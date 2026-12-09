package contracts_test

import (
	"testing"
	"time"

	"github.com/smart-print-kiosk/edge/internal/contracts"
)

var vecNow = time.Date(2026, 11, 22, 0, 2, 0, 0, time.UTC) // inside the vector's validity window

func validEnvelope() *contracts.Envelope {
	ts := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	exp := time.Date(2026, 11, 22, 0, 5, 0, 0, time.UTC)
	return &contracts.Envelope{
		V: 1, ID: "env-1", Seq: 10,
		TS: ts, Exp: exp,
		Kiosk: "K001", Type: "payment.confirmed",
		Body: map[string]interface{}{"amount_paise": 1000, "job_ref": "J-1"},
	}
}

func TestValidateEnvelopeAcceptsValid(t *testing.T) {
	if err := contracts.ValidateEnvelope(validEnvelope(), vecNow, 9); err != nil {
		t.Fatalf("valid envelope rejected: %v", err)
	}
}

func TestValidateEnvelopeRejectsExpired(t *testing.T) {
	env := validEnvelope()
	now := env.Exp.Add(time.Second)
	err := contracts.ValidateEnvelope(env, now, 0)
	assertCode(t, err, "MSG_EXPIRED")
}

func TestValidateEnvelopeRejectsMissingExpiry(t *testing.T) {
	env := validEnvelope()
	env.Exp = time.Time{}
	err := contracts.ValidateEnvelope(env, vecNow, 0)
	assertCode(t, err, "MSG_MALFORMED")
}

func TestValidateEnvelopeRejectsReplay(t *testing.T) {
	env := validEnvelope()
	env.Seq = 10
	if err := contracts.ValidateEnvelope(env, vecNow, 10); err == nil {
		t.Fatal("equal seq accepted (replay)")
	}
	if err := contracts.ValidateEnvelope(env, vecNow, 11); err == nil {
		t.Fatal("lower seq accepted (replay)")
	}
	assertCode(t, contracts.ValidateEnvelope(env, vecNow, 11), "MSG_REPLAY")
}

func TestValidateEnvelopeRejectsBadHeaders(t *testing.T) {
	cases := map[string]func(*contracts.Envelope){
		"version 0":     func(e *contracts.Envelope) { e.V = 0 },
		"version 2":     func(e *contracts.Envelope) { e.V = 2 },
		"empty id":      func(e *contracts.Envelope) { e.ID = "" },
		"empty kiosk":   func(e *contracts.Envelope) { e.Kiosk = "" },
		"zero seq":      func(e *contracts.Envelope) { e.Seq = 0 },
		"negative seq":  func(e *contracts.Envelope) { e.Seq = -5 },
	}
	for name, mutate := range cases {
		env := validEnvelope()
		mutate(env)
		err := contracts.ValidateEnvelope(env, vecNow, 0)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		assertCode(t, err, "MSG_MALFORMED")
	}
}

func assertCode(t *testing.T, err error, want contracts.ErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", want)
	}
	code, ok := contracts.EnvelopeErrorCode(err)
	if !ok {
		t.Fatalf("error %v is not an envelope error", err)
	}
	if code != want {
		t.Fatalf("error code = %s, want %s (err: %v)", code, want, err)
	}
}
