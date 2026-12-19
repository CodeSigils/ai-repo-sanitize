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

func headSnapshotFixture(t *testing.T) (string, map[string]refInfo) {
	t.Helper()
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "branch", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "change\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	refs, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	return src, refs
}

func TestLocalRewriteRejectsHeadChangesDuringPlanning(t *testing.T) {
	for _, kind := range []string{"preflight", "dry-run", "backup-planning", "backup-clone"} {
		t.Run(kind, func(t *testing.T) {
			src, before := headSnapshotFixture(t)
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			marker := filepath.Join(bin, "switched")
			trigger := "rev-list"
			if kind == "backup-clone" {
				trigger = "--mirror"
			}
			script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = %s ] && [ ! -f %s ]; then : > %s; %s \"$@\"; %s -C %s symbolic-ref HEAD refs/heads/side; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(trigger), strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit))
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			backup := filepath.Join(t.TempDir(), "backup.git")
			switch kind {
			case "preflight":
				_, err = PreflightLocalBranchRewrite(src)
			case "dry-run":
				_, err = PreflightLocalBranchRewriteDryRun(src)
			default:
				_, err = rewriteLocalBranchesWithBackup(src, backup)
			}
			if err == nil || !strings.Contains(err.Error(), "HEAD changed") {
				t.Fatalf("expected HEAD drift refusal, got %v", err)
			}
			after, err := refFingerprint(src)
			if err != nil || !sameRefFingerprint(before, after) {
				t.Fatalf("branch refs changed: %v", err)
			}
			if head := runGit(t, src, "symbolic-ref", "HEAD"); head != "refs/heads/side" {
				t.Fatalf("HEAD=%s", head)
			}
		})
	}
}

func TestLocalApplyReportsHeadChangeAfterTransaction(t *testing.T) {
	src, before := headSnapshotFixture(t)
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "switched")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then : > %s; %s \"$@\"; %s -C %s symbolic-ref HEAD refs/heads/side; exit 0; fi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil || !strings.Contains(err.Error(), "post-apply HEAD verification failed") || !strings.Contains(err.Error(), "refs may have changed") {
		t.Fatalf("expected uncertain HEAD failure, got %v", err)
	}
	for _, result := range results {
		if got := runGit(t, src, "rev-parse", "refs/heads/"+result.Branch); got != result.NewTip {
			t.Fatalf("branch %s=%s, want %s", result.Branch, got, result.NewTip)
		}
	}
}

func TestLocalPreflightRejectsDetachedAndUnbornHead(t *testing.T) {
	src, _ := headSnapshotFixture(t)
	runGit(t, src, "checkout", "-q", "--detach")
	if _, err := PreflightLocalBranchRewrite(src); err == nil {
		t.Fatal("expected detached HEAD refusal")
	}
	empty := t.TempDir()
	runGit(t, empty, "init", "-q", "--initial-branch", "master")
	if _, err := PreflightLocalBranchRewriteDryRun(empty); err == nil {
		t.Fatal("expected unborn HEAD refusal")
	}
}
