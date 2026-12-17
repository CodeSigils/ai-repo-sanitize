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

func TestApplyStagingRewriteToSourceBranchesAppliesAtomically(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyStagingRewriteToSourceBranches(src, staging, results, before); err != nil {
		t.Fatal(err)
	}
	for _, res := range results {
		got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/"+res.Branch))
		if got != res.NewTip {
			t.Fatalf("branch %s=%s want %s", res.Branch, got, res.NewTip)
		}
	}
	// idempotent-ish: no-op when already applied? no, old tip changed so snapshot would mismatch.
}

func TestApplyStagingRewriteToSourceBranchesFailsOnStaleSnapshot(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Move source after snapshot.
	runGit(t, src, "commit", "--allow-empty", "-m", "later")
	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil || !strings.Contains(err.Error(), "snapshot mismatch") {
		t.Fatalf("expected snapshot mismatch, got: %v", err)
	}
}

func TestApplyStagingRewriteToSourceBranchesFailsOnTamperedStaging(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Tamper staging tip.
	runGit(t, staging, "update-ref", "refs/heads/master", results[0].OldTip)
	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	// Source must be unchanged.
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != results[0].OldTip {
		t.Fatalf("source changed on failure: %s", got)
	}
}

func TestApplyStagingRewriteToSourceBranchesIsAtomicOnStaleOneRef(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "checkout", "-b", "feature")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Move only master after snapshot; feature still at snapshot old tip.
	runGit(t, src, "commit", "--allow-empty", "-m", "master moved")
	masterNow := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	featureOld := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/feature"))
	_ = root
	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	// Neither branch should be rewritten.
	if got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master")); got != masterNow {
		t.Fatalf("master changed: %s", got)
	}
	if got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/feature")); got != featureOld {
		t.Fatalf("feature changed: %s", got)
	}
}

func TestApplyStagingRewriteToSourceBranchesFailsOnIncompleteResultSet(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Supply only master result.
	filtered := []StagingRewriteResult{}
	for _, r := range results {
		if r.Branch == "master" {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) != 1 {
		t.Fatalf("expected one master result, got %d", len(filtered))
	}
	err = applyStagingRewriteToSourceBranches(src, staging, filtered, before)
	if err == nil || !strings.Contains(err.Error(), "do not match snapshot branch scope") {
		t.Fatalf("expected scope mismatch, got: %v", err)
	}
	// Side branch must remain unchanged and still contain attribution.
	sideMsg := runGit(t, src, "log", "-1", "--format=%B", "refs/heads/side")
	if !strings.Contains(sideMsg, "Co-authored-by:") {
		t.Fatalf("side branch message unexpectedly changed: %q", sideMsg)
	}
	masterTip := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	for _, r := range results {
		if r.Branch == "master" && masterTip != r.OldTip {
			t.Fatalf("master changed on failure: got %s want %s", masterTip, r.OldTip)
		}
	}
}

func TestApplyStagingRewriteToSourceBranchesFailsWhenUnchangedRefMovesBeforeTransaction(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side-clean")
	sideOld := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/side"))
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	masterOld := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Sanity: side unchanged, master changed.
	for _, r := range results {
		switch r.Branch {
		case "side":
			if r.NewTip != r.OldTip {
				t.Fatalf("side should be unchanged: %+v", r)
			}
		case "master":
			if r.NewTip == r.OldTip {
				t.Fatalf("master should change: %+v", r)
			}
		}
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "moved")
	// Wrapper: on update-ref --stdin, move side ref once before delegating.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = \"update-ref\" ] && [ ! -f %s ]; then : > %s; %s -C %s update-ref refs/heads/side %s; break; fi; done\nexec %s \"$@\"\n",
		strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(root), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	// Master must not be rewritten by apply.
	gotMaster := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if gotMaster != masterOld {
		t.Fatalf("master changed despite failed transaction: got %s want %s", gotMaster, masterOld)
	}
	// Side was moved by simulated race (to root) - proves it was outside old protection before.
	gotSide := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/side"))
	if gotSide != root {
		t.Fatalf("side race simulation did not apply: got %s want %s", gotSide, root)
	}
	_ = sideOld
}

func TestApplyUnchangedBranchesChecksTransaction(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "commit", "--allow-empty", "-m", "clean")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if results[0].OldTip != results[0].NewTip {
		t.Fatal("expected unchanged result")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "moved")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = update-ref ] && [ ! -f %s ]; then : > %s; %s -C %s update-ref refs/heads/master %s; break; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(root), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := applyStagingRewriteToSourceBranches(src, staging, results, before); err == nil {
		t.Fatal("expected stale transaction failure")
	}
	if got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master")); got != root {
		t.Fatalf("race ref = %s, want %s", got, root)
	}
}

