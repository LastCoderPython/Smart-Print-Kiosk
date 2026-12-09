package api

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/smart-print-kiosk/cloud/internal/db"
	"github.com/smart-print-kiosk/cloud/internal/providers"
	"github.com/smart-print-kiosk/cloud/internal/signing"
)

// envelopeTTL bounds how long a signed envelope stays acceptable to a kiosk
// (the edge rejects anything older — replay protection window).
const envelopeTTL = 5 * time.Minute

// maxWebhookBody caps webhook payload size; Razorpay payloads are far smaller.
const maxWebhookBody = 1 << 20 // 1 MB

type WebhookHandler struct {
	db        *db.PostgresDB
	secretKey string
	priv      ed25519.PrivateKey
	provider  providers.Adapter
}

func NewWebhookHandler(database *db.PostgresDB, secretKey string, priv ed25519.PrivateKey, provider providers.Adapter) *WebhookHandler {
	return &WebhookHandler{
		db:        database,
		secretKey: secretKey,
		priv:      priv,
		provider:  provider,
	}
}

// razorpayWebhook is the subset of the Razorpay webhook payload we consume.
type razorpayWebhook struct {
	Event   string `json:"event"`
	Payload struct {
		Payment struct {
			Entity struct {
				ID     string `json:"id"`
				Amount int64  `json:"amount"` // paise
				Status string `json:"status"`
				Notes  struct {
					KioskID string `json:"kiosk_id"`
					JobID   string `json:"job_id"`
				} `json:"notes"`
			} `json:"entity"`
		} `json:"payment"`
	} `json:"payload"`
}

// HandleRazorpay receives webhooks from Razorpay (or the local fake provider).
// Flow: verify HMAC → extract payment credit → match against the job's
// intent (single confirmation, exact amount, expiry classification) →
// persist + queue the signed envelope in one transaction.
func (h *WebhookHandler) HandleRazorpay(w http.ResponseWriter, r *http.Request) {
	signature := r.Header.Get("X-Razorpay-Signature")
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	// 1. Verify HMAC signature
	if !h.verifySignature(body, signature) {
		slog.Warn("Invalid webhook signature")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// 2. Parse payload
	var payload razorpayWebhook
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	// Only payment-credit events release print jobs; ACK the rest so the
	// provider stops retrying.
	if !isCreditEvent(payload.Event) {
		slog.Info("Ignoring non-credit webhook event", "event", payload.Event)
		w.WriteHeader(http.StatusOK)
		return
	}

	entity := payload.Payload.Payment.Entity
	kioskID := entity.Notes.KioskID
	jobID := entity.Notes.JobID
	if kioskID == "" || jobID == "" {
		slog.Warn("Webhook missing kiosk_id/job_id in notes", "event_id", r.Header.Get("X-Razorpay-Event-Id"))
		w.WriteHeader(http.StatusOK) // ACK so they stop retrying
		return
	}

	eventID := r.Header.Get("X-Razorpay-Event-Id")
	if eventID == "" {
		eventID = entity.ID // fallback
	}

	// 3. The money path: payment + intent matching + signed envelope, one tx.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	buildPayload := func(seq int64, late bool) (string, error) {
		now := time.Now().UTC()
		envType := "payment.confirmed"
		if late {
			envType = "payment.late" // payment after expiry → LATE_CREDIT on the kiosk, never prints
		}
		env := &signing.Envelope{
			V:     1,
			ID:    eventID,
			Seq:   seq,
			TS:    now,
			Exp:   now.Add(envelopeTTL),
			Kiosk: kioskID,
			Type:  envType,
			Body: map[string]interface{}{
				"amount_paise": entity.Amount,
				"job_ref":      jobID,
				"payment_ref":  entity.ID,
				"provider":     "razorpay",
			},
		}
		if err := signing.Sign(env, h.priv); err != nil {
			return "", fmt.Errorf("sign envelope: %w", err)
		}
		wire, err := json.Marshal(env)
		if err != nil {
			return "", fmt.Errorf("marshal envelope: %w", err)
		}
		return string(wire), nil
	}

	result, err := h.db.ConfirmPaymentAndQueue(
		ctx, eventID, "razorpay", entity.ID, jobID, kioskID, entity.Amount, entity.Status, buildPayload,
	)
	if err != nil {
		slog.Error("Failed to process payment", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// 4. Classify the outcome. Everything except a hard error is ACKed (200)
	// so the provider stops retrying; the payment row is stored either way.
	switch result {
	case db.ResultConfirmed:
		slog.Info("Payment confirmed", "event_id", eventID, "kiosk_id", kioskID, "job_id", jobID, "amount_paise", entity.Amount)
		// W2-9: kill the QR seconds after confirmation so nobody pays twice.
		if err := h.closeIntentForJob(r.Context(), jobID); err != nil {
			slog.Warn("CloseIntent failed (QR may remain payable)", "job_id", jobID, "error", err)
		}
	case db.ResultLate:
		slog.Warn("Late payment for expired intent — stored, never prints; refund via admin",
			"event_id", eventID, "job_id", jobID, "amount_paise", entity.Amount)
		if err := h.closeIntentForJob(r.Context(), jobID); err != nil {
			slog.Warn("CloseIntent failed", "job_id", jobID, "error", err)
		}
	case db.ResultDuplicateEvent:
		slog.Info("Duplicate webhook event redelivered", "event_id", eventID)
	case db.ResultDuplicatePay:
		slog.Warn("PAY_DUPLICATE: second payment for a confirmed intent — stored, no print; refund via admin",
			"event_id", eventID, "job_id", jobID, "amount_paise", entity.Amount)
	case db.ResultAmountMismatch:
		slog.Warn("PAY_AMOUNT_MISMATCH: paid amount ≠ intent amount — stored, no print",
			"event_id", eventID, "job_id", jobID, "paid_paise", entity.Amount)
	case db.ResultNoIntent:
		slog.Warn("PAY_UNKNOWN: payment for a job with no intent — stored, no print",
			"event_id", eventID, "job_id", jobID)
	case db.ResultRefundedIntent:
		slog.Warn("Payment arrived for an already-refunded job — stored, no action",
			"event_id", eventID, "job_id", jobID)
	}

	w.WriteHeader(http.StatusOK)
}

// closeIntentForJob best-effort invalidates the QR at the provider (W2-9),
// so a second scan of the same code cannot collect money again.
func (h *WebhookHandler) closeIntentForJob(ctx context.Context, jobRef string) error {
	providerRef, err := h.db.GetProviderRefByJobRef(ctx, jobRef)
	if err != nil {
		return fmt.Errorf("lookup intent for close: %w", err)
	}
	if providerRef == "" {
		return nil
	}
	return h.provider.CloseIntent(ctx, providerRef)
}

// isCreditEvent reports whether this webhook event means money actually moved
// into our account (as opposed to created/pending/failed events).
func isCreditEvent(event string) bool {
	switch event {
	case "qr_code.credited", "payment.captured", "payment.success":
		return true
	}
	return false
}

func (h *WebhookHandler) verifySignature(body []byte, signature string) bool {
	mac := hmac.New(sha256.New, []byte(h.secretKey))
	mac.Write(body)
	expectedMAC := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(signature), []byte(expectedMAC))
}
