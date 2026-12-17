package sanitize

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func localPublishFixture(t *testing.T, unchanged bool) (string, string, string, LocalApplyDryRun, PublishLeasePlan) {
	t.Helper()
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	if unchanged {
		runGit(t, src, "branch", "unchanged")
	}
	runGit(t, src, "commit", "--allow-empty", "-m", "change\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	remote := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, filepath.Dir(remote), "clone", "--bare", "-q", "--no-hardlinks", "--", src, remote)
	dryRun, err := PreflightLocalBranchRewriteDryRun(src)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := ObserveLocalBranchRefs(remote)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PlanPublishLease(dryRun, observed)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.git")
	if _, err := rewriteLocalBranchesWithBackup(src, backup); err != nil {
		t.Fatal(err)
	}
	return src, backup, remote, dryRun, plan
}

func TestPublishLocalLeasePlanPublishesVerifiedTip(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.String(), plan.Entries[0].ExpectedRemoteOID) || !strings.Contains(report.String(), plan.Entries[0].NewTip) {
		t.Fatalf("missing lease evidence: %q", report.String())
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].NewTip {
		t.Fatalf("remote tip %s, want %s", got, plan.Entries[0].NewTip)
	}
	if got := runGit(t, backup, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
		t.Fatalf("backup changed: %s", got)
	}
	if phase := localPublishStatePhase(t, backup); phase != "completed" {
		t.Fatalf("phase=%s", phase)
	}
}

func TestPublishLocalLeasePlanWithoutPython(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a Unix executable symlink")
	}
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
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
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].NewTip {
		t.Fatalf("remote tip %s, want %s", got, plan.Entries[0].NewTip)
	}
}

