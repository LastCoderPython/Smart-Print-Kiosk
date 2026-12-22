package statemachine

import (
	"fmt"

	"github.com/smart-print-kiosk/edge/internal/contracts"
	"github.com/smart-print-kiosk/edge/internal/ledger"
)

// JobStateMachine represents the pure transitions for a print job.
// It determines the next state based on the current state and incoming event.
// It does NOT perform I/O.
//
// Lifecycle (Wave 2):
//
//	CREATED → UPLOADED → PRICED → AWAITING_PAYMENT → PAID → RELEASED →
//	PRINTING → COMPLETED
//
// Side branches: cancel (pre-payment), expiry (AWAITING_PAYMENT) →
// LATE_CREDIT (late payment), refund (post-payment), failure (anywhere
// after upload). PAGE_PRINTED is a progress event: it stays in PRINTING.
type JobStateMachine struct{}

// Transition calculates the next state given a current state and a new event.
func (sm *JobStateMachine) Transition(currentState contracts.JobState, event ledger.LedgerEvent) (contracts.JobState, error) {
	// Job creation: the only valid initial event.
	if currentState == "" {
		if event.Type == contracts.EvtJobCreated {
			return contracts.StatePending, nil
		}
		return "", fmt.Errorf("invalid initial event: %s", event.Type)
	}

	switch currentState {
	case contracts.StatePending: // CREATED: file not yet confirmed in tmpfs
		switch event.Type {
		case contracts.EvtJobUploaded:
			return contracts.JobUploaded, nil
		case contracts.EvtJobCancelled:
			return contracts.StateCancelled, nil
		}

	case contracts.JobUploaded:
		switch event.Type {
		case contracts.EvtJobPriced:
			return contracts.JobPriced, nil
		case contracts.EvtJobFailed:
			return contracts.StateFailed, nil
		case contracts.EvtJobCancelled:
			return contracts.StateCancelled, nil
		case contracts.EvtJobExpired: // boot recovery: files are gone
			return contracts.JobExpired, nil
		}

	case contracts.JobPriced:
		switch event.Type {
		case contracts.EvtIntentCreated:
			return contracts.JobAwaitingPayment, nil
		case contracts.EvtJobCancelled:
			return contracts.StateCancelled, nil
		case contracts.EvtJobExpired: // boot recovery / intent request failure timeout
			return contracts.JobExpired, nil
		case contracts.EvtJobFailed: // printer submission can fail after pricing
			return contracts.StateFailed, nil
		}

	case contracts.JobAwaitingPayment:
		switch event.Type {
		case contracts.EvtPaymentAccepted:
			return contracts.StatePaid, nil
		case contracts.EvtJobExpired:
			return contracts.JobExpired, nil
		case contracts.EvtJobCancelled:
			return contracts.StateCancelled, nil
		}

	case contracts.StatePaid:
		switch event.Type {
		case contracts.EvtJobReleased:
			return contracts.JobReleased, nil
		case contracts.EvtRefundIssued:
			return contracts.StateRefunded, nil
		case contracts.EvtJobFailed: // submit/release failed after payment → refund path
			return contracts.StateFailed, nil
		}

	case contracts.JobReleased:
		switch event.Type {
		case contracts.EvtPrintStarted:
			return contracts.StatePrinting, nil
		case contracts.EvtRefundIssued:
			return contracts.StateRefunded, nil
		case contracts.EvtJobFailed:
			return contracts.StateFailed, nil
		}

	case contracts.StatePrinting:
		switch event.Type {
		case contracts.EvtPagePrinted:
			// Progress event: page(s) completed, still printing. Not a state
			// change — the ledger records the sheet for refund evidence.
			return contracts.StatePrinting, nil
		case contracts.EvtJobCompleted:
			return contracts.StateCompleted, nil
		case contracts.EvtJobFailed:
			return contracts.StateFailed, nil
		}

	case contracts.JobExpired:
		// P6: EXPIRED has exactly ONE exit — a late payment stores credit.
		switch event.Type {
		case contracts.EvtLateCreditStored:
			return contracts.JobLateCredit, nil
		}

	case contracts.JobLateCredit:
		switch event.Type {
		case contracts.EvtRefundIssued:
			return contracts.StateRefunded, nil
		}

	case contracts.StateCompleted, contracts.StateFailed, contracts.StateCancelled, contracts.StateRefunded:
		// Terminal states cannot transition
		return currentState, fmt.Errorf("invalid transition: already in terminal state %s", currentState)
	}

	return currentState, fmt.Errorf("invalid transition from %s via %s", currentState, event.Type)
}
