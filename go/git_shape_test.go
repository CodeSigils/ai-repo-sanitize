package sanitize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsLinkedWorktreeFailsClosedOnQueryError(t *testing.T) {
	_, err := isLinkedWorktree(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "cannot determine git dir") {
		t.Fatalf("expected fail-closed error, got: %v", err)
	}
}

func TestRequireCompleteHistoryFailsClosedOnUnknownDepth(t *testing.T) {
	for _, tc := range []struct{ name, script, want string }{
		{"query failure", "#!/bin/sh\nexit 1\n", "check repository depth"},
		{"unexpected response", "#!/bin/sh\nprintf 'unknown\\n'\n", "cannot determine whether repository is shallow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(tc.script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			if err := requireCompleteHistory(t.TempDir()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q refusal, got %v", tc.want, err)
			}
		})
	}
}

func TestHasObjectAlternatesFailsClosedOnQueryError(t *testing.T) {
	_, err := hasObjectAlternates(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "cannot determine alternates path") {
		t.Fatalf("expected fail-closed error, got: %v", err)
	}
}

func TestHasPartialCloneFailsClosedOnQueryError(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	cfg := filepath.Join(dir, ".git", "config")
	if err := os.Chmod(cfg, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfg, 0o644) })
	_, err := hasPartialClone(dir)
	if err == nil || !strings.Contains(err.Error(), "cannot determine partial-clone configuration") {
		t.Fatalf("expected fail-closed error, got: %v", err)
	}
}

func TestRequireRepoFailsClosedOnPartialCloneQueryError(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	cfg := filepath.Join(dir, ".git", "config")
	if err := os.Chmod(cfg, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cfg, 0o644) })
	err := requireRepo(dir)
	// Config is unreadable: requireRepo must fail closed (either early repo-shape
	// query or partial-clone query). It must not accept the repo.
	if err == nil {
		t.Fatal("expected fail-closed error, got nil")
	}
}
