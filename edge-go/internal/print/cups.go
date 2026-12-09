package print

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// CUPSPrinter implements Printer by wrapping the lp/lpstat CLI tools.
// The Pi MUST be configured with IPP Everywhere (driverless).
//
// Money-safety: SubmitHeld parks the job with `job-hold-until=indefinite`;
// Release resumes it (`lp -i <id> -H resume`).
//
// NOTE (T-BENCH): mechanical sheet counts (`job-media-sheets-completed`)
// require IPP attribute access, validated on real hardware. Until then,
// Progress reports sheets only when a job completes (ExpectedPages × Copies,
// best-effort). The FakePrinter provides true per-sheet progress for the
// simulator; the CUPS path is bench-gated.
type CUPSPrinter struct {
	printerName string
}

// NewCUPSPrinter creates a CUPS-backed printer. Empty name = system default.
func NewCUPSPrinter(printerName string) *CUPSPrinter {
	if printerName == "" {
		printerName = "_default"
	}
	return &CUPSPrinter{printerName: printerName}
}

// SubmitHeld parks a job at the printer without printing it.
func (c *CUPSPrinter) SubmitHeld(ctx context.Context, pdfPath string, opts PrintOptions) (JobHandle, error) {
	args := []string{}
	if c.printerName != "_default" {
		args = append(args, "-d", c.printerName)
	}
	args = append(args,
		"-n", strconv.Itoa(max(1, opts.Copies)),
		"-o", sides(opts.Duplex),
		"-o", "job-hold-until=indefinite", // park until payment
		pdfPath,
	)

	out, err := exec.CommandContext(ctx, "lp", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("lp (held) failed: %w (output: %s)", err, out)
	}
	vendorID := parseRequestID(string(out))
	if vendorID == "" {
		return "", fmt.Errorf("could not parse job id from lp output: %s", out)
	}
	return JobHandle(vendorID), nil
}

// Release lets a held job start printing.
func (c *CUPSPrinter) Release(ctx context.Context, handle JobHandle) error {
	out, err := exec.CommandContext(ctx, "lp", "-i", string(handle), "-H", "resume").CombinedOutput()
	if err != nil {
		return fmt.Errorf("lp release %s failed: %w (output: %s)", handle, err, out)
	}
	return nil
}

// Progress reports job status. Sheet counts are best-effort until T-BENCH
// validates IPP attributes on real hardware.
func (c *CUPSPrinter) Progress(ctx context.Context, handle JobHandle) (PrintProgress, error) {
	// Completed?
	out, err := exec.CommandContext(ctx, "lpstat", "-W", "completed", "-o", c.printerName).Output()
	if err == nil && strings.Contains(string(out), string(handle)) {
		return PrintProgress{Status: StatusCompleted}, nil
	}

	// Still queued/printing?
	out, err = exec.CommandContext(ctx, "lpstat", "-W", "not-completed", "-o", c.printerName).Output()
	if err == nil && strings.Contains(string(out), string(handle)) {
		return PrintProgress{Status: StatusPrinting}, nil
	}

	// Neither list knows it: CUPS purged a finished job (cupsd history) or
	// it failed. Treat unknown-after-submitted as failed — safe for money
	// (refund path), never falsely completed.
	return PrintProgress{Status: StatusFailed, ErrorCode: "PRINT_STATUS_UNKNOWN"}, nil
}

// Cancel removes a held or printing job.
func (c *CUPSPrinter) Cancel(ctx context.Context, handle JobHandle) error {
	out, err := exec.CommandContext(ctx, "cancel", "-a", string(handle)).CombinedOutput()
	if err != nil {
		// Job may already be gone (completed/purged) — not an error.
		if strings.Contains(strings.ToLower(string(out)), "unknown") {
			return nil
		}
		return fmt.Errorf("cancel %s failed: %w (output: %s)", handle, err, out)
	}
	return nil
}

// IsOnline reports whether CUPS has the destination accepting jobs.
func (c *CUPSPrinter) IsOnline(ctx context.Context) (bool, error) {
	out, err := exec.CommandContext(ctx, "lpstat", "-p", c.printerName).Output()
	if err != nil {
		return false, nil // printer not configured/reachable
	}
	return !strings.Contains(string(out), "not accepting"), nil
}

// parseRequestID extracts the job id from "request id is PRINTER-123 (1 file(s))".
func parseRequestID(out string) string {
	parts := strings.Fields(out)
	// "request id is <printer>-<id> (n file(s))"
	for i, p := range parts {
		if p == "is" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

func sides(duplex bool) string {
	if duplex {
		return "sides=two-sided-long-edge"
	}
	return "sides=one-sided"
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
