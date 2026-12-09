package statemachine

import (
	"fmt"
	"testing"

	"github.com/smart-print-kiosk/edge/internal/contracts"
	"github.com/smart-print-kiosk/edge/internal/ledger"
)

// modelStates and modelEvents enumerate the full finite space of the machine.
// Keep in sync with internal/contracts/types.go — completeness depends on it.
// Provisioned by the formal-verify-kiosk skill.
func modelStates() []contracts.JobState {
	return []contracts.JobState{
		contracts.JobCreated, contracts.JobUploaded, contracts.JobPriced,
		contracts.JobAwaitingPayment, contracts.JobPaid, contracts.JobReleased,
		contracts.JobPrinting, contracts.JobCompleted, contracts.JobExpired,
		contracts.JobCancelled, contracts.JobFailed, contracts.JobLateCredit,
		contracts.JobRefunded,
	}
}

func modelEvents() []contracts.LedgerEventType {
	return []contracts.LedgerEventType{
		contracts.EvtJobCreated, contracts.EvtJobUploaded, contracts.EvtJobPriced,
		contracts.EvtIntentRequested, contracts.EvtIntentCreated, contracts.EvtEvidenceReceived,
		contracts.EvtPaymentAccepted, contracts.EvtJobReleased, contracts.EvtPagePrinted,
		contracts.EvtJobCompleted, contracts.EvtJobFailed, contracts.EvtCreditIssued,
		contracts.EvtCreditUsed, contracts.EvtJobExpired, contracts.EvtLateCreditStored,
		contracts.EvtAdminApproved, contracts.EvtConfigApplied,
		contracts.EvtJobCancelled, contracts.EvtPrintStarted, contracts.EvtRefundIssued,
	}
}

// progressEvents legitimately leave the state unchanged (progress records).
var progressEvents = map[contracts.LedgerEventType]bool{
	contracts.EvtPagePrinted: true,
}

func isMachineTerminal(s contracts.JobState) bool {
	return s.IsTerminal()
}

func step(s contracts.JobState, e contracts.LedgerEventType) (contracts.JobState, bool) {
	ns, err := (&JobStateMachine{}).Transition(s, ledger.LedgerEvent{Type: e})
	return ns, err == nil
}

// P3: audit the entire (state × event) relation.
func TestModelCheckExhaustiveTransitionAudit(t *testing.T) {
	known := map[contracts.JobState]bool{}
	for _, s := range modelStates() {
		known[s] = true
	}
	edges := 0
	space := append([]contracts.JobState{""}, modelStates()...)
	for _, s := range space {
		for _, e := range modelEvents() {
			ns, ok := step(s, e)
			if !ok {
				continue
			}
			edges++
			if !known[ns] {
				t.Errorf("P3: %s --%s--> %s targets a state outside the declared model", s, e, ns)
			}
			if ns == s && !progressEvents[e] {
				t.Errorf("P3: %s --%s--> is a silent self-loop (only PAGE_PRINTED progress events may self-loop)", s, e)
			}
		}
	}
	t.Logf("P3: audited %d states x %d events, found %d defined edges", len(space), len(modelEvents()), edges)
}

// P2: terminal states must reject every event.
func TestModelCheckTerminalStatesAbsorbing(t *testing.T) {
	for _, s := range modelStates() {
		if !isMachineTerminal(s) {
			continue
		}
		for _, e := range modelEvents() {
			if ns, ok := step(s, e); ok {
				t.Errorf("P2: terminal state %s is not absorbing: --%s--> %s succeeds", s, e, ns)
			}
		}
	}
}

// P1: print/release states reachable only after PAYMENT_ACCEPTED.
func TestModelCheckNoPrintWithoutPayment(t *testing.T) {
	type node struct {
		state contracts.JobState
		paid  bool
	}
	gated := []contracts.JobState{contracts.JobPrinting, contracts.JobReleased, contracts.JobCompleted}

	start := node{state: contracts.JobCreated, paid: false}
	visited := map[node]bool{start: true}
	frontier := []node{start}
	// Include the creation edge ("" --JOB_CREATED--> CREATED), also unpaid.
	if ns, ok := step("", contracts.EvtJobCreated); ok {
		n := node{state: ns, paid: false}
		if !visited[n] {
			visited[n] = true
			frontier = append(frontier, n)
		}
	}

	violation := ""
	for len(frontier) > 0 && violation == "" {
		cur := frontier[0]
		frontier = frontier[1:]
		for _, e := range modelEvents() {
			ns, ok := step(cur.state, e)
			if !ok {
				continue
			}
			paid := cur.paid || e == contracts.EvtPaymentAccepted
			for _, g := range gated {
				if ns == g && !paid {
					violation = fmt.Sprintf("%s --%s--> %s with paid=false", cur.state, e, ns)
					break
				}
			}
			n := node{state: ns, paid: paid}
			if !visited[n] {
				visited[n] = true
				frontier = append(frontier, n)
			}
		}
	}
	if violation != "" {
		t.Fatalf("P1 VIOLATED (no print without payment): reachable %s", violation)
	}
	t.Logf("P1: explored all %d reachable (state,paid) configurations; print/release states only reachable after PAYMENT_ACCEPTED", len(visited))
}

// P4: reachability + dead-end detection.
func TestModelCheckReachabilityAndDeadEnds(t *testing.T) {
	reach := map[contracts.JobState]bool{}
	frontier := []contracts.JobState{}
	if ns, ok := step("", contracts.EvtJobCreated); ok {
		reach[ns] = true
		frontier = append(frontier, ns)
	}
	for len(frontier) > 0 {
		cur := frontier[0]
		frontier = frontier[1:]
		for _, e := range modelEvents() {
			if ns, ok := step(cur, e); ok && !reach[ns] {
				reach[ns] = true
				frontier = append(frontier, ns)
			}
		}
	}

	var reachable, unreachable []string
	for _, s := range modelStates() {
		if reach[s] {
			reachable = append(reachable, string(s))
		} else {
			unreachable = append(unreachable, string(s))
		}
	}

	for _, s := range modelStates() {
		if !reach[s] || isMachineTerminal(s) {
			continue
		}
		anyOut := false
		for _, e := range modelEvents() {
			if _, ok := step(s, e); ok {
				anyOut = true
				break
			}
		}
		if !anyOut {
			t.Errorf("P4: reachable non-terminal state %s has NO outgoing transitions — jobs can get stuck there forever", s)
		}
	}

	t.Logf("P4: reachable states: %v", reachable)
	t.Logf("P4: unreachable (declared but dead code in the machine): %v", unreachable)
}

// P6: EXPIRED has exactly one exit — LATE_CREDIT_STORED. A payment that
// arrives late must never resurrect an expired job into a payable state.
func TestModelCheckExpiredSingleExit(t *testing.T) {
	exits := 0
	for _, e := range modelEvents() {
		ns, ok := step(contracts.JobExpired, e)
		if !ok {
			continue
		}
		exits++
		if e != contracts.EvtLateCreditStored || ns != contracts.JobLateCredit {
			t.Errorf("P6: EXPIRED --%s--> %s is a forbidden exit (only LATE_CREDIT_STORED → LATE_CREDIT allowed)", e, ns)
		}
	}
	if exits != 1 {
		t.Errorf("P6: EXPIRED has %d exits, want exactly 1", exits)
	}
}
