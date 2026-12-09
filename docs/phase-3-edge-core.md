# Phase 3: Edge Core & Hardened Print Pipeline (Go)

**Status:** ✅ Complete  
**Risk Level:** High (Hardware + Memory constraints)  
**Estimated Duration:** 6–8 days  
**Goal:** Build the core Go business logic — the SQLite event ledger, the job state machine, a hardened document conversion pipeline, and the IPP Everywhere printer client.

---

## What Was Built (Implementation Log)

| File | Description |
|---|---|
| [edge-go/internal/ledger/schema.sql](../edge-go/internal/ledger/schema.sql) | Immutable SQLite WAL database schema (`ledger_events`, `jobs`) |
| [edge-go/internal/ledger/ledger.go](../edge-go/internal/ledger/ledger.go) | Event appending with SHA-256 hash chaining |
| [edge-go/internal/ledger/chain.go](../edge-go/internal/ledger/chain.go) | Cryptographic hash computation over canonical JSON |
| [edge-go/internal/ledger/ledger_test.go](../edge-go/internal/ledger/ledger_test.go) | Hash chaining tests |
| [edge-go/internal/statemachine/job.go](../edge-go/internal/statemachine/job.go) | Pure state machine transition logic for jobs |
| [edge-go/internal/pipeline/pipeline.go](../edge-go/internal/pipeline/pipeline.go) | `ConvertToPDF` using LibreOffice inside memory-limited `systemd-run` cgroups |
| [edge-go/internal/pipeline/wipe.go](../edge-go/internal/pipeline/wipe.go) | Secure session wiping from `tmpfs` |
| [edge-go/internal/print/printer.go](../edge-go/internal/print/printer.go) | Hardware abstraction interface (`Printer`) |
| [edge-go/internal/print/cups.go](../edge-go/internal/print/cups.go) | IPP Everywhere / CUPS wrapper via `lp` and `lpstat` |
| [edge-go/internal/simulator/fake_printer.go](../edge-go/internal/simulator/fake_printer.go) | Test double to simulate printing, paper jams, and offline states |

---

## 3.1 Architecture Overview

All components in this phase are pure Go (no CGo, no external system calls except where explicitly noted). Every external interaction (printer, converter) is behind an interface, with a `simulator/` fake implementation for unit tests.

```
edge-go/internal/
├── statemachine/   → Pure job transitions (no I/O)
├── ledger/         → SQLite WAL append-only event log
├── pipeline/       → Document intake, conversion, preview
└── print/          → IPP Everywhere client
```

---

## 3.2 The SQLite Event Ledger

### 3.2.1 Design Principles
- **Append-Only:** Events are never updated or deleted. State is always derived by replaying events.
- **Hash Chain:** Each event's `hash` is `SHA256(prev_hash || canonical_json(event))`. This creates a tamper-evident chain. A single bit flip in any historical event is detected at startup.
- **One Transaction Per State Change:** Appending the event AND updating the `jobs` table happen in a single SQLite transaction.

### 3.2.2 Schema

File: `edge-go/internal/ledger/schema.sql`

```sql
PRAGMA journal_mode=WAL;
PRAGMA synchronous=FULL;        -- Flush to disk on every commit
PRAGMA foreign_keys=ON;

CREATE TABLE IF NOT EXISTS ledger_events (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id        TEXT UNIQUE NOT NULL,   -- UUIDv7
    type            TEXT NOT NULL,          -- LedgerEventType enum
    job_id          TEXT,
    payment_ref     TEXT,
    amount_paise    INTEGER,
    pages           INTEGER,
    body_json       TEXT NOT NULL,          -- Full event payload. NEVER filenames.
    prev_hash       TEXT NOT NULL,
    hash            TEXT NOT NULL,          -- sha256(prev_hash || canonical row)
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

CREATE TABLE IF NOT EXISTS spent_refs (
    ref             TEXT PRIMARY KEY,       -- Provider payment ID or Token ID
    kind            TEXT NOT NULL,          -- 'payment' | 'token'
    first_seq       INTEGER NOT NULL,
    job_id          TEXT
);

CREATE TABLE IF NOT EXISTS credits (
    credit_id       TEXT PRIMARY KEY,
    source_ref      TEXT NOT NULL,
    remaining_paise INTEGER NOT NULL,
    expires_at      TEXT NOT NULL,
    state           TEXT NOT NULL           -- 'active' | 'used' | 'expired'
);
```

