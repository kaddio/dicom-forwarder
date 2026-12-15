package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWaitingFilesCountsQueueAndRejected(t *testing.T) {
	dir := t.TempDir()
	for name, files := range map[string]int{"queue": 2, "rejected": 1, "tmp": 5} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < files; i++ {
			if err := os.WriteFile(filepath.Join(dir, name, string(rune('a'+i))), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := waitingFiles(dir); got != 3 {
		t.Fatalf("waitingFiles = %d, want 3", got)
	}
	if got := waitingFiles(filepath.Join(dir, "missing")); got != 0 {
		t.Fatalf("waitingFiles on a missing folder = %d, want 0", got)
	}
}