func TestApplyPlanRejectsRefCreatedDuringVerification(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	tip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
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
	marker := filepath.Join(bin, "created")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = rev-list ] && [ ! -f %s ]; then : > %s; %s -C %s update-ref refs/heads/raced %s; break; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(tip), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = planStagingBranchApply(src, staging, results, before)
	if err == nil || !strings.Contains(err.Error(), "changed during apply verification") {
		t.Fatalf("expected snapshot drift, got %v", err)
	}
	if got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/raced")); got != tip {
		t.Fatalf("race ref = %s, want %s", got, tip)
	}
}

func TestApplyStagingRewriteToSourceBranchesReportsUncertainWhenUpdateRefCommitsButErrors(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].NewTip == results[0].OldTip {
		t.Fatalf("expected one changed result: %+v", results)
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "fired")
	// Wrapper: let update-ref transaction commit, then report failure.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = \"update-ref\" ] && [ ! -f %s ]; then : > %s; %s \"$@\"; exit 1; fi; done\nexec %s \"$@\"\n",
		strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "outcome uncertain") || !strings.Contains(err.Error(), "refs may have changed") {
		t.Fatalf("expected uncertain-state error, got: %v", err)
	}
	// Ref actually changed despite error.
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != results[0].NewTip {
		t.Fatalf("expected committed ref change despite wrapper error: got %s want %s", got, results[0].NewTip)
	}
}

func TestApplyStagingRewriteToSourceBranchesReportsUncertainWhenPostVerifyFails(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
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
	marker := filepath.Join(bin, "applied")
	// Let transaction succeed; fail post-apply refFingerprint.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = \"update-ref\" ]; then %s \"$@\"; rc=$?; if [ $rc -eq 0 ]; then : > %s; fi; exit $rc; fi; done\nif [ -f %s ]; then for a in \"$@\"; do if [ \"$a\" = \"for-each-ref\" ]; then echo 'simulated post-verify failure' >&2; exit 1; fi; done; fi\nexec %s \"$@\"\n",
		strconv.Quote(realGit), strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "post-apply verification failed") || !strings.Contains(err.Error(), "refs may have changed") {
		t.Fatalf("expected post-apply uncertain-state error, got: %v", err)
	}
	// Ref was actually changed.
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != results[0].NewTip {
		t.Fatalf("expected ref changed before post-verify failure: got %s want %s", got, results[0].NewTip)
	}
}

func TestApplyStagingRewriteToSourceBranchesFailsWhenObjectTransferFails(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt staging so rewritten object cannot be read during transfer.
	for _, res := range results {
		for _, e := range res.Entries {
			if e.OldSHA != e.NewSHA {
				objPath := filepath.Join(staging, ".git", "objects", e.NewSHA[:2], e.NewSHA[2:])
				if err := os.Remove(objPath); err != nil {
					// loose object may be packed in rare cases; fall back to corrupting via wrapper below
					_ = err
				}
			}
		}
	}
	// Also make cat-file fail in staging as a deterministic failure injection.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nif [ \"${1:-}\" = \"-C\" ] && [ \"${2:-}\" = %s ] && [ \"${3:-}\" = \"cat-file\" ]; then echo 'injected transfer read failure' >&2; exit 1; fi\nexec %s \"$@\"\n", strconv.Quote(staging), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "refs may have changed") {
		t.Fatalf("transfer failure should happen before ref mutation: %v", err)
	}
	// Source refs unchanged.
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != results[0].OldTip {
		t.Fatalf("source changed on transfer failure: got %s want %s", got, results[0].OldTip)
	}
}

