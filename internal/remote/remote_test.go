package remote

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordKeepsLastSuccessAcrossFailures(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := Load(repo); ok {
		t.Fatal("record before any push")
	}
	Record(repo, "nas-01:all.git", "abc123", nil)
	first, _ := Load(repo)
	Record(repo, "nas-01:all.git", "def456", errors.New("unreachable"))
	state, ok := Load(repo)
	if !ok || state.LastError != "unreachable" || state.Head != "abc123" || !state.LastSuccess.Equal(first.LastSuccess) {
		t.Fatalf("after a failure: %+v", state)
	}
	Record(repo, "elsewhere:all.git", "def456", errors.New("unreachable"))
	if state, _ := Load(repo); !state.LastSuccess.IsZero() {
		t.Fatalf("a new remote inherited the old one's success: %+v", state)
	}
}
