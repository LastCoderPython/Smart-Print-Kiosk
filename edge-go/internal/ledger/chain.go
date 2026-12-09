package ledger

import (
	"crypto/sha256"
	"database/sql"
	"fmt"

	"github.com/smart-print-kiosk/edge/internal/contracts"
)

// ChainError is a typed ledger-verification failure. Code is a stable
// identifier the server branches on (archive vs lockdown).
type ChainError struct {
	Code string
	Msg  string
}

func (e *ChainError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Msg) }

// Verification outcomes.
var (
	ErrTampered    = &ChainError{Code: "LEDGER_TAMPERED"}
	ErrChainBreak  = &ChainError{Code: "LEDGER_CHAIN_BREAK"}
	ErrPreV1Format = &ChainError{Code: "LEDGER_FORMAT_PRE_V1"}
)

// ComputeHash calculates a tamper-evident hash.
// hash = sha256(prevHash || canonicalJSON(event))
func ComputeHash(prevHash string, event interface{}) (string, error) {
	canonical, err := contracts.CanonicalJSON(event)
	if err != nil {
		return "", fmt.Errorf("ComputeHash canonical JSON failed: %w", err)
	}

	h := sha256.New()
	h.Write([]byte(prevHash))
	h.Write(canonical)
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// hashEventV1 covers ALL persisted fields (v1). Note: the pre-Wave-1 format
// hashed only {event_id, type, job_id, amount_paise, body_json} — that older
// field set is still checked in VerifyChain to detect LEGACY chains.
func hashEventV1(prevHash string, ev *LedgerEvent, bodyJSON string) (string, error) {
	return ComputeHash(prevHash, map[string]interface{}{
		"event_id":     ev.EventID,
		"type":         ev.Type,
		"job_id":       ev.JobID,
		"payment_ref":  ev.PaymentRef,
		"amount_paise": ev.AmountPaise,
		"pages":        ev.Pages,
		"body_json":    bodyJSON,
	})
}

func hashEventV0(prevHash, eventID, eventType, jobID string, amountPaise int64, bodyJSON string) (string, error) {
	return ComputeHash(prevHash, map[string]interface{}{
		"event_id":     eventID,
		"type":         eventType,
		"job_id":       jobID,
		"amount_paise": amountPaise,
		"body_json":    bodyJSON,
	})
}

// VerifyChain walks every ledger row in sequence order and re-derives the
// hash chain. Any divergence from the stored hashes is reported as a typed
// ChainError:
//
//	LEDGER_FORMAT_PRE_V1 — legacy hash format (benign; caller auto-archives)
//	LEDGER_CHAIN_BREAK   — prev_hash linkage broken (middle rows reordered/removed)
//	LEDGER_TAMPERED      — a row's content no longer matches its hash
//
// Known limitation: truncation of the TAIL (deleting the newest rows) leaves
// a self-consistent shorter chain and cannot be detected locally. That
// residual is covered by cloud-side reconciliation (Wave 5), which compares
// payment_events against kiosk ledgers.
func (l *Ledger) VerifyChain() error {
	rows, err := l.db.Query(`
		SELECT seq, event_id, type, job_id, payment_ref, amount_paise, pages, body_json, prev_hash, hash
		FROM ledger_events ORDER BY seq ASC
	`)
	if err != nil {
		return fmt.Errorf("verify chain: query: %w", err)
	}
	defer rows.Close()

	prev := "GENESIS"
	for rows.Next() {
		var (
			seq                int64
			eventID, eventType string
			jobID              sql.NullString
			paymentRef         sql.NullString
			amountPaise        sql.NullInt64
			pages              sql.NullInt64
			bodyJSON, rowPrev  string
			rowHash            string
		)
		if err := rows.Scan(&seq, &eventID, &eventType, &jobID, &paymentRef, &amountPaise, &pages, &bodyJSON, &rowPrev, &rowHash); err != nil {
			return fmt.Errorf("verify chain: scan seq=%d: %w", seq, err)
		}

		if rowPrev != prev {
			return &ChainError{
				Code: ErrChainBreak.Code,
				Msg:  fmt.Sprintf("row seq=%d prev_hash=%s but chain expects %s (rows reordered or removed)", seq, rowPrev, prev),
			}
		}

		v1, err := ComputeHash(prev, map[string]interface{}{
			"event_id":     eventID,
			"type":         eventType,
			"job_id":       jobID.String,
			"payment_ref":  paymentRef.String,
			"amount_paise": amountPaise.Int64,
			"pages":        pages.Int64,
			"body_json":    bodyJSON,
		})
		if err != nil {
			return fmt.Errorf("verify chain: hash seq=%d: %w", seq, err)
		}
		if v1 == rowHash {
			prev = rowHash
			continue
		}

		// Not v1 — is this a legacy (pre-Wave-1) chain?
		v0, err := hashEventV0(prev, eventID, eventType, jobID.String, amountPaise.Int64, bodyJSON)
		if err != nil {
			return fmt.Errorf("verify chain: v0 hash seq=%d: %w", seq, err)
		}
		if v0 == rowHash {
			return &ChainError{
				Code: ErrPreV1Format.Code,
				Msg:  fmt.Sprintf("row seq=%d uses the legacy hash format (missing payment_ref/pages coverage)", seq),
			}
		}

		return &ChainError{
			Code: ErrTampered.Code,
			Msg:  fmt.Sprintf("row seq=%d content does not match its stored hash", seq),
		}
	}
	return rows.Err()
}