func TestApplyStagingRewriteToSourceBranchesReportsUncertainWhenNewRefAppearsPostApply(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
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
	marker := filepath.Join(bin, "applied")
	// Let update-ref succeed, then create an unexpected new ref before post-verify reads refs.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = \"update-ref\" ]; then %s \"$@\"; rc=$?; if [ $rc -eq 0 ]; then : > %s; fi; exit $rc; fi; done\nif [ -f %s ]; then for a in \"$@\"; do if [ \"$a\" = \"for-each-ref\" ]; then %s -C %s update-ref refs/heads/sneaky %s >/dev/null 2>&1 || true; break; fi; done; fi\nexec %s \"$@\"\n",
		strconv.Quote(realGit), strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(results[0].OldTip), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "refs may have changed") {
		t.Fatalf("expected uncertain-state error, got: %v", err)
	}
	// Applied branch changed.
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != results[0].NewTip {
		t.Fatalf("expected ref changed: got %s want %s", got, results[0].NewTip)
	}
}

func TestPlanStagingBranchApplyIsReadOnlyAndIncludesUnchangedRefs(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "branch", "clean")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planStagingBranchApply(src, staging, results, before)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Updates) != 2 {
		t.Fatalf("expected 2 updates (including unchanged), got %d", len(plan.Updates))
	}
	var sawClean, sawMaster bool
	for _, u := range plan.Updates {
		switch u.Ref {
		case "refs/heads/clean":
			sawClean = true
			if u.Old != root || u.New != root {
				t.Fatalf("clean should be unchanged: %+v", u)
			}
		case "refs/heads/master":
			sawMaster = true
			if u.Old == u.New {
				t.Fatalf("master should change: %+v", u)
			}
		}
	}
	if !sawClean || !sawMaster {
		t.Fatalf("missing refs: clean=%v master=%v", sawClean, sawMaster)
	}
	// Read-only: source refs unchanged.
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, after) {
		t.Fatalf("plan mutated source refs")
	}
}

func TestApplyStagingRewriteToSourceBranchesFailsWhenBatchWriteFails(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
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
	// Fail only hash-object writes into source repo (batch transfer path); all other commands pass.
	logPath := filepath.Join(bin, "seen.txt")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\necho \"CMD:$*\" >> %s\nfor a in \"$@\"; do :; done\n# fail batch hash-object write into source repo\ncase \"$*\" in *\"-C %s\"*hash-object*) echo 'injected batch write failure' >&2; exit 1 ;; esac\nexec %s \"$@\"\n", strconv.Quote(logPath), src, strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err = applyStagingRewriteToSourceBranches(src, staging, results, before)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "refs may have changed") {
		t.Fatalf("batch write failure should happen before ref mutation: %v", err)
	}
	if !strings.Contains(err.Error(), "transfer") && !strings.Contains(err.Error(), "injected batch write failure") {
		t.Fatalf("expected transfer/write error, got: %v", err)
	}
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != results[0].OldTip {
		t.Fatalf("source changed on batch write failure: got %s want %s", got, results[0].OldTip)
	}
}

