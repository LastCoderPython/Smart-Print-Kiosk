// Package contracts defines the shared types used across the edge and cloud.
// All money values are expressed as integer Paise (₹1 = 100 Paise).
// NEVER use float64 for money.
package contracts

import "time"

// Paise is the canonical money type. All amounts are stored and transmitted as paise.
// ₹10.00 = Paise(1000). Never use float64 for any monetary calculation.
type Paise int64

// JobState represents the state of a print job on the edge device.
type JobState string

const (
	JobCreated         JobState = "CREATED"
	JobUploaded        JobState = "UPLOADED"
	JobPriced          JobState = "PRICED"
	JobAwaitingPayment JobState = "AWAITING_PAYMENT"
	JobPaid            JobState = "PAID"
	JobReleased        JobState = "RELEASED"
	JobPrinting        JobState = "PRINTING"
	JobCompleted       JobState = "COMPLETED"
	JobExpired         JobState = "EXPIRED"
	JobCancelled       JobState = "CANCELLED"
	JobFailed          JobState = "FAILED"
	JobLateCredit      JobState = "LATE_CREDIT"
	JobRefunded        JobState = "REFUNDED"

	// Aliases for statemachine compatibility
	StatePending   = JobCreated
	StatePaid      = JobPaid
	StatePrinting  = JobPrinting
	StateCompleted = JobCompleted
	StateFailed    = JobFailed
	StateCancelled = JobCancelled
	StateRefunded  = JobRefunded
)

// IsTerminal returns true if the job state requires no further processing.
// NOTE: EXPIRED is NOT terminal — a late payment can still move it to
// LATE_CREDIT (property P6). LATE_CREDIT is NOT terminal either — it still
// awaits a refund (→ REFUNDED).
func (s JobState) IsTerminal() bool {
	switch s {
	case JobCompleted, JobCancelled, JobFailed, JobRefunded:
		return true
	}
	return false
}

// LedgerEventType identifies each event appended to the immutable ledger.
type LedgerEventType string

const (
	EvtJobCreated       LedgerEventType = "JOB_CREATED"
	EvtJobUploaded      LedgerEventType = "JOB_UPLOADED"
	EvtJobPriced        LedgerEventType = "JOB_PRICED"
	EvtIntentRequested  LedgerEventType = "INTENT_REQUESTED"
	EvtIntentCreated    LedgerEventType = "INTENT_CREATED"
	EvtEvidenceReceived LedgerEventType = "EVIDENCE_RECEIVED"
	EvtPaymentAccepted  LedgerEventType = "PAYMENT_ACCEPTED"
	EvtJobReleased      LedgerEventType = "JOB_RELEASED"
	EvtPagePrinted      LedgerEventType = "PAGE_PRINTED"
	EvtJobCompleted     LedgerEventType = "JOB_COMPLETED"
	EvtJobFailed        LedgerEventType = "JOB_FAILED"
	EvtCreditIssued     LedgerEventType = "CREDIT_ISSUED"
	EvtCreditUsed       LedgerEventType = "CREDIT_USED"
	EvtJobExpired       LedgerEventType = "JOB_EXPIRED"
	EvtLateCreditStored LedgerEventType = "LATE_CREDIT_STORED"
	EvtAdminApproved    LedgerEventType = "ADMIN_APPROVED"
	EvtConfigApplied    LedgerEventType = "CONFIG_APPLIED"

	// Canonical constants for events previously referenced via aliases.
	EvtJobCancelled LedgerEventType = "JOB_CANCELLED"
	EvtPrintStarted LedgerEventType = "PRINT_STARTED"
	EvtRefundIssued LedgerEventType = "REFUND_ISSUED"

	// Aliases for statemachine compatibility
	EventJobCreated       = EvtJobCreated
	EventPaymentConfirmed = EvtPaymentAccepted
	EventJobCancelled     = EvtJobCancelled
	EventPrintStarted     = EvtPrintStarted
	EventRefundIssued     = EvtRefundIssued
	EventPrintSuccess     = EvtJobCompleted
	EventPrintFailed      = EvtJobFailed
)

// Envelope is the signed wrapper for all MQTT and inter-service messages.
// The Sig field is an Ed25519 signature over canonical JSON of all other fields.
type Envelope struct {
	V     int         `json:"v"`     // Schema version, currently 1
	ID    string      `json:"id"`    // UUIDv7
	Seq   int64       `json:"seq"`   // Monotonically increasing per-kiosk
	TS    time.Time   `json:"ts"`    // Created at (UTC)
	Exp   time.Time   `json:"exp"`   // Expires at (UTC)
	Kiosk string      `json:"kiosk"` // Kiosk ID (e.g. K001)
	Type  string      `json:"type"`  // Message type
	Body  interface{} `json:"body"`  // Payload (type-dependent)
	Sig   string      `json:"sig"`   // Ed25519 base64 signature
}

// PaymentConfirmedBody is the body of a "payment.confirmed" MQTT message.
type PaymentConfirmedBody struct {
	AmountPaise Paise  `json:"amount_paise"`
	JobRef      string `json:"job_ref"`
	UTR         string `json:"utr"`
	Provider    string `json:"provider"`
}

// ErrorCode is a stable, namespaced error identifier used in logs and API responses.
type ErrorCode string

const (
	ErrPaySigInvalid     ErrorCode = "PAY_SIG_INVALID"
	ErrPayDuplicate      ErrorCode = "PAY_DUPLICATE"
	ErrPayAmountMismatch ErrorCode = "PAY_AMOUNT_MISMATCH"
	ErrPrintJam          ErrorCode = "PRINT_JAM"
	ErrPrintPaperOut     ErrorCode = "PRINT_PAPER_OUT"
	ErrPrintOffline      ErrorCode = "PRINT_OFFLINE"
	ErrLinkDown          ErrorCode = "LINK_DOWN"
	ErrDocUnsupported    ErrorCode = "DOC_UNSUPPORTED"
	ErrDocTooLarge       ErrorCode = "DOC_TOO_LARGE"
	ErrDocConvertTimeout ErrorCode = "DOC_CONVERT_TIMEOUT"
	ErrDocEncrypted      ErrorCode = "DOC_ENCRYPTED"
	ErrDocMalformed      ErrorCode = "DOC_MALFORMED"
	ErrMsgExpired        ErrorCode = "MSG_EXPIRED"
	ErrMsgReplay         ErrorCode = "MSG_REPLAY"
	ErrMsgMalformed      ErrorCode = "MSG_MALFORMED"
	ErrDevUnidentified   ErrorCode = "DEV_UNIDENTIFIED"
	ErrLedgerTampered    ErrorCode = "LEDGER_TAMPERED"
	ErrPayUnknown        ErrorCode = "PAY_UNKNOWN"
	ErrJobNotFound       ErrorCode = "JOB_NOT_FOUND"
	ErrSigInvalid        ErrorCode = "SIG_INVALID"
)
