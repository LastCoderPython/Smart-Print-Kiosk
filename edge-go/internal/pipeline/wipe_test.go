package pipeline

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWipeAllRemovesEverythingAndRecreatesRoot(t *testing.T) {
	tmp, _ := os.MkdirTemp("", "kiosk-wipe-*")
	defer os.RemoveAll(tmp)
	root := filepath.Join(tmp, "kiosk-tmp")

	p := NewPipeline(root)

	// Simulate stale crash leftovers
	for _, d := range []string{"session-1", "session-2", "session-3"} {
		dir := filepath.Join(root, d)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "raw_upload"), []byte("stale"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	n, err := p.WipeAll()
	if err != nil {
		t.Fatalf("WipeAll: %v", err)
	}
	if n != 3 {
		t.Errorf("removed %d entries, want 3", n)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("root must exist after wipe: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("root not empty after wipe: %v", entries)
	}
}

func TestWipeAllOnMissingRoot(t *testing.T) {
	tmp, _ := os.MkdirTemp("", "kiosk-wipe-*")
	defer os.RemoveAll(tmp)
	root := filepath.Join(tmp, "does-not-exist")

	p := NewPipeline(root)
	n, err := p.WipeAll()
	if err != nil {
		t.Fatalf("WipeAll on missing root: %v", err)
	}
	if n != 0 {
		t.Errorf("removed %d, want 0", n)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("root should be created: %v", err)
	}
}

func TestWipeSession(t *testing.T) {
	tmp, _ := os.MkdirTemp("", "kiosk-wipe-*")
	defer os.RemoveAll(tmp)
	root := filepath.Join(tmp, "kiosk-tmp")
	p := NewPipeline(root)

	dir := filepath.Join(root, "session-1")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "raw_upload"), []byte("x"), 0o600)

	if err := p.WipeSession("session-1"); err != nil {
		t.Fatalf("WipeSession: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("session dir still exists after wipe")
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("tmpfs root must survive session wipes: %v", err)
	}
}