func TestPlanLocalBranchApplyPreflightIsReadOnly(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "feature")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "clean")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	pre, err := planLocalBranchApplyPreflight(src, staging, results, before)
	if err != nil {
		t.Fatal(err)
	}
	if pre.TotalUpdates != 2 || len(pre.PlannedBranches) != 2 {
		t.Fatalf("unexpected preflight: %+v", pre)
	}
	if len(pre.ChangedBranches) != 1 || pre.ChangedBranches[0] != "feature" {
		t.Fatalf("expected only feature changed: %+v", pre)
	}
	if len(pre.UnchangedBranches) != 1 || pre.UnchangedBranches[0] != "master" {
		t.Fatalf("expected master unchanged: %+v", pre)
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("ref count changed: before=%d after=%d", len(before), len(after))
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("ref changed by preflight: %s", k)
		}
	}
}

func TestPlanLocalBranchApplyPreflightFailsClosedOnIncompleteResults(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	onlyMaster := make([]StagingRewriteResult, 0, 1)
	for _, r := range results {
		if r.Branch == "master" {
			onlyMaster = append(onlyMaster, r)
		}
	}
	_, err = planLocalBranchApplyPreflight(src, staging, onlyMaster, before)
	if err == nil || !strings.Contains(err.Error(), "do not match snapshot branch scope") {
		t.Fatalf("expected scope mismatch, got: %v", err)
	}
}

func TestPlanLocalBranchApplyPreflightFailsClosedOnRefDrift(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate concurrent ref movement after snapshot.
	runGit(t, src, "commit", "--allow-empty", "-m", "moved")
	_, err = planLocalBranchApplyPreflight(src, staging, results, before)
	if err == nil || !strings.Contains(err.Error(), "snapshot mismatch") {
		t.Fatalf("expected snapshot mismatch, got: %v", err)
	}
}

func TestPreflightLocalBranchRewriteIsReadOnly(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "feature")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "clean")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	pre, err := PreflightLocalBranchRewrite(src)
	if err != nil {
		t.Fatal(err)
	}
	if pre.TotalUpdates != 2 || len(pre.ChangedBranches) != 1 || pre.ChangedBranches[0] != "feature" {
		t.Fatalf("unexpected preflight: %+v", pre)
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("source ref changed by preflight: %s", k)
		}
	}
}

func TestPreflightRejectsShallowHistory(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "init", "-q", "--initial-branch", "master")
	runGit(t, source, "config", "user.name", "Test")
	runGit(t, source, "config", "user.email", "t@example.com")
	runGit(t, source, "commit", "--allow-empty", "-m", "root")
	shallow := filepath.Join(root, "shallow")
	runGit(t, root, "clone", "-q", "--depth=1", "file://"+source, shallow)
	runGit(t, shallow, "remote", "remove", "origin")
	if got := strings.TrimSpace(runGit(t, shallow, "rev-parse", "--is-shallow-repository")); got != "true" {
		t.Fatalf("expected shallow fixture, got %q", got)
	}
	before, err := refFingerprint(shallow)
	if err != nil {
		t.Fatal(err)
	}
	for _, preflight := range []struct {
		name string
		run  func() error
	}{
		{"summary", func() error { _, err := PreflightLocalBranchRewrite(shallow); return err }},
		{"dry-run", func() error { _, err := PreflightLocalBranchRewriteDryRun(shallow); return err }},
	} {
		t.Run(preflight.name, func(t *testing.T) {
			if err := preflight.run(); err == nil || !strings.Contains(err.Error(), "shallow repository") {
				t.Fatalf("expected shallow refusal, got %v", err)
			}
		})
	}
	after, err := refFingerprint(shallow)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("source refs changed: before=%v after=%v err=%v", before, after, err)
	}
}

