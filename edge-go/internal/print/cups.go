package print

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// getJobAttributesTest is the ipptool request used to read the local CUPS
// job's state and mechanical sheet count.
const getJobAttributesTest = `{
  OPERATION Get-Job-Attributes
  GROUP operation-attributes-tag
  ATTR charset attributes-charset utf-8
  ATTR language attributes-natural-language en
  ATTR uri job-uri $uri
  ATTR name requesting-user-name root
  ATTR keyword requested-attributes job-state,job-state-reasons,job-media-sheets-completed
}
`

// CUPSPrinter implements Printer by wrapping the lp/lpstat CLI tools.
// The Pi MUST be configured with IPP Everywhere (driverless).
//
// Money-safety: SubmitHeld parks the job with `job-hold-until=indefinite`;
// Release resumes it (`lp -i <id> -H resume`).
//
// Progress reads job-state and job-media-sheets-completed from the local
// CUPS scheduler over IPP (the attributes T-BENCH validated on the M403dn).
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

// Progress reports job status and sheets physically completed.
//
// Primary path: IPP Get-Job-Attributes on the local CUPS job URI. IPP's
// job-state is unambiguous (completed vs canceled vs aborted) and
// job-media-sheets-completed is the mechanical sheet truth.
//
// The old lpstat pair (completed, then not-completed) raced at the instant a
// job finished: the job moved from active to finished between the two
// commands, so neither list contained it and a successfully printed job was
// reported as FAILED ("We're sorry…") — with paper already in the tray.
func (c *CUPSPrinter) Progress(ctx context.Context, handle JobHandle) (PrintProgress, error) {
	if p, ok := c.progressIPP(ctx, handle); ok {
		return p, nil
	}
	// Fallback for hosts without ipptool: fixed-order lpstat.
	return c.progressLPStat(ctx, handle), nil
}

func (c *CUPSPrinter) progressIPP(ctx context.Context, handle JobHandle) (PrintProgress, bool) {
	jobID := jobIDFromHandle(handle)
	if jobID == "" {
		return PrintProgress{}, false
	}
	f, err := os.CreateTemp("", "kiosk-jab-*.test")
	if err != nil {
		return PrintProgress{}, false
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.WriteString(getJobAttributesTest); err != nil {
		f.Close()
		return PrintProgress{}, false
	}
	f.Close()

	uri := "ipp://localhost:631/jobs/" + jobID
	out, err := exec.CommandContext(ctx, "ipptool", "-tv", uri, name).CombinedOutput()
	text := string(out)
	if errors.Is(err, exec.ErrNotFound) || strings.Contains(text, "executable file not found") {
		return PrintProgress{}, false // ipptool not installed
	}
	if !strings.Contains(text, "status-code =") {
		return PrintProgress{}, false // unexpected ipptool failure
	}
	return parseIPPJobAttrs(text)
}

// parseIPPJobAttrs maps the attributes printed by `ipptool -tv` to a
// PrintProgress. The bool is false when the output is not interpretable.
func parseIPPJobAttrs(text string) (PrintProgress, bool) {
	if strings.Contains(text, "status-code = client-error-not-found") {
		// CUPS purged its history or never accepted the job: after submit
		// this is treated as failed (refund path), never falsely completed.
		return PrintProgress{Status: StatusFailed, ErrorCode: "PRINT_STATUS_UNKNOWN"}, true
	}
	if !strings.Contains(text, "status-code = successful-ok") {
		return PrintProgress{}, false
	}

	sheets := 0
	if v := ippAttrValue(text, "job-media-sheets-completed (integer) = "); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			sheets = n
		}
	}

	switch ippAttrValue(text, "job-state (enum) = ") {
	case "completed":
		return PrintProgress{Status: StatusCompleted, SheetsCompleted: sheets}, true
	case "canceled":
		return PrintProgress{Status: StatusCancelled, SheetsCompleted: sheets}, true
	case "aborted":
		return PrintProgress{Status: StatusFailed, ErrorCode: "PRINT_ABORTED", SheetsCompleted: sheets}, true
	case "pending", "pending-held", "pending-stopped", "processing", "processing-stopped":
		return PrintProgress{Status: StatusPrinting, SheetsCompleted: sheets}, true
	default:
		return PrintProgress{}, false
	}
}

// ippAttrValue returns the trimmed value after key on the first matching line.
func ippAttrValue(text, key string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, key) {
			return strings.TrimSpace(strings.TrimPrefix(line, key))
		}
	}
	return ""
}

// progressLPStat is the fallback when ipptool is unavailable. Query
// not-completed FIRST: a job only moves forward (active → finished), so
// checking the active list before the finished list cannot miss a job that
// completes between the two commands.
func (c *CUPSPrinter) progressLPStat(ctx context.Context, handle JobHandle) PrintProgress {
	out, err := exec.CommandContext(ctx, "lpstat", "-W", "not-completed", "-o", c.printerName).Output()
	if err == nil && lpstatHasJob(string(out), handle) {
		return PrintProgress{Status: StatusPrinting}
	}
	out, err = exec.CommandContext(ctx, "lpstat", "-W", "completed", "-o", c.printerName).Output()
	if err == nil && lpstatHasJob(string(out), handle) {
		return PrintProgress{Status: StatusCompleted}
	}
	return PrintProgress{Status: StatusFailed, ErrorCode: "PRINT_STATUS_UNKNOWN"}
}

// lpstatHasJob matches the exact job id in the first column ("demo-1" must
// not match "demo-10").
func lpstatHasJob(out string, handle JobHandle) bool {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == string(handle) {
			return true
		}
	}
	return false
}

// jobIDFromHandle extracts the CUPS numeric job id from a request id like
// "demo-1" (printer-name-N) or a bare number.
func jobIDFromHandle(handle JobHandle) string {
	s := string(handle)
	if i := strings.LastIndex(s, "-"); i >= 0 {
		s = s[i+1:]
	}
	if s == "" {
		return ""
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return s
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
