package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/smart-print-kiosk/edge/internal/contracts"
	"github.com/smart-print-kiosk/edge/internal/ledger"
	"github.com/smart-print-kiosk/edge/internal/print"
)

// job is the in-memory working set for one print job. The LEDGER is the
// source of truth for state; this view drives the UI and holds runtime
// handles (pdf path, print handle, QR) that cannot be persisted.
type job struct {
	state       contracts.JobState
	amountPaise int64
	pages       int
	sheetsDone  int
	sessionID   string
	pdfPath     string
	qrPayload   string
	intentID    string
	expiresAt   time.Time
	printHandle print.JobHandle
	hidden      bool // cleared from the kiosk view after its display window
}

// CreateJob is the JobCreator callback invoked by the upload handler once a
// file is safely in tmpfs: JOB_CREATED → JOB_UPLOADED, then the async
// pipeline takes over (convert → price → submit held → intent).
func (a *App) CreateJob(sessionID string) (string, error) {
	now := time.Now().UTC()

	a.ledgerMu.Lock()
	jobID, err := a.ledger.NextJobID(a.cfg.KioskID, now)
	if err != nil {
		a.ledgerMu.Unlock()
		return "", fmt.Errorf("derive job id: %w", err)
	}
	if err := a.ledger.Append(ledger.LedgerEvent{
		Type:      contracts.EvtJobCreated,
		JobID:     jobID,
		CreatedAt: now,
	}, contracts.StatePending); err != nil {
		a.ledgerMu.Unlock()
		return "", fmt.Errorf("append JOB_CREATED: %w", err)
	}
	if err := a.ledger.Append(ledger.LedgerEvent{
		Type:      contracts.EvtJobUploaded,
		JobID:     jobID,
		Body:      map[string]interface{}{"session_id": sessionID},
		CreatedAt: now,
	}, contracts.JobUploaded); err != nil {
		a.ledgerMu.Unlock()
		return "", fmt.Errorf("append JOB_UPLOADED: %w", err)
	}
	a.ledgerMu.Unlock()

	a.mu.Lock()
	a.jobs[jobID] = &job{
		state:     contracts.JobUploaded,
		sessionID: sessionID,
	}
	a.mu.Unlock()

	slog.Info("Job created", "job_id", jobID, "session_id", sessionID)

	go a.processJob(jobID)
	return jobID, nil
}

