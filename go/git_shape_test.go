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