### 3.2.3 Hash Chain Implementation (Go)

File: `edge-go/internal/ledger/chain.go`

```go
package ledger

import (
    "crypto/sha256"
    "encoding/json"
    "fmt"
)

// CanonicalJSON produces a deterministic JSON encoding:
// UTF-8, sorted keys, no extra whitespace.
func CanonicalJSON(v any) ([]byte, error) {
    // Use encoding/json with sorted keys. Go's json.Marshal already sorts map keys.
    return json.Marshal(v)
}

// ComputeHash calculates a new chain hash:
//   hash = sha256(prevHash || canonicalJSON(event))
func ComputeHash(prevHash string, event any) (string, error) {
    canonical, err := CanonicalJSON(event)
    if err != nil {
        return "", fmt.Errorf("canonical JSON failed: %w", err)
    }
    h := sha256.New()
    h.Write([]byte(prevHash))
    h.Write(canonical)
    return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// VerifyChain replays all events from seq=1 and verifies the hash chain.
// Returns an error immediately if any link is broken.
// Called at startup and periodically in the background.
func (l *Ledger) VerifyChain() error {
    // ... query all events ordered by seq, re-compute each hash, compare
    return nil
}
```

### 3.2.4 Recovery on Boot

On startup, the Go service runs this recovery algorithm:

```go
func (l *Ledger) RecoverOnBoot() error {
    // 1. Verify the entire hash chain.
    if err := l.VerifyChain(); err != nil {
        return fmt.Errorf("CRITICAL: ledger chain broken: %w", err)
    }
    // 2. Find all jobs not in a terminal state.
    //    Terminal states: COMPLETED, EXPIRED, CANCELLED, FAILED, LATE_CREDIT
    activeJobs, _ := l.GetNonTerminalJobs()
    for _, job := range activeJobs {
        switch job.State {
        case "AWAITING_PAYMENT":
            // Timer has passed — mark as EXPIRED, wipe tmpfs for this job.
            l.Append(LedgerEvent{Type: "JOB_EXPIRED", JobID: job.JobID})
            wipe(job.JobID)
        case "PAID":
            // Payment was confirmed but print wasn't released. Keep job valid.
            // Re-display the "Print" button on the kiosk screen.
        case "RELEASED", "PRINTING":
            // Process was killed mid-print. Query IPP for pages actually printed.
            pagesCompleted := ipp.GetSheetsCompleted(job.CUPSJobID)
            refundPaise := job.PricePaise - (pagesCompleted * pricePerPage)
            l.Append(LedgerEvent{Type: "JOB_FAILED", Pages: pagesCompleted})
            credits.IssueCredit(refundPaise, job.JobID)
            wipe(job.JobID)
        }
    }
    return nil
}
```

---

## 3.3 Job State Machine (Pure Functions)

The state machine is a **pure function** — it takes a state + event and returns a new state + list of effects. It never executes side effects directly.

File: `edge-go/internal/statemachine/job.go`