func localPublishStatePhase(t *testing.T, backup string) string {
	t.Helper()
	data, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase     string           `json:"phase"`
		LeasePlan PublishLeasePlan `json:"lease_plan"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.LeasePlan.Entries) == 0 {
		t.Fatal("marker has no lease plan")
	}
	return state.Phase
}

func TestPublishLocalLeasePlanRejectsDriftAndUnchangedRefs(t *testing.T) {
	t.Run("remote drift", func(t *testing.T) {
		src, backup, remote, dryRun, plan := localPublishFixture(t, false)
		root := runGit(t, remote, "rev-parse", "refs/heads/master^")
		runGit(t, remote, "update-ref", "refs/heads/master", root)
		var report bytes.Buffer
		if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "mismatch") {
			t.Fatalf("expected mismatch, got %v", err)
		}
		if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != root {
			t.Fatalf("remote changed: %s", got)
		}
		if report.Len() != 0 {
			t.Fatalf("unexpected report: %q", report.String())
		}
	})
	t.Run("unchanged ref", func(t *testing.T) {
		src, backup, remote, dryRun, plan := localPublishFixture(t, true)
		before, err := refFingerprint(remote)
		if err != nil {
			t.Fatal(err)
		}
		var report bytes.Buffer
		if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "unchanged refs") {
			t.Fatalf("expected unchanged refusal, got %v", err)
		}
		after, err := refFingerprint(remote)
		if err != nil || !sameRefFingerprint(before, after) {
			t.Fatalf("remote changed: %v", err)
		}
	})
}

type failingPublishWriter struct{}

func (failingPublishWriter) Write([]byte) (int, error) { return 0, errors.New("report unavailable") }

type publishWriterFunc func([]byte) (int, error)

func (f publishWriterFunc) Write(p []byte) (int, error) { return f(p) }

func TestPublishLocalLeasePlanReportFailureDoesNotPush(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, failingPublishWriter{}); err == nil || !strings.Contains(err.Error(), "report unavailable") {
		t.Fatalf("expected report failure, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
		t.Fatalf("remote changed: %s", got)
	}
}

func TestPublishLocalLeasePlanRejectsForgedCommitGraph(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	marker, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		WorkDir    string            `json:"work_dir"`
		HeadRef    string            `json:"head_ref"`
		RewriteMap []RewriteMapEntry `json:"rewrite_map"`
	}
	if err := json.Unmarshal(marker, &state); err != nil {
		t.Fatal(err)
	}
	tree := runGit(t, src, "rev-parse", "refs/heads/master^{tree}")
	parent := runGit(t, src, "rev-parse", "refs/heads/master^")
	forged := runGit(t, src, "commit-tree", tree, "-p", parent, "-m", "forged message")
	runGit(t, src, "update-ref", "refs/heads/master", forged)
	dryRun.Entries[0].NewTip = forged
	plan.Entries[0].NewTip = forged
	found := false
	for i := range state.RewriteMap {
		if state.RewriteMap[i].OldSHA == dryRun.Entries[0].OldTip {
			state.RewriteMap[i].NewSHA = forged
			found = true
		}
	}
	if !found {
		t.Fatal("old tip missing from fixture rewrite map")
	}
	if err := writeState(backup, map[string]any{"phase": "completed", "work_dir": state.WorkDir, "head_ref": state.HeadRef, "entries": dryRun.Entries, "rewrite_map": state.RewriteMap}); err != nil {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "message mismatch") {
		t.Fatalf("expected graph verification failure, got %v", err)
	}
	if report.Len() != 0 {
		t.Fatalf("unexpected report: %q", report.String())
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
		t.Fatalf("remote changed: %s", got)
	}
}

func TestPublishLocalLeasePlanMarkerFailureBeforePush(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	writer := publishWriterFunc(func(p []byte) (int, error) {
		if err := os.Mkdir(backup+".rewrite-state.json.tmp", 0o700); err != nil {
			t.Fatal(err)
		}
		return len(p), nil
	})
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, writer); err == nil || !strings.Contains(err.Error(), "publish-started") {
		t.Fatalf("expected marker error, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
		t.Fatalf("remote changed: %s", got)
	}
}

func TestPublishLocalLeasePlanRejectsLocalURLRewrite(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	runGit(t, src, "config", "url.file:///unexpected.pushInsteadOf", remote)
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "URL rewrites") {
		t.Fatalf("expected URL rewrite refusal, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
		t.Fatalf("remote changed: %s", got)
	}
}

func TestPublishLocalLeasePlanRejectsSharedRemoteObjectStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a Unix directory symlink")
	}
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	objects := filepath.Join(remote, "objects")
	if err := os.RemoveAll(objects); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(src, ".git", "objects"), objects); err != nil {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "independent object store") {
		t.Fatalf("expected isolation refusal, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
		t.Fatalf("remote changed: %s", got)
	}
}

func TestPublishLocalLeasePlanRejectsIncompleteObjectStores(t *testing.T) {
	for _, target := range []string{"remote alternates", "backup alternates", "remote partial", "backup partial"} {
		t.Run(target, func(t *testing.T) {
			src, backup, remote, dryRun, plan := localPublishFixture(t, false)
			repo := remote
			if strings.HasPrefix(target, "backup") {
				repo = backup
			}
			if strings.HasSuffix(target, "alternates") {
				path := filepath.Join(repo, "objects", "info", "alternates")
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(filepath.Join(src, ".git", "objects")+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				runGit(t, repo, "config", "remote.origin.promisor", "true")
			}
			var report bytes.Buffer
			if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil {
				t.Fatal("expected incomplete-store refusal")
			}
			if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
				t.Fatalf("remote changed: %s", got)
			}
		})
	}
}

func TestPublishLocalLeasePlanRejectsChangesDuringReport(t *testing.T) {
	for _, target := range []string{"source", "remote", "backup", "state"} {
		t.Run(target, func(t *testing.T) {
			src, backup, remote, dryRun, plan := localPublishFixture(t, false)
			root := runGit(t, remote, "rev-parse", "refs/heads/master^")
			repo := map[string]string{"source": src, "remote": remote, "backup": backup}[target]
			writer := publishWriterFunc(func(p []byte) (int, error) {
				if target == "state" {
					if err := os.WriteFile(backup+".rewrite-state.json", []byte("changed"), 0o600); err != nil {
						t.Fatal(err)
					}
				} else {
					runGit(t, repo, "update-ref", "refs/heads/master", root)
				}
				return len(p), nil
			})
			err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, writer)
			if err == nil {
				t.Fatal("expected drift refusal")
			}
			if target == "remote" && !strings.Contains(err.Error(), "outcome uncertain") {
				t.Fatalf("expected uncertain push outcome, got %v", err)
			}
			want := plan.Entries[0].ExpectedRemoteOID
			if target == "remote" {
				want = root
			}
			if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != want {
				t.Fatalf("unexpected remote ref %s, want %s", got, want)
			}
		})
	}
}

func multiLocalPublishFixture(t *testing.T) (string, string, string, string, LocalApplyDryRun, PublishLeasePlan, map[string]ObservedRemoteRef) {
	t.Helper()
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := runGit(t, src, "rev-parse", "HEAD")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	remote := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, filepath.Dir(remote), "clone", "--bare", "-q", "--no-hardlinks", "--", src, remote)
	dryRun, err := PreflightLocalBranchRewriteDryRun(src)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := ObserveLocalBranchRefs(remote)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PlanPublishLease(dryRun, observed)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.git")
	if _, err := rewriteLocalBranchesWithBackup(src, backup); err != nil {
		t.Fatal(err)
	}
	return src, backup, remote, root, dryRun, plan, observed
}

func TestPublishLocalLeasePlanAtomicallyRejectsOneMovedRef(t *testing.T) {
	src, backup, remote, root, dryRun, plan, observed := multiLocalPublishFixture(t)
	writer := publishWriterFunc(func(p []byte) (int, error) {
		runGit(t, remote, "update-ref", "refs/heads/side", root)
		return len(p), nil
	})
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, writer); err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
		t.Fatalf("expected uncertain outcome, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != observed["refs/heads/master"].OID {
		t.Fatalf("master changed: %s", got)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/side"); got != root {
		t.Fatalf("side changed: %s", got)
	}
}

func TestPublishLocalLeasePlanPublishesMultipleRefs(t *testing.T) {
	src, backup, remote, _, dryRun, plan, _ := multiLocalPublishFixture(t)
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(plan.Entries))
	}
	for _, entry := range plan.Entries {
		if got := runGit(t, remote, "rev-parse", entry.Ref); got != entry.NewTip {
			t.Fatalf("%s got %s want %s", entry.Ref, got, entry.NewTip)
		}
		if got := runGit(t, backup, "rev-parse", entry.Ref); got != entry.ExpectedRemoteOID {
			t.Fatalf("backup %s changed: %s", entry.Ref, got)
		}
	}
}

func TestPublishLocalLeasePlanRejectsHeadChangesDuringReport(t *testing.T) {
	for _, target := range []string{"source", "backup"} {
		t.Run(target, func(t *testing.T) {
			src, backup, remote, _, dryRun, plan, observed := multiLocalPublishFixture(t)
			repo := src
			if target == "backup" {
				repo = backup
			}
			writer := publishWriterFunc(func(p []byte) (int, error) {
				runGit(t, repo, "symbolic-ref", "HEAD", "refs/heads/side")
				return len(p), nil
			})
			if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, writer); err == nil || !strings.Contains(err.Error(), "HEAD changed") {
				t.Fatalf("expected HEAD drift refusal, got %v", err)
			}
			after, err := ObserveLocalBranchRefs(remote)
			if err != nil || len(after) != len(observed) {
				t.Fatalf("remote changed: %v", err)
			}
			for ref, value := range observed {
				if after[ref] != value {
					t.Fatalf("remote ref %s changed", ref)
				}
			}
		})
	}
}

func TestPublishLocalLeasePlanReportsHeadChangeAfterPush(t *testing.T) {
	src, backup, remote, _, dryRun, plan, _ := multiLocalPublishFixture(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "pushed")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = push ] && [ ! -f %s ]; then : > %s; %s \"$@\"; %s -C %s symbolic-ref HEAD refs/heads/side; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "remote may have changed") {
		t.Fatalf("expected uncertain HEAD failure, got %v", err)
	}
	for _, entry := range plan.Entries {
		if got := runGit(t, remote, "rev-parse", entry.Ref); got != entry.NewTip {
			t.Fatalf("%s=%s, want %s", entry.Ref, got, entry.NewTip)
		}
	}
	if phase := localPublishStatePhase(t, backup); phase != "publish-started" {
		t.Fatalf("phase=%s", phase)
	}
}

func TestPublishLocalLeasePlanReportsLocalChangesAfterPush(t *testing.T) {
	for _, target := range []string{"source-ref", "backup-head"} {
		t.Run(target, func(t *testing.T) {
			src, backup, remote, root, dryRun, plan, _ := multiLocalPublishFixture(t)
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			marker := filepath.Join(bin, "pushed")
			change := fmt.Sprintf("%s -C %s update-ref refs/heads/side %s", strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(root))
			if target == "backup-head" {
				change = fmt.Sprintf("%s -C %s symbolic-ref HEAD refs/heads/side", strconv.Quote(realGit), strconv.Quote(backup))
			}
			script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = push ] && [ ! -f %s ]; then : > %s; %s \"$@\"; %s; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), change, strconv.Quote(realGit))
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			var report bytes.Buffer
			if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "remote may have changed") {
				t.Fatalf("expected uncertain outcome, got %v", err)
			}
			for _, entry := range plan.Entries {
				if got := runGit(t, remote, "rev-parse", entry.Ref); got != entry.NewTip {
					t.Fatalf("%s=%s, want %s", entry.Ref, got, entry.NewTip)
				}
			}
			if phase := localPublishStatePhase(t, backup); phase != "publish-started" {
				t.Fatalf("phase=%s", phase)
			}
		})
	}
}

func TestPublishLocalLeasePlanAtomicRaceAfterAdvertisement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a Unix shell hook")
	}
	src, backup, remote, root, dryRun, plan, observed := multiLocalPublishFixture(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(src, ".git", "hooks", "pre-push")
	script := fmt.Sprintf("#!/bin/sh\nexec %s -C %s update-ref refs/heads/side %s %s\n", strconv.Quote(realGit), strconv.Quote(remote), strconv.Quote(root), strconv.Quote(observed["refs/heads/side"].OID))
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
		t.Fatalf("expected uncertain outcome, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != observed["refs/heads/master"].OID {
		t.Fatalf("master changed: %s", got)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/side"); got != root {
		t.Fatalf("side race not observed: %s", got)
	}
	if phase := localPublishStatePhase(t, backup); phase != "publish-started" {
		t.Fatalf("phase=%s", phase)
	}
}

func TestPublishLocalLeasePlanReportsLostResult(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "pushed")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = push ] && [ ! -f %s ]; then : > %s; %s \"$@\"; exit 23; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
		t.Fatalf("expected uncertain outcome, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].NewTip {
		t.Fatalf("remote tip %s, want %s", got, plan.Entries[0].NewTip)
	}
	if got := runGit(t, backup, "rev-parse", "refs/heads/master"); got != plan.Entries[0].ExpectedRemoteOID {
		t.Fatalf("backup changed: %s", got)
	}
	if phase := localPublishStatePhase(t, backup); phase != "publish-started" {
		t.Fatalf("phase=%s", phase)
	}
}

func TestPublishLocalLeasePlanMarkerFailureAfterPush(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "pushed")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = push ] && [ ! -f %s ]; then : > %s; %s \"$@\"; /bin/mkdir %s; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(backup+".rewrite-state.json.tmp"), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var report bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &report); err == nil || !strings.Contains(err.Error(), "inspect") {
		t.Fatalf("expected marker failure, got %v", err)
	}
	if got := runGit(t, remote, "rev-parse", "refs/heads/master"); got != plan.Entries[0].NewTip {
		t.Fatalf("remote tip %s, want %s", got, plan.Entries[0].NewTip)
	}
	if phase := localPublishStatePhase(t, backup); phase != "publish-started" {
		t.Fatalf("phase=%s", phase)
	}
}
