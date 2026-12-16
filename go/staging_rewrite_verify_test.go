package sanitize

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyStagingRewriteResultPasses(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main clean")
	runGit(t, src, "merge", "--no-ff", "-m", "merge clean", "side")

	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyStagingRewriteResult(src, staging, res); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnTamperedTip(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	// Tamper staging ref back to old tip.
	runGit(t, staging, "update-ref", "refs/heads/master", res.OldTip)
	err = verifyStagingRewriteResult(src, staging, res)
	if err == nil || !strings.Contains(err.Error(), "tip mismatch") {
		t.Fatalf("expected tip mismatch error, got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnRemainingAttribution(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	oldTip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	staging := filepath.Join(t.TempDir(), "staging")
	runGit(t, filepath.Dir(staging), "clone", "--quiet", "--no-hardlinks", "--", src, staging)

	// Tampered result claims no change but staging tip still has attribution.
	tampered := StagingRewriteResult{
		Branch:  "master",
		OldTip:  oldTip,
		NewTip:  oldTip,
		Entries: []RewriteMapEntry{{OldSHA: oldTip, NewSHA: oldTip, Changed: false}},
	}
	err := verifyStagingRewriteResult(src, staging, tampered)
	if err == nil || !strings.Contains(err.Error(), "attribution remains") {
		t.Fatalf("expected attribution remains error, got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnSourceTipMismatch(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	// Move source tip after staging rewrite result was produced.
	runGit(t, src, "commit", "--allow-empty", "-m", "later")
	err = verifyStagingRewriteResult(src, staging, res)
	if err == nil || !strings.Contains(err.Error(), "source branch \"master\" tip mismatch") {
		t.Fatalf("expected source tip mismatch error, got: %v", err)
	}
}
