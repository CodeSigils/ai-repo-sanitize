package sanitize

import (
	"strings"
	"testing"
)

func TestAtomicUpdateRefsAppliesAll(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	old := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "commit", "--allow-empty", "-m", "next")
	newTip := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	// reset master to old, then atomically move master and create branch
	runGit(t, dir, "update-ref", "refs/heads/master", old)
	runGit(t, dir, "update-ref", "refs/heads/feature", old)
	err := atomicUpdateRefs(dir, []refUpdate{
		{Ref: "refs/heads/master", Old: old, New: newTip},
		{Ref: "refs/heads/feature", Old: old, New: newTip},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/master")); got != newTip {
		t.Fatalf("master=%s", got)
	}
	if got := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/feature")); got != newTip {
		t.Fatalf("feature=%s", got)
	}
}

func TestAtomicUpdateRefsFailsClosedOnStaleOld(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	old := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "commit", "--allow-empty", "-m", "next")
	newTip := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	// master is at newTip, but we claim old - should fail and not move feature
	runGit(t, dir, "update-ref", "refs/heads/feature", old)
	err := atomicUpdateRefs(dir, []refUpdate{
		{Ref: "refs/heads/master", Old: old, New: old}, // stale
		{Ref: "refs/heads/feature", Old: old, New: newTip},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	// feature must not have moved (transaction atomic)
	if got := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/feature")); got != old {
		t.Fatalf("feature moved on failure: %s", got)
	}
	if got := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/master")); got != newTip {
		t.Fatalf("master changed on failure: %s", got)
	}
}
