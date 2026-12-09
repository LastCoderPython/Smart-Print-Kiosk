package print

import "context"

// PrintOptions configures a print submission.
type PrintOptions struct {
	Copies        int
	Duplex        bool
	ExpectedPages int // pages in the document (for progress reporting fallbacks)
}

// JobHandle identifies a job parked at the printer.
type JobHandle string

// JobStatus is the lifecycle of a vendor print job.
type JobStatus string

const (
	StatusHeld      JobStatus = "HELD"
	StatusPrinting  JobStatus = "PRINTING"
	StatusCompleted JobStatus = "COMPLETED"
	StatusFailed    JobStatus = "FAILED"
	StatusCancelled JobStatus = "CANCELLED"
)

// PrintProgress is the mechanical truth used for billing and refunds.
type PrintProgress struct {
	Status          JobStatus
	SheetsCompleted int // sheets physically ejected (job-media-sheets-completed)
	ErrorCode       string
}

// Printer is the hardware interface. Production: CUPS/IPP Everywhere.
// Dev: simulator.FakePrinter.
//
// Money-safety contract (W2-6): SubmitHeld parks a document at the printer
// WITHOUT printing; only Release lets paper move. The kiosk submits at
// PRICED and releases only on cryptographic payment confirmation.
type Printer interface {
	// SubmitHeld parks a PDF at the printer without starting the job.
	SubmitHeld(ctx context.Context, pdfPath string, opts PrintOptions) (JobHandle, error)

	// Release lets a held job start printing.
	Release(ctx context.Context, handle JobHandle) error

	// Progress reports sheets physically completed and current status.
	Progress(ctx context.Context, handle JobHandle) (PrintProgress, error)

	// Cancel removes a held or printing job.
	Cancel(ctx context.Context, handle JobHandle) error

	// IsOnline reports whether the printer is responding.
	IsOnline(ctx context.Context) (bool, error)
}