// processJob drives UPLOADED → PRICED → AWAITING_PAYMENT:
// convert → count pages → price → submit HELD to the printer (W2-6) →
// request a payment intent → start the expiry timer.
func (a *App) processJob(jobID string) {
	// 1. Convert to PDF (fast path: already a PDF)
	pdfPath, err := a.pipeline.ConvertToPDF(context.Background(), a.sessionOf(jobID), a.rawPathOf(jobID))
	if err != nil {
		a.failJob(jobID, classifyConvertError(err), err)
		return
	}
	a.mu.Lock()
	if j := a.jobs[jobID]; j != nil {
		j.pdfPath = pdfPath
	}
	a.mu.Unlock()

	// 2. Count pages and price (D13: flat ₹X per B&W page)
	pages, err := a.pageCounter.CountPages(pdfPath)
	if err != nil {
		a.failJob(jobID, "DOC_MALFORMED", err)
		return
	}
	price := int64(pages) * a.pricePerPage

	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:        contracts.EvtJobPriced,
		JobID:       jobID,
		AmountPaise: contracts.Paise(price),
		Pages:       pages,
	}); err != nil {
		return // invalid transition = a cancel/expiry won the race; logged already
	}

	// 3. Submit HELD to the printer — conversion and queueing happen BEFORE
	// payment so the release is instant (W2-6).
	handle, err := a.printer.SubmitHeld(context.Background(), pdfPath, print.PrintOptions{
		Copies:        1, // pilot: single copy, no duplex (D13)
		ExpectedPages: pages,
	})
	if err != nil {
		a.failJob(jobID, "PRINT_OFFLINE", err)
		return
	}
	a.mu.Lock()
	if j := a.jobs[jobID]; j != nil {
		j.printHandle = handle
	}
	a.mu.Unlock()
	slog.Info("Job parked at printer (held)", "job_id", jobID, "handle", handle)

	// 4. Payment intent (retry briefly — cloud hiccups shouldn't kill a job)
	var intent PaymentIntent
	for attempt := 1; attempt <= 3; attempt++ {
		intent, err = a.paymentClient.CreateIntent(a.cfg.KioskID, jobID, price)
		if err == nil {
			break
		}
		slog.Warn("Intent request failed", "job_id", jobID, "attempt", attempt, "error", err)
		time.Sleep(time.Duration(attempt) * 2 * time.Second)
	}
	if err != nil {
		// No payment possible → job dies. Print handle cancelled.
		a.cancelHeld(jobID)
		a.expireJob(jobID, fmt.Sprintf("intent creation failed: %v", err))
		return
	}

	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:        contracts.EvtIntentCreated,
		JobID:       jobID,
		AmountPaise: contracts.Paise(intent.AmountPaise),
		PaymentRef:  intent.IntentID,
		Body:        map[string]interface{}{"qr_payload": intent.QRPayload, "expires_at": intent.ExpiresAt.Format(time.RFC3339)},
	}); err != nil {
		a.cancelHeld(jobID)
		return
	}

	a.mu.Lock()
	if j := a.jobs[jobID]; j != nil {
		j.qrPayload = intent.QRPayload
		j.intentID = intent.IntentID
		j.expiresAt = intent.ExpiresAt
	}
	a.mu.Unlock()

	// 5. Expiry timer (W2-3): QR unpayable after the TTL.
	time.AfterFunc(a.paymentTTL, func() { a.onPaymentExpired(jobID) })

	slog.Info("Awaiting payment", "job_id", jobID, "amount_paise", price, "pages", pages, "expires_at", intent.ExpiresAt)
}

// printJob drives PAID → RELEASED → PRINTING → COMPLETED/FAILED.
// Called in a goroutine on payment confirmation.
func (a *App) printJob(jobID string) {
	j := a.jobOf(jobID)
	if j == nil || j.printHandle == "" {
		// Never submitted (e.g. boot-recovered job) — nothing to print.
		a.failJob(jobID, "PRINT_OFFLINE", errors.New("no print handle at print time"))
		return
	}

	// Release the held job: paper may now move.
	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:  contracts.EvtJobReleased,
		JobID: jobID,
	}); err != nil {
		a.cancelHeld(jobID)
		return
	}
	if err := a.printer.Release(context.Background(), j.printHandle); err != nil {
		a.failJob(jobID, "PRINT_OFFLINE", err)
		return
	}

	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:  contracts.EvtPrintStarted,
		JobID: jobID,
	}); err != nil {
		return
	}

	// Poll progress: one PAGE_PRINTED ledger event per completed sheet
	// (W2-7 — mechanical refund evidence).
	ctx := context.Background()
	lastSheets := 0
	for {
		progress, err := a.printer.Progress(ctx, j.printHandle)
		if err != nil {
			a.failJob(jobID, "PRINT_OFFLINE", err)
			return
		}

		for sheet := lastSheets + 1; sheet <= progress.SheetsCompleted; sheet++ {
			if _, err := a.transition(jobID, ledger.LedgerEvent{
				Type:  contracts.EvtPagePrinted,
				JobID: jobID,
				Pages: sheet,
			}); err != nil {
				return
			}
			lastSheets = sheet
			a.mu.Lock()
			if jv := a.jobs[jobID]; jv != nil {
				jv.sheetsDone = sheet
			}
			a.mu.Unlock()
		}

		switch progress.Status {
		case print.StatusCompleted:
			if _, err := a.transition(jobID, ledger.LedgerEvent{
				Type:  contracts.EvtJobCompleted,
				JobID: jobID,
			}); err != nil {
				return
			}
			a.wipeSession(jobID)
			slog.Info("Job completed", "job_id", jobID, "sheets", lastSheets)
			return
		case print.StatusFailed, print.StatusCancelled:
			a.failJob(jobID, orDefault(progress.ErrorCode, "PRINT_FAILED"), fmt.Errorf("printer reported %s", progress.Status))
			return
		}

		time.Sleep(a.printPollInterval)
	}
}

