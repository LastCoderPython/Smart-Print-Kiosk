package simulator

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/smart-print-kiosk/edge/internal/print"
)

// FakePrinter implements print.Printer for local dev/testing.
//
// Semantics mirror the CUPS flow: SubmitHeld parks the job (HELD), Release
// starts it, and sheets tick one at a time with pageDelay between them.
// JamAtPage simulates a paper jam after N sheets (P12); ForceNextJobFailure
// fails at submission; SetOffline simulates an unreachable printer.
type FakePrinter struct {
	mu         sync.Mutex // guards jobs map AND every fakeJob's fields
	jobCounter int
	jobs       map[string]*fakeJob
	pageDelay  time.Duration
	offline    bool

	failNextJob bool
	jamAtPage   int // one-shot: next released job jams after N sheets
}

type fakeJob struct {
	opts       print.PrintOptions
	status     print.JobStatus
	sheetsDone int
	errCode    string
	cancel     chan struct{}
}

// NewFakePrinter creates a printer whose sheets complete every `delay`.
func NewFakePrinter(delay time.Duration) *FakePrinter {
	return &FakePrinter{
		jobs:      make(map[string]*fakeJob),
		pageDelay: delay,
	}
}

// SetOffline toggles printer availability.
func (f *FakePrinter) SetOffline(offline bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offline = offline
}

// ForceNextJobFailure fails the next SubmitHeld call.
func (f *FakePrinter) ForceNextJobFailure() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNextJob = true
}

// JamAtPage makes the next released job jam after n sheets (0 = never).
func (f *FakePrinter) JamAtPage(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jamAtPage = n
}

// SubmitHeld parks a job at the printer without printing it.
func (f *FakePrinter) SubmitHeld(ctx context.Context, pdfPath string, opts print.PrintOptions) (print.JobHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.offline {
		return "", fmt.Errorf("printer is offline")
	}
	if f.failNextJob {
		f.failNextJob = false
		slog.Warn("[FAKE] Printer forced to fail at submission", "file", pdfPath)
		return "", fmt.Errorf("submission failed (forced)")
	}

	f.jobCounter++
	id := fmt.Sprintf("FAKE-%d", f.jobCounter)
	f.jobs[id] = &fakeJob{
		opts:   opts,
		status: print.StatusHeld,
		cancel: make(chan struct{}),
	}
	slog.Info("[FAKE] Job submitted HELD", "handle", id, "file", pdfPath,
		"copies", opts.Copies, "pages", opts.ExpectedPages)
	return print.JobHandle(id), nil
}

// Release starts the held job printing, one sheet per pageDelay.
func (f *FakePrinter) Release(ctx context.Context, handle print.JobHandle) error {
	f.mu.Lock()
	job, ok := f.jobs[string(handle)]
	jamAt := f.jamAtPage
	f.jamAtPage = 0 // one-shot
	if !ok {
		f.mu.Unlock()
		return fmt.Errorf("unknown job handle %s", handle)
	}
	if job.status != print.StatusHeld {
		f.mu.Unlock()
		return fmt.Errorf("job %s is %s, not HELD", handle, job.status)
	}
	job.status = print.StatusPrinting
	totalSheets := job.opts.ExpectedPages * max(1, job.opts.Copies)
	f.mu.Unlock()

	go func(id string, job *fakeJob, total int, jamAt int) {
		ticker := time.NewTicker(f.pageDelay)
		defer ticker.Stop()
		for sheet := 1; sheet <= total; sheet++ {
			select {
			case <-job.cancel:
				f.mu.Lock()
				if job.status == print.StatusPrinting {
					job.status = print.StatusCancelled
				}
				f.mu.Unlock()
				slog.Info("[FAKE] Print cancelled", "handle", id, "sheets_done", job.sheetsDone)
				return
			case <-ticker.C:
			}

			f.mu.Lock()
			if jamAt > 0 && sheet > jamAt {
				job.status = print.StatusFailed
				job.errCode = "PRINT_JAM"
				f.mu.Unlock()
				slog.Warn("[FAKE] Paper jam!", "handle", id, "sheets_done", job.sheetsDone, "of", total)
				return
			}
			job.sheetsDone = sheet
			if sheet == total {
				job.status = print.StatusCompleted
			}
			sheets := job.sheetsDone
			f.mu.Unlock()
			slog.Info("[FAKE] Sheet ejected", "handle", id, "sheet", sheets, "of", total)
		}
	}(string(handle), job, totalSheets, jamAt)

	return nil
}

// Progress reports mechanical truth: sheets physically completed.
func (f *FakePrinter) Progress(ctx context.Context, handle print.JobHandle) (print.PrintProgress, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	job, ok := f.jobs[string(handle)]
	if !ok {
		return print.PrintProgress{}, fmt.Errorf("unknown job handle %s", handle)
	}
	return print.PrintProgress{
		Status:          job.status,
		SheetsCompleted: job.sheetsDone,
		ErrorCode:       job.errCode,
	}, nil
}

// Cancel removes a held or printing job.
func (f *FakePrinter) Cancel(ctx context.Context, handle print.JobHandle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	job, ok := f.jobs[string(handle)]
	if !ok {
		return fmt.Errorf("unknown job handle %s", handle)
	}
	switch job.status {
	case print.StatusHeld:
		job.status = print.StatusCancelled
	case print.StatusPrinting:
		close(job.cancel) // the print goroutine marks it cancelled
	default:
		// already terminal — nothing to do
	}
	return nil
}

// IsOnline reports printer availability.
func (f *FakePrinter) IsOnline(ctx context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.offline, nil
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
