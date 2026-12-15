package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func leaseFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", remote)
	runGit(t, root, "clone", "-q", remote, "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "initial", "-m", "Co-authored-by: Claude")
	runGit(t, work, "push", "-q", "-u", "origin", "master")
	return root, work, remote
}

func TestRewriteRejectsDifferentPushDestination(t *testing.T) {
	root, work, remote := leaseFixture(t)
	other := filepath.Join(root, "other.git")
	runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", other)
	runGit(t, work, "remote", "set-url", "--push", "origin", other)
	before := runGit(t, work, "rev-parse", "HEAD")
	_, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
	if err == nil || !strings.Contains(err.Error(), "URLs must match") {
		t.Fatalf("expected URL error: %v", err)
	}
	if after := runGit(t, work, "rev-parse", "HEAD"); after != before {
		t.Fatal("local history was rewritten")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("backup source was changed")
	}
}

func TestRewriteRejectsRelativePushPathBeforeBackup(t *testing.T) {
	root, work, remote := leaseFixture(t)
	before := runGit(t, work, "rev-parse", "HEAD")
	backup := filepath.Join(root, "backup.git")
	_, err := Rewrite(Plan{Work: work, Branch: "master", Remote: "../remote.git", Backup: backup, Push: true})
	if err == nil || !strings.Contains(err.Error(), "absolute local path") {
		t.Fatalf("expected relative path error: %v", err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should not exist: %v", err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}
}

func TestRewriteRejectsUnsyncedLocalTip(t *testing.T) {
	root, work, remote := leaseFixture(t)
	runGit(t, work, "commit", "--allow-empty", "-qm", "local-only")
	localBefore := runGit(t, work, "rev-parse", "HEAD")
	remoteBefore := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	_, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
	if err == nil || !strings.Contains(err.Error(), "does not match the backed-up remote tip") {
		t.Fatalf("expected tip mismatch: %v", err)
	}
	if got := runGit(t, work, "rev-parse", "HEAD"); got != localBefore {
		t.Fatal("local history changed")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != remoteBefore {
		t.Fatal("remote history changed")
	}
}

func TestRewriteLeaseRejectsRemoteAdvanceAfterBackup(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	runGit(t, root, "clone", "-q", remote, "other-work")
	other := filepath.Join(root, "other-work")
	runGit(t, other, "config", "user.name", "Fixture")
	runGit(t, other, "config", "user.email", "fixture@example.invalid")
	before := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	fakeDir := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fakeDir, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$SANITIZE_TEST_FILTER\" \"$@\" || exit $?\ngit -C \"$SANITIZE_TEST_OTHER\" commit --allow-empty -qm concurrent || exit $?\ngit -C \"$SANITIZE_TEST_OTHER\" push -q origin master\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SANITIZE_TEST_FILTER", filter)
	t.Setenv("SANITIZE_TEST_OTHER", other)
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(root, "backup.git")
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || report.Pushed {
		t.Fatalf("expected lease rejection: report=%+v err=%v", report, err)
	}
	concurrent := runGit(t, other, "rev-parse", "HEAD")
	if concurrent == before {
		t.Fatal("concurrent fixture did not advance remote")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != concurrent {
		t.Fatal("concurrent remote commit was overwritten")
	}
	if got := runGit(t, root, "--git-dir", backup, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("backup did not preserve original remote tip")
	}
}

func TestRewritePushUsesVerifiedTipWhenLocalBranchChanges(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	for _, timing := range []string{"fetch", "push"} {
		t.Run(timing, func(t *testing.T) {
			root, work, remote := leaseFixture(t)
			before := runGit(t, work, "rev-parse", "HEAD")
			tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
			late := runGit(t, work, "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude")
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			fake := filepath.Join(root, "fakebin")
			if err := os.Mkdir(fake, 0755); err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nif [ \"$3\" = push ] && [ \"$TEST_TIMING\" = push ]; then \"$TEST_GIT\" -C \"$2\" update-ref refs/heads/master \"$TEST_LATE\" || exit $?; fi\n\"$TEST_GIT\" \"$@\" || exit $?\nif [ \"$3\" = fetch ] && [ \"$TEST_TIMING\" = fetch ]; then \"$TEST_GIT\" -C \"$2\" update-ref refs/heads/master \"$TEST_LATE\" || exit $?; fi\n"
			if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TEST_GIT", realGit)
			t.Setenv("TEST_TIMING", timing)
			t.Setenv("TEST_LATE", late)
			t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
			report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: filepath.Join(root, "backup.git"), Push: true})
			remoteTip := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
			if timing == "fetch" {
				if err == nil || report.Pushed || remoteTip != before {
					t.Fatalf("report=%+v err=%v remote=%s", report, err, remoteTip)
				}
			} else {
				if err != nil || !report.Pushed || remoteTip == before || remoteTip == late {
					t.Fatalf("report=%+v err=%v remote=%s", report, err, remoteTip)
				}
				if log := runGit(t, root, "--git-dir", remote, "log", "--format=%B"); strings.Contains(log, "Claude") {
					t.Fatalf("unverified attribution was published: %s", log)
				}
			}
			if got := runGit(t, work, "rev-parse", "refs/heads/master"); got != late {
				t.Fatal("concurrent local branch change was lost")
			}
		})
	}
}
