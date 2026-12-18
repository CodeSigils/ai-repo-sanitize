package sanitize

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRewriteBranchesAndTagsWithBackupHappyPathAndRecovery(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "tag", "root-tag")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "branch", "feature")
	runGit(t, src, "tag", "feature-tag")
	// local-only branch and tag (not merged into other refs beyond their own names)
	runGit(t, src, "checkout", "-q", "-b", "local-only")
	runGit(t, src, "commit", "--allow-empty", "-m", "local\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "local-only-tag")
	runGit(t, src, "checkout", "-q", "master")

	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.git")
	res, err := rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err != nil {
		t.Fatalf("rewrite with backup: %v", err)
	}
	if len(res.Branches) != 3 || len(res.Tags) != 3 {
		t.Fatalf("unexpected result: branches=%d tags=%d", len(res.Branches), len(res.Tags))
	}

	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup refs diverged from source snapshot")
	}
	if sameRefFingerprint(before, after) {
		t.Fatalf("source refs unexpectedly unchanged")
	}
	for name, b := range before {
		a, ok := after[name]
		if !ok {
			t.Fatalf("missing ref after rewrite: %s", name)
		}
		// All refs are in tx (changed or unchanged) and must exist; changed ones differ.
		_ = b
		_ = a
	}
	// No attribution remains in rewritten reachable history.
	out := runGit(t, src, "log", "--all", "--format=%B")
	for _, needle := range []string{"Co-authored-by:", "noreply@anthropic.com", "noreply@anthropic.com"} {
		if strings.Contains(out, needle) {
			t.Fatalf("attribution remained: %q in %q", needle, out)
		}
	}
	// local-only tag and branch still exist and point at rewritten commits.
	if _, err := git(src, "rev-parse", "--verify", "refs/heads/local-only^{commit}"); err != nil {
		t.Fatalf("local-only branch missing: %v", err)
	}
	if _, err := git(src, "rev-parse", "--verify", "refs/tags/local-only-tag^{commit}"); err != nil {
		t.Fatalf("local-only tag missing: %v", err)
	}

	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		WorkDir string                  `json:"work_dir"`
		HeadRef string                  `json:"head_ref"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	if state.Phase != "completed" || state.HeadRef != "refs/heads/master" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}
	entriesByRef := map[string]LocalApplyDryRunEntry{}
	for _, e := range state.Entries {
		entriesByRef[e.Ref] = e
	}
	for ref, b := range before {
		e, ok := entriesByRef[ref]
		if !ok {
			t.Fatalf("missing state entry for %s", ref)
		}
		if e.OldTip != b.oid || e.NewTip != after[ref].oid {
			t.Fatalf("state entry mismatch for %s: %+v", ref, e)
		}
	}

	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if report.Phase != "completed" || report.LocalRefs != "rewritten" || report.HeadState != "matches" || report.WorktreeDirty {
		t.Fatalf("unexpected recovery report: %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupRefusesExistingStateFiles(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"backup.git", "backup.git.rewrite-state.json", "backup.git.rewrite-state.json.tmp"} {
		backup := filepath.Join(t.TempDir(), "backup.git")
		path := filepath.Join(filepath.Dir(backup), name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".json") {
			if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_, err := rewriteBranchesAndLightweightTagsWithBackup(src, backup)
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("expected refusal for %s, got %v", name, err)
		}
		after, err2 := refFingerprint(src)
		if err2 != nil || !sameRefFingerprint(before, after) {
			t.Fatalf("source changed after refusal: %v", err2)
		}
		got, err2 := os.ReadFile(path)
		if err2 != nil || string(got) != "keep" && !strings.HasSuffix(name, "backup.git") {
			// directory case has no "keep" content
			if strings.HasSuffix(name, "backup.git") {
				if _, statErr := os.Stat(path); statErr != nil {
					t.Fatalf("existing path changed: %v", statErr)
				}
			} else {
				t.Fatalf("existing file changed: %q %v", got, err2)
			}
		}
	}
}

func TestRewriteBranchesAndTagsWithBackupRecordsUncertainApply(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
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
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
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
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v", err)
	}
	if state.Phase != "local-apply-started" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}
	entriesByRef := map[string]LocalApplyDryRunEntry{}
	for _, e := range state.Entries {
		entriesByRef[e.Ref] = e
	}
	for ref, b := range before {
		e, ok := entriesByRef[ref]
		if !ok || e.OldTip != b.oid || e.NewTip != after[ref].oid {
			t.Fatalf("entry mismatch for %s: ok=%v entry=%+v after=%+v", ref, ok, e, after[ref])
		}
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if report.LocalRefs != "rewritten" {
		t.Fatalf("expected rewritten local refs after uncertain tx, got %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupFailsBeforeApplyIfMarkerCannotBeWritten(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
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
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || !strings.Contains(err.Error(), "local-apply-started") {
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

func TestRewriteBranchesAndTagsWithBackupRefusesSnapshotDriftDuringBackup(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "tag", "root-tag")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "drifted")
	backup := filepath.Join(t.TempDir(), "backup.git")
	// Intercept clone: run real clone, then create a new source ref so the
	// post-clone snapshot comparison detects drift before rewrite.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do\n  if [ \"$a\" = clone ] && [ ! -f %s ]; then\n    %s \"$@\"\n    : > %s\n    %s -C %s branch drifted-branch\n    exit 0\n  fi\ndone\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || !strings.Contains(err.Error(), "changed during backup") {
		t.Fatalf("expected drift refusal, got %v", err)
	}
	// Source gained the drift ref (mutation happened), but original refs must remain.
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range before {
		got, ok := after[name]
		if !ok || got != want {
			t.Fatalf("original ref changed: %s got=%+v want=%+v", name, got, want)
		}
	}
	if _, ok := after["refs/heads/drifted-branch"]; !ok {
		t.Fatalf("fixture did not create drift ref")
	}
	// No rewrite recovery state should be written before the backup is accepted.
	if _, err := os.Lstat(backup + ".rewrite-state.json"); !os.IsNotExist(err) {
		t.Fatalf("unexpected state marker: %v", err)
	}
}

func TestRewriteBranchesAndTagsWithBackupRecordsNewRefOutsideTransaction(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "rogue-created")
	// Run the real ref transaction, then simulate a concurrent writer creating a
	// new ref outside the transaction before post-verify observes the ref set.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then %s \"$@\"; : > %s; %s -C %s branch rogue-outside-tx HEAD; exit 0; fi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(t.TempDir(), "backup.git")
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil {
		t.Fatalf("expected post-verify uncertainty error")
	}
	msg := err.Error()
	for _, needle := range []string{"verify before retry", "new ref creation outside transaction"} {
		if !strings.Contains(msg, needle) {
			t.Fatalf("expected %q in error, got %v", needle, err)
		}
	}

	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup changed: %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := after["refs/heads/rogue-outside-tx"]; !ok {
		t.Fatalf("fixture did not create rogue ref")
	}
	// Planned refs were applied by the transaction (rewritten) despite rogue ref.
	entriesByRef := map[string]LocalApplyDryRunEntry{}
	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v", err)
	}
	if state.Phase != "local-apply-started" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}
	for _, e := range state.Entries {
		entriesByRef[e.Ref] = e
	}
	for ref, b := range before {
		e, ok := entriesByRef[ref]
		a, aok := after[ref]
		if !ok || !aok || e.OldTip != b.oid || e.NewTip != a.oid {
			t.Fatalf("planned ref mismatch for %s: ok=%v entry=%+v after=%+v", ref, ok, e, after[ref])
		}
		if b.oid == a.oid {
			t.Fatalf("expected rewritten planned ref %s to change", ref)
		}
	}

	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	// Planned refs were applied but a rogue ref exists outside the plan; recovery
	// must surface a non-clean state (diverged) rather than silent success.
	if report.Phase != "local-apply-started" || report.LocalRefs != "diverged" {
		t.Fatalf("expected local-apply-started/diverged recovery, got %+v", report)
	}
	if report.HeadState == "" {
		t.Fatalf("expected head state in recovery report: %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupRefusesPlannedRefCASMismatch(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "moved")
	// Before the CAS transaction runs, simulate a concurrent writer moving a
	// planned ref. The transaction must fail (old SHA mismatch) and leave refs
	// as the writer left them; backup and started-marker remain for recovery.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then\n  head=$(%s -C %s rev-parse HEAD)\n  tree=$(%s -C %s rev-parse HEAD^{tree})\n  rogue=$(%s -C %s commit-tree \"$tree\" -p \"$head\" -m \"rogue concurrent commit\")\n  %s -C %s update-ref refs/heads/master \"$rogue\"\n  : > %s\nfi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(marker), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(t.TempDir(), "backup.git")
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil {
		t.Fatalf("expected CAS mismatch failure")
	}
	msg := err.Error()
	for _, needle := range []string{"outcome uncertain", "verify before retry"} {
		if !strings.Contains(msg, needle) {
			t.Fatalf("expected %q in error, got %v", needle, err)
		}
	}

	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup changed: %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	// Writer moved master; CAS tx must not have applied rewritten tips.
	if after["refs/heads/master"].oid == before["refs/heads/master"].oid {
		t.Fatalf("fixture did not move master")
	}
	// Tag was in the same tx and should remain unchanged (atomic failure).
	if after["refs/tags/root-tag"] != before["refs/tags/root-tag"] {
		t.Fatalf("tag changed despite CAS failure: before=%+v after=%+v", before["refs/tags/root-tag"], after["refs/tags/root-tag"])
	}
	// Master is writer's value, not a rewritten value from our plan.
	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v", err)
	}
	if state.Phase != "local-apply-started" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}
	for _, e := range state.Entries {
		if e.Ref == "refs/heads/master" && e.NewTip == after["refs/heads/master"].oid {
			t.Fatalf("master was rewritten to planned tip despite CAS mismatch")
		}
	}

	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if report.Phase != "local-apply-started" || report.LocalRefs != "diverged" {
		t.Fatalf("expected local-apply-started/diverged recovery, got %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupRefusesPlannedBranchDeletedBeforeTx(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "deleted")
	// Before the CAS transaction runs, simulate a concurrent writer deleting a
	// planned branch ref. The transaction must fail (old SHA no longer matches)
	// and must not apply rewritten tips to other refs.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then\n  %s -C %s update-ref -d refs/heads/master\n  : > %s\nfi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(marker), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(t.TempDir(), "backup.git")
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil {
		t.Fatalf("expected CAS/delete mismatch failure")
	}
	msg := err.Error()
	for _, needle := range []string{"outcome uncertain", "verify before retry"} {
		if !strings.Contains(msg, needle) {
			t.Fatalf("expected %q in error, got %v", needle, err)
		}
	}

	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup changed: %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	// Writer deleted master; tx must not have recreated/applied rewritten master.
	if _, ok := after["refs/heads/master"]; ok {
		t.Fatalf("master should remain deleted by writer, got %+v", after["refs/heads/master"])
	}
	// Tag was in the same tx and should remain unchanged (atomic failure).
	if after["refs/tags/root-tag"] != before["refs/tags/root-tag"] {
		t.Fatalf("tag changed despite CAS failure: before=%+v after=%+v", before["refs/tags/root-tag"], after["refs/tags/root-tag"])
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
		t.Fatalf("parse state: %v", err)
	}
	if state.Phase != "local-apply-started" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}

	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if report.Phase != "local-apply-started" || report.LocalRefs != "diverged" {
		t.Fatalf("expected local-apply-started/diverged recovery, got %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupRefusesPlannedTagMovedBeforeTx(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "moved-tag")
	// Before the CAS transaction runs, simulate a concurrent writer moving a
	// planned lightweight tag. The transaction must fail atomically and must not
	// apply rewritten branch tips.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then\n  head=$(%s -C %s rev-parse HEAD)\n  tree=$(%s -C %s rev-parse HEAD^{tree})\n  rogue=$(%s -C %s commit-tree \"$tree\" -p \"$head\" -m \"rogue tag move\")\n  %s -C %s update-ref refs/tags/root-tag \"$rogue\"\n  : > %s\nfi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(marker), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(t.TempDir(), "backup.git")
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil {
		t.Fatalf("expected CAS mismatch failure")
	}
	msg := err.Error()
	for _, needle := range []string{"outcome uncertain", "verify before retry"} {
		if !strings.Contains(msg, needle) {
			t.Fatalf("expected %q in error, got %v", needle, err)
		}
	}

	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup changed: %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	// Writer moved tag; CAS tx must not have applied rewritten tips.
	if after["refs/tags/root-tag"].oid == before["refs/tags/root-tag"].oid {
		t.Fatalf("fixture did not move tag")
	}
	// Master was in the same tx and should remain unchanged (atomic failure).
	if after["refs/heads/master"] != before["refs/heads/master"] {
		t.Fatalf("master changed despite CAS failure: before=%+v after=%+v", before["refs/heads/master"], after["refs/heads/master"])
	}
	// Tag is writer's value, not a rewritten value from our plan.
	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v", err)
	}
	if state.Phase != "local-apply-started" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}
	for _, e := range state.Entries {
		if e.Ref == "refs/tags/root-tag" && e.NewTip == after["refs/tags/root-tag"].oid {
			t.Fatalf("tag was rewritten to planned tip despite CAS mismatch")
		}
	}

	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if report.Phase != "local-apply-started" || report.LocalRefs != "diverged" {
		t.Fatalf("expected local-apply-started/diverged recovery, got %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupObjectTransferFailureKeepsOriginalRefs(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// Fail object transfer into source (hash-object -w) after the started marker
	// has been written by the backup wrapper hook. No ref mutation should occur.
	script := "#!/bin/sh\nset -eu\ncdir=\"\"; prev=\"\"\nfor a in \"$@\"; do\n  if [ \"$prev\" = \"-C\" ]; then cdir=\"$a\"; fi\n  if [ \"$a\" = \"hash-object\" ] && [ \"$cdir\" = " + strconv.Quote(src) + " ]; then\n    echo injected object-transfer failure >&2\n    exit 1\n  fi\n  prev=\"$a\"\ndone\nexec " + strconv.Quote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(t.TempDir(), "backup.git")
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || !strings.Contains(err.Error(), "transfer objects to source") {
		t.Fatalf("expected object-transfer failure, got %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("source refs changed after object-transfer failure: %v", err)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup changed: %v", err)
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
		t.Fatalf("parse state: %v", err)
	}
	if state.Phase != "local-apply-started" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	// Started marker exists but no refs moved; recovery must report original.
	if report.Phase != "local-apply-started" || report.LocalRefs != "original" {
		t.Fatalf("expected local-apply-started/original recovery, got %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupTxFailureBeforeApplyKeepsOriginalRefs(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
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
	// Fail the ref transaction command without running it. The wrapper must treat
	// this as uncertain (command failed) while leaving refs untouched.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then : > %s; echo injected tx failure >&2; exit 23; fi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	backup := filepath.Join(t.TempDir(), "backup.git")
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
		t.Fatalf("expected uncertain outcome, got %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("source refs changed when tx was not executed: %v", err)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil || !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup changed: %v", err)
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
		t.Fatalf("parse state: %v", err)
	}
	if state.Phase != "local-apply-started" || len(state.Entries) != len(before) {
		t.Fatalf("unexpected state: %+v", state)
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	// Conservative uncertainty: command failed before tx ran, refs remain original.
	if report.Phase != "local-apply-started" || report.LocalRefs != "original" {
		t.Fatalf("expected local-apply-started/original recovery, got %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupInterruptionAfterStartedMarker(t *testing.T) {
	// Bounded interruption evidence (not power-loss/fsync durability): kill the
	// helper process after local-apply-started marker is durably written but
	// before apply/transaction completes. The hook runs before object transfer and
	// ref mutation, so source refs must remain original; backup remains valid and
	// recovery must report the started marker with inspect-before-retry state.
	if os.Getenv("AI_REPO_SANITIZE_BT_BACKUP_HELPER") == "1" {
		source := os.Getenv("AI_REPO_SANITIZE_BT_SOURCE")
		backup := os.Getenv("AI_REPO_SANITIZE_BT_BACKUP")
		ready := os.Getenv("AI_REPO_SANITIZE_BT_READY")
		_, err := rewriteBranchesAndLightweightTagsWithBackupWithHook(source, backup, func([]LocalApplyDryRunEntry, RewriteEngineResult) error {
			if err := os.WriteFile(ready, []byte("ready\n"), 0o644); err != nil {
				return err
			}
			time.Sleep(30 * time.Second)
			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := t.TempDir()
	runGit(t, source, "init")
	runGit(t, source, "config", "user.name", "Test")
	runGit(t, source, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(source, "f.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "add", "f.txt")
	runGit(t, source, "commit", "-m", "subject\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, source, "tag", "v1")
	runGit(t, source, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(source, "f.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "commit", "-am", "feature tip")
	runGit(t, source, "checkout", "master")
	before, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}

	backup := filepath.Join(t.TempDir(), "mirror.git")
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(exe, "-test.run=TestRewriteBranchesAndTagsWithBackupInterruptionAfterStartedMarker$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"AI_REPO_SANITIZE_BT_BACKUP_HELPER=1",
		"AI_REPO_SANITIZE_BT_SOURCE="+source,
		"AI_REPO_SANITIZE_BT_BACKUP="+backup,
		"AI_REPO_SANITIZE_BT_READY="+ready,
	)
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper did not reach ready state: %v\n%s", err, out.String())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read state after interruption: %v\n%s", err, out.String())
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v\n%s", err, out.String())
	}
	if state.Phase != "local-apply-started" {
		t.Fatalf("state phase=%q want local-apply-started\n%s", state.Phase, out.String())
	}
	if len(state.Entries) == 0 {
		t.Fatalf("expected planned entries in started marker\n%s", out.String())
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup refs changed after interrupted run")
	}
	sourceRefs, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, sourceRefs) {
		t.Fatalf("source refs changed before apply (hook is pre-mutation): before=%v after=%v", before, sourceRefs)
	}
	rep, err := inspectLocalRewriteRecovery(source, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v (source refs=%v backup refs=%v)", err, sourceRefs, backupRefs)
	}
	if rep.Phase != "local-apply-started" {
		t.Fatalf("recovery phase=%q want local-apply-started", rep.Phase)
	}
	if rep.LocalRefs != "original" {
		t.Fatalf("recovery local refs=%q want original (interrupted before mutation)", rep.LocalRefs)
	}
}

func TestRewriteBranchesAndTagsWithBackupInterruptionAfterLockBeforeBackupReady(t *testing.T) {
	// Bounded interruption evidence (not power-loss/fsync durability): kill the
	// helper process while mirror clone (backup creation) is in progress, after
	// rewrite lock was acquired but before backup-ready marker is written.
	// Lock must remain (fail-closed, no silent break); no started marker exists;
	// source refs unchanged. A subsequent attempt must refuse because lock/backup
	// path exists.
	if os.Getenv("AI_REPO_SANITIZE_BT_LOCK_HELPER") == "1" {
		source := os.Getenv("AI_REPO_SANITIZE_BT_SOURCE")
		backup := os.Getenv("AI_REPO_SANITIZE_BT_BACKUP")
		ready := os.Getenv("AI_REPO_SANITIZE_BT_READY")
		realGit := os.Getenv("AI_REPO_SANITIZE_BT_REAL_GIT")
		bin := filepath.Join(os.Getenv("AI_REPO_SANITIZE_BT_BIN"), "git")
		// Delegate to real git except clone --mirror to backup: signal ready, sleep.
		script := fmt.Sprintf("#!/bin/sh\nset -eu\nclone=0\nfor a in \"$@\"; do [ \"$a\" != clone ] || clone=1; done\nif [ \"$clone\" = 1 ]; then\n  : > %s\n  sleep 30\nfi\nexec %s \"$@\"\n", ready, realGit)
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		_, err := rewriteBranchesAndLightweightTagsWithBackup(source, backup)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := t.TempDir()
	runGit(t, source, "init")
	runGit(t, source, "config", "user.name", "Test")
	runGit(t, source, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(source, "f.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "add", "f.txt")
	runGit(t, source, "commit", "-m", "subject")
	runGit(t, source, "tag", "v1")
	before, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}

	backup := filepath.Join(t.TempDir(), "mirror.git")
	ready := filepath.Join(t.TempDir(), "ready")
	binDir := t.TempDir()
	cmd := exec.Command(exe, "-test.run=TestRewriteBranchesAndTagsWithBackupInterruptionAfterLockBeforeBackupReady$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"AI_REPO_SANITIZE_BT_LOCK_HELPER=1",
		"AI_REPO_SANITIZE_BT_SOURCE="+source,
		"AI_REPO_SANITIZE_BT_BACKUP="+backup,
		"AI_REPO_SANITIZE_BT_READY="+ready,
		"AI_REPO_SANITIZE_BT_REAL_GIT="+realGit,
		"AI_REPO_SANITIZE_BT_BIN="+binDir,
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper did not reach ready state: %v\n%s", err, out.String())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	// Lock must remain (fail-closed; no silent break / no auto-cleanup).
	lockPath := rewriteLockPath(backup)
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("expected lock to remain after kill: %v\n%s", err, out.String())
	}
	// No started/backup-ready marker should exist.
	if _, err := os.Stat(backup + ".rewrite-state.json"); !os.IsNotExist(err) {
		t.Fatalf("expected no rewrite-state marker before backup-ready, got err=%v", err)
	}
	// Source refs unchanged.
	sourceRefs, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, sourceRefs) {
		t.Fatalf("source refs changed: before=%v after=%v", before, sourceRefs)
	}
	// Recovery must be inspectable (no auto-cleanup): lock present, backup/marker missing.
	report, err := inspectLocalRewriteRecovery(source, backup)
	if err != nil {
		t.Fatalf("inspect recovery after lock-held interruption: %v", err)
	}
	if !report.LockPresent || report.LockGuidance == "" {
		t.Fatalf("expected lock present with guidance, got %+v", report)
	}
	if report.Phase != "lock-held-backup-missing" || report.LocalRefs != "unknown" || report.HeadState != "unknown" {
		t.Fatalf("expected lock-held-backup-missing/unknown report, got %+v", report)
	}
	if !strings.Contains(report.LockMetadataError, "inspect backup") {
		t.Fatalf("expected backup-missing detail, got %+v", report)
	}

	// Subsequent attempt must refuse fail-closed (lock and/or partial backup path exists).
	_, err = rewriteBranchesAndLightweightTagsWithBackup(source, backup)
	if err == nil {
		t.Fatalf("expected refusal when lock/partial backup state exists")
	}
}

func TestRewriteBranchesAndTagsWithBackupInterruptionAfterBackupReadyBeforeStartedMarker(t *testing.T) {
	// Bounded interruption evidence (not power-loss/fsync durability): kill the
	// helper process after backup-ready marker is durably written but before the
	// local-apply-started marker is written and before object transfer/ref
	// mutation begins. The fake git intercepts the engine's pre-mutation clean-
	// worktree check (status --porcelain) once the backup-ready marker exists.
	// Expected: lock remains fail-closed, backup-ready marker remains, no
	// started marker, source refs unchanged, recovery reports backup-ready/matches-
	// backup with lock present.
	if os.Getenv("AI_REPO_SANITIZE_BT_READY_HELPER") == "1" {
		source := os.Getenv("AI_REPO_SANITIZE_BT_SOURCE")
		backup := os.Getenv("AI_REPO_SANITIZE_BT_BACKUP")
		ready := os.Getenv("AI_REPO_SANITIZE_BT_READY")
		realGit := os.Getenv("AI_REPO_SANITIZE_BT_REAL_GIT")
		bin := filepath.Join(os.Getenv("AI_REPO_SANITIZE_BT_BIN"), "git")
		// Delegate to real git except the first status --porcelain after
		// backup-ready marker exists (engine pre-mutation check). Then signal ready
		// and sleep until killed.
		script := fmt.Sprintf("#!/bin/sh\nset -eu\nstatus=0\nporcelain=0\nfor a in \"$@\"; do\n  [ \"$a\" != status ] || status=1\n  case \"$a\" in --porcelain*) porcelain=1 ;; esac\ndone\nstate=%s\nif [ \"$status\" = 1 ] && [ \"$porcelain\" = 1 ] && [ -f \"$state\" ] && grep -q '\"phase\":\"backup-ready\"' \"$state\" && [ ! -f %s ]; then\n  : > %s\n  sleep 30\nfi\nexec %s \"$@\"\n", strconv.Quote(backup+".rewrite-state.json"), strconv.Quote(ready), strconv.Quote(ready), strconv.Quote(realGit))
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		_, err := rewriteBranchesAndLightweightTagsWithBackup(source, backup)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := t.TempDir()
	runGit(t, source, "init")
	runGit(t, source, "config", "user.name", "Test")
	runGit(t, source, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(source, "f.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "add", "f.txt")
	runGit(t, source, "commit", "-m", "subject\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, source, "tag", "v1")
	runGit(t, source, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(source, "f.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "commit", "-am", "feature tip")
	runGit(t, source, "checkout", "master")
	before, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}

	backup := filepath.Join(t.TempDir(), "mirror.git")
	ready := filepath.Join(t.TempDir(), "ready")
	binDir := t.TempDir()
	cmd := exec.Command(exe, "-test.run=TestRewriteBranchesAndTagsWithBackupInterruptionAfterBackupReadyBeforeStartedMarker$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"AI_REPO_SANITIZE_BT_READY_HELPER=1",
		"AI_REPO_SANITIZE_BT_SOURCE="+source,
		"AI_REPO_SANITIZE_BT_BACKUP="+backup,
		"AI_REPO_SANITIZE_BT_READY="+ready,
		"AI_REPO_SANITIZE_BT_REAL_GIT="+realGit,
		"AI_REPO_SANITIZE_BT_BIN="+binDir,
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper did not reach ready state: %v\n%s", err, out.String())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	lockPath := rewriteLockPath(backup)
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("expected lock to remain after kill: %v\n%s", err, out.String())
	}
	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read state after interruption: %v\n%s", err, out.String())
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v\n%s", err, out.String())
	}
	if state.Phase != "backup-ready" {
		t.Fatalf("state phase=%q want backup-ready\n%s", state.Phase, out.String())
	}
	if len(state.Entries) != 0 {
		t.Fatalf("backup-ready marker should not contain planned entries: %+v", state)
	}

	backupRefs, err := refFingerprint(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup refs changed after interrupted run")
	}
	sourceRefs, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, sourceRefs) {
		t.Fatalf("source refs changed before apply: before=%v after=%v", before, sourceRefs)
	}

	report, err := inspectLocalRewriteRecovery(source, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if !report.LockPresent || report.LockGuidance == "" {
		t.Fatalf("expected lock present with guidance, got %+v", report)
	}
	if report.Phase != "backup-ready" || report.LocalRefs != "matches-backup" {
		t.Fatalf("expected backup-ready/matches-backup recovery, got %+v", report)
	}
	if report.WorktreeDirty {
		t.Fatalf("expected clean worktree in recovery report, got %+v", report)
	}

	// Subsequent attempt must refuse fail-closed (lock/backup/state paths exist).
	_, err = rewriteBranchesAndLightweightTagsWithBackup(source, backup)
	if err == nil {
		t.Fatalf("expected refusal when lock/backup-ready state exists")
	}
}

func TestRewriteBranchesAndTagsWithBackupInterruptionDuringObjectTransfer(t *testing.T) {
	// Bounded interruption evidence (not power-loss/fsync durability): kill the
	// helper process group while the source-repo object transfer (hash-object)
	// command is running, after local-apply-started marker was written. Refs must
	// remain original (transaction not started); backup unchanged; recovery
	// reports local-apply-started/original. Objects may have been partially/fully
	// written (object storage mutation is pre-ref-tx by design).
	if os.Getenv("AI_REPO_SANITIZE_BT_TRANSFER_HELPER") == "1" {
		source := os.Getenv("AI_REPO_SANITIZE_BT_SOURCE")
		backup := os.Getenv("AI_REPO_SANITIZE_BT_BACKUP")
		_, err := rewriteBranchesAndLightweightTagsWithBackup(source, backup)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := t.TempDir()
	runGit(t, source, "init")
	runGit(t, source, "config", "user.name", "Test")
	runGit(t, source, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(source, "f.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "add", "f.txt")
	runGit(t, source, "commit", "-m", "subject\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, source, "tag", "v1")
	before, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "mirror.git")
	ready := filepath.Join(t.TempDir(), "ready")
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nhash=0\nwrite=0\nstdinpaths=0\ntarget=0\nfor a in \"$@\"; do [ \"$a\" != hash-object ] || hash=1; [ \"$a\" != -w ] || write=1; [ \"$a\" != --stdin-paths ] || stdinpaths=1; [ \"$a\" != %s ] || target=1; done\nif [ \"$hash\" = 1 ] && [ \"$write\" = 1 ] && [ \"$stdinpaths\" = 1 ] && [ \"$target\" = 1 ] && [ ! -f %s ]; then : > %s; %s \"$@\" & child=$!; wait $child; exit $?; fi\nexec %s \"$@\"\n", strconv.Quote(source), strconv.Quote(ready), strconv.Quote(ready), strconv.Quote(realGit), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(exe, "-test.run=TestRewriteBranchesAndTagsWithBackupInterruptionDuringObjectTransfer$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"AI_REPO_SANITIZE_BT_TRANSFER_HELPER=1",
		"AI_REPO_SANITIZE_BT_SOURCE="+source,
		"AI_REPO_SANITIZE_BT_BACKUP="+backup,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		t.Fatalf("helper did not reach ready state: %v\n%s", err, out.String())
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Wait()

	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read state after interruption: %v\n%s", err, out.String())
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v\n%s", err, out.String())
	}
	if state.Phase != "local-apply-started" {
		t.Fatalf("state phase=%q want local-apply-started\n%s", state.Phase, out.String())
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup refs changed after interrupted transfer")
	}
	sourceRefs, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, sourceRefs) {
		t.Fatalf("source refs changed during interrupted object transfer: before=%v after=%v", before, sourceRefs)
	}
	rep, err := inspectLocalRewriteRecovery(source, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if rep.Phase != "local-apply-started" || rep.LocalRefs != "original" {
		t.Fatalf("recovery=%+v want local-apply-started/original", rep)
	}
}

func TestRewriteBranchesAndTagsWithBackupInterruptionDuringRefTransaction(t *testing.T) {
	// Bounded interruption evidence (not power-loss/fsync durability): kill the
	// helper process group while git update-ref --stdin transaction is running.
	// Atomic tx means refs should be original or fully applied; started marker is
	// preserved; backup unchanged; recovery must report local-apply-started.
	if os.Getenv("AI_REPO_SANITIZE_BT_TX_HELPER") == "1" {
		source := os.Getenv("AI_REPO_SANITIZE_BT_SOURCE")
		backup := os.Getenv("AI_REPO_SANITIZE_BT_BACKUP")
		_, err := rewriteBranchesAndLightweightTagsWithBackup(source, backup)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	source := t.TempDir()
	runGit(t, source, "init")
	runGit(t, source, "config", "user.name", "Test")
	runGit(t, source, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(source, "f.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, source, "add", "f.txt")
	runGit(t, source, "commit", "-m", "subject\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, source, "tag", "v1")
	before, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "mirror.git")
	ready := filepath.Join(t.TempDir(), "ready")
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\ntarget=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; [ \"$a\" != %s ] || target=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ \"$target\" = 1 ] && [ ! -f %s ]; then : > %s; %s \"$@\" & child=$!; wait $child; exit $?; fi\nexec %s \"$@\"\n", strconv.Quote(source), strconv.Quote(ready), strconv.Quote(ready), strconv.Quote(realGit), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(exe, "-test.run=TestRewriteBranchesAndTagsWithBackupInterruptionDuringRefTransaction$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"AI_REPO_SANITIZE_BT_TX_HELPER=1",
		"AI_REPO_SANITIZE_BT_SOURCE="+source,
		"AI_REPO_SANITIZE_BT_BACKUP="+backup,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		t.Fatalf("helper did not reach ready state: %v\n%s", err, out.String())
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Wait()

	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read state after interruption: %v\n%s", err, out.String())
	}
	var state struct {
		Phase   string                  `json:"phase"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatalf("parse state: %v\n%s", err, out.String())
	}
	if state.Phase != "local-apply-started" {
		t.Fatalf("state phase=%q want local-apply-started\n%s", state.Phase, out.String())
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, backupRefs) {
		t.Fatalf("backup refs changed after interrupted tx")
	}
	sourceRefs, err := refFingerprint(source)
	if err != nil {
		t.Fatal(err)
	}
	sameAsBefore := sameRefFingerprint(before, sourceRefs)
	sameAsPlanned := len(state.Entries) == len(sourceRefs)
	if sameAsPlanned {
		for _, e := range state.Entries {
			if got := sourceRefs[e.Ref]; got.oid != e.NewTip {
				sameAsPlanned = false
				break
			}
		}
	}
	if !sameAsBefore && !sameAsPlanned {
		t.Fatalf("source refs neither original nor fully planned after interrupted tx:\nbefore=%v\nplanned=%v\nafter=%v", before, state.Entries, sourceRefs)
	}
	rep, err := inspectLocalRewriteRecovery(source, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if rep.Phase != "local-apply-started" {
		t.Fatalf("recovery phase=%q want local-apply-started", rep.Phase)
	}
	if sameAsBefore && rep.LocalRefs != "original" {
		t.Fatalf("recovery=%+v want original for unchanged source", rep)
	}
	if sameAsPlanned && rep.LocalRefs != "rewritten" {
		t.Fatalf("recovery=%+v want rewritten for fully applied source", rep)
	}
}