```go
package statemachine

type Effect struct {
    Type    string // "WRITE_LEDGER", "START_TIMER", "SEND_MQTT", "WIPE_TMPFS"
    Payload any
}

type Transition struct {
    From    string
    Event   string
    To      string
    Effects []Effect
}

var jobTransitions = []Transition{
    {From: "CREATED", Event: "FILE_ACCEPTED", To: "UPLOADED",
        Effects: []Effect{{Type: "WRITE_LEDGER", Payload: "JOB_CREATED"}}},

    {From: "UPLOADED", Event: "PRICE_COMPUTED", To: "PRICED",
        Effects: []Effect{{Type: "WRITE_LEDGER", Payload: "JOB_PRICED"}}},

    {From: "PRICED", Event: "INTENT_REQUESTED", To: "AWAITING_PAYMENT",
        Effects: []Effect{
            {Type: "WRITE_LEDGER", Payload: "INTENT_REQUESTED"},
            {Type: "START_TIMER", Payload: "PAYMENT_TIMEOUT_600s"},
        }},

    {From: "AWAITING_PAYMENT", Event: "PAYMENT_CONFIRMED", To: "PAID",
        Effects: []Effect{{Type: "WRITE_LEDGER", Payload: "PAYMENT_ACCEPTED"}}},

    {From: "AWAITING_PAYMENT", Event: "TIMER_EXPIRED", To: "EXPIRED",
        Effects: []Effect{
            {Type: "WRITE_LEDGER", Payload: "JOB_EXPIRED"},
            {Type: "WIPE_TMPFS", Payload: nil},
        }},

    {From: "PAID", Event: "USER_RELEASES", To: "RELEASED",
        Effects: []Effect{{Type: "WRITE_LEDGER", Payload: "JOB_RELEASED"}}},

    {From: "RELEASED", Event: "PRINT_STARTED", To: "PRINTING", Effects: nil},

    {From: "PRINTING", Event: "PRINT_COMPLETE", To: "COMPLETED",
        Effects: []Effect{
            {Type: "WRITE_LEDGER", Payload: "JOB_COMPLETED"},
            {Type: "WIPE_TMPFS", Payload: nil},
        }},

    {From: "PRINTING", Event: "PRINTER_FAULT", To: "FAILED",
        Effects: []Effect{
            {Type: "WRITE_LEDGER", Payload: "JOB_FAILED"},
            {Type: "WIPE_TMPFS", Payload: nil},
        }},
}

// Transition applies a state machine event.
// Returns the new state and a list of effects to be executed by the caller.
// NEVER executes I/O itself.
func Transition(currentState, event string) (newState string, effects []Effect, err error) {
    for _, t := range jobTransitions {
        if t.From == currentState && t.Event == event {
            return t.To, t.Effects, nil
        }
    }
    return "", nil, fmt.Errorf("invalid transition: %s + %s", currentState, event)
}
```

---

## 3.4 Hardened Document Pipeline

### 3.4.1 Tmpfs Setup

The Raspberry Pi OS must mount a `tmpfs` at `/kiosk-tmp`. This ensures:
- All uploaded files live in RAM, not the SD card.
- A power cut automatically wipes all temporary data.
- No SD card wear from file writes.

```bash
# /etc/fstab
tmpfs   /kiosk-tmp  tmpfs   defaults,size=256M,noexec,nosuid   0 0
```

### 3.4.2 Pipeline Stages (Go)

Each stage is a function that takes a job context and returns an error. Each has a timeout.

File: `edge-go/internal/pipeline/pipeline.go`

```go
package pipeline

import (
    "context"
    "fmt"
    "time"
)

// Run executes the document pipeline for an uploaded file.
// Each stage has a strict timeout. Any failure returns a typed error.
func Run(ctx context.Context, jobID string, rawPath string) (*PipelineResult, error) {
    stages := []Stage{
        {Name: "validate_magic_bytes",  Timeout: 5 * time.Second,  Fn: validateMagicBytes},
        {Name: "pdf_sanity_check",      Timeout: 10 * time.Second, Fn: pdfSanityCheck},
        {Name: "convert_to_pdf",        Timeout: 30 * time.Second, Fn: convertToPDF},    // LibreOffice
        {Name: "count_pages",           Timeout: 5 * time.Second,  Fn: countPages},
        {Name: "render_preview",        Timeout: 15 * time.Second, Fn: renderPreview},
        {Name: "compute_price",         Timeout: 1 * time.Second,  Fn: computePrice},
    }

    for _, stage := range stages {
        stageCtx, cancel := context.WithTimeout(ctx, stage.Timeout)
        defer cancel()
        if err := stage.Fn(stageCtx, jobID, rawPath); err != nil {
            return nil, fmt.Errorf("stage %s failed: %w", stage.Name, err)
        }
    }
    return &PipelineResult{}, nil
}
```

