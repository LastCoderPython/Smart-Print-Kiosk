package ledger

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	_ "github.com/mattn/go-sqlite3"
	"github.com/smart-print-kiosk/edge/internal/contracts"
)

//go:embed schema.sql
var schemaSQL string

// LedgerEvent represents a single immutable state change in the system.
type LedgerEvent struct {
	EventID     string                    `json:"event_id"`
	Type        contracts.LedgerEventType `json:"type"`
	JobID       string                    `json:"job_id,omitempty"`
	PaymentRef  string                    `json:"payment_ref,omitempty"`
	AmountPaise contracts.Paise           `json:"amount_paise,omitempty"`
	Pages       int                       `json:"pages,omitempty"`
	Body        interface{}               `json:"body"`
	CreatedAt   time.Time                 `json:"created_at"`
}

// Ledger manages the SQLite WAL database.
type Ledger struct {
	db *sql.DB
}

// NewLedger opens the SQLite database (creating parent directories as needed)
// and initializes the schema. The schema is embedded in the binary, so the
// working directory never matters.
func NewLedger(dbPath string) (*Ledger, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create ledger dir: %w", err)
	}

	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}

	return &Ledger{db: db}, nil
}

// AppendLegacyV0 writes an event using the pre-Wave-1 hash format (5 fields,
// no payment_ref/pages coverage). TEST-SUPPORT ONLY — exists so tests can
// build legacy chains and prove VerifyChain classifies them PRE_V1.
func (l *Ledger) AppendLegacyV0(event LedgerEvent, newState contracts.JobState) error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if event.EventID == "" {
		event.EventID = uuid.New().String()
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}

	var prevHash string
	err = tx.QueryRow(`SELECT hash FROM ledger_events ORDER BY seq DESC LIMIT 1`).Scan(&prevHash)
	if err == sql.ErrNoRows {
		prevHash = "GENESIS"
	} else if err != nil {
		return fmt.Errorf("get prev hash: %w", err)
	}

	bodyJSON, _ := json.Marshal(event.Body)
	newHash, err := hashEventV0(prevHash, event.EventID, string(event.Type), event.JobID, int64(event.AmountPaise), string(bodyJSON))
	if err != nil {
		return err
	}

	_, err = tx.Exec(`
		INSERT INTO ledger_events
		(event_id, type, job_id, payment_ref, amount_paise, pages, body_json, prev_hash, hash, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, event.EventID, event.Type, event.JobID, event.PaymentRef, event.AmountPaise,
		event.Pages, string(bodyJSON), prevHash, newHash, event.CreatedAt.Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("insert legacy event: %w", err)
	}

	if event.JobID != "" && newState != "" {
		_, err = tx.Exec(`
			INSERT INTO jobs (job_id, state, created_at, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(job_id) DO UPDATE SET state = excluded.state, updated_at = excluded.updated_at
		`, event.JobID, newState, event.CreatedAt.Format(time.RFC3339), event.CreatedAt.Format(time.RFC3339))
		if err != nil {
			return fmt.Errorf("upsert job: %w", err)
		}
	}
	return tx.Commit()
}

// ExecRaw runs arbitrary SQL against the ledger. TEST-SUPPORT ONLY — used by
// tests to simulate tampering (UPDATE/DELETE) before calling VerifyChain.
func (l *Ledger) ExecRaw(query string) error {
	_, err := l.db.Exec(query)
	return err
}

// NextJobID derives the next job identifier for today:
// J-<yyyymmdd>-<kiosk>-<seq> (D16). The seq counts this kiosk's JOB_CREATED
// events today — collision-safe because the ledger is append-only, and
// reboot-safe because the count comes from the ledger itself.
func (l *Ledger) NextJobID(kioskID string, now time.Time) (string, error) {
	prefix := fmt.Sprintf("J-%s-%s-", now.UTC().Format("20060102"), kioskID)

	var count int
	if err := l.db.QueryRow(`SELECT COUNT(*) FROM ledger_events WHERE type = ? AND job_id LIKE ?`, string(contracts.EvtJobCreated), prefix+"%").Scan(&count); err != nil {
		return "", fmt.Errorf("count jobs: %w", err)
	}
	return fmt.Sprintf("%s%03d", prefix, count+1), nil
}

// JobRecord is the jobs-table projection used to rebuild the view at boot.
type JobRecord struct {
	JobID       string
	State       contracts.JobState
	AmountPaise int64
	Pages       int
}

// AllJobs returns every job's current projected state.
func (l *Ledger) AllJobs() ([]JobRecord, error) {
	rows, err := l.db.Query(`SELECT job_id, state, COALESCE(price_paise, 0), COALESCE(pages, 0) FROM jobs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []JobRecord
	for rows.Next() {
		var rec JobRecord
		if err := rows.Scan(&rec.JobID, &rec.State, &rec.AmountPaise, &rec.Pages); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// Events returns the ledger events for a job in sequence order (test and
// recovery introspection).
func (l *Ledger) Events(jobID string) ([]LedgerEvent, error) {
	rows, err := l.db.Query(`
		SELECT event_id, type, job_id, COALESCE(payment_ref, ''), COALESCE(amount_paise, 0), COALESCE(pages, 0), body_json, created_at
		FROM ledger_events WHERE job_id = ? ORDER BY seq ASC
	`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LedgerEvent
	for rows.Next() {
		var ev LedgerEvent
		var bodyJSON string
		var createdAt string
		if err := rows.Scan(&ev.EventID, &ev.Type, &ev.JobID, &ev.PaymentRef, &ev.AmountPaise, &ev.Pages, &bodyJSON, &createdAt); err != nil {
			return nil, err
		}
		ev.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Close releases the database handle (checkpoints WAL).
func (l *Ledger) Close() error {
	return l.db.Close()
}

// Append writes a new event to the ledger and updates the projection (jobs table)
// within a single SQLite transaction.
func (l *Ledger) Append(event LedgerEvent, newState contracts.JobState) error {
	return l.AppendWithSeq(event, newState, "", 0)
}

// AppendWithSeq writes an event, updates the jobs projection, and records the
// highest accepted envelope seq for the kiosk — all in ONE transaction, so a
// seq watermark only ever advances when its event is durably stored.
func (l *Ledger) AppendWithSeq(event LedgerEvent, newState contracts.JobState, kioskID string, seq int64) error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if event.EventID == "" {
		event.EventID = uuid.New().String()
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}

	// 1. Get previous hash
	var prevHash string
	err = tx.QueryRow(`SELECT hash FROM ledger_events ORDER BY seq DESC LIMIT 1`).Scan(&prevHash)
	if err == sql.ErrNoRows {
		prevHash = "GENESIS"
	} else if err != nil {
		return fmt.Errorf("get prev hash: %w", err)
	}

	// 2. Compute new hash — v1 covers ALL persisted fields
	bodyJSON, _ := json.Marshal(event.Body)
	newHash, err := hashEventV1(prevHash, &event, string(bodyJSON))
	if err != nil {
		return err
	}

	// 3. Insert event
	_, err = tx.Exec(`
		INSERT INTO ledger_events
		(event_id, type, job_id, payment_ref, amount_paise, pages, body_json, prev_hash, hash, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, event.EventID, event.Type, event.JobID, event.PaymentRef, event.AmountPaise,
		event.Pages, string(bodyJSON), prevHash, newHash, event.CreatedAt.Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("insert event: %w", err)
	}

	// 4. Update Jobs projection (price/pages only move forward: NULLIF keeps
	// prior values when an event carries zeros).
	if event.JobID != "" && newState != "" {
		_, err = tx.Exec(`
			INSERT INTO jobs (job_id, state, price_paise, pages, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(job_id) DO UPDATE SET
				state = excluded.state,
				price_paise = COALESCE(NULLIF(excluded.price_paise, 0), jobs.price_paise),
				pages = COALESCE(NULLIF(excluded.pages, 0), jobs.pages),
				updated_at = excluded.updated_at
		`, event.JobID, newState, int64(event.AmountPaise), event.Pages,
			event.CreatedAt.Format(time.RFC3339), event.CreatedAt.Format(time.RFC3339))
		if err != nil {
			return fmt.Errorf("upsert job: %w", err)
		}
	}

	// 5. Advance the replay-protection watermark (only when the event is committed)
	if kioskID != "" && seq > 0 {
		_, err = tx.Exec(`
			INSERT INTO accepted_seqs (kiosk_id, seq) VALUES (?, ?)
			ON CONFLICT(kiosk_id) DO UPDATE SET seq = excluded.seq
		`, kioskID, seq)
		if err != nil {
			return fmt.Errorf("upsert accepted seq: %w", err)
		}
	}

	return tx.Commit()
}

// LoadAcceptedSeqs returns the highest accepted envelope seq per kiosk,
// used to seed replay protection at boot.
func (l *Ledger) LoadAcceptedSeqs() (map[string]int64, error) {
	rows, err := l.db.Query(`SELECT kiosk_id, seq FROM accepted_seqs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]int64)
	for rows.Next() {
		var k string
		var s int64
		if err := rows.Scan(&k, &s); err != nil {
			return nil, err
		}
		out[k] = s
	}
	return out, rows.Err()
}
