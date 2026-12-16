package sanitize

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyStagingRewriteToSourceBranchesAppliesAtomically(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyStagingRewriteToSourceBranches(src, staging, results, before); err != nil {
		t.Fatal(err)
	}
	for _, res := range results {
		got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/"+res.Branch))
		if got != res.NewTip {
			t.Fatalf("branch %s=%s want %s", res.Branch, got, res.NewTip)
		}
	}
	// idempotent-ish: no-op when already applied? no, old tip changed so snapshot would mismatch.
}

func TestApplyStagingRewriteToSourceBranchesFailsOnStaleSnapshot(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Move source after snapshot.
	runGit(t, src, "commit", "--allow-empty", "-m", "later")
	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil || !strings.Contains(err.Error(), "snapshot mismatch") {
		t.Fatalf("expected snapshot mismatch, got: %v", err)
	}
}

func TestApplyStagingRewriteToSourceBranchesFailsOnTamperedStaging(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Tamper staging tip.
	runGit(t, staging, "update-ref", "refs/heads/master", results[0].OldTip)
	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	// Source must be unchanged.
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != results[0].OldTip {
		t.Fatalf("source changed on failure: %s", got)
	}
}
