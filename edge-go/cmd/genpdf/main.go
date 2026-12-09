// genpdf writes a minimal valid N-page blank PDF — used by the E2E flow so
// pdfinfo reports a real page count for pricing.
//
//	go run ./cmd/genpdf -pages 3 -o test.pdf
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

func main() {
	pages := flag.Int("pages", 3, "number of blank pages")
	out := flag.String("o", "test.pdf", "output path")
	flag.Parse()

	var objs []string
	objs = append(objs, "<</Type/Catalog/Pages 2 0 R>>")
	kids := make([]string, *pages)
	for i := range kids {
		kids[i] = fmt.Sprintf("%d 0 R", 3+i)
	}
	objs = append(objs, fmt.Sprintf("<</Type/Pages/Kids[%s]/Count %d>>", strings.Join(kids, " "), *pages))
	for i := 0; i < *pages; i++ {
		objs = append(objs, "<</Type/Page/Parent 2 0 R/MediaBox[0 0 612 792]/Resources<<>>>>")
	}

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj%s endobj\n", i+1, o)
	}
	xrefStart := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objs)+1)
	b.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xrefStart)

	if err := os.WriteFile(*out, []byte(b.String()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s (%d pages, %d bytes)\n", *out, *pages, b.Len())
}
