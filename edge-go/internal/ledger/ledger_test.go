package ledger_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/smart-print-kiosk/edge/internal/contracts"
	"github.com/smart-print-kiosk/edge/internal/ledger"
)

func newTestLedger(t *testing.T) (*ledger.Ledger, string) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "kiosk-ledger-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })

	dbPath := filepath.Join(tmpDir, "nested", "deep", "ledger.db") // dirs intentionally missing (T1)
	l, err := ledger.NewLedger(dbPath)
	if err != nil {
		t.Fatalf("Failed to create ledger at nested path: %v", err)
	}
	t.Cleanup(func() { l.Close() })
	return l, dbPath
}

func appendSampleEvents(t *testing.T, l *ledger.Ledger) {
	t.Helper()
	ev1 := ledger.LedgerEvent{
		Type:        contracts.EventJobCreated,
		JobID:       "job-1",
		PaymentRef:  "",
		AmountPaise: 0,
		Pages:       3,
		Body:        map[string]interface{}{"filename_size": 1234},
	}
	if err := l.Append(ev1, contracts.StatePending); err != nil {
		t.Fatalf("Append 1 failed: %v", err)
	}
	ev2 := ledger.LedgerEvent{
		Type:        contracts.EventPaymentConfirmed,
		JobID:       "job-1",
		PaymentRef:  "pay_123",
		AmountPaise: 1000,
		Body:        map[string]interface{}{"payment_id": "pay_123"},
	}
	if err := l.AppendWithSeq(ev2, contracts.StatePaid, "K001", 42); err != nil {
		t.Fatalf("AppendWithSeq failed: %v", err)
	}
}

func TestLedgerAppendAndVerifyChain(t *testing.T) {
	l, _ := newTestLedger(t)
	appendSampleEvents(t, l)

	if err := l.VerifyChain(); err != nil {
		t.Fatalf("VerifyChain on a clean chain failed: %v", err)
	}
}

func TestVerifyChainDetectsTamperedRow(t *testing.T) {
	l, dbPath := newTestLedger(t)
	appendSampleEvents(t, l)
	l.Close()

	tamperRow(t, dbPath, `UPDATE ledger_events SET amount_paise = 999999 WHERE seq = 2`)

	l2, err := ledger.NewLedger(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()

	err = l2.VerifyChain()
	if err == nil {
		t.Fatal("tampered chain verified clean")
	}
	var ce *ledger.ChainError
	if !errors.As(err, &ce) || ce.Code != ledger.ErrTampered.Code {
		t.Fatalf("want LEDGER_TAMPERED, got %v", err)
	}
}

func TestVerifyChainDetectsRemoval(t *testing.T) {
	l, dbPath := newTestLedger(t)
	appendSampleEvents(t, l) // rows 1 (JOB_CREATED) and 2 (PAYMENT)

	// A third row, so the deleted one is in the MIDDLE. (Deleting the TAIL
	// leaves a self-consistent shorter chain — undetectable by any hash
	// chain alone; that residual is covered by cloud reconciliation.)
	ev3 := ledger.LedgerEvent{
		Type:        contracts.EvtPagePrinted,
		JobID:       "job-1",
		AmountPaise: 0,
		Pages:       1,
		Body:        map[string]interface{}{"page": 1},
	}
	if err := l.Append(ev3, contracts.StatePaid); err != nil {
		t.Fatal(err)
	}
	l.Close()

	// Deleting a middle row breaks prev_hash linkage
	tamperRow(t, dbPath, `DELETE FROM ledger_events WHERE seq = 2`)

	l2, _ := ledger.NewLedger(dbPath)
	defer l2.Close()

	err := l2.VerifyChain()
	if err == nil {
		t.Fatal("chain with a removed middle row verified clean")
	}
	var ce *ledger.ChainError
	if !errors.As(err, &ce) {
		t.Fatalf("want ChainError, got %v", err)
	}
	if ce.Code != ledger.ErrChainBreak.Code && ce.Code != ledger.ErrTampered.Code {
		t.Fatalf("want CHAIN_BREAK or TAMPERED, got %s", ce.Code)
	}
}

func TestVerifyChainFlagsLegacyFormatAsPreV1(t *testing.T) {
	l, dbPath := newTestLedger(t)

	// Build a legacy-format chain: v0 hash covers only 5 fields
	ev := ledger.LedgerEvent{
		EventID:     "legacy-1",
		Type:        contracts.EventJobCreated,
		JobID:       "job-legacy",
		PaymentRef:  "pay_ref_not_covered", // v0 hashes ignore this — that's the point
		AmountPaise: 500,
		Body:        map[string]interface{}{"x": 1},
	}
	if err := l.AppendLegacyV0(ev, contracts.StatePending); err != nil {
		t.Fatalf("AppendLegacyV0: %v", err)
	}
	l.Close()

	l2, _ := ledger.NewLedger(dbPath)
	defer l2.Close()

	err := l2.VerifyChain()
	if err == nil {
		t.Fatal("legacy chain verified as current format")
	}
	var ce *ledger.ChainError
	if !errors.As(err, &ce) || ce.Code != ledger.ErrPreV1Format.Code {
		t.Fatalf("want LEDGER_FORMAT_PRE_V1, got %v", err)
	}
}

func TestVerifyChainEmptyLedger(t *testing.T) {
	l, _ := newTestLedger(t)
	if err := l.VerifyChain(); err != nil {
		t.Fatalf("empty ledger must verify clean, got %v", err)
	}
}

func TestAcceptedSeqsPersistAcrossReopen(t *testing.T) {
	l, dbPath := newTestLedger(t)
	appendSampleEvents(t, l) // records K001 → 42
	l.Close()

	l2, err := ledger.NewLedger(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()

	seqs, err := l2.LoadAcceptedSeqs()
	if err != nil {
		t.Fatal(err)
	}
	if got := seqs["K001"]; got != 42 {
		t.Fatalf("accepted seq for K001 = %d, want 42 (replay watermark must survive reopen)", got)
	}
}

// tamperRow runs raw SQL against the ledger file (test-only corruption).
func tamperRow(t *testing.T, dbPath, sql string) {
	t.Helper()
	l, err := ledger.NewLedger(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.ExecRaw(sql); err != nil {
		t.Fatalf("tamper (%s): %v", sql, err)
	}
}
