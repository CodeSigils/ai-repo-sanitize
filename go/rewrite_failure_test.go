package sanitize

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteBackupPreservesLocalOnlyBranch(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	runGit(t, work, "checkout", "-b", "local-only")
	runGit(t, work, "commit", "--allow-empty", "-m", "local", "-m", "Co-authored-by: Codex <codex@example.com>")
	old := runGit(t, work, "rev-parse", "HEAD")
	runGit(t, work, "checkout", "master")
	backup := filepath.Join(root, "backup-local.git")
	if _, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup}); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, backup, "rev-parse", "refs/sanitize-backup/heads/local-only"); got != old {
		t.Fatalf("backup got %s want %s", got, old)
	}
}

func TestRewritePushDoesNotFollowTags(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	runGit(t, work, "tag", "-a", "local-only", "-m", "local tag")
	runGit(t, work, "config", "push.followTags", "true")
	if _, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := git(remote, "show-ref", "--verify", "refs/tags/local-only"); err == nil {
		t.Fatal("unexpected remote tag")
	}
}

func TestRewriteRejectsReplacementRefIntroducedBeforeFilter(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	replacement := runGit(t, work, "commit-tree", tree, "-m", "replacement", "-m", "Co-authored-by: Claude")
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ngit update-ref \"refs/replace/$TEST_ORIGINAL\" \"$TEST_REPLACEMENT\" || exit $?\nexec \"$TEST_FILTER\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FILTER", filter)
	t.Setenv("TEST_ORIGINAL", before)
	t.Setenv("TEST_REPLACEMENT", replacement)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
	if err == nil || report.Pushed {
		t.Fatalf("expected refusal: report=%+v err=%v", report, err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
	if got := runGit(t, work, "rev-parse", "--verify", "refs/replace/"+before); got != replacement {
		t.Fatal("concurrent replacement ref was lost")
	}
}

func TestRewriteRejectsBenignRefAddedDuringFilter(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	benign := runGit(t, work, "commit-tree", tree, "-m", "late benign")
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ngit update-ref refs/heads/benign-injected \"$TEST_BENIGN\" || exit $?\nexec \"$TEST_FILTER\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FILTER", filter)
	t.Setenv("TEST_BENIGN", benign)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
	if err == nil || report.Pushed {
		t.Fatalf("expected refusal: report=%+v err=%v", report, err)
	}
	if !strings.Contains(err.Error(), "unexpected ref changes detected during rewrite") {
		t.Fatalf("expected ref-delta refusal, got: %v", err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
	if got := runGit(t, work, "rev-parse", "--verify", "refs/heads/benign-injected"); got != benign {
		t.Fatal("injected benign ref was lost")
	}
}

func TestRewriteRejectsBenignRefDeletedDuringFilter(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	runGit(t, work, "update-ref", "refs/heads/keep-me", before)
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$TEST_FILTER\" \"$@\" || exit $?\ngit update-ref -d refs/heads/keep-me || exit $?\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FILTER", filter)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
	if err == nil || report.Pushed {
		t.Fatalf("expected refusal: report=%+v err=%v", report, err)
	}
	if !strings.Contains(err.Error(), "unexpected ref changes detected during rewrite") {
		t.Fatalf("expected ref-delta refusal, got: %v", err)
	}
	if !strings.Contains(err.Error(), "deleted refs/heads/keep-me") {
		t.Fatalf("expected deleted-ref detail, got: %v", err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
	if out, err := exec.Command("git", "-C", work, "rev-parse", "--verify", "refs/heads/keep-me").CombinedOutput(); err == nil {
		t.Fatalf("expected deleted ref to remain absent locally: %s", out)
	}
}

func TestRewriteRejectsSymbolicRefChangeDuringFilter(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	runGit(t, work, "update-ref", "refs/heads/keep-me", before)
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$TEST_FILTER\" \"$@\" || exit $?\ngit symbolic-ref refs/heads/keep-me refs/heads/master || exit $?\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FILTER", filter)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
	if err == nil || report.Pushed || !strings.Contains(err.Error(), "changed refs/heads/keep-me") {
		t.Fatalf("expected changed-ref refusal: report=%+v err=%v", report, err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
	if got := runGit(t, work, "symbolic-ref", "refs/heads/keep-me"); got != "refs/heads/master" {
		t.Fatalf("symbolic target changed: %s", got)
	}
}

func TestRewriteRejectsDirtyWorkTreeBeforeBackup(t *testing.T) {
	for _, scenario := range []string{"unstaged", "staged", "untracked"} {
		t.Run(scenario, func(t *testing.T) {
			root, work, remote := leaseFixture(t)
			tracked := filepath.Join(work, "tracked")
			if err := os.WriteFile(tracked, []byte("original"), 0644); err != nil {
				t.Fatal(err)
			}
			runGit(t, work, "add", "tracked")
			runGit(t, work, "commit", "-qm", "tracked file")
			runGit(t, work, "push", "-q", "origin", "master")
			changed := tracked
			if scenario == "untracked" {
				changed = filepath.Join(work, "untracked")
			}
			if err := os.WriteFile(changed, []byte("preserve me"), 0644); err != nil {
				t.Fatal(err)
			}
			if scenario == "staged" {
				runGit(t, work, "add", "tracked")
			}
			status := runGit(t, work, "status", "--porcelain=v1", "--untracked-files=normal")
			before := runGit(t, work, "rev-parse", "HEAD")
			backup := filepath.Join(root, "backup.git")
			report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
			if err == nil || !strings.Contains(err.Error(), "staged, unstaged, or untracked") || report.Pushed {
				t.Fatalf("report=%+v err=%v", report, err)
			}
			if _, err := os.Stat(backup); !os.IsNotExist(err) {
				t.Fatalf("backup should not be created: %v", err)
			}
			if got := runGit(t, work, "status", "--porcelain=v1", "--untracked-files=normal"); got != status {
				t.Fatalf("status changed: %q to %q", status, got)
			}
			if data, err := os.ReadFile(changed); err != nil || string(data) != "preserve me" {
				t.Fatalf("local content changed: %q, %v", data, err)
			}
			if got := runGit(t, work, "rev-parse", "HEAD"); got != before {
				t.Fatal("local history changed")
			}
			if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
				t.Fatal("remote history changed")
			}
		})
	}
}

func TestRewriteRejectsShallowHistoryBeforeBackup(t *testing.T) {
	root, source, remote := leaseFixture(t)
	runGit(t, source, "commit", "--allow-empty", "-qm", "second")
	runGit(t, source, "push", "-q", "origin", "master")
	before := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	work := filepath.Join(root, "shallow")
	runGit(t, root, "clone", "-q", "--depth=1", "file://"+remote, work)
	if got := runGit(t, work, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Fatalf("fixture is not shallow: %s", got)
	}
	if _, _, err := Check(work); err != nil {
		t.Fatalf("read-only scan should still work: %v", err)
	}
	backup := filepath.Join(root, "backup.git")
	for _, push := range []bool{false, true} {
		report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: "file://" + remote, Backup: backup, Push: push})
		if err == nil || !strings.Contains(err.Error(), "shallow repository") || report.Pushed {
			t.Fatalf("push=%v report=%+v err=%v", push, report, err)
		}
		if _, err := os.Stat(backup); !os.IsNotExist(err) {
			t.Fatalf("backup should not be created: %v", err)
		}
		if got := runGit(t, work, "rev-parse", "HEAD"); got != before {
			t.Fatal("local history changed")
		}
		if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
			t.Fatal("remote history changed")
		}
	}
}

