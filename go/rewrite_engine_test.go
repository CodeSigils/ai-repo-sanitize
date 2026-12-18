package sanitize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyBranchAndLightweightTagRewriteToSource(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "-b", "main")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")

	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "a.txt")
	runGit(t, src, "commit", "-q", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "root-tag")

	if err := os.WriteFile(filepath.Join(src, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "b.txt")
	runGit(t, src, "commit", "-q", "-m", "feat\n\nCo-authored-by: Codex <codex@example.com>")
	oldTip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "v1")

	staging := filepath.Join(t.TempDir(), "staging")
	res, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(res.Branches) != 1 || len(res.Tags) != 2 {
		t.Fatalf("unexpected result counts: branches=%d tags=%d", len(res.Branches), len(res.Tags))
	}

	newTip := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/main"))
	if newTip == oldTip {
		t.Fatalf("expected rewritten branch tip")
	}
	msg := runGit(t, src, "log", "-1", "--format=%B", "refs/heads/main")
	if strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("attribution remained in branch tip: %q", msg)
	}
	rootAfter := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/main^"))
	if rootAfter != root {
		t.Fatalf("unchanged root rewritten: got %s want %s", rootAfter, root)
	}

	tagV1 := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/tags/v1^{commit}"))
	if tagV1 != newTip {
		t.Fatalf("v1 tag not remapped: got %s want %s", tagV1, newTip)
	}
	tagRoot := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/tags/root-tag^{commit}"))
	if tagRoot != root {
		t.Fatalf("root tag changed: got %s want %s", tagRoot, root)
	}

	// source refs remain only expected set
	refs := runGit(t, src, "for-each-ref", "--format=%(refname)")
	for _, line := range strings.Split(strings.TrimSpace(refs), "\n") {
		switch strings.TrimSpace(line) {
		case "refs/heads/main", "refs/tags/root-tag", "refs/tags/v1":
		default:
			t.Fatalf("unexpected ref: %q", line)
		}
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceFailsOnDirtyWorktree(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "-b", "main")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "a.txt")
	runGit(t, src, "commit", "-q", "-m", "root")
	if err := os.WriteFile(filepath.Join(src, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	_, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil {
		t.Fatal("expected dirty worktree error")
	}
	low := strings.ToLower(err.Error())
	if !strings.Contains(low, "working tree") && !strings.Contains(low, "clean") && !strings.Contains(low, "untracked") && !strings.Contains(low, "changes") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceFailsOnAnnotatedTag(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "-b", "main")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "root")
	runGit(t, src, "tag", "-a", "-m", "annotated", "v1")

	staging := filepath.Join(t.TempDir(), "staging")
	_, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil {
		t.Fatal("expected annotated tag refusal")
	}
	if !strings.Contains(err.Error(), "only lightweight commit tags supported") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceFailsOnRemoteRef(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "-b", "main")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "root")
	head := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "update-ref", "refs/remotes/origin/main", head)

	staging := filepath.Join(t.TempDir(), "staging")
	_, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil {
		t.Fatal("expected remote ref refusal")
	}
	if !strings.Contains(err.Error(), "unsupported ref scope") {
		t.Fatalf("unexpected error: %v", err)
	}
}
