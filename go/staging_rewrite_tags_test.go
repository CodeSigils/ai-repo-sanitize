package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteBranchesAndLightweightCommitTagsRemapsCommitTag(t *testing.T) {
	src := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("git", "init", "-q")
	run("git", "config", "user.name", "T")
	run("git", "config", "user.email", "t@example.com")
	run("git", "config", "commit.gpgsign", "false")
	run("git", "config", "tag.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", "a.txt")
	run("git", "commit", "-q", "-m", "chore: add file\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	run("git", "tag", "v1")
	oldHead := run("git", "rev-parse", "HEAD")
	oldTag := run("git", "rev-parse", "refs/tags/v1")
	if oldHead != oldTag {
		t.Fatalf("expected lightweight tag to point at HEAD")
	}

	staging := filepath.Join(t.TempDir(), "staging")
	branchRes, tagRes, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(branchRes) != 1 {
		t.Fatalf("branch results=%d", len(branchRes))
	}
	if len(tagRes) != 1 {
		t.Fatalf("tag results=%d", len(tagRes))
	}
	if tagRes[0].Tag != "refs/tags/v1" {
		t.Fatalf("tag=%s", tagRes[0].Tag)
	}
	if tagRes[0].OldOID != oldHead {
		t.Fatalf("old tag oid=%s want %s", tagRes[0].OldOID, oldHead)
	}
	if tagRes[0].NewOID == oldHead {
		t.Fatalf("expected rewritten tag target")
	}
	if tagRes[0].NewOID != branchRes[0].NewTip {
		t.Fatalf("tag new oid %s != branch new tip %s", tagRes[0].NewOID, branchRes[0].NewTip)
	}
	gitOut := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// staging tag moved
	gotTag := gitOut(staging, "rev-parse", "refs/tags/v1^{commit}")
	if gotTag != tagRes[0].NewOID {
		t.Fatalf("staging tag=%s want %s", gotTag, tagRes[0].NewOID)
	}
	// source unchanged
	gotSrcTag := gitOut(src, "rev-parse", "refs/tags/v1^{commit}")
	if gotSrcTag != oldHead {
		t.Fatalf("source tag changed: %s", gotSrcTag)
	}
	gotSrcHead := gitOut(src, "rev-parse", "HEAD")
	if gotSrcHead != oldHead {
		t.Fatalf("source head changed: %s", gotSrcHead)
	}
}

func TestRewriteBranchesAndLightweightCommitTagsRejectsAnnotatedTag(t *testing.T) {
	src := t.TempDir()
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("git", "init", "-q")
	run("git", "config", "user.name", "T")
	run("git", "config", "user.email", "t@example.com")
	run("git", "config", "commit.gpgsign", "false")
	run("git", "config", "tag.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", "a.txt")
	run("git", "commit", "-q", "-m", "clean")
	run("git", "tag", "-a", "-m", "release", "v1")
	staging := filepath.Join(t.TempDir(), "staging")
	_, _, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "only lightweight commit tags supported") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRewriteBranchesAndLightweightCommitTagsPreservesUnchangedTarget(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := runGit(t, src, "rev-parse", "HEAD")
	runGit(t, src, "tag", "root-tag", root)
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	staging := filepath.Join(t.TempDir(), "staging")
	_, tags, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1 {
		t.Fatalf("got %d tags, want 1", len(tags))
	}
	if tags[0].OldOID != root || tags[0].NewOID != root {
		t.Fatalf("unexpected tag result: %+v", tags[0])
	}
	if got := runGit(t, staging, "rev-parse", "refs/tags/root-tag^{commit}"); got != root {
		t.Fatalf("staging tag %s, want %s", got, root)
	}
}

func TestRewriteBranchesAndLightweightCommitTagsRejectsRemoteRef(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "update-ref", "refs/remotes/origin/master", "HEAD")
	staging := filepath.Join(t.TempDir(), "staging")
	_, _, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err == nil || !strings.Contains(err.Error(), "unsupported ref scope") {
		t.Fatalf("expected unsupported ref scope, got %v", err)
	}
}

func TestRewriteBranchesAndLightweightCommitTagsRejectsNonCommitTagTarget(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	blob := strings.TrimSpace(runGit(t, src, "hash-object", "-w", filepath.Join(src, ".git", "HEAD")))
	runGit(t, src, "update-ref", "refs/tags/blob-tag", blob)
	staging := filepath.Join(t.TempDir(), "staging")
	_, _, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err == nil || !strings.Contains(err.Error(), "unsupported tag object type") {
		t.Fatalf("expected unsupported tag object type, got %v", err)
	}
}
