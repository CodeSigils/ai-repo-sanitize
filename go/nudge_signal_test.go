package sanitize

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestNudgeSignalRecovery(t *testing.T) {
	if os.Getenv("SANITIZE_TEST_SIGNAL_CHILD") == "1" {
		err := nudge(os.Getenv("SANITIZE_TEST_WORK"), "owner", "repo", "master", os.Getenv("SANITIZE_TEST_TIP"))
		if !errors.Is(err, context.Canceled) {
			os.Exit(3)
		}
		os.Exit(0)
	}
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signal test")
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	fakeDir := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fakeDir, 0755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(root, "gh.log")
	marker := filepath.Join(root, "switched")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$SANITIZE_TEST_GH_LOG\"\ncase \"$*\" in\n  *--jq*) printf 'master\\n' ;;\n  *default_branch=refresh/sidebar-flush*) : > \"$SANITIZE_TEST_SWITCHED\" ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "gh"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNudgeSignalRecovery$")
	cmd.Env = append(os.Environ(), "SANITIZE_TEST_SIGNAL_CHILD=1", "SANITIZE_TEST_WORK="+work, "SANITIZE_TEST_TIP="+before, "SANITIZE_TEST_GH_LOG="+logFile, "SANITIZE_TEST_SWITCHED="+marker, "PATH="+fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if ctx.Err() != nil {
			_ = cmd.Wait()
			t.Fatalf("fake switch not reached: %s", output.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("signal recovery: %v: %s", err, output.String())
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("master changed")
	}
	if _, err := git(root, "--git-dir", remote, "rev-parse", "--verify", "refs/heads/refresh/sidebar-flush"); err == nil {
		t.Fatal("scratch branch remains")
	}
	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "--hostname github.com") || !strings.Contains(lines[1], "default_branch=refresh/sidebar-flush") || !strings.Contains(lines[2], "default_branch=master") {
		t.Fatalf("unexpected gh calls: %s", log)
	}
}

func TestNudgeRejectsUnexpectedDefaultBeforePush(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake gh executable")
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	fakeDir := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fakeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeDir, "gh"), []byte("#!/bin/sh\nprintf 'other-branch\\n'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	err := nudge(work, "owner", "repo", "master", before)
	if err == nil || !strings.Contains(err.Error(), "refusing cache nudge") {
		t.Fatalf("expected default mismatch: %v", err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("master changed")
	}
	if _, err := git(root, "--git-dir", remote, "rev-parse", "--verify", "refs/heads/refresh/sidebar-flush"); err == nil {
		t.Fatal("scratch branch was created")
	}
}

func TestNudgeRejectsBranchChangedAfterVerification(t *testing.T) {
	root, work, remote := leaseFixture(t)
	verified := runGit(t, work, "rev-parse", "refs/heads/master")
	runGit(t, work, "commit", "--allow-empty", "-qm", "later")
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "gh"), []byte("#!/bin/sh\nprintf 'master\\n'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := nudge(work, "owner", "repo", "master", verified); err == nil || !strings.Contains(err.Error(), "changed after verification") {
		t.Fatalf("expected refusal: %v", err)
	}
	if _, err := git(root, "--git-dir", remote, "rev-parse", "--verify", "refs/heads/refresh/sidebar-flush"); err == nil {
		t.Fatal("scratch branch was created")
	}
}
