package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Pipeline manages the secure document conversion process.
type Pipeline struct {
	tmpRoot string
}

func NewPipeline(tmpRoot string) *Pipeline {
	return &Pipeline{tmpRoot: tmpRoot}
}

// RawUploadPath is where the upload handler streams a file for a session.
func (p *Pipeline) RawUploadPath(sessionID string) string {
	return filepath.Join(p.tmpRoot, sessionID, "raw_upload")
}

// ConvertToPDF converts Office documents to PDF using LibreOffice headless.
// In production, this uses systemd-run to enforce cgroups memory limits (200MB)
// to prevent malicious bombs (e.g. billion laughs attack in docx) from OOMing the Pi.
func (p *Pipeline) ConvertToPDF(ctx context.Context, sessionID, inputFile string) (string, error) {
	jobDir := filepath.Join(p.tmpRoot, sessionID)

	// Fast path: if already PDF, just rename it
	magic := make([]byte, 4)
	f, err := os.Open(inputFile)
	if err == nil {
		f.Read(magic)
		f.Close()
		if string(magic) == "%PDF" {
			outputFile := filepath.Join(jobDir, "output.pdf")
			os.Rename(inputFile, outputFile)
			return outputFile, nil
		}
	}

	// It's an office doc. Convert it.
	slog.Info("Starting secure LibreOffice conversion", "session_id", sessionID)

	// Ensure conversion doesn't hang forever
	convertCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	// In a real Pi environment, we'd use systemd-run:
	// systemd-run --user --scope -p MemoryMax=200M libreoffice --headless ...
	// For cross-platform dev/simulator, we just call libreoffice/soffice.
	var cmd *exec.Cmd
	if isPiProdEnvironment() {
		cmd = exec.CommandContext(convertCtx, "systemd-run",
			"--user", "--scope", "-p", "MemoryMax=200M",
			"libreoffice", "--headless", "--convert-to", "pdf",
			"--outdir", jobDir, inputFile)
	} else {
		// Attempt to use 'soffice' or 'libreoffice' depending on OS
		cmd = exec.CommandContext(convertCtx, "soffice",
			"--headless", "--convert-to", "pdf",
			"--outdir", jobDir, inputFile)
	}

	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("conversion failed: %w (output: %s)", err, out)
	}

	// LibreOffice derives the output filename from the input filename.
	// Since our input file is named "raw_upload", output is "raw_upload.pdf".
	outputFile := filepath.Join(jobDir, "raw_upload.pdf")
	if _, err := os.Stat(outputFile); os.IsNotExist(err) {
		return "", fmt.Errorf("expected output file %s not found after conversion", outputFile)
	}

	return outputFile, nil
}

func isPiProdEnvironment() bool {
	// Simple heuristic: if we are running as root on arm64 linux, or if a specific env var is set.
	return os.Getenv("KIOSK_ENV") == "production"
}
