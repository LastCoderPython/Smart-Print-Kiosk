// Package pipeline — page counting for pricing.
package pipeline

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// PageCounter counts the pages of a PDF file. Injectable so tests and the
// simulator never shell out (W2-4).
type PageCounter interface {
	CountPages(pdfPath string) (int, error)
}

// PDFInfoCounter is the production implementation: shells `pdfinfo`
// (poppler-utils, preinstalled on Raspberry Pi OS) and parses "Pages: N".
type PDFInfoCounter struct{}

// CountPages runs pdfinfo and extracts the page count.
func (PDFInfoCounter) CountPages(pdfPath string) (int, error) {
	out, err := exec.Command("pdfinfo", pdfPath).Output()
	if err != nil {
		return 0, fmt.Errorf("pdfinfo %s: %w", pdfPath, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "Pages:" {
			n, err := strconv.Atoi(fields[1])
			if err != nil || n < 1 {
				return 0, fmt.Errorf("pdfinfo: implausible page count %q", fields[1])
			}
			return n, nil
		}
	}
	return 0, fmt.Errorf("pdfinfo: no Pages line in output")
}