func TestPreflightAndApplyRejectDirtyWorktree(t *testing.T) {
	for _, kind := range []string{"untracked", "unstaged", "staged"} {
		t.Run(kind, func(t *testing.T) {
			src := t.TempDir()
			runGit(t, src, "init", "-q", "--initial-branch", "master")
			runGit(t, src, "config", "user.name", "Test")
			runGit(t, src, "config", "user.email", "t@example.com")
			tracked := filepath.Join(src, "tracked")
			if err := os.WriteFile(tracked, []byte("original\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, src, "add", "tracked")
			runGit(t, src, "commit", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
			before, err := refFingerprint(src)
			if err != nil {
				t.Fatal(err)
			}
			staging := filepath.Join(t.TempDir(), "staging")
			results, err := rewriteAllBranchesInStagingClone(src, staging)
			if err != nil {
				t.Fatal(err)
			}
			path := tracked
			if kind == "untracked" {
				path = filepath.Join(src, "untracked")
			}
			if err := os.WriteFile(path, []byte("modified\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if kind == "staged" {
				runGit(t, src, "add", "tracked")
			}
			status := runGit(t, src, "status", "--porcelain=v1")
			for _, op := range []struct {
				name string
				run  func() error
			}{
				{"preflight", func() error { _, err := PreflightLocalBranchRewrite(src); return err }},
				{"dry-run", func() error { _, err := PreflightLocalBranchRewriteDryRun(src); return err }},
				{"apply", func() error { return applyStagingRewriteToSourceBranches(src, staging, results, before) }},
			} {
				if err := op.run(); err == nil || !strings.Contains(err.Error(), "staged, unstaged, or untracked") {
					t.Errorf("%s: expected dirty refusal, got %v", op.name, err)
				}
			}
			after, err := refFingerprint(src)
			if err != nil || !sameRefFingerprint(before, after) {
				t.Fatalf("refs changed: %v", err)
			}
			if got := runGit(t, src, "status", "--porcelain=v1"); got != status {
				t.Fatalf("worktree status changed: %q -> %q", status, got)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "modified\n" {
				t.Fatalf("file changed: %q, %v", data, err)
			}
		})
	}
}

func TestApplyRejectsWorktreeChangesAtMutationBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, trigger, want string }{
		{"during verification", "rev-list", "worktree changed during apply verification"},
		{"during object transfer", "hash-object", "worktree changed before ref transaction"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := t.TempDir()
			runGit(t, src, "init", "-q", "--initial-branch", "master")
			runGit(t, src, "config", "user.name", "Test")
			runGit(t, src, "config", "user.email", "t@example.com")
			runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
			before, err := refFingerprint(src)
			if err != nil {
				t.Fatal(err)
			}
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
			file := filepath.Join(src, "concurrent-edit")
			marker := filepath.Join(bin, "triggered")
			script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = %s ] && [ ! -f %s ]; then : > %s; %s \"$@\"; printf changed > %s; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(tc.trigger), strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(file), strconv.Quote(realGit))
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			err = applyStagingRewriteToSourceBranches(src, staging, results, before)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
			after, err := refFingerprint(src)
			if err != nil || !sameRefFingerprint(before, after) {
				t.Fatalf("source refs changed: %v", err)
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != "changed" {
				t.Fatalf("concurrent edit lost: %q, %v", data, err)
			}
		})
	}
}

func TestPreflightRejectsWorktreeChangeDuringPlanning(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		t.Run(fmt.Sprintf("dry-run=%t", dryRun), func(t *testing.T) {
			src := t.TempDir()
			runGit(t, src, "init", "-q", "--initial-branch", "master")
			runGit(t, src, "config", "user.name", "Test")
			runGit(t, src, "config", "user.email", "t@example.com")
			runGit(t, src, "commit", "--allow-empty", "-m", "root")
			before, err := refFingerprint(src)
			if err != nil {
				t.Fatal(err)
			}
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			file := filepath.Join(src, "concurrent-edit")
			marker := filepath.Join(bin, "triggered")
			script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = rev-list ] && [ ! -f %s ]; then : > %s; %s \"$@\"; printf changed > %s; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(file), strconv.Quote(realGit))
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if dryRun {
				_, err = PreflightLocalBranchRewriteDryRun(src)
			} else {
				_, err = PreflightLocalBranchRewrite(src)
			}
			if err == nil || !strings.Contains(err.Error(), "worktree changed during preflight") {
				t.Fatalf("expected worktree drift refusal, got %v", err)
			}
			after, err := refFingerprint(src)
			if err != nil || !sameRefFingerprint(before, after) {
				t.Fatalf("source refs changed: %v", err)
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != "changed" {
				t.Fatalf("concurrent edit lost: %q, %v", data, err)
			}
		})
	}
}

func TestPreflightLocalBranchRewriteFailsClosedOnUnsupportedTag(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "tag", "v1")
	_, err := PreflightLocalBranchRewrite(src)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unsupported") {
		t.Fatalf("expected unsupported ref error, got: %v", err)
	}
}

