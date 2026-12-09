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

-- Monotonic per-kiosk envelope sequence numbers (W1-5). Allocated inside the
-- outbox transaction so a number is never reused, never clock-dependent.
CREATE TABLE IF NOT EXISTS kiosk_seqs (
    kiosk_id TEXT PRIMARY KEY,
    seq      BIGINT NOT NULL
);

-- Payment intents: one QR per job, single confirmation (W2-9).
CREATE TABLE IF NOT EXISTS intents (
    intent_id    TEXT PRIMARY KEY,
    kiosk_id     TEXT NOT NULL,
    job_ref      TEXT NOT NULL,
    amount_paise BIGINT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'CREATED',  -- CREATED | CONFIRMED | EXPIRED | REFUNDED
    provider     TEXT NOT NULL,
    provider_ref TEXT,
    qr_payload   TEXT,
    expires_at   TIMESTAMP WITH TIME ZONE NOT NULL,
    created_at   TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_intents_job_ref ON intents(job_ref);
-- W2-9: at most ONE live (CREATED) intent per job at any time.
CREATE UNIQUE INDEX IF NOT EXISTS idx_intents_active_job ON intents(job_ref) WHERE status = 'CREATED';

CREATE INDEX IF NOT EXISTS idx_outbox_unsent ON outbox_messages(id) WHERE sent_at IS NULL;
