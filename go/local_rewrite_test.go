package sanitize

import (
	"bytes"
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

func TestLocalRewriteBranchesMatchesPythonGraph(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required for the differential oracle")
	}
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo is required for the differential oracle")
	}
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main")
	runGit(t, src, "merge", "--no-ff", "-m", "merge", "side")
	pyRepo := filepath.Join(t.TempDir(), "python")
	runGit(t, filepath.Dir(pyRepo), "clone", "--quiet", "--no-hardlinks", "--", src, pyRepo)
	runGit(t, pyRepo, "branch", "side", "refs/remotes/origin/side")
	runGit(t, pyRepo, "remote", "remove", "origin")
	srcPath, err := filepath.Abs("../src")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-c", "import sys; from pathlib import Path; from ai_repo_sanitize.rewrite import rewrite_messages; rewrite_messages(Path(sys.argv[1]))", pyRepo)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+srcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Python rewrite failed: %v: %s", err, out)
	}
	if _, err := rewriteLocalBranches(src); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	var compare func(string, string)
	compare = func(goSHA, pySHA string) {
		t.Helper()
		if previous, ok := seen[goSHA]; ok {
			if previous != pySHA {
				t.Fatalf("inconsistent mapping for %s", goSHA)
			}
			return
		}
		seen[goSHA] = pySHA
		goObj, err := readCommitObject(src, goSHA)
		if err != nil {
			t.Fatal(err)
		}
		pyObj, err := readCommitObject(pyRepo, pySHA)
		if err != nil {
			t.Fatal(err)
		}
		goParents, err := commitParents(goObj.Headers)
		if err != nil {
			t.Fatal(err)
		}
		pyParents, err := commitParents(pyObj.Headers)
		if err != nil {
			t.Fatal(err)
		}
		if len(goParents) != len(pyParents) || !bytes.Equal(goObj.Message, pyObj.Message) {
			t.Fatalf("commit graph or message differs: Go=%s Python=%s", goSHA, pySHA)
		}
		goHeaders, pyHeaders := goObj.Headers, pyObj.Headers
		for i := range goParents {
			goHeaders = replaceCommitParent(goHeaders, goParents[i], strings.Repeat("0", 40))
			pyHeaders = replaceCommitParent(pyHeaders, pyParents[i], strings.Repeat("0", 40))
			compare(goParents[i], pyParents[i])
		}
		if !bytes.Equal(goHeaders, pyHeaders) {
			t.Fatalf("commit metadata differs: Go=%s Python=%s", goSHA, pySHA)
		}
	}
	for _, ref := range []string{"refs/heads/master", "refs/heads/side"} {
		compare(runGit(t, src, "rev-parse", ref), runGit(t, pyRepo, "rev-parse", ref))
	}
	if len(seen) != 4 {
		t.Fatalf("compared %d commits, want 4", len(seen))
	}
}