func TestPreflightLocalBranchRewriteFailsClosedOnUnsupportedRemoteRef(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	sha := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "update-ref", "refs/remotes/origin/master", sha)
	_, err := PreflightLocalBranchRewrite(src)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unsupported") {
		t.Fatalf("expected unsupported ref error, got: %v", err)
	}
}

func TestPlanLocalBranchApplyDryRunIsReadOnlyAndExact(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "feature")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "clean")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planLocalBranchApplyDryRun(src, staging, results, before)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("entries=%+v", plan.Entries)
	}
	byRef := map[string]LocalApplyDryRunEntry{}
	for _, e := range plan.Entries {
		byRef[e.Ref] = e
	}
	feature := byRef["refs/heads/feature"]
	master := byRef["refs/heads/master"]
	if feature.Ref == "" || master.Ref == "" {
		t.Fatalf("missing entries: %+v", plan.Entries)
	}
	if feature.Status != "changed" || feature.OldTip == "" || feature.NewTip == "" || feature.OldTip == feature.NewTip {
		t.Fatalf("feature entry: %+v", feature)
	}
	if master.Status != "unchanged" || master.OldTip == "" || master.OldTip != master.NewTip {
		t.Fatalf("master entry: %+v", master)
	}
	// Old tips match snapshot.
	if feature.OldTip != before["refs/heads/feature"].oid {
		t.Fatalf("feature old tip mismatch: %+v snapshot=%+v", feature, before["refs/heads/feature"])
	}
	if master.OldTip != before["refs/heads/master"].oid {
		t.Fatalf("master old tip mismatch: %+v snapshot=%+v", master, before["refs/heads/master"])
	}
	// No mutation.
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("source ref changed by dry-run: %s before=%+v after=%+v", k, v, after[k])
		}
	}
}

func TestPlanLocalBranchApplyDryRunFailsClosedOnRefDrift(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Move source ref after snapshot.
	runGit(t, src, "commit", "--allow-empty", "-m", "later")
	_, err = planLocalBranchApplyDryRun(src, staging, results, before)
	if err == nil || !strings.Contains(err.Error(), "snapshot mismatch") {
		t.Fatalf("expected snapshot mismatch, got: %v", err)
	}
}

func TestPlanLocalBranchApplyDryRunFailsClosedOnIncompleteScope(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "clean")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Supply only master result.
	filtered := results[:0]
	for _, r := range results {
		if r.Branch == "master" {
			filtered = append(filtered, r)
		}
	}
	_, err = planLocalBranchApplyDryRun(src, staging, filtered, before)
	if err == nil || !strings.Contains(err.Error(), "do not match snapshot branch scope") {
		t.Fatalf("expected scope mismatch, got: %v", err)
	}
}

func TestPreflightLocalBranchRewriteDryRunIsReadOnly(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "feature")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "clean")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PreflightLocalBranchRewriteDryRun(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("entries=%+v", plan.Entries)
	}
	byRef := map[string]LocalApplyDryRunEntry{}
	for _, e := range plan.Entries {
		byRef[e.Ref] = e
	}
	if byRef["refs/heads/feature"].Status != "changed" {
		t.Fatalf("feature entry: %+v", byRef["refs/heads/feature"])
	}
	if byRef["refs/heads/master"].Status != "unchanged" {
		t.Fatalf("master entry: %+v", byRef["refs/heads/master"])
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("source ref changed by dry-run: %s before=%+v after=%+v", k, v, after[k])
		}
	}
}
