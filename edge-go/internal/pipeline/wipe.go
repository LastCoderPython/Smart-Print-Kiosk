package pipeline

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// WipeSession completely removes all temporary files associated with a session.
// This is critical for privacy. Files only ever exist in tmpfs (RAM),
// and this removes them from RAM.
func (p *Pipeline) WipeSession(sessionID string) error {
	jobDir := filepath.Join(p.tmpRoot, sessionID)

	err := os.RemoveAll(jobDir)
	if err != nil {
		slog.Error("Failed to wipe session from tmpfs", "session_id", sessionID, "error", err)
		return err
	}

	slog.Info("Session wiped successfully", "session_id", sessionID)
	return nil
}

// WipeAll removes EVERYTHING under the tmpfs root and recreates it empty.
// Called at boot: anything left over from a crash or power-cut is stale by
// definition (jobs cannot survive a reboot) and must not linger in RAM.
// Returns the number of entries (sessions/files) removed.
func (p *Pipeline) WipeAll() (int, error) {
	entries, err := os.ReadDir(p.tmpRoot)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(p.tmpRoot, 0o700); err != nil {
			return 0, fmt.Errorf("wipe: mkdir tmpfs root: %w", err)
		}
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("wipe: read tmpfs root: %w", err)
	}

	if err := os.RemoveAll(p.tmpRoot); err != nil {
		return len(entries), fmt.Errorf("wipe: remove tmpfs root: %w", err)
	}
	if err := os.MkdirAll(p.tmpRoot, 0o700); err != nil {
		return len(entries), fmt.Errorf("wipe: recreate tmpfs root: %w", err)
	}

	slog.Info("tmpfs wiped for boot privacy", "removed_entries", len(entries))
	return len(entries), nil
}
