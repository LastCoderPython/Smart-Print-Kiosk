package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"time"

	_ "github.com/lib/pq"
)

// PostgresDB wraps the sql.DB instance
type PostgresDB struct {
	pool *sql.DB
}

// NewPostgresDB connects to Postgres and ensures the schema exists.
func NewPostgresDB(dsn string) (*PostgresDB, error) {
	pool, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, fmt.Errorf("connect db: %w", err)
	}

	if err := pool.Ping(); err != nil {
		return nil, fmt.Errorf("ping db: %w", err)
	}

	schema, err := os.ReadFile("internal/db/schema.sql")
	if err != nil {
		// Fallback for tests
		schema = []byte(`
			CREATE TABLE IF NOT EXISTS payment_events (
				provider_event_id   TEXT PRIMARY KEY,
				provider            TEXT NOT NULL,
				provider_payment_id TEXT,
				kiosk_id            TEXT NOT NULL,
				amount_paise        INTEGER NOT NULL,
				status              TEXT NOT NULL,
				received_at         TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
			);
			CREATE TABLE IF NOT EXISTS outbox_messages (
				id              SERIAL PRIMARY KEY,
				kiosk_id        TEXT NOT NULL,
				topic           TEXT NOT NULL,
				payload_json    TEXT NOT NULL,
				created_at      TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
				sent_at         TIMESTAMP WITH TIME ZONE
			);
			CREATE TABLE IF NOT EXISTS kiosk_seqs (
				kiosk_id TEXT PRIMARY KEY,
				seq      BIGINT NOT NULL
			);
			CREATE TABLE IF NOT EXISTS intents (
				intent_id    TEXT PRIMARY KEY,
				kiosk_id     TEXT NOT NULL,
				job_ref      TEXT NOT NULL,
				amount_paise BIGINT NOT NULL,
				status       TEXT NOT NULL DEFAULT 'CREATED',
				provider     TEXT NOT NULL,
				provider_ref TEXT,
				qr_payload   TEXT,
				expires_at   TIMESTAMP WITH TIME ZONE NOT NULL,
				created_at   TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
			);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_intents_active_job
				ON intents(job_ref) WHERE status = 'CREATED';
		`)
	}

	if _, err := pool.Exec(string(schema)); err != nil {
		return nil, fmt.Errorf("init schema: %w", err)
	}

	return &PostgresDB{pool: pool}, nil
}

// ConfirmResult classifies what happened to a payment webhook. Only
// ResultConfirmed and ResultLate queue an envelope; every other outcome is
// acknowledged (200) without moving money toward a print.
type ConfirmResult string

const (
	ResultConfirmed      ConfirmResult = "CONFIRMED"       // payment matched intent → envelope sent
	ResultLate           ConfirmResult = "LATE_CONFIRMED"  // payment for expired intent → payment.late envelope (never prints)
	ResultDuplicateEvent ConfirmResult = "DUPLICATE_EVENT" // same provider event id redelivered
	ResultDuplicatePay   ConfirmResult = "DUPLICATE_PAY"   // second payment for a confirmed intent (W2-9)
	ResultAmountMismatch ConfirmResult = "AMOUNT_MISMATCH" // paid ≠ intent amount (W2-2)
	ResultNoIntent       ConfirmResult = "NO_INTENT"       // payment for a job with no intent
	ResultRefundedIntent ConfirmResult = "REFUNDED_INTENT" // payment arrived for an already-refunded job
)

// IntentRow mirrors the intents table.
type IntentRow struct {
	IntentID    string
	KioskID     string
	JobRef      string
	AmountPaise int64
	Status      string
	Provider    string
	ProviderRef string
	QRPayload   string
	ExpiresAt   time.Time
	CreatedAt   time.Time
}

// GetOrCreateIntent returns the one live intent for a job (W2-9: a second
// request returns the existing intent, never creates a second). Stale
// CREATED intents past their expiry are lazily expired first.
// Close releases the connection pool.
func (db *PostgresDB) Close() error {
	return db.pool.Close()
}

