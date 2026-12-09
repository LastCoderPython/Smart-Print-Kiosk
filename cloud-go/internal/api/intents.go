package api

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/smart-print-kiosk/cloud/internal/db"
	"github.com/smart-print-kiosk/cloud/internal/providers"
	"github.com/smart-print-kiosk/cloud/internal/signing"
)

// IntentTTL is how long a payment QR stays payable (W2-3: 5 minutes).
const IntentTTL = 5 * time.Minute

// IntentsHandler serves the kiosk-facing payment-intent API and the admin
// refund API. Both are shared-secret authenticated (X-Kiosk-Key /
// X-Admin-Key) until per-kiosk certs arrive with Wave 3 TLS.
type IntentsHandler struct {
	db       *db.PostgresDB
	provider providers.Adapter
	kioskKey string
	adminKey string
	priv     ed25519.PrivateKey
}

func NewIntentsHandler(database *db.PostgresDB, provider providers.Adapter, kioskKey, adminKey string, priv ed25519.PrivateKey) *IntentsHandler {
	return &IntentsHandler{db: database, provider: provider, kioskKey: kioskKey, adminKey: adminKey, priv: priv}
}

// intentRequest is what the kiosk sends when a job is priced.
type intentRequest struct {
	KioskID     string `json:"kiosk_id"`
	JobRef      string `json:"job_ref"`
	AmountPaise int64  `json:"amount_paise"`
}

// intentResponse tells the kiosk what to render as a QR code.
type intentResponse struct {
	IntentID    string    `json:"intent_id"`
	JobRef      string    `json:"job_ref"`
	QRPayload   string    `json:"qr_payload"`
	AmountPaise int64     `json:"amount_paise"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// HandleCreateIntent serves POST /payments/intent (kiosk-authenticated).
// W2-9: one live intent per job — a repeat request returns the existing one.
func (h *IntentsHandler) HandleCreateIntent(w http.ResponseWriter, r *http.Request) {
	if !checkKey(w, r, "X-Kiosk-Key", h.kioskKey) {
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req intentRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if req.KioskID == "" || req.JobRef == "" || req.AmountPaise <= 0 {
		http.Error(w, `{"error":"MSG_MALFORMED","message":"kiosk_id, job_ref and positive amount_paise are required"}`, http.StatusBadRequest)
		return
	}

	// Create at the provider first, then persist.
	intent, err := h.provider.CreateIntent(r.Context(), req.JobRef, req.AmountPaise, IntentTTL)
	if err != nil {
		slog.Error("Provider intent creation failed", "provider", h.provider.Name(), "error", err)
		http.Error(w, `{"error":"PROVIDER_UNAVAILABLE"}`, http.StatusBadGateway)
		return
	}

	row := db.IntentRow{
		IntentID:    uuid.New().String(),
		KioskID:     req.KioskID,
		JobRef:      req.JobRef,
		AmountPaise: req.AmountPaise,
		Status:      "CREATED",
		Provider:    h.provider.Name(),
		ProviderRef: intent.ProviderRef,
		QRPayload:   intent.QRPayload,
		ExpiresAt:   intent.ExpiresAt,
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	stored, created, err := h.db.GetOrCreateIntent(ctx, row)
	if err != nil {
		slog.Error("Failed to store intent", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !created {
		slog.Info("Returning existing live intent (W2-9 single-intent rule)", "job_ref", req.JobRef, "intent_id", stored.IntentID)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(intentResponse{
		IntentID:    stored.IntentID,
		JobRef:      stored.JobRef,
		QRPayload:   stored.QRPayload,
		AmountPaise: stored.AmountPaise,
		ExpiresAt:   stored.ExpiresAt,
	})
}

// refundRequest identifies what to refund.
type refundRequest struct {
	IntentID string `json:"intent_id"`
}

// HandleRefund serves POST /admin/refund (admin-authenticated).
func (h *IntentsHandler) HandleRefund(w http.ResponseWriter, r *http.Request) {
	if !checkKey(w, r, "X-Admin-Key", h.adminKey) {
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req refundRequest
	if err := json.Unmarshal(body, &req); err != nil || req.IntentID == "" {
		http.Error(w, `{"error":"MSG_MALFORMED"}`, http.StatusBadRequest)
		return
	}

	// Refund at the provider AFTER the DB refund commits? No — provider
	// first is unsafe (double refund on retry); DB-first is safe (single
	// transition) and a failed provider call is a manual follow-up. The
	// envelope only goes out when the DB transition succeeds.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	result, err := h.db.RefundAndQueue(ctx, req.IntentID, func(seq int64, intent db.IntentRow) (string, error) {
		env := &signing.Envelope{
			V:     1,
			ID:    "refund-" + uuid.New().String(),
			Seq:   seq,
			TS:    time.Now().UTC(),
			Exp:   time.Now().UTC().Add(5 * time.Minute),
			Kiosk: intent.KioskID,
			Type:  "payment.refunded",
			Body: map[string]interface{}{
				"job_ref":      intent.JobRef,
				"amount_paise": intent.AmountPaise,
				"intent_id":    intent.IntentID,
			},
		}
		if err := signing.Sign(env, h.priv); err != nil {
			return "", err
		}
		wire, err := json.Marshal(env)
		if err != nil {
			return "", err
		}
		return string(wire), nil
	})
	if err != nil {
		slog.Error("Refund failed", "intent_id", req.IntentID, "error", err)
		http.Error(w, `{"error":"REFUND_FAILED"}`, http.StatusBadRequest)
		return
	}

	if result == db.ResultDuplicateEvent {
		// Already refunded — idempotent success.
		w.WriteHeader(http.StatusOK)
		return
	}

	// Provider-side refund (best-effort; DB already guarantees single-flight).
	if err := h.provider.Refund(r.Context(), req.IntentID, 0); err != nil {
		slog.Warn("Provider refund call failed — needs manual follow-up", "intent_id", req.IntentID, "error", err)
	} else {
		slog.Info("Refund issued", "intent_id", req.IntentID)
	}
	w.WriteHeader(http.StatusOK)
}

// checkKey enforces a shared-secret header with constant-time comparison.
func checkKey(w http.ResponseWriter, r *http.Request, header, want string) bool {
	got := r.Header.Get(header)
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}