func TestRewriteBackupFailuresLeaveHistoryUntouched(t *testing.T) {
	for _, scenario := range []string{"existing destination", "clone failure"} {
		t.Run(scenario, func(t *testing.T) {
			root, work, remote := leaseFixture(t)
			before := runGit(t, work, "rev-parse", "HEAD")
			backup := filepath.Join(root, "backup.git")
			marker := filepath.Join(root, "filter-ran")
			fakeDir := filepath.Join(root, "fakebin")
			if err := os.Mkdir(fakeDir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(fakeDir, "git-filter-repo"), []byte("#!/bin/sh\ntouch \"$SANITIZE_TEST_MARKER\"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SANITIZE_TEST_MARKER", marker)
			t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			source := remote
			want := "git clone"
			if scenario == "existing destination" {
				if err := os.Mkdir(backup, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(backup, "keep"), []byte("preserve"), 0644); err != nil {
					t.Fatal(err)
				}
				want = "backup mirror already exists"
			} else {
				source = filepath.Join(root, "missing.git")
			}
			report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: source, Backup: backup, Push: true})
			if err == nil || !strings.Contains(err.Error(), want) || report.Pushed {
				t.Fatalf("report=%+v err=%v", report, err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("filter ran or marker stat failed: %v", err)
			}
			if got := runGit(t, work, "rev-parse", "HEAD"); got != before {
				t.Fatal("local history changed")
			}
			if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
				t.Fatal("remote history changed")
			}
			if scenario == "existing destination" {
				content, err := os.ReadFile(filepath.Join(backup, "keep"))
				if err != nil || string(content) != "preserve" {
					t.Fatalf("existing backup changed: %q, %v", content, err)
				}
			}
		})
	}
}