// onPaymentExpired fires when the payment TTL lapses.
func (a *App) onPaymentExpired(jobID string) {
	j := a.jobOf(jobID)
	if j == nil {
		return
	}
	if j.state != contracts.JobAwaitingPayment {
		return // paid, cancelled, or already expired — the machine guards
	}
	a.cancelHeld(jobID)
	a.expireJob(jobID, "payment window elapsed")
}

// expireJob moves a job to EXPIRED (never prints; a late payment can still
// store credit → LATE_CREDIT, P6).
func (a *App) expireJob(jobID, reason string) {
	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:  contracts.EvtJobExpired,
		JobID: jobID,
		Body:  map[string]interface{}{"reason": reason},
	}); err != nil {
		return
	}
	a.mu.Lock()
	if j := a.jobs[jobID]; j != nil {
		j.qrPayload = "" // QR off the screen
	}
	a.mu.Unlock()
	a.wipeSession(jobID)
	slog.Info("Job expired", "job_id", jobID, "reason", reason)
}

// failJob moves a job to FAILED with a stable error code. The cause is
// logged FIRST — a rejected transition must never hide the original error
// (found the hard way: a printer failure at PRICED was invisible because
// the machine rejected JOB_FAILED and failJob returned early).
func (a *App) failJob(jobID, code string, cause error) {
	slog.Error("Job failed", "job_id", jobID, "error_code", code, "cause", cause)
	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:  contracts.EvtJobFailed,
		JobID: jobID,
		Body:  map[string]interface{}{"error_code": code, "detail": cause.Error()},
	}); err != nil {
		slog.Error("FAILED transition rejected — job left in prior state", "job_id", jobID, "from_state", a.jobOf(jobID).state, "error", err)
		return
	}
	a.wipeSession(jobID)
}

// cancelJob handles POST /api/jobs/<id>/cancel (W2-8).
func (a *App) cancelJob(jobID string) error {
	a.cancelHeld(jobID)
	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:  contracts.EvtJobCancelled,
		JobID: jobID,
		Body:  map[string]interface{}{"source": "api"},
	}); err != nil {
		return err
	}
	a.wipeSession(jobID)
	return nil
}

// storeLateCredit handles payment.late envelopes: EXPIRED → LATE_CREDIT.
// The money is recorded but paper NEVER moves (P6).
func (a *App) storeLateCredit(jobID string, amount contracts.Paise, body interface{}) {
	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:        contracts.EvtLateCreditStored,
		JobID:       jobID,
		AmountPaise: amount,
		Body:        body,
	}); err != nil {
		return
	}
	slog.Warn("Late payment stored as credit (no print) — refund via admin", "job_id", jobID, "amount_paise", amount)
}

// refundJob handles payment.refunded envelopes: → REFUNDED + cancel print.
func (a *App) refundJob(jobID string, body interface{}) {
	a.cancelHeld(jobID)
	if _, err := a.transition(jobID, ledger.LedgerEvent{
		Type:  contracts.EvtRefundIssued,
		JobID: jobID,
		Body:  body,
	}); err != nil {
		return
	}
	a.wipeSession(jobID)
	slog.Info("Job refunded", "job_id", jobID)
}

