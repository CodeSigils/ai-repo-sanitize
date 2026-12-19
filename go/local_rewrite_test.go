package sanitize

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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

func TestLocalRewriteWithBackupPreservesOriginalRefs(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.git")
	entries, err := rewriteLocalBranchesWithBackup(src, backup)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].OldTip != before["refs/heads/master"].oid || entries[0].OldTip == entries[0].NewTip {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup refs differ: %v", err)
	}
	if got := runGit(t, src, "rev-parse", "refs/heads/master"); got != entries[0].NewTip {
		t.Fatalf("source tip = %s, want %s", got, entries[0].NewTip)
	}
	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatal(err)
	}
	if state.Phase != "completed" || len(state.Entries) != 1 || state.Entries[0] != entries[0] {
		t.Fatalf("unexpected recovery state: %+v", state)
	}
}

func TestLocalRewriteWithBackupWithoutPython(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a Unix executable symlink")
	}
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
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
	backup := filepath.Join(t.TempDir(), "backup.git")
	entries, err := rewriteLocalBranchesWithBackup(src, backup)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].OldTip != before["refs/heads/master"].oid || entries[0].OldTip == entries[0].NewTip {
		t.Fatalf("unexpected rewrite plan: %+v", entries)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup refs differ: %v", err)
	}
	if got := runGit(t, src, "rev-parse", "refs/heads/master"); got != entries[0].NewTip {
		t.Fatalf("rewritten tip %s, want %s", got, entries[0].NewTip)
	}
}

func TestLocalRewriteWithBackupRejectsExistingRecoveryState(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.git")
	state := backup + ".rewrite-state.json"
	if err := os.WriteFile(state, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rewriteLocalBranchesWithBackup(src, backup); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected existing-state refusal, got %v", err)
	}
	if data, err := os.ReadFile(state); err != nil || string(data) != "existing" {
		t.Fatalf("existing state changed: %q, %v", data, err)
	}
	if _, err := os.Lstat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup unexpectedly created: %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("source refs changed: %v", err)
	}
}

func TestLocalRewriteWithBackupRejectsDestinationInsideWorktree(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	subdir := filepath.Join(src, "subdir")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subdir, "tracked"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "subdir/tracked")
	runGit(t, src, "commit", "-m", "root")
	backup := filepath.Join(src, "backup.git")
	if _, err := rewriteLocalBranchesWithBackup(subdir, backup); err == nil || !strings.Contains(err.Error(), "outside source worktree") {
		t.Fatalf("expected backup location refusal, got %v", err)
	}
	if _, err := os.Lstat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup unexpectedly created: %v", err)
	}
}

func TestLocalRewriteWithBackupIgnoresGlobalCloneRedirect(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	config := filepath.Join(t.TempDir(), "global-config")
	runGit(t, src, "config", "--file", config, "url.https://invalid.example/repository.insteadOf", src)
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	backup := filepath.Join(t.TempDir(), "backup.git")
	if _, err := rewriteLocalBranchesWithBackup(src, backup); err != nil {
		t.Fatalf("local clone was affected by global URL redirect: %v", err)
	}
}

func TestLocalRewriteWithBackupRecordsUncertainApply(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "failed")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then : > %s; %s \"$@\"; exit 23; fi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(t.TempDir(), "backup.git")
	if _, err := rewriteLocalBranchesWithBackup(src, backup); err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
		t.Fatalf("expected uncertain outcome, got %v", err)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup changed: %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || sameRefFingerprint(before, after) {
		t.Fatalf("fixture did not apply transaction: %v", err)
	}
	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil || state.Phase != "local-apply-started" || len(state.Entries) != 1 || state.Entries[0].OldTip != before["refs/heads/master"].oid || state.Entries[0].NewTip != after["refs/heads/master"].oid {
		t.Fatalf("unexpected state %s: %v", stateBytes, err)
	}
}

func TestLocalRewriteWithBackupFailsBeforeApplyIfPlanCannotBeRecorded(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	backup := filepath.Join(t.TempDir(), "backup.git")
	marker := filepath.Join(bin, "triggered")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = rev-list ] && [ ! -f %s ]; then : > %s; /bin/mkdir %s; break; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(backup+".rewrite-state.json.tmp"), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := rewriteLocalBranchesWithBackup(src, backup); err == nil || !strings.Contains(err.Error(), "local-apply-started") {
		t.Fatalf("expected marker failure, got %v", err)
	}
	for _, repo := range []string{src, backup} {
		refs, err := refFingerprint(repo)
		if err != nil || !sameRefFingerprint(before, refs) {
			t.Fatalf("refs changed in %s: %v", repo, err)
		}
	}
	data, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal(data, &state); err != nil || state.Phase != "backup-ready" {
		t.Fatalf("unexpected marker %s: %v", data, err)
	}
}

func TestLocalRewriteWithBackupRejectsMissingBackupObject(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	tip := before["refs/heads/master"].oid
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	backup := filepath.Join(t.TempDir(), "backup.git")
	object := filepath.Join(backup, "objects", tip[:2], tip[2:])
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = --mirror ]; then %s \"$@\"; /bin/rm %s; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(realGit), strconv.Quote(object), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := rewriteLocalBranchesWithBackup(src, backup); err == nil || !strings.Contains(err.Error(), "verify backup objects") {
		t.Fatalf("expected backup integrity refusal, got %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("source refs changed: %v", err)
	}
	if _, err := os.Lstat(backup + ".rewrite-state.json"); !os.IsNotExist(err) {
		t.Fatalf("unexpected marker: %v", err)
	}
}