func (db *PostgresDB) GetOrCreateIntent(ctx context.Context, row IntentRow) (IntentRow, bool, error) {
	tx, err := db.pool.BeginTx(ctx, nil)
	if err != nil {
		return IntentRow{}, false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Lazily expire stale intents so a fresh one can be created.
	if _, err := tx.ExecContext(ctx, `
		UPDATE intents SET status = 'EXPIRED'
		WHERE job_ref = $1 AND status = 'CREATED' AND expires_at < CURRENT_TIMESTAMP
	`, row.JobRef); err != nil {
		return IntentRow{}, false, fmt.Errorf("expire stale intents: %w", err)
	}

	// Try to create the live intent (partial unique index enforces one per job).
	res, err := tx.ExecContext(ctx, `
		INSERT INTO intents (intent_id, kiosk_id, job_ref, amount_paise, status, provider, provider_ref, qr_payload, expires_at)
		VALUES ($1, $2, $3, $4, 'CREATED', $5, $6, $7, $8)
		ON CONFLICT DO NOTHING
	`, row.IntentID, row.KioskID, row.JobRef, row.AmountPaise, row.Provider, row.ProviderRef, row.QRPayload, row.ExpiresAt)
	if err != nil {
		return IntentRow{}, false, fmt.Errorf("insert intent: %w", err)
	}
	created, _ := res.RowsAffected()

	if created == 0 {
		// W2-9: return the existing live intent unchanged.
		existing, err := queryIntentTx(ctx, tx, `SELECT * FROM intents WHERE job_ref = $1 AND status = 'CREATED'`, row.JobRef)
		if err != nil {
			return IntentRow{}, false, fmt.Errorf("get existing intent: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return IntentRow{}, false, err
		}
		return existing, false, nil
	}

	if err := tx.Commit(); err != nil {
		return IntentRow{}, false, err
	}
	return row, true, nil
}

func queryIntentTx(ctx context.Context, tx *sql.Tx, query string, args ...interface{}) (IntentRow, error) {
	var row IntentRow
	err := tx.QueryRowContext(ctx, query, args...).Scan(
		&row.IntentID, &row.KioskID, &row.JobRef, &row.AmountPaise,
		&row.Status, &row.Provider, &row.ProviderRef, &row.QRPayload,
		&row.ExpiresAt, &row.CreatedAt,
	)
	if err != nil {
		return IntentRow{}, err
	}
	return row, nil
}

// ConfirmPaymentAndQueue is the money path: payment event, intent matching
// (single confirmation, amount check, expiry classification), seq
// allocation, and the signed envelope — all in ONE transaction. The payload
// is built by buildPayload(seq, late) inside the tx so the envelope always
// carries the durably-allocated seq.
func (db *PostgresDB) ConfirmPaymentAndQueue(
	ctx context.Context,
	providerEventID, provider, providerPaymentID, jobRef, kioskID string,
	amountPaise int64, status string,
	buildPayload func(seq int64, late bool) (string, error),
) (ConfirmResult, error) {
	tx, err := db.pool.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// 1. Store the payment event (idempotent by provider event id).
	res, err := tx.ExecContext(ctx, `
		INSERT INTO payment_events (provider_event_id, provider, provider_payment_id, kiosk_id, amount_paise, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (provider_event_id) DO NOTHING
	`, providerEventID, provider, providerPaymentID, kioskID, amountPaise, status)
	if err != nil {
		return "", fmt.Errorf("insert payment event: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return ResultDuplicateEvent, nil
	}

	// 2. Match the latest intent for this job (row-locked: two concurrent
	// webhooks for the same intent cannot both confirm).
	intent, err := queryIntentTx(ctx, tx, `SELECT * FROM intents WHERE job_ref = $1 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, jobRef)
	if err == sql.ErrNoRows {
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return ResultNoIntent, nil
	}
	if err != nil {
		return "", fmt.Errorf("get intent: %w", err)
	}

	late := false
	switch intent.Status {
	case "CONFIRMED":
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return ResultDuplicatePay, nil // W2-9: single confirmation per intent
	case "REFUNDED":
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return ResultRefundedIntent, nil
	case "EXPIRED":
		late = true // payment after expiry → LATE_CREDIT on the kiosk (never prints)
	case "CREATED":
		if intent.ExpiresAt.Before(time.Now().UTC()) {
			late = true
		} else if amountPaise != intent.AmountPaise {
			// W2-2: strict exact match. Payment stays stored for reconciliation;
			// the intent stays open for a correct payment.
			if err := tx.Commit(); err != nil {
				return "", err
			}
			return ResultAmountMismatch, nil
		}
	default:
		return "", fmt.Errorf("unknown intent status %q", intent.Status)
	}

	// 3. Consume the intent (single confirmation).
	if _, err := tx.ExecContext(ctx, `UPDATE intents SET status = 'CONFIRMED' WHERE intent_id = $1`, intent.IntentID); err != nil {
		return "", fmt.Errorf("confirm intent: %w", err)
	}

	// 4. Allocate the monotonic seq (W1-5).
	var seq int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO kiosk_seqs (kiosk_id, seq) VALUES ($1, 1)
		ON CONFLICT (kiosk_id) DO UPDATE SET seq = kiosk_seqs.seq + 1
		RETURNING seq
	`, kioskID).Scan(&seq)
	if err != nil {
		return "", fmt.Errorf("allocate seq: %w", err)
	}

	// 5. Build the signed envelope with the allocated seq.
	payload, err := buildPayload(seq, late)
	if err != nil {
		return "", fmt.Errorf("build payload: %w", err)
	}

	// 6. Queue it.
	topic := "kiosk/" + kioskID + "/inbox"
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO outbox_messages (kiosk_id, topic, payload_json) VALUES ($1, $2, $3)
	`, kioskID, topic, payload); err != nil {
		return "", fmt.Errorf("insert outbox message: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}

	if late {
		return ResultLate, nil
	}
	return ResultConfirmed, nil
}

// RefundAndQueue refunds a confirmed intent and queues the REFUND_ISSUED
// envelope in one transaction. buildPayload receives the intent row so the
// envelope body can reference the job.
func (db *PostgresDB) RefundAndQueue(
	ctx context.Context,
	intentID string,
	buildPayload func(seq int64, intent IntentRow) (string, error),
) (ConfirmResult, error) {
	tx, err := db.pool.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	intent, err := queryIntentTx(ctx, tx, `SELECT * FROM intents WHERE intent_id = $1 FOR UPDATE`, intentID)
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("intent %s not found", intentID)
	}
	if err != nil {
		return "", fmt.Errorf("get intent: %w", err)
	}

	switch intent.Status {
	case "REFUNDED":
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return ResultDuplicateEvent, nil // already refunded
	case "CONFIRMED":
		// ok
	default:
		return "", fmt.Errorf("intent %s is %s; only CONFIRMED intents are refundable", intentID, intent.Status)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE intents SET status = 'REFUNDED' WHERE intent_id = $1`, intentID); err != nil {
		return "", fmt.Errorf("mark refunded: %w", err)
	}

	var seq int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO kiosk_seqs (kiosk_id, seq) VALUES ($1, 1)
		ON CONFLICT (kiosk_id) DO UPDATE SET seq = kiosk_seqs.seq + 1
		RETURNING seq
	`, intent.KioskID).Scan(&seq)
	if err != nil {
		return "", fmt.Errorf("allocate seq: %w", err)
	}

	payload, err := buildPayload(seq, intent)
	if err != nil {
		return "", fmt.Errorf("build payload: %w", err)
	}

	topic := "kiosk/" + intent.KioskID + "/inbox"
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO outbox_messages (kiosk_id, topic, payload_json) VALUES ($1, $2, $3)
	`, intent.KioskID, topic, payload); err != nil {
		return "", fmt.Errorf("insert outbox message: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}
	return ResultConfirmed, nil
}

// GetProviderRefByJobRef returns the provider reference of the latest
// intent for a job ("" if none) — used to close the QR after confirmation.
func (db *PostgresDB) GetProviderRefByJobRef(ctx context.Context, jobRef string) (string, error) {
	var ref sql.NullString
	err := db.pool.QueryRowContext(ctx, `
		SELECT provider_ref FROM intents WHERE job_ref = $1 ORDER BY created_at DESC LIMIT 1
	`, jobRef).Scan(&ref)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return ref.String, nil
}

// FetchUnsentMessages gets a batch of messages to send via MQTT.
func (db *PostgresDB) FetchUnsentMessages(ctx context.Context, limit int) ([]OutboxMsg, error) {
	rows, err := db.pool.QueryContext(ctx, `
		SELECT id, topic, payload_json
		FROM outbox_messages
		WHERE sent_at IS NULL
		ORDER BY id ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []OutboxMsg
	for rows.Next() {
		var msg OutboxMsg
		if err := rows.Scan(&msg.ID, &msg.Topic, &msg.PayloadJSON); err != nil {
			return nil, err
		}
		msgs = append(msgs, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return msgs, nil
}

// MarkMessageSent updates the sent_at timestamp.
func (db *PostgresDB) MarkMessageSent(ctx context.Context, id int) error {
	_, err := db.pool.ExecContext(ctx, `
		UPDATE outbox_messages SET sent_at = CURRENT_TIMESTAMP WHERE id = $1
	`, id)
	return err
}

type OutboxMsg struct {
	ID          int
	Topic       string
	PayloadJSON string
}