func TestFindFilterRepoMissingReturnsInstallHint(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir) // no git-filter-repo, no python
	_, err := findFilterRepo()
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "git-filter-repo not found") || !strings.Contains(err.Error(), "uv tool install git-filter-repo") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRewriteFailuresDoNotPublish(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   string
	}{
		{"filter fails", "#!/bin/sh\nexit 17\n", "git filter-repo failed"},
		{"residual attribution", "#!/bin/sh\nexit 0\n", "attribution still present"},
		{"tree changed", "#!/bin/sh\nprintf changed > file\ngit add file\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -qm changed\n", "tree changed during rewrite"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			remote := filepath.Join(root, "remote.git")
			runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", remote)
			runGit(t, root, "clone", "-q", remote, "work")
			work := filepath.Join(root, "work")
			runGit(t, work, "config", "user.name", "Fixture")
			runGit(t, work, "config", "user.email", "fixture@example.invalid")
			if err := os.WriteFile(filepath.Join(work, "file"), []byte("original"), 0644); err != nil {
				t.Fatal(err)
			}
			runGit(t, work, "add", "file")
			runGit(t, work, "commit", "-qm", "initial", "-m", "Co-authored-by: Claude")
			runGit(t, work, "push", "-q", "-u", "origin", "master")
			before := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
			fakeDir := filepath.Join(root, "fakebin")
			if err := os.Mkdir(fakeDir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(fakeDir, "git-filter-repo"), []byte(c.script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			backup := filepath.Join(root, "backup.git")
			report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got report=%+v error=%v, expected %q", report, err, c.want)
			}
			if report.Pushed {
				t.Fatal("reported a push after a failed safety gate")
			}
			if after := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); after != before {
				t.Fatal("remote history changed")
			}
			if _, err := os.Stat(backup); err != nil {
				t.Fatalf("backup missing: %v", err)
			}
		})
	}
}

