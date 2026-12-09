---
name: Formal Verify Kiosk
description: Model-check the kiosk job state machine — prove invariants like "no print without payment" hold over ALL event sequences, not just the cases tests reach. Use when asked to formally verify or prove a property, or before/after changing edge-go/internal/statemachine or contracts.
---

# Formal Verify Kiosk — exhaustive model checking

The job state machine (`edge-go/internal/statemachine/job.go`) is a **pure, memoryless function**: `(state, event) → state`. That makes it perfectly checkable: instead of sampling paths like unit tests do, we enumerate the **entire** transition relation and every reachable configuration. A property that passes here holds in *every* case in scope — no untested path exists.

## Properties proved

| # | Property | Why it matters |
|---|---|---|
| P1 | **No print without payment** — `PRINTING`, `RELEASED`, `COMPLETED` are unreachable unless `PAYMENT_ACCEPTED` occurred earlier on the path | The core money-safety invariant of the kiosk: paper never moves unpaid |
| P2 | **Terminal states are absorbing** — no event escapes a terminal state | A refunded/completed job can never be resurrected into printing |
| P3 | **Every defined edge lands in the declared model** — no silent self-loops, no transitions to undeclared states | Catches typos and alias drift between statemachine and contracts |
| P4 | **No reachable dead ends** — every reachable non-terminal state has ≥1 outgoing transition | A job that can get stuck forever is a student standing at a kiosk |

## Step 1 — Provision the checker

If `edge-go/internal/statemachine/exhaustive_model_test.go` does **not** exist, create it with exactly this content. If it exists but `contracts/types.go` has gained/renamed states or events since, extend `modelStates()` / `modelEvents()` to match the contracts enums first — the checker is only complete when its lists cover every constant.

```go
package statemachine

import (
	"fmt"
	"testing"

	"github.com/smart-print-kiosk/edge/internal/contracts"
	"github.com/smart-print-kiosk/edge/internal/ledger"
)

// modelStates and modelEvents enumerate the full finite space of the machine.
// Keep in sync with internal/contracts/types.go — completeness depends on it.
func modelStates() []contracts.JobState {
	return []contracts.JobState{
		contracts.JobCreated, contracts.JobUploaded, contracts.JobPriced,
		contracts.JobAwaitingPayment, contracts.JobPaid, contracts.JobReleased,
		contracts.JobPrinting, contracts.JobCompleted, contracts.JobExpired,
		contracts.JobCancelled, contracts.JobFailed, contracts.JobLateCredit,
		contracts.JobState("REFUNDED"),
	}
}

func modelEvents() []contracts.LedgerEventType {
	return []contracts.LedgerEventType{
		contracts.EvtJobCreated, contracts.EvtJobPriced, contracts.EvtIntentRequested,
		contracts.EvtIntentCreated, contracts.EvtEvidenceReceived, contracts.EvtPaymentAccepted,
		contracts.EvtJobReleased, contracts.EvtPagePrinted, contracts.EvtJobCompleted,
		contracts.EvtJobFailed, contracts.EvtCreditIssued, contracts.EvtCreditUsed,
		contracts.EvtJobExpired, contracts.EvtLateCreditStored, contracts.EvtAdminApproved,
		contracts.EvtConfigApplied,
		contracts.LedgerEventType("JOB_CANCELLED"),
		contracts.LedgerEventType("PRINT_STARTED"),
		contracts.LedgerEventType("REFUND_ISSUED"),
	}
}

func isMachineTerminal(s contracts.JobState) bool {
	return s.IsTerminal() || s == contracts.JobState("REFUNDED")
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
			if ns == s {
				t.Errorf("P3: %s --%s--> is a silent self-loop", s, e)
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
```

## Step 2 — Run

From the `edge-go` directory:

```
go test ./internal/statemachine -run TestModelCheck -v
```

On Windows (or any host with a broken/32-bit cgo toolchain), the `ledger` import drags in `go-sqlite3`, which fails to build. The model check never opens a database, so disable cgo for it:

PowerShell: `$env:CGO_ENABLED='0'; go test ./internal/statemachine -run TestModelCheck -v`
bash: `CGO_ENABLED=0 go test ./internal/statemachine -run TestModelCheck -v`

The `-race` full-suite run below still needs a working cgo toolchain; if the host lacks one, report it as SKIP with the reason rather than silently dropping it.

Then the full property regression suite:

```
go test ./... -race
```

## Step 3 — Interpret

- **All PASS** → P1–P4 hold over the complete state space. Say so explicitly: this is proof by exhaustive enumeration, not sampling. Include the `reachable states` / `unreachable` log lines in the report — the unreachable list is honest signal about machine-vs-contracts drift (today `UPLOADED`, `PRICED`, `AWAITING_PAYMENT`, `RELEASED`, `EXPIRED`, `LATE_CREDIT` are declared in contracts but have no transitions implemented).
- **P1 FAIL** → the counterexample line shows the exact edge that leaks an unpaid job toward printing. Treat as a money-safety bug: fix the machine before anything else.
- **P2 FAIL** → some event resurrects a finished/refunded job. Serious: could reprint or double-charge.
- **P3 FAIL** → contracts and machine disagree about the state universe; align the enums.
- **P4 FAIL** → a reachable live-lock; students would stand at the kiosk forever.

If a failure is genuinely intended behavior, do not weaken the property silently — surface the trade-off and let the user decide.

## Step 4 — Report

| Property | Verdict | Evidence |
|---|---|---|
| P1 no print without payment | PASS/FAIL | configs explored / counterexample edge |
| P2 terminal absorbing | PASS/FAIL | offending event if any |
| P3 exhaustive edge audit | PASS/FAIL | states × events, edge count |
| P4 no reachable dead ends | PASS/FAIL | reachable set, dead-end state if any |

## Scope limits (say these in the report)

- This proves the **pure transition function** only. It does not prove the wiring around it (signature verification, MQTT delivery, ledger durability) — that is `verify-kiosk`'s job, and the ledger hash chain has its own tests in `internal/ledger`.
- Completeness depends on `modelStates()`/`modelEvents()` covering every constant in `contracts/types.go`; re-sync them whenever contracts change, which is why provisioning lives here instead of in the repo.
