package sanitize

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyBranchAndTagRewriteGraphRejectsMissingBranchResult(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "change\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	scope := classifyRefScope(before)
	staging := filepath.Join(t.TempDir(), "staging")
	_, tags, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	_, err = verifyBranchAndTagRewriteGraph(src, staging, before, scope, nil, tags)
	if err == nil || !strings.Contains(err.Error(), "missing branch rewrite result") {
		t.Fatalf("expected missing branch result error, got %v", err)
	}
}

func TestVerifyBranchAndTagRewriteGraphRejectsMissingTagResult(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "tag", "v1")

	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	scope := classifyRefScope(before)
	staging := filepath.Join(t.TempDir(), "staging")
	branches, _, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	_, err = verifyBranchAndTagRewriteGraph(src, staging, before, scope, branches, nil)
	if err == nil || !strings.Contains(err.Error(), "missing tag rewrite result") {
		t.Fatalf("expected missing tag result error, got %v", err)
	}
}
