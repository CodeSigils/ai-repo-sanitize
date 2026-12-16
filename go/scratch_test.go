package sanitize

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScratchPushCancellationReportsAmbiguousRemoteOutcome(t *testing.T) {
	root, work, remote := leaseFixture(t)
	tip := runGit(t, work, "rev-parse", "refs/heads/master")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "accepted")
	script := "#!/bin/sh\n\"$TEST_REAL_GIT\" \"$@\" || exit $?\nif [ \"$3\" = push ]; then : > \"$TEST_MARKER\"; while :; do :; done; fi\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("TEST_MARKER", marker)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- createScratchContext(ctx, work, "refresh/sidebar-flush", tip) }()
	deadline := time.After(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case err := <-result:
			t.Fatalf("push ended before acceptance: %v", err)
		case <-deadline:
			t.Fatal("fake remote did not accept scratch")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "outcome may be unknown") {
			t.Fatalf("expected ambiguous cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled scratch push did not return")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/refresh/sidebar-flush"); got != tip {
		t.Fatalf("scratch=%s expected=%s", got, tip)
	}
}

func TestScratchPushFailureReportsAmbiguousRemoteOutcome(t *testing.T) {
	root, work, remote := leaseFixture(t)
	tip := runGit(t, work, "rev-parse", "refs/heads/master")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$TEST_REAL_GIT\" \"$@\" || exit $?\nif [ \"$3\" = push ]; then exit 17; fi\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	err = createScratch(work, "refresh/sidebar-flush", tip)
	if err == nil || !strings.Contains(err.Error(), "outcome may be unknown") {
		t.Fatalf("expected ambiguous error: %v", err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/refresh/sidebar-flush"); got != tip {
		t.Fatalf("scratch=%s expected=%s", got, tip)
	}
}

func TestScratchCreationAndDeletion(t *testing.T) {
	root, work, remote := leaseFixture(t)
	tip := runGit(t, work, "rev-parse", "refs/heads/master")
	const scratch = "refresh/sidebar-flush"
	ref := "refs/heads/" + scratch
	if err := createScratch(work, scratch, tip); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", ref); got != tip {
		t.Fatalf("got %s, expected %s", got, tip)
	}
	if err := deleteScratch(work, scratch, tip); err != nil {
		t.Fatal(err)
	}
	if _, err := git(root, "--git-dir", remote, "rev-parse", "--verify", ref); err == nil {
		t.Fatal("scratch branch remains")
	}
}

func TestScratchUsesVerifiedCommitAfterBranchMoves(t *testing.T) {
	root, work, remote := leaseFixture(t)
	verified := runGit(t, work, "rev-parse", "refs/heads/master")
	runGit(t, work, "commit", "--allow-empty", "-qm", "later")
	if err := createScratch(work, "refresh/sidebar-flush", verified); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/refresh/sidebar-flush"); got != verified {
		t.Fatalf("got %s, expected %s", got, verified)
	}
}

func TestScratchCreationRejectsExistingBranchAtSameTip(t *testing.T) {
	root, work, remote := leaseFixture(t)
	tip := runGit(t, work, "rev-parse", "refs/heads/master")
	const scratch = "refresh/sidebar-flush"
	ref := "refs/heads/" + scratch
	runGit(t, root, "--git-dir", remote, "update-ref", ref, tip)
	if err := createScratch(work, scratch, tip); err == nil {
		t.Fatal("accepted existing scratch branch")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", ref); got != tip {
		t.Fatal("existing scratch branch changed")
	}
}

func TestScratchCreationRejectsExistingBranchAtDifferentTip(t *testing.T) {
	root, work, remote := leaseFixture(t)
	old := runGit(t, work, "rev-parse", "refs/heads/master")
	const scratch = "refresh/sidebar-flush"
	ref := "refs/heads/" + scratch
	runGit(t, root, "--git-dir", remote, "update-ref", ref, old)
	runGit(t, work, "commit", "--allow-empty", "-qm", "new")
	newTip := runGit(t, work, "rev-parse", "refs/heads/master")
	if err := createScratch(work, scratch, newTip); err == nil {
		t.Fatal("overwrote existing scratch branch")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", ref); got != old {
		t.Fatal("existing scratch branch changed")
	}
}

func TestScratchDeletionRejectsConcurrentAdvance(t *testing.T) {
	root, work, remote := leaseFixture(t)
	tip := runGit(t, work, "rev-parse", "refs/heads/master")
	const scratch = "refresh/sidebar-flush"
	ref := "refs/heads/" + scratch
	if err := createScratch(work, scratch, tip); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "commit", "--allow-empty", "-qm", "concurrent")
	newTip := runGit(t, work, "rev-parse", "refs/heads/master")
	runGit(t, work, "push", "-q", "origin", "HEAD:"+ref)
	if err := deleteScratch(work, scratch, tip); err == nil || !strings.Contains(err.Error(), "outcome may be unknown") || !strings.Contains(err.Error(), ref) {
		t.Fatalf("expected ambiguous deletion error naming %s: %v", ref, err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", ref); got != newTip {
		t.Fatal("concurrent scratch change was lost")
	}
}

func TestScratchDeletionAcceptedThenErrorReportsUnknownOutcome(t *testing.T) {
	root, work, remote := leaseFixture(t)
	tip := runGit(t, work, "rev-parse", "refs/heads/master")
	const scratch = "refresh/sidebar-flush"
	ref := "refs/heads/" + scratch
	if err := createScratch(work, scratch, tip); err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$TEST_REAL_GIT\" \"$@\" || exit $?\nif [ \"$3\" = push ]; then exit 17; fi\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	err = deleteScratch(work, scratch, tip)
	if err == nil || !strings.Contains(err.Error(), "outcome may be unknown") || !strings.Contains(err.Error(), ref) {
		t.Fatalf("expected ambiguous deletion error naming %s: %v", ref, err)
	}
	if out, err := exec.Command(realGit, "--git-dir", remote, "rev-parse", "--verify", ref).CombinedOutput(); err == nil {
		t.Fatalf("scratch ref still exists: %s", out)
	}
}
