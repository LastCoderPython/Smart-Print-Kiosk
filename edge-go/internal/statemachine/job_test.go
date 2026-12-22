package statemachine

import (
	"testing"

	"github.com/smart-print-kiosk/edge/internal/contracts"
	"github.com/smart-print-kiosk/edge/internal/ledger"
)

// Regression: printer submission can fail after pricing (e.g. a missing CUPS
// PDF filter). failJob() emits JOB_FAILED from PRICED; without this edge the
// transition was rejected and the job stuck in PRICED forever.
func TestPricedCanFail(t *testing.T) {
	sm := &JobStateMachine{}
	next, err := sm.Transition(contracts.JobPriced, ledger.LedgerEvent{Type: contracts.EvtJobFailed})
	if err != nil {
		t.Fatalf("PRICED + JOB_FAILED should transition to FAILED, got error: %v", err)
	}
	if next != contracts.StateFailed {
		t.Fatalf("expected FAILED, got %s", next)
	}
}
