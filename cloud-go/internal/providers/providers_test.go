package providers_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/smart-print-kiosk/cloud/internal/providers"
)

func TestFakeAdapterCreatesIntent(t *testing.T) {
	var a providers.FakeAdapter
	intent, err := a.CreateIntent(context.Background(), "J-20261208-K001-001", 600, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if intent.ProviderRef == "" || intent.QRPayload == "" {
		t.Fatalf("intent incomplete: %+v", intent)
	}
	if !strings.HasPrefix(intent.QRPayload, "upi://pay?") {
		t.Errorf("QR payload should be a UPI string, got %q", intent.QRPayload)
	}
	if !strings.Contains(intent.QRPayload, "am=6") { // 600 paise = ₹6
		t.Errorf("QR payload should carry rupees amount, got %q", intent.QRPayload)
	}
	if !strings.Contains(intent.QRPayload, "J-20261208-K001-001") {
		t.Errorf("QR payload should carry the job ref, got %q", intent.QRPayload)
	}
	if time.Until(intent.ExpiresAt) > 5*time.Minute+time.Second {
		t.Errorf("expiry should honor the TTL, got %v", intent.ExpiresAt)
	}
}

func TestFakeAdapterRejectsBadAmount(t *testing.T) {
	var a providers.FakeAdapter
	if _, err := a.CreateIntent(context.Background(), "J-1", 0, time.Minute); err == nil {
		t.Fatal("zero amount accepted")
	}
	if _, err := a.CreateIntent(context.Background(), "J-1", -5, time.Minute); err == nil {
		t.Fatal("negative amount accepted")
	}
}

func TestFakeAdapterCloseAndRefundAreNoops(t *testing.T) {
	var a providers.FakeAdapter
	if err := a.CloseIntent(context.Background(), "ref"); err != nil {
		t.Fatal(err)
	}
	if err := a.Refund(context.Background(), "ref", 600); err != nil {
		t.Fatal(err)
	}
}

func TestRazorpayStubRefusesEverything(t *testing.T) {
	a := &providers.RazorpayAdapter{}
	if _, err := a.CreateIntent(context.Background(), "J-1", 600, time.Minute); err == nil {
		t.Fatal("stub accepted CreateIntent")
	} else if !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("want not-configured error, got %v", err)
	}
	if err := a.CloseIntent(context.Background(), "ref"); err == nil {
		t.Fatal("stub accepted CloseIntent")
	}
	if err := a.Refund(context.Background(), "ref", 600); err == nil {
		t.Fatal("stub accepted Refund")
	}
}
