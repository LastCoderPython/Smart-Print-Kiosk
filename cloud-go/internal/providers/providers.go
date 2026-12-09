// Package providers defines the payment-provider adapter interface (D3).
// Switching providers = implementing this interface + an env var — never a
// refactor. The fake adapter is the dev default; Razorpay lands post-KYC.
package providers

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"time"
)

// Intent is a payment intent created at a provider: what the kiosk shows as
// a QR code and what a webhook is matched against.
type Intent struct {
	ProviderRef string // provider's payment/QR reference
	QRPayload   string // rendered as the QR code (e.g. upi://pay?...)
	ExpiresAt   time.Time
}

// Adapter is the payment-provider boundary.
type Adapter interface {
	Name() string
	CreateIntent(ctx context.Context, jobRef string, amountPaise int64, ttl time.Duration) (Intent, error)
	// CloseIntent invalidates the QR at the provider moments after payment
	// confirms, so a second scan cannot collect money again (W2-9).
	CloseIntent(ctx context.Context, providerRef string) error
	Refund(ctx context.Context, providerRef string, amountPaise int64) error
}

// FakeAdapter is the local-dev payment provider. QR payloads are real
// UPI-shaped strings so the kiosk UI renders an honest QR; nothing can
// actually pay them.
type FakeAdapter struct{}

func (FakeAdapter) Name() string { return "fake" }

func (FakeAdapter) CreateIntent(ctx context.Context, jobRef string, amountPaise int64, ttl time.Duration) (Intent, error) {
	if amountPaise <= 0 {
		return Intent{}, fmt.Errorf("fake: amount must be positive, got %d paise", amountPaise)
	}
	qr := fmt.Sprintf("upi://pay?pa=printkiosk@fake&pn=Print%%20Kiosk&am=%d&tn=%s",
		amountPaise/100, url.QueryEscape(jobRef))
	return Intent{
		ProviderRef: fmt.Sprintf("fake_intent_%d", time.Now().UnixNano()),
		QRPayload:   qr,
		ExpiresAt:   time.Now().UTC().Add(ttl),
	}, nil
}

func (FakeAdapter) CloseIntent(ctx context.Context, providerRef string) error {
	slog.Info("[FAKE] Intent closed — QR no longer payable", "provider_ref", providerRef)
	return nil
}

func (FakeAdapter) Refund(ctx context.Context, providerRef string, amountPaise int64) error {
	slog.Info("[FAKE] Refund issued", "provider_ref", providerRef, "amount_paise", amountPaise)
	return nil
}

// RazorpayAdapter is a stub until the account completes KYC (W2-5). It
// refuses every operation with a typed error so misconfiguration is loud.
type RazorpayAdapter struct {
	KeyID     string
	KeySecret string
}

func (r *RazorpayAdapter) Name() string { return "razorpay" }

// ErrNotConfigured is returned by the Razorpay stub for every operation.
var ErrNotConfigured = fmt.Errorf("razorpay: not configured — set RAZORPAY_KEY_ID/RAZORPAY_KEY_SECRET after KYC (W2-5)")

func (r *RazorpayAdapter) CreateIntent(ctx context.Context, jobRef string, amountPaise int64, ttl time.Duration) (Intent, error) {
	return Intent{}, ErrNotConfigured
}

func (r *RazorpayAdapter) CloseIntent(ctx context.Context, providerRef string) error {
	return ErrNotConfigured
}

func (r *RazorpayAdapter) Refund(ctx context.Context, providerRef string, amountPaise int64) error {
	return ErrNotConfigured
}
