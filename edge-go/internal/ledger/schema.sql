PRAGMA journal_mode=WAL;
PRAGMA synchronous=FULL;
PRAGMA foreign_keys=ON;

CREATE TABLE IF NOT EXISTS ledger_events (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id        TEXT UNIQUE NOT NULL,   -- UUIDv7
    type            TEXT NOT NULL,          -- LedgerEventType enum
    job_id          TEXT,
    payment_ref     TEXT,
    amount_paise    INTEGER,
    pages           INTEGER,
    body_json       TEXT NOT NULL,          -- Full event payload
    prev_hash       TEXT NOT NULL,
    hash            TEXT NOT NULL,          -- sha256(prev_hash || canonical_json(row))
    created_at      TEXT NOT NULL,          -- RFC3339 UTC
    synced_at       TEXT                    -- NULL until confirmed by cloud
);

CREATE TABLE IF NOT EXISTS jobs (
    job_id          TEXT PRIMARY KEY,
    state           TEXT NOT NULL,
    price_paise     INTEGER,
    pages           INTEGER,
    copies          INTEGER,
    duplex          INTEGER DEFAULT 0,
    created_at      TEXT NOT NULL,
    updated_at      TEXT NOT NULL
);

-- Highest accepted envelope seq per publisher (replay protection, survives reboots)
CREATE TABLE IF NOT EXISTS accepted_seqs (
    kiosk_id TEXT PRIMARY KEY,
    seq      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS credits (
    credit_id       TEXT PRIMARY KEY,
    source_ref      TEXT NOT NULL,
    remaining_paise INTEGER NOT NULL,
    expires_at      TEXT NOT NULL,
    state           TEXT NOT NULL           -- 'active' | 'used' | 'expired'
);