### 3.4.3 LibreOffice Sandbox (Cgroup Enforcement)

LibreOffice is run inside a cgroup with strict limits. Go executes it as a subprocess:

```go
package pipeline

import (
    "context"
    "os/exec"
)

func convertToPDF(ctx context.Context, jobID string, inputPath string) error {
    outputDir := fmt.Sprintf("/kiosk-tmp/%s/", jobID)

    // Run LibreOffice with:
    // - A context deadline (kills process if conversion takes too long)
    // - The conversion command
    cmd := exec.CommandContext(ctx,
        "systemd-run",           // Use systemd to enforce resource limits
        "--scope",
        "--property=MemoryMax=512M",   // Hard memory cap
        "--property=CPUQuota=80%",     // Don't starve the Go process
        "--",
        "libreoffice",
        "--headless",
        "--convert-to", "pdf",
        "--outdir", outputDir,
        inputPath,
    )

    if out, err := cmd.CombinedOutput(); err != nil {
        // Context deadline exceeded = conversion timed out
        if ctx.Err() != nil {
            return ErrConversionTimeout
        }
        return fmt.Errorf("libreoffice failed: %w (output: %s)", err, out)
    }
    return nil
}
```

---

## 3.5 IPP Everywhere Printer Client

### 3.5.1 Hardware Requirement (Locked)

The physical printer **MUST** support IPP Everywhere (also called Driverless Printing or AirPrint). Confirm this before purchasing hardware. Check the printer model at: https://www.pwg.org/printers/

Recommended for kiosk use:
- **Brother HL-L2351DW** (fast, reliable, IPP Everywhere certified)
- **HP LaserJet Pro MFP** (broad IPP Everywhere support)
- **Canon imageCLASS LBP** (confirm IPP Everywhere before purchase)

### 3.5.2 Go IPP Client Interface

File: `edge-go/internal/print/printer.go`

```go
package print

// Printer is the interface all printer implementations must satisfy.
// The real CUPSPrinter and the FakePrinter both implement this.
type Printer interface {
    // SubmitHeld sends a PDF to CUPS in a "held" state (won't print until Released).
    SubmitHeld(pdfPath string, opts PrintOptions) (JobHandle, error)

    // Release un-holds a CUPS job, triggering actual printing.
    Release(handle JobHandle) error

    // Progress returns pages physically ejected and current printer state.
    Progress(handle JobHandle) (PrintProgress, error)

    // Cancel cancels a queued or held print job.
    Cancel(handle JobHandle) error

    // Health returns the current printer hardware state.
    Health() (PrinterHealth, error)
}

type PrintOptions struct {
    Copies     int
    Duplex     bool
    PageRanges string  // e.g., "1-5" or "" for all pages
}

type JobHandle struct {
    CUPSJobID int
}

type PrintProgress struct {
    // Mechanical pages physically ejected from the printer.
    // From IPP attribute: job-media-sheets-completed
    // This is the ONLY value used for billing. Never use buffer page counts.
    SheetsCompleted int

    State string  // "processing", "completed", "stopped", "cancelled"
}

type PrinterHealth struct {
    State   string   // "idle", "processing", "stopped"
    Reasons []string // IPP printer-state-reasons, e.g., "media-empty", "media-jam"
    Ready   bool
}
```