func TestRewriteRejectsChangedSideBranchTree(t *testing.T) {
	root, work, remote := leaseFixture(t)
	if err := os.WriteFile(filepath.Join(work, "file"), []byte("master\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "file")
	runGit(t, work, "commit", "-qm", "master content")
	runGit(t, work, "push", "-q", "origin", "master")
	runGit(t, work, "switch", "-qc", "side")
	runGit(t, work, "commit", "--allow-empty", "-qm", "side commit")
	runGit(t, work, "push", "-q", "origin", "side")
	runGit(t, work, "switch", "-q", "master")
	masterBefore := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	sideBefore := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/side")
	fakeDir := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fakeDir, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ngit switch -q side || exit $?\nprintf changed > file\ngit add file || exit $?\ngit -c user.name=Fixture -c user.email=fixture@example.invalid commit -qm altered || exit $?\ngit switch -q master\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
	if err == nil || !strings.Contains(err.Error(), "tree changed for branch refs/heads/side") {
		t.Fatalf("report=%+v error=%v", report, err)
	}
	if report.Pushed {
		t.Fatal("reported a push after side branch changed")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != masterBefore {
		t.Fatal("remote master changed")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/side"); got != sideBefore {
		t.Fatal("remote side changed")
	}
}

func TestVerifyBranchTreesRejectsDeletedBranch(t *testing.T) {
	_, work, _ := leaseFixture(t)
	runGit(t, work, "branch", "side")
	before, err := branchTrees(work)
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "branch", "-D", "side")
	if err := verifyBranchTrees(work, before); err == nil || !strings.Contains(err.Error(), "branch refs/heads/side missing") {
		t.Fatalf("expected missing branch failure: %v", err)
	}
}

func TestRewriteRejectsMissingTargetBranchBeforeBackup(t *testing.T) {
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	backup := filepath.Join(root, "backup.git")
	report, err := Rewrite(Plan{Work: work, Branch: "nope", Remote: remote, Backup: backup, Push: true})
	if err == nil || !strings.Contains(err.Error(), "target branch \"nope\" does not exist") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should not be created: %v", err)
	}
	if got := runGit(t, work, "rev-parse", "HEAD"); got != before {
		t.Fatal("local history changed")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
}

func TestRewriteRejectsDetachedHeadBeforeBackup(t *testing.T) {
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	runGit(t, work, "checkout", "--detach")
	backup := filepath.Join(root, "backup.git")
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || !strings.Contains(err.Error(), "detached HEAD") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should not be created: %v", err)
	}
	if got := runGit(t, work, "rev-parse", "HEAD"); got != before {
		t.Fatal("local history changed")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
}

func TestRewriteRejectsUnbornHead(t *testing.T) {
	work := t.TempDir()
	runGit(t, work, "init", "-q", "--initial-branch=master")
	report, err := Rewrite(Plan{Work: work, Branch: "master"})
	if err == nil || !strings.Contains(err.Error(), "unborn HEAD") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestRewriteRejectsBareRepository(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "repo.git")
	runGit(t, root, "init", "--bare", "--initial-branch=master", bare)
	report, err := Rewrite(Plan{Work: bare, Branch: "master"})
	if err == nil || !strings.Contains(err.Error(), "bare repository is not supported") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestRewriteRejectsLinkedWorktree(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "repo")
	runGit(t, root, "init", "--initial-branch=master", work)
	runGit(t, work, "config", "user.name", "Tester")
	runGit(t, work, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(work, "f.txt"), []byte("ok\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "f.txt")
	runGit(t, work, "commit", "-m", "chore: normal")
	linked := filepath.Join(root, "wt")
	runGit(t, work, "worktree", "add", "-b", "wtbranch", linked)
	report, err := Rewrite(Plan{Work: linked, Branch: "wtbranch"})
	if err == nil || !strings.Contains(err.Error(), "linked worktree is not supported") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestRewriteRejectsObjectAlternates(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	runGit(t, root, "init", "--initial-branch=master", src)
	runGit(t, src, "config", "user.name", "Tester")
	runGit(t, src, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(src, "f.txt"), []byte("ok\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "f.txt")
	runGit(t, src, "commit", "-m", "chore: normal")
	other := filepath.Join(root, "other")
	runGit(t, root, "init", other)
	altDir := filepath.Join(other, ".git", "objects", "info")
	if err := os.MkdirAll(altDir, 0o755); err != nil {
		t.Fatal(err)
	}
	altPath := filepath.Join(altDir, "alternates")
	if err := os.WriteFile(altPath, []byte(filepath.Join(src, ".git", "objects")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := Rewrite(Plan{Work: other, Branch: "master"})
	if err == nil || !strings.Contains(err.Error(), "object alternates is not supported") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestRewriteRejectsEnvObjectAlternates(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "repo")
	runGit(t, root, "init", "--initial-branch=master", work)
	runGit(t, work, "config", "user.name", "Tester")
	runGit(t, work, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(work, "f.txt"), []byte("ok\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "f.txt")
	runGit(t, work, "commit", "-m", "chore: normal")
	t.Setenv("GIT_ALTERNATE_OBJECT_DIRECTORIES", "/tmp/objects")
	report, err := Rewrite(Plan{Work: work, Branch: "master"})
	if err == nil || !strings.Contains(err.Error(), "object alternates is not supported") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestRewriteRejectsPartialClone(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	runGit(t, root, "init", "--initial-branch=master", src)
	runGit(t, src, "config", "user.name", "Tester")
	runGit(t, src, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(src, "f.txt"), []byte("ok\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "f.txt")
	runGit(t, src, "commit", "-m", "chore: normal")
	runGit(t, src, "config", "uploadpack.allowfilter", "true")
	runGit(t, src, "config", "uploadpack.allowanysha1inwant", "true")
	partial := filepath.Join(root, "partial")
	runGit(t, root, "clone", "--filter=blob:none", "--no-checkout", "file://"+src, partial)
	report, err := Rewrite(Plan{Work: partial, Branch: "master"})
	if err == nil || !strings.Contains(err.Error(), "partial clone / promisor remote is not supported") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestRewriteRejectsSHA256Repository(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "repo")
	runGit(t, root, "init", "--initial-branch=master", "--object-format=sha256", work)
	runGit(t, work, "config", "user.name", "Tester")
	runGit(t, work, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(work, "f.txt"), []byte("ok\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "f.txt")
	runGit(t, work, "commit", "-m", "chore: normal")
	report, err := Rewrite(Plan{Work: work, Branch: "master"})
	if err == nil || !strings.Contains(err.Error(), "unsupported repository object format") || !strings.Contains(err.Error(), "sha256") || report.Pushed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestRewritePushAcceptedThenErrorReportsAmbiguousOutcome(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nfor arg in \"$@\"; do if [ \"$arg\" = push ]; then printf 'push\\n' >> \"$TEST_PUSH_LOG\"; \"$TEST_REAL_GIT\" \"$@\" || exit $?; echo 'simulated lost response' >&2; exit 23; fi; done\nexec \"$TEST_REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "push-attempts")
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("TEST_PUSH_LOG", log)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(root, "backup.git")
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || report.Pushed || !strings.Contains(err.Error(), "outcome may be unknown") {
		t.Fatalf("expected ambiguous push error: report=%+v err=%v", report, err)
	}
	attempts, err := os.ReadFile(log)
	if err != nil || string(attempts) != "push\n" {
		t.Fatalf("push attempts=%q err=%v", attempts, err)
	}
	data, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	remoteTip := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	if state["phase"] != "publish-started" || state["expected_remote"] != before || remoteTip == before || state["verified_tip"] != remoteTip {
		t.Fatalf("state=%v remote=%s original=%s", state, remoteTip, before)
	}
}

func TestPostPushMarkerFailurePreservesPublishStarted(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	root, work, remote := leaseFixture(t)
	original := runGit(t, work, "rev-parse", "HEAD")
	backup := filepath.Join(root, "backup.git")
	temporaryMarker := backup + ".rewrite-state.json.tmp"
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nfor arg in \"$@\"; do if [ \"$arg\" = push ]; then printf 'push\\n' >> \"$TEST_PUSH_LOG\"; \"$TEST_REAL_GIT\" \"$@\" || exit $?; mkdir \"$TEST_MARKER_TMP\" || exit $?; exit 0; fi; done\nexec \"$TEST_REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "push-attempts")
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("TEST_PUSH_LOG", log)
	t.Setenv("TEST_MARKER_TMP", temporaryMarker)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || !report.Pushed || !strings.Contains(err.Error(), temporaryMarker) ||
		!strings.Contains(err.Error(), "could not write rewrite state for phase pushed") ||
		!strings.Contains(err.Error(), "inspect the backup, worktree and remote before retrying") {
		t.Fatalf("expected post-push marker failure: report=%+v err=%v", report, err)
	}
	attempts, err := os.ReadFile(log)
	if err != nil || string(attempts) != "push\n" {
		t.Fatalf("push attempts=%q err=%v", attempts, err)
	}
	data, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	remoteTip := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	backupTip := runGit(t, root, "--git-dir", backup, "rev-parse", "refs/heads/master")
	if state["phase"] != "publish-started" || state["expected_remote"] != original || remoteTip == original || state["verified_tip"] != remoteTip || backupTip != original {
		t.Fatalf("state=%v remote=%s backup=%s original=%s", state, remoteTip, backupTip, original)
	}
	if info, err := os.Stat(temporaryMarker); err != nil || !info.IsDir() {
		t.Fatalf("marker obstruction not preserved: %v", err)
	}
}

func TestRewritePushFailureRecordsPublishStartedMarker(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")

	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	gitWrapper := "#!/bin/sh\nfor arg in \"$@\"; do if [ \"$arg\" = \"push\" ]; then echo \"simulated push failure\" >&2; exit 23; fi; done\nexec \"$TEST_REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(gitWrapper), 0755); err != nil {
		t.Fatal(err)
	}
	// Keep git-filter-repo available (it may resolve via PATH as its own command).
	// Rewrite invokes git-filter-repo directly by name, so no wrapper needed.
	_ = filter

	backup := filepath.Join(root, "backup.git")
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))

	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || report.Pushed {
		t.Fatalf("expected push failure: report=%+v err=%v", report, err)
	}
	if !strings.Contains(err.Error(), "simulated push failure") && !strings.Contains(err.Error(), "git push") {
		t.Fatalf("expected push failure error, got: %v", err)
	}

	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
	backupTip := runGit(t, root, "--git-dir", backup, "rev-parse", "refs/heads/master")
	if backupTip != before {
		t.Fatal("backup tip changed")
	}
	local := runGit(t, work, "rev-parse", "refs/heads/master")
	if local == before {
		t.Fatal("local rewrite did not happen")
	}
	log := runGit(t, work, "log", "--format=%B")
	if strings.Contains(log, "Co-authored-by: Claude") {
		t.Fatal("Claude trailer still present")
	}

	statePath := backup + ".rewrite-state.json"
	data, readErr := os.ReadFile(statePath)
	if readErr != nil {
		t.Fatalf("read state marker: %v", readErr)
	}
	var state map[string]any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("parse state marker: %v", err)
	}
	if state["phase"] != "publish-started" {
		t.Fatalf("expected publish-started phase, got: %v", state["phase"])
	}
	if state["expected_remote"] != before {
		t.Fatalf("expected_remote mismatch: %v", state["expected_remote"])
	}
	if state["verified_tip"] != local {
		t.Fatalf("verified_tip mismatch: %v", state["verified_tip"])
	}
	if state["before_tree"] != state["after_tree"] {
		t.Fatalf("expected before_tree == after_tree: %v != %v", state["before_tree"], state["after_tree"])
	}
	if state["version"] != float64(1) {
		t.Fatalf("version=%v", state["version"])
	}
	if state["branch"] != "master" {
		t.Fatalf("branch=%v", state["branch"])
	}
	if state["remote_url"] != remote {
		t.Fatalf("remote_url=%v want %s", state["remote_url"], remote)
	}
	if state["work_dir"] != work {
		t.Fatalf("work_dir=%v want %s", state["work_dir"], work)
	}
	if state["backup_dir"] != backup {
		if abs, _ := filepath.Abs(backup); state["backup_dir"] != abs {
			t.Fatalf("backup_dir=%v", state["backup_dir"])
		}
	}
}
