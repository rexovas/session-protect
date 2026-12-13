package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func commitFile(t *testing.T, repo string, name string, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Commit(repo, "snapshot", ""); err != nil {
		t.Fatal(err)
	}
}

func bareRemote(t *testing.T) string {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "backup.git")
	if out, err := exec.Command("git", "init", "--bare", "--quiet", remote).CombinedOutput(); err != nil {
		t.Fatalf("init bare: %v: %s", err, out)
	}
	return remote
}

func TestPushDeliversEveryCommit(t *testing.T) {
	gitEnv(t)
	repo := filepath.Join(t.TempDir(), "all")
	if err := Ensure(repo); err != nil {
		t.Fatal(err)
	}
	commitFile(t, repo, "s.jsonl", "one\n")
	commitFile(t, repo, "s.jsonl", "one\ntwo\n")
	remote := bareRemote(t)

	if err := Push(repo, remote); err != nil {
		t.Fatalf("first push: %v", err)
	}
	commitFile(t, repo, "s.jsonl", "one\ntwo\nthree\n")
	if err := Push(repo, remote); err != nil {
		t.Fatalf("second push: %v", err)
	}
	if err := Push(repo, remote); err != nil {
		t.Fatalf("push with nothing new: %v", err)
	}

	count, err := exec.Command("git", "-C", remote, "rev-list", "--count", "--all").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(count)) != "3" {
		t.Fatalf("remote has %s commits, want all 3", strings.TrimSpace(string(count)))
	}
}

// The remote may only gain history: a local history that no longer
// contains the remote's (rewritten, or another machine's repo) is refused,
// never forced over it.
func TestPushNeverOverwritesDivergedRemote(t *testing.T) {
	gitEnv(t)
	remote := bareRemote(t)
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")
	for _, repo := range []string{first, second} {
		if err := Ensure(repo); err != nil {
			t.Fatal(err)
		}
		// Both repos must push the same branch name.
		if err := run(repo, "symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
			t.Fatal(err)
		}
	}
	commitFile(t, first, "a.jsonl", "first machine\n")
	commitFile(t, second, "b.jsonl", "second machine\n")
	if err := Push(first, remote); err != nil {
		t.Fatal(err)
	}
	err := Push(second, remote)
	if err == nil || !strings.Contains(err.Error(), "diverged") {
		t.Fatalf("push over diverged remote: got %v, want a divergence refusal", err)
	}
	head, _ := exec.Command("git", "-C", remote, "rev-parse", "main").Output()
	if strings.TrimSpace(string(head)) != strings.TrimSpace(mustOutput(t, first, "rev-parse", "HEAD")) {
		t.Fatal("remote's history was replaced")
	}
}

func TestPushReportsUnreachableRemote(t *testing.T) {
	gitEnv(t)
	repo := filepath.Join(t.TempDir(), "all")
	if err := Ensure(repo); err != nil {
		t.Fatal(err)
	}
	commitFile(t, repo, "s.jsonl", "one\n")
	if err := Push(repo, filepath.Join(t.TempDir(), "missing.git")); err == nil {
		t.Fatal("expected an error pushing to a remote that does not exist")
	}
}

func TestRepackLeavesSmallReposAlone(t *testing.T) {
	gitEnv(t)
	repo := filepath.Join(t.TempDir(), "all")
	if err := Ensure(repo); err != nil {
		t.Fatal(err)
	}
	commitFile(t, repo, "s.jsonl", "one\n")
	loose, err := LooseBytes(repo)
	if err != nil {
		t.Fatal(err)
	}
	if loose <= 0 {
		t.Fatalf("loose bytes = %d after a commit, want > 0", loose)
	}
	packed, err := Repack(repo)
	if err != nil || packed {
		t.Fatalf("Repack on a tiny repo = %v, %v; want no repack", packed, err)
	}
}

func mustOutput(t *testing.T, repo string, args ...string) string {
	t.Helper()
	out, err := output(repo, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
