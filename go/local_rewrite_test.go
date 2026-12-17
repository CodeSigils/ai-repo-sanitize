package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLocalRewriteBranchesWithoutPython(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a Unix executable symlink")
	}
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	file := filepath.Join(src, "content")
	if err := os.WriteFile(file, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "content")
	runGit(t, src, "commit", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main")
	runGit(t, src, "merge", "--no-ff", "-m", "merge", "side")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	trees, err := branchTrees(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(realGit, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, command := range []string{"python", "python3", "git-filter-repo"} {
		if _, err := exec.LookPath(command); err == nil {
			t.Fatalf("unexpected executable %s on PATH", command)
		}
	}
	entries, err := rewriteLocalBranches(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	for _, entry := range entries {
		if entry.Status != "changed" || entry.OldTip != before[entry.Ref].oid || entry.NewTip == entry.OldTip {
			t.Fatalf("unexpected result: %+v", entry)
		}
		if got := strings.TrimSpace(runGit(t, src, "rev-parse", entry.Ref)); got != entry.NewTip {
			t.Fatalf("%s: got %s want %s", entry.Ref, got, entry.NewTip)
		}
		if got := strings.ToLower(runGit(t, src, "log", "--format=%B", entry.Ref)); strings.Contains(got, "co-authored-by: claude") {
			t.Fatalf("attribution remains on %s", entry.Ref)
		}
		if got := runGit(t, src, "rev-parse", entry.Ref+"^{tree}"); got != trees[entry.Ref] {
			t.Fatalf("tree changed on %s", entry.Ref)
		}
		if got := runGit(t, src, "cat-file", "-t", entry.OldTip); got != "commit" {
			t.Fatalf("original commit unavailable: %s", got)
		}
	}
	if status := runGit(t, src, "status", "--porcelain=v1"); status != "" {
		t.Fatalf("worktree changed: %q", status)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "original\n" {
		t.Fatalf("worktree file changed: %q, %v", data, err)
	}
}

func TestLocalRewriteBranchesRejectsUnsupportedRefsWithoutMutation(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "tag", "keep")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rewriteLocalBranches(src); err == nil || !strings.Contains(err.Error(), "unsupported ref scope") {
		t.Fatalf("expected unsupported-ref refusal, got %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("refs changed: %v", err)
	}
}