### 3.5.3 CUPS IPP Implementation (Go)

```go
package print

import (
    "github.com/phin1x/go-ipp"
)

type CUPSPrinter struct {
    client      *ipp.CUPSClient
    printerName string
}

func NewCUPSPrinter(printerName string) *CUPSPrinter {
    return &CUPSPrinter{
        client:      ipp.NewCUPSClient("localhost", 631, "", "", false),
        printerName: printerName,
    }
}

func (p *CUPSPrinter) SubmitHeld(pdfPath string, opts PrintOptions) (JobHandle, error) {
    req := ipp.NewRequest(ipp.OperationPrintJob, 1)
    req.OperationAttributes["printer-uri"] = ipp.MakeUri("localhost", 631, p.printerName)
    req.OperationAttributes["document-format"] = "application/pdf"
    req.JobAttributes["job-hold-until"] = "indefinite"  // HELD state
    req.JobAttributes["copies"] = opts.Copies
    if opts.Duplex {
        req.JobAttributes["sides"] = "two-sided-long-edge"
    }
    // ... submit job with file
    return JobHandle{CUPSJobID: 0 /* from response */}, nil
}

func (p *CUPSPrinter) Progress(handle JobHandle) (PrintProgress, error) {
    attrs, err := p.client.GetJobAttributes(handle.CUPSJobID, []string{
        "job-media-sheets-completed",   // Physical pages ejected ← billing source of truth
        "job-state",
        "job-state-reasons",
    })
    if err != nil {
        return PrintProgress{}, err
    }
    return PrintProgress{
        SheetsCompleted: attrs["job-media-sheets-completed"].(int),
        State:           attrs["job-state"].(string),
    }, nil
}
```

---

## 3.6 Wipe Service

After every terminal job state (COMPLETED, FAILED, EXPIRED), all temporary files **must** be deleted. The wipe service also runs at boot.

File: `edge-go/internal/pipeline/wipe.go`

```go
package pipeline

import (
    "log/slog"
    "os"
    "path/filepath"
)

const tmpfsRoot = "/kiosk-tmp"

// WipeJob deletes all temporary files associated with a job.
// Filenames are NEVER logged — only job IDs.
func WipeJob(jobID string) error {
    jobDir := filepath.Join(tmpfsRoot, jobID)
    if err := os.RemoveAll(jobDir); err != nil {
        return fmt.Errorf("wipe failed for job %s: %w", jobID, err)
    }
    slog.Info("Job files wiped", "job_id", jobID)
    return nil
}

// WipeAll clears the entire tmpfs on boot.
// Any file left from a previous crashed session is removed.
func WipeAll() error {
    entries, _ := os.ReadDir(tmpfsRoot)
    for _, e := range entries {
        os.RemoveAll(filepath.Join(tmpfsRoot, e.Name()))
    }
    slog.Info("Tmpfs wiped on boot")
    return nil
}
```

---

## 3.7 Phase 3 Acceptance Criteria

- [ ] `TestHashChainTamper`: Mutate one byte in any historical ledger event → `VerifyChain()` returns an error.
- [ ] `TestRecoveryPRINTING`: Simulate kill signal while state is `PRINTING`, reboot, verify job transitions to `FAILED` and credit is issued.
- [ ] `TestPDFBomb`: Upload a 500MB file. `cgroup` kills the LibreOffice process, `ErrConversionTimeout` or `ErrMemoryLimit` is returned, tmpfs is wiped.
- [ ] `TestInvalidTransition`: Attempt an invalid state transition (e.g., `COMPLETED -> PAID`). Returns typed error. Nothing written to ledger.
- [ ] `TestIPPProgress`: Mock IPP returns `job-media-sheets-completed=5`, `Progress()` returns `SheetsCompleted: 5`.
- [ ] `TestWipeOnBoot`: Create files in `/kiosk-tmp`, call `WipeAll()`, verify directory is empty.
