package db_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/smart-print-kiosk/cloud/internal/db"
)

// These tests exercise the MONEY PATH (intent matching, single confirmation,
// amount checks, seq allocation) against a real Postgres. They run wherever
// TEST_DATABASE_URL points (CI service container; local docker postgres) and
// skip otherwise.

func testDB(t *testing.T) *db.PostgresDB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set — run against a Postgres (CI does this automatically)")
	}
	database, err := db.NewPostgresDB(dsn)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

// unique returns collision-free ids so tests coexist in a shared database.
func unique(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

type payloadCall struct {
	seq  int64
	late bool
}

// pay calls ConfirmPaymentAndQueue with a recording payload builder.
func pay(t *testing.T, database *db.PostgresDB, eventID, jobRef, kioskID string, amount int64) (db.ConfirmResult, []payloadCall) {
	t.Helper()
	var calls []payloadCall
	res, err := database.ConfirmPaymentAndQueue(
		context.Background(), eventID, "razorpay", "pay_"+eventID, jobRef, kioskID, amount, "captured",
		func(seq int64, late bool) (string, error) {
			calls = append(calls, payloadCall{seq: seq, late: late})
			return fmt.Sprintf(`{"seq":%d,"late":%v}`, seq, late), nil
		},
	)
	if err != nil {
		t.Fatalf("ConfirmPaymentAndQueue(%s): %v", eventID, err)
	}
	return res, calls
}

func createIntent(t *testing.T, database *db.PostgresDB, kioskID, jobRef string, amount int64, ttl time.Duration) db.IntentRow {
	t.Helper()
	row := db.IntentRow{
		IntentID:    unique("intent"),
		KioskID:     kioskID,
		JobRef:      jobRef,
		AmountPaise: amount,
		Status:      "CREATED",
		Provider:    "fake",
		ProviderRef: unique("ref"),
		QRPayload:   "upi://pay?pa=fake&am=1&tn=" + jobRef,
		ExpiresAt:   time.Now().UTC().Add(ttl),
	}
	stored, created, err := database.GetOrCreateIntent(context.Background(), row)
	if err != nil {
		t.Fatalf("GetOrCreateIntent: %v", err)
	}
	if !created {
		t.Fatalf("expected a fresh intent for %s", jobRef)
	}
	return stored
}

func outboxCount(t *testing.T, database *db.PostgresDB, kioskID string) int {
	t.Helper()
	msgs, err := database.FetchUnsentMessages(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if m.Topic == "kiosk/"+kioskID+"/inbox" {
			n++
		}
	}
	return n
}

func TestConfirmExactAmountQueuesEnvelope(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	createIntent(t, database, kiosk, job, 600, 5*time.Minute)

	res, calls := pay(t, database, unique("ev"), job, kiosk, 600)
	if res != db.ResultConfirmed {
		t.Fatalf("result = %s, want CONFIRMED", res)
	}
	if len(calls) != 1 || calls[0].seq != 1 || calls[0].late {
		t.Fatalf("payload calls = %+v, want one call seq=1 late=false", calls)
	}
	if got := outboxCount(t, database, kiosk); got != 1 {
		t.Fatalf("outbox rows = %d, want 1", got)
	}
}

func TestDuplicateEventRedeliveryIsIdempotent(t *testing.T) {
	database := testDB(t)
	kiosk, job, ev := unique("K"), unique("J"), unique("ev")
	createIntent(t, database, kiosk, job, 600, 5*time.Minute)

	pay(t, database, ev, job, kiosk, 600)
	res, calls := pay(t, database, ev, job, kiosk, 600) // same provider event id
	if res != db.ResultDuplicateEvent {
		t.Fatalf("result = %s, want DUPLICATE_EVENT", res)
	}
	if len(calls) != 0 {
		t.Fatalf("duplicate event built a payload: %+v", calls)
	}
	if got := outboxCount(t, database, kiosk); got != 1 {
		t.Fatalf("outbox rows = %d, want 1 (no re-send)", got)
	}
}

func TestSecondPaymentForConfirmedIntentNeverPrints(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	createIntent(t, database, kiosk, job, 600, 5*time.Minute)

	pay(t, database, unique("ev"), job, kiosk, 600)
	res, calls := pay(t, database, unique("ev"), job, kiosk, 600) // different event, same job (W2-9)
	if res != db.ResultDuplicatePay {
		t.Fatalf("result = %s, want DUPLICATE_PAY", res)
	}
	if len(calls) != 0 {
		t.Fatalf("duplicate payment built an envelope: %+v", calls)
	}
	if got := outboxCount(t, database, kiosk); got != 1 {
		t.Fatalf("outbox rows = %d, want 1 (single confirmation)", got)
	}
}

func TestAmountMismatchLeavesIntentOpen(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	createIntent(t, database, kiosk, job, 600, 5*time.Minute)

	res, calls := pay(t, database, unique("ev"), job, kiosk, 500) // underpay (W2-2)
	if res != db.ResultAmountMismatch {
		t.Fatalf("result = %s, want AMOUNT_MISMATCH", res)
	}
	if len(calls) != 0 {
		t.Fatalf("mismatch built a payload: %+v", calls)
	}

	// The intent stays open: the CORRECT amount still confirms.
	res, _ = pay(t, database, unique("ev"), job, kiosk, 600)
	if res != db.ResultConfirmed {
		t.Fatalf("recovery payment: result = %s, want CONFIRMED", res)
	}
	if got := outboxCount(t, database, kiosk); got != 1 {
		t.Fatalf("outbox rows = %d, want 1", got)
	}
}

func TestPaymentAfterExpiryIsLateNeverPrints(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	// CREATED but past its expiry — the lazy-expiry classification path
	createIntent(t, database, kiosk, job, 600, -1*time.Minute)

	res, calls := pay(t, database, unique("ev"), job, kiosk, 600)
	if res != db.ResultLate {
		t.Fatalf("result = %s, want LATE_CONFIRMED", res)
	}
	if len(calls) != 1 || !calls[0].late {
		t.Fatalf("payload calls = %+v, want one LATE call", calls)
	}
	// Late still consumes the intent: single confirmation (W2-9).
	res2, calls2 := pay(t, database, unique("ev"), job, kiosk, 600)
	if res2 != db.ResultDuplicatePay || len(calls2) != 0 {
		t.Fatalf("payment after late confirm: result=%s calls=%+v — intent must be consumed", res2, calls2)
	}
}

func TestPaymentForJobWithoutIntent(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	res, calls := pay(t, database, unique("ev"), job, kiosk, 600)
	if res != db.ResultNoIntent {
		t.Fatalf("result = %s, want NO_INTENT", res)
	}
	if len(calls) != 0 {
		t.Fatalf("no-intent payment built a payload: %+v", calls)
	}
}

func TestOneLiveIntentPerJob(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	first := createIntent(t, database, kiosk, job, 600, 5*time.Minute)

	// A second request returns the SAME intent (W2-9), never a second QR.
	stored, created, err := database.GetOrCreateIntent(context.Background(), db.IntentRow{
		IntentID:    unique("intent"),
		KioskID:     kiosk,
		JobRef:      job,
		AmountPaise: 600,
		Status:      "CREATED",
		Provider:    "fake",
		ProviderRef: unique("ref"),
		ExpiresAt:   time.Now().UTC().Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("second GetOrCreateIntent created a NEW intent — violates single-intent rule")
	}
	if stored.IntentID != first.IntentID {
		t.Fatalf("returned intent %s, want existing %s", stored.IntentID, first.IntentID)
	}
}

func TestStaleIntentLazilyExpiredSoFreshOneCanBeCreated(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	stale := createIntent(t, database, kiosk, job, 600, -1*time.Minute) // already expired

	fresh := db.IntentRow{
		IntentID:    unique("intent"),
		KioskID:     kiosk,
		JobRef:      job,
		AmountPaise: 600,
		Status:      "CREATED",
		Provider:    "fake",
		ProviderRef: unique("ref"),
		ExpiresAt:   time.Now().UTC().Add(5 * time.Minute),
	}
	stored, created, err := database.GetOrCreateIntent(context.Background(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	if !created || stored.IntentID == stale.IntentID {
		t.Fatalf("expected a FRESH intent after lazy expiry, got %+v (created=%v)", stored, created)
	}
}

func TestRefundOnlyForConfirmedIntents(t *testing.T) {
	database := testDB(t)
	kiosk, job := unique("K"), unique("J")
	intent := createIntent(t, database, kiosk, job, 600, 5*time.Minute)

	build := func(seq int64, row db.IntentRow) (string, error) {
		return fmt.Sprintf(`{"refund":%q,"seq":%d}`, row.JobRef, seq), nil
	}

	// Not paid yet → refund refused
	if _, err := database.RefundAndQueue(context.Background(), intent.IntentID, build); err == nil {
		t.Fatal("refund accepted for an UNPAID intent")
	}

	// Pay, then refund → envelope queued
	pay(t, database, unique("ev"), job, kiosk, 600)
	res, err := database.RefundAndQueue(context.Background(), intent.IntentID, build)
	if err != nil || res != db.ResultConfirmed {
		t.Fatalf("refund after payment: res=%s err=%v", res, err)
	}
	if got := outboxCount(t, database, kiosk); got != 2 { // payment + refund envelopes
		t.Fatalf("outbox rows = %d, want 2", got)
	}

	// Double refund → idempotent, no new envelope
	res, err = database.RefundAndQueue(context.Background(), intent.IntentID, build)
	if err != nil || res != db.ResultDuplicateEvent {
		t.Fatalf("double refund: res=%s err=%v (want DUPLICATE_EVENT)", res, err)
	}
	if got := outboxCount(t, database, kiosk); got != 2 {
		t.Fatalf("outbox rows after double refund = %d, want 2", got)
	}
}

func TestSeqAllocationIsContiguousPerKiosk(t *testing.T) {
	database := testDB(t)
	kiosk := unique("K")
	for i := 1; i <= 3; i++ {
		job := unique("J")
		createIntent(t, database, kiosk, job, 200, 5*time.Minute)
		res, calls := pay(t, database, unique("ev"), job, kiosk, 200)
		if res != db.ResultConfirmed {
			t.Fatalf("payment %d: result = %s", i, res)
		}
		if len(calls) != 1 || calls[0].seq != int64(i) {
			t.Fatalf("payment %d allocated seq %+v, want %d — clock-independent DB counter (W1-5)", i, calls, i)
		}
	}
}
