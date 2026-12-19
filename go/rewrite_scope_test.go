package sanitize

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAnalyzeRewriteScope(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	runGit(t, dir, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	r, err := AnalyzeRewriteScope(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.ReachableCommits != 2 {
		t.Fatalf("commits=%d", r.ReachableCommits)
	}
	if r.CandidateMessages != 1 {
		t.Fatalf("candidates=%d", r.CandidateMessages)
	}
	if r.RefScope.HasUnsupported {
		t.Fatalf("unexpected unsupported: %+v", r.RefScope)
	}
	if len(r.RefScope.Branches) != 1 {
		t.Fatalf("branches=%v", r.RefScope.Branches)
	}
}

func TestAnalyzeRewriteScopeReportsUnsupportedRefs(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	runGit(t, dir, "tag", "v1")
	r, err := AnalyzeRewriteScope(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !r.RefScope.HasUnsupported {
		t.Fatal("expected unsupported")
	}
	if len(r.RefScope.Tags) != 1 {
		t.Fatalf("tags=%v", r.RefScope.Tags)
	}
}

func TestAnalyzeRewriteScopeFailsOnRefDrift(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	runGit(t, dir, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "moved")
	// Mutate a ref during commit object batch read, between fingerprint snapshots.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = \"cat-file\" ] && [ ! -f %s ]; then : > %s; %s -C %s commit --allow-empty -m 'drift' >/dev/null 2>&1; break; fi; done\nexec %s \"$@\"\n",
		strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(dir), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = AnalyzeRewriteScope(dir)
	if err == nil || !strings.Contains(err.Error(), "ref snapshot changed during scope analysis") {
		t.Fatalf("expected ref drift error, got: %v", err)
	}
}
