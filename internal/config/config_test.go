package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultsAreValid(t *testing.T) {
	cfg := Defaults()
	if err := cfg.validate(); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
	if cfg.Topology != "combined" {
		t.Fatalf("default topology = %q", cfg.Topology)
	}
	if cfg.Encryption.Mode != "none" {
		t.Fatalf("default encryption = %q", cfg.Encryption.Mode)
	}
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	t.Setenv("SESSION_PROTECT_CONFIG", filepath.Join(t.TempDir(), "absent.toml"))
	cfg, err := Load()
	if err != nil {
		t.Fatalf("missing file should not error: %v", err)
	}
	if cfg.BackupRoot != Defaults().BackupRoot {
		t.Fatalf("expected default backup root, got %q", cfg.BackupRoot)
	}
}

func TestLoadOverlay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
backup_root = "~/backups"
topology = "per-target"

[encryption]
mode = "none"

[targets.codex]
enabled = false

[targets.claude]
include = ["projects/"]
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SESSION_PROTECT_CONFIG", path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	home, _ := os.UserHomeDir()
	if cfg.BackupRoot != filepath.Join(home, "backups") {
		t.Fatalf("backup root not expanded: %q", cfg.BackupRoot)
	}
	if cfg.Topology != "per-target" {
		t.Fatalf("topology = %q", cfg.Topology)
	}
	if cfg.Encryption.Mode != "none" {
		t.Fatalf("encryption = %q", cfg.Encryption.Mode)
	}

	resolved := cfg.ResolveTargets()
	if len(resolved) != 1 || resolved[0].Name != "claude" {
		t.Fatalf("expected only claude after disabling codex, got %+v", resolved)
	}
	if len(resolved[0].Include) != 1 || resolved[0].Include[0] != "projects/" {
		t.Fatalf("claude include override not applied: %+v", resolved[0].Include)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("topology = \"weird\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SESSION_PROTECT_CONFIG", path)
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid topology")
	}
}

func TestRepoFor(t *testing.T) {
	cfg := Defaults()
	cfg.BackupRoot = "/data"

	repo, prefix := cfg.RepoFor("claude")
	if repo != filepath.Join("/data", "all") || prefix != "claude" {
		t.Fatalf("combined: repo=%q prefix=%q", repo, prefix)
	}

	cfg.Topology = "per-target"
	repo, prefix = cfg.RepoFor("claude")
	if repo != filepath.Join("/data", "claude") || prefix != "" {
		t.Fatalf("per-target: repo=%q prefix=%q", repo, prefix)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]string{
		"topology = \"weird\"\n":           "topology",
		"[encryption]\nmode = \"rot13\"\n": "encryption.mode",
		"[schedule]\ntime = \"25:99\"\n":   "schedule.time",
		"[assist]\nbackend = \"skynet\"\n": "assist.backend",
	}
	for content, wantErr := range cases {
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SESSION_PROTECT_CONFIG", path)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("config %q: err = %v, want mention of %s", content, err, wantErr)
		}
	}
}

func TestExpandHome(t *testing.T) {
	home, _ := os.UserHomeDir()
	if got := expandHome("~/x"); got != filepath.Join(home, "x") {
		t.Fatalf("expandHome = %s", got)
	}
	if got := expandHome("/abs/path"); got != "/abs/path" {
		t.Fatal("absolute paths must pass through")
	}
}

func TestEffectiveKeep(t *testing.T) {
	cfg := Defaults()
	if got := cfg.EffectiveKeep(); got != "all" {
		t.Fatalf("unencrypted default keep = %q, want all", got)
	}
	cfg.Encryption.Mode = "git-crypt"
	if got := cfg.EffectiveKeep(); got != "policy" {
		t.Fatalf("git-crypt default keep = %q, want policy", got)
	}
	cfg.Retention.Keep = "all"
	if got := cfg.EffectiveKeep(); got != "all" {
		t.Fatalf("explicit keep = %q, want all", got)
	}
	if d := Defaults().Retention; d.Daily != 7 || d.Weekly != 4 || d.Monthly != 6 {
		t.Fatalf("default retention counts = %+v", d)
	}
	cfg.Retention.Keep = "forever"
	if cfg.validate() == nil {
		t.Fatal("an unknown retention.keep must be rejected")
	}
}

func TestRemoteValidation(t *testing.T) {
	cases := []struct {
		name    string
		toml    string
		wantErr bool
	}{
		{"combined remote", "[remote]\nurl = \"nas-01:backups/all.git\"\n", false},
		{"per-target needs placeholder", "topology = \"per-target\"\n[remote]\nurl = \"nas-01:backups/x.git\"\n", true},
		{"per-target with placeholder", "topology = \"per-target\"\n[remote]\nurl = \"nas-01:backups/{repo}.git\"\n", false},
		{"retention rewrites history", "[retention]\nkeep = \"policy\"\n[remote]\nurl = \"nas-01:b.git\"\n", true},
		{"git-crypt defaults to policy", "[encryption]\nmode = \"git-crypt\"\n[remote]\nurl = \"nas-01:b.git\"\n", true},
		{"git-crypt keeping everything", "[encryption]\nmode = \"git-crypt\"\n[retention]\nkeep = \"all\"\n[remote]\nurl = \"nas-01:b.git\"\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(c.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SESSION_PROTECT_CONFIG", path)
			_, err := Load()
			if (err != nil) != c.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, c.wantErr)
			}
		})
	}
}

func TestRemoteURLFor(t *testing.T) {
	remote := Remote{URL: "ssh://git@git.example:2222/me/sp-{repo}.git"}
	if got := remote.URLFor("/root/claude"); got != "ssh://git@git.example:2222/me/sp-claude.git" {
		t.Fatalf("URLFor = %q", got)
	}
	if got := (Remote{}).URLFor("/root/all"); got != "" {
		t.Fatalf("URLFor without a remote = %q, want empty", got)
	}
}