// transition applies an event through the state machine and the ledger.
// The machine is the concurrency guard: whichever of payment/expiry/cancel
// arrives first wins; the others get a typed "invalid transition" error.
func (a *App) transition(jobID string, ev ledger.LedgerEvent) (contracts.JobState, error) {
	a.mu.Lock()
	j := a.jobs[jobID]
	current := contracts.JobState("")
	if j != nil {
		current = j.state
	}
	a.mu.Unlock()

	newState, err := a.sm.Transition(current, ev)
	if err != nil {
		slog.Warn("Transition rejected", "job_id", jobID, "from", current, "event", ev.Type, "error", err)
		return current, err
	}

	a.ledgerMu.Lock()
	appErr := a.ledger.Append(ev, newState)
	a.ledgerMu.Unlock()
	if appErr != nil {
		slog.Error("Ledger append failed", "job_id", jobID, "event", ev.Type, "error", appErr)
		return current, appErr
	}

	a.mu.Lock()
	if j := a.jobs[jobID]; j != nil {
		j.state = newState
		j.hidden = false // a revived job (e.g. late credit) is shown again
		if ev.AmountPaise != 0 {
			j.amountPaise = int64(ev.AmountPaise)
		}
		if ev.Pages != 0 && ev.Type == contracts.EvtJobPriced {
			j.pages = ev.Pages
		}
	}
	a.mu.Unlock()

	if stateAutoClears(newState) {
		a.scheduleJobClear(jobID, newState)
	}

	return newState, nil
}

// stateAutoClears reports whether the kiosk screen should return to idle
// after a short display window once a job reaches this state. EXPIRED is
// included even though it is not terminal: the job stays in memory so a late
// payment can still reach LATE_CREDIT (P6), but it stops occupying the screen.
func stateAutoClears(s contracts.JobState) bool {
	return s.IsTerminal() || s == contracts.JobExpired
}

// scheduleJobClear hides a finished/expired job from the kiosk view after
// the display window, so the screen returns to "Ready to Print" on its own.
// The job is hidden (not deleted): EXPIRED must still accept a late payment,
// and the ledger keeps the full audit trail.
func (a *App) scheduleJobClear(jobID string, shownState contracts.JobState) {
	time.AfterFunc(a.terminalDisplayTTL, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if j := a.jobs[jobID]; j != nil && j.state == shownState {
			j.hidden = true
			slog.Info("Finished job cleared from kiosk view", "job_id", jobID, "state", shownState)
		}
	})
}

// cancelHeld removes a parked/printing job from the printer (best-effort).
func (a *App) cancelHeld(jobID string) {
	a.mu.Lock()
	j := a.jobs[jobID]
	handle := print.JobHandle("")
	if j != nil {
		handle = j.printHandle
	}
	a.mu.Unlock()
	if handle == "" {
		return
	}
	if err := a.printer.Cancel(context.Background(), handle); err != nil {
		slog.Warn("Printer cancel failed", "job_id", jobID, "handle", handle, "error", err)
	}
}

// wipeSession removes tmpfs files for the job (privacy).
func (a *App) wipeSession(jobID string) {
	a.mu.Lock()
	sessionID := ""
	if j := a.jobs[jobID]; j != nil {
		sessionID = j.sessionID
	}
	a.mu.Unlock()
	if sessionID == "" {
		return
	}
	if err := a.pipeline.WipeSession(sessionID); err != nil {
		slog.Error("Session wipe failed", "job_id", jobID, "session_id", sessionID, "error", err)
	}
}

func (a *App) jobOf(jobID string) *job {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.jobs[jobID]
}

func (a *App) sessionOf(jobID string) string {
	if j := a.jobOf(jobID); j != nil {
		return j.sessionID
	}
	return ""
}

func (a *App) rawPathOf(jobID string) string {
	if j := a.jobOf(jobID); j != nil {
		return a.pipeline.RawUploadPath(j.sessionID)
	}
	return ""
}

func classifyConvertError(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return "DOC_CONVERT_TIMEOUT"
	default:
		return "DOC_MALFORMED"
	}
}

func orDefault(code, fallback string) string {
	if code == "" {
		return fallback
	}
	return code
}
