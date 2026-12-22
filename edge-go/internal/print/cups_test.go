package print

import "testing"

func TestParseIPPJobAttrsCompletedWithSheets(t *testing.T) {
	text := `    /tmp/kiosk-jab [PASS]
        status-code = successful-ok (successful-ok)
        job-state (enum) = completed
        job-state-reasons (keyword) = job-completed-successfully
        job-media-sheets-completed (integer) = 2
`
	p, ok := parseIPPJobAttrs(text)
	if !ok {
		t.Fatal("expected parse to succeed")
	}
	if p.Status != StatusCompleted || p.SheetsCompleted != 2 {
		t.Fatalf("got %+v, want COMPLETED with 2 sheets", p)
	}
}

func TestParseIPPJobAttrsStates(t *testing.T) {
	cases := []struct {
		name   string
		state  string
		status JobStatus
	}{
		{"processing", "processing", StatusPrinting},
		{"pending", "pending", StatusPrinting},
		{"canceled", "canceled", StatusCancelled},
		{"aborted", "aborted", StatusFailed},
	}
	for _, tc := range cases {
		text := "status-code = successful-ok (successful-ok)\njob-state (enum) = " + tc.state + "\n"
		p, ok := parseIPPJobAttrs(text)
		if !ok {
			t.Fatalf("%s: parse failed", tc.name)
		}
		if p.Status != tc.status {
			t.Fatalf("%s: status = %s, want %s", tc.name, p.Status, tc.status)
		}
	}
}

func TestParseIPPJobAttrsNotFound(t *testing.T) {
	text := "status-code = client-error-not-found (Job #99 does not exist.)\n"
	p, ok := parseIPPJobAttrs(text)
	if !ok || p.Status != StatusFailed || p.ErrorCode != "PRINT_STATUS_UNKNOWN" {
		t.Fatalf("got %+v ok=%v, want FAILED/PRINT_STATUS_UNKNOWN", p, ok)
	}
}

func TestJobIDFromHandle(t *testing.T) {
	cases := map[JobHandle]string{
		"demo-1":  "1",
		"demo-42": "42",
		"12":      "12",
		"bad":     "",
		"":        "",
	}
	for h, want := range cases {
		if got := jobIDFromHandle(h); got != want {
			t.Fatalf("jobIDFromHandle(%q) = %q, want %q", h, got, want)
		}
	}
}

func TestLPStatExactJobMatch(t *testing.T) {
	out := "demo-10                 root              1024   Tue Dec 22 04:28:21 2026\n"
	if lpstatHasJob(out, "demo-1") {
		t.Fatal("demo-1 must not match demo-10")
	}
	if !lpstatHasJob(out, "demo-10") {
		t.Fatal("demo-10 should match")
	}
}