func TestRewriteBranchesAndTagsWithBackupRefusesExistingLock(t *testing.T) {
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
	lockPath := rewriteLockPath(backup)
	if err := os.WriteFile(lockPath, []byte("{\"version\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || (!strings.Contains(err.Error(), "rewrite lock already exists") && !strings.Contains(err.Error(), "recovery state already exists")) {
		t.Fatalf("expected lock refusal, got %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("source refs changed: %v", err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should not exist, stat err=%v", err)
	}
	if _, err := os.Stat(backup + ".rewrite-state.json"); !os.IsNotExist(err) {
		t.Fatalf("state marker should not exist, stat err=%v", err)
	}
	b, err := os.ReadFile(lockPath)
	if err != nil || string(b) != "{\"version\":1}\n" {
		t.Fatalf("lock file changed: err=%v body=%q", err, string(b))
	}
}

func TestRewriteBranchesAndTagsWithBackupLockLifecycleOnSuccess(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
	backup := filepath.Join(t.TempDir(), "backup.git")
	lockPath := rewriteLockPath(backup)
	_, err := rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock should be removed on completed success, stat err=%v", err)
	}
	stateBytes, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase    string          `json:"phase"`
		LockPath string          `json:"lock_path"`
		Lock     rewriteLockInfo `json:"lock"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatal(err)
	}
	if state.Phase != "completed" || state.LockPath != lockPath {
		t.Fatalf("unexpected state lock metadata: %+v", state)
	}
	if state.Lock.SourceDir == "" || state.Lock.BackupDir != backup || state.Lock.HeadRef != "refs/heads/master" {
		t.Fatalf("unexpected lock metadata: %+v", state.Lock)
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatal(err)
	}
	if report.LockPresent || report.LockPath != lockPath {
		t.Fatalf("recovery should report no lock: %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupUncertainApplyKeepsLock(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "root-tag")
	backup := filepath.Join(t.TempDir(), "backup.git")
	lockPath := rewriteLockPath(backup)

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "failed")
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0\nstdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then : > %s; echo injected tx failure >&2; exit 23; fi\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || !strings.Contains(err.Error(), "outcome uncertain") {
		t.Fatalf("expected uncertain failure, got %v", err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock should remain after uncertain apply: %v", err)
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatal(err)
	}
	if !report.LockPresent || report.LockPath != lockPath {
		t.Fatalf("recovery should report lock present: %+v", report)
	}
	if report.Phase != "local-apply-started" {
		t.Fatalf("unexpected phase: %+v", report)
	}
}

func TestRewriteBranchesAndTagsWithBackupReleasesLockOnPreMutationFailure(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	backup := filepath.Join(t.TempDir(), "backup.git")
	lockPath := rewriteLockPath(backup)

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// Fail clone (backup creation) before backup-ready marker and before any
	// source ref mutation. Lock must not be left behind.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nif [ \"${1:-}\" = \"-c\" ] && [ \"${3:-}\" = \"clone\" ]; then echo injected clone failure >&2; exit 17; fi\nexec %s \"$@\"\n", strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = rewriteBranchesAndLightweightTagsWithBackup(src, backup)
	if err == nil || !strings.Contains(err.Error(), "clone local backup") {
		t.Fatalf("expected clone failure, got %v", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock should be released on pre-mutation failure, stat err=%v", err)
	}
}

func TestInspectLocalRewriteRecoveryReportsLockMetadataProblems(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	backup := filepath.Join(t.TempDir(), "backup.git")
	if _, err := rewriteBranchesAndLightweightTagsWithBackup(src, backup); err != nil {
		t.Fatalf("rewrite with backup: %v", err)
	}
	lockPath := rewriteLockPath(backup)
	bad := rewriteLockInfo{Version: 2, SourceDir: "/wrong", BackupDir: "/wrong", HeadRef: "refs/heads/nope", PID: 1, Host: "h", CreatedAt: "now"}
	b, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery: %v", err)
	}
	if !report.LockPresent || !report.LockReadable || !strings.Contains(report.LockMetadataError, "lock metadata mismatch") {
		t.Fatalf("expected metadata mismatch report, got %+v", report)
	}
	for _, want := range []string{"version=2", "backup_dir", "source_dir", "head_ref"} {
		if !strings.Contains(report.LockMetadataError, want) {
			t.Fatalf("missing %q in %q", want, report.LockMetadataError)
		}
	}
	if !strings.Contains(report.LockGuidance, "do not auto-delete") || !strings.Contains(report.LockGuidance, "no active rewrite owns it") {
		t.Fatalf("expected manual lock guidance, got %+v", report)
	}
	if err := os.WriteFile(lockPath, []byte("{not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err = inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("inspect recovery unreadable: %v", err)
	}
	if !report.LockPresent || report.LockReadable || !strings.Contains(report.LockMetadataError, "parse rewrite lock") {
		t.Fatalf("expected parse error report, got %+v", report)
	}
	if !strings.Contains(report.LockGuidance, "do not auto-delete") {
		t.Fatalf("expected manual lock guidance, got %+v", report)
	}
}
