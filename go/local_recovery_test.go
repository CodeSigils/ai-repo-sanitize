package sanitize

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectLocalRewriteRecoveryClassifiesRefs(t *testing.T) {
	src, backup, _, root, dryRun, _, observed := multiLocalPublishFixture(t)
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil || report.Phase != "completed" || report.LocalRefs != "rewritten" || report.HeadState != "matches" || report.WorktreeDirty {
		t.Fatalf("unexpected completed state: %+v, %v", report, err)
	}
	canonical, err := filepath.EvalSymlinks(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeState(backup, map[string]any{"phase": "local-apply-started", "work_dir": canonical, "head_ref": "refs/heads/master", "entries": dryRun.Entries}); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "update-ref", "refs/heads/side", observed["refs/heads/side"].OID)
	report, err = inspectLocalRewriteRecovery(src, backup)
	if err != nil || report.LocalRefs != "mixed" {
		t.Fatalf("expected mixed state: %+v, %v", report, err)
	}
	runGit(t, src, "update-ref", "refs/heads/master", observed["refs/heads/master"].OID)
	report, err = inspectLocalRewriteRecovery(src, backup)
	if err != nil || report.LocalRefs != "original" {
		t.Fatalf("expected original state: %+v, %v", report, err)
	}
	runGit(t, src, "update-ref", "refs/heads/side", root)
	file := filepath.Join(src, "untracked")
	if err := os.WriteFile(file, []byte("preserve"), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeRefs, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	beforeMarker, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	report, err = inspectLocalRewriteRecovery(src, backup)
	if err != nil || report.LocalRefs != "diverged" || !report.WorktreeDirty {
		t.Fatalf("expected dirty diverged state: %+v, %v", report, err)
	}
	afterRefs, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(beforeRefs, afterRefs) {
		t.Fatalf("refs changed: %v", err)
	}
	afterMarker, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil || string(beforeMarker) != string(afterMarker) {
		t.Fatalf("marker changed: %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "preserve" {
		t.Fatalf("worktree changed: %q, %v", data, err)
	}
}

func TestInspectLocalRewriteRecoveryReportsHeadChanges(t *testing.T) {
	src, backup, _, _, _, _, _ := multiLocalPublishFixture(t)
	runGit(t, src, "symbolic-ref", "HEAD", "refs/heads/side")
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil || report.HeadState != "changed" {
		t.Fatalf("expected changed HEAD: %+v, %v", report, err)
	}
	runGit(t, src, "checkout", "-q", "--detach")
	report, err = inspectLocalRewriteRecovery(src, backup)
	if err != nil || report.HeadState != "detached" {
		t.Fatalf("expected detached HEAD: %+v, %v", report, err)
	}
}

func TestInspectLocalRewriteRecoveryBackupReadyAndInvalidMarker(t *testing.T) {
	src, backup, _, _, _, _, observed := multiLocalPublishFixture(t)
	for ref, value := range observed {
		runGit(t, src, "update-ref", ref, value.OID)
	}
	canonical, err := filepath.EvalSymlinks(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeState(backup, map[string]any{"phase": "backup-ready", "work_dir": canonical, "head_ref": "refs/heads/master"}); err != nil {
		t.Fatal(err)
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil || report.LocalRefs != "matches-backup" {
		t.Fatalf("expected matching snapshot: %+v, %v", report, err)
	}
	if err := os.WriteFile(backup+".rewrite-state.json", []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspectLocalRewriteRecovery(src, backup); err == nil {
		t.Fatal("expected invalid marker refusal")
	}
}

func TestInspectLocalRewriteRecoveryRejectsWrongWorktree(t *testing.T) {
	src, backup, _, _, _, _, _ := multiLocalPublishFixture(t)
	other := t.TempDir()
	runGit(t, other, "init", "-q", "--initial-branch", "master")
	runGit(t, other, "config", "user.name", "Test")
	runGit(t, other, "config", "user.email", "test@example.invalid")
	runGit(t, other, "commit", "--allow-empty", "-m", "root")
	if _, err := inspectLocalRewriteRecovery(other, backup); err == nil {
		t.Fatal("expected worktree mismatch refusal")
	}
	if _, err := inspectLocalRewriteRecovery(src, backup); err != nil {
		t.Fatal(err)
	}
}

func TestInspectLocalPublishRecoveryOriginalAndRewritten(t *testing.T) {
	src, backup, remote, dryRun, plan := localPublishFixture(t, false)
	completedMarker, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inspectLocalPublishRecovery(src, backup, remote); err == nil {
		t.Fatal("expected refusal before publish-started marker")
	}
	canonicalSource, err := filepath.EvalSymlinks(src)
	if err != nil {
		t.Fatal(err)
	}
	canonicalRemote, err := filepath.EvalSymlinks(remote)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeState(backup, map[string]any{"phase": "publish-started", "work_dir": canonicalSource, "head_ref": "refs/heads/master", "remote_dir": canonicalRemote, "entries": dryRun.Entries, "lease_plan": plan}); err != nil {
		t.Fatal(err)
	}
	report, err := inspectLocalPublishRecovery(src, backup, remote)
	if err != nil || report.Local.LocalRefs != "rewritten" || report.RemoteBranches != "original" {
		t.Fatalf("unexpected original remote: %+v, %v", report, err)
	}
	if err := os.WriteFile(backup+".rewrite-state.json", completedMarker, 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &output); err != nil {
		t.Fatal(err)
	}
	report, err = inspectLocalPublishRecovery(src, backup, remote)
	if err != nil || report.Local.LocalRefs != "rewritten" || report.RemoteBranches != "rewritten" {
		t.Fatalf("unexpected rewritten remote: %+v, %v", report, err)
	}
	other := filepath.Join(t.TempDir(), "other.git")
	runGit(t, filepath.Dir(other), "init", "--bare", "-q", other)
	if _, err := inspectLocalPublishRecovery(src, backup, other); err == nil {
		t.Fatal("expected remote identity refusal")
	}
}

func TestInspectLocalPublishRecoveryMixedAndDiverged(t *testing.T) {
	src, backup, remote, root, dryRun, plan, observed := multiLocalPublishFixture(t)
	var output bytes.Buffer
	if err := publishLocalLeasePlan(src, backup, remote, dryRun, plan, &output); err != nil {
		t.Fatal(err)
	}
	runGit(t, remote, "update-ref", "refs/heads/side", observed["refs/heads/side"].OID)
	report, err := inspectLocalPublishRecovery(src, backup, remote)
	if err != nil || report.RemoteBranches != "mixed" {
		t.Fatalf("expected mixed remote: %+v, %v", report, err)
	}
	runGit(t, remote, "update-ref", "refs/heads/side", root)
	before, err := refFingerprint(remote)
	if err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	report, err = inspectLocalPublishRecovery(src, backup, remote)
	if err != nil || report.RemoteBranches != "diverged" {
		t.Fatalf("expected diverged remote: %+v, %v", report, err)
	}
	after, err := refFingerprint(remote)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("remote changed: %v", err)
	}
	afterMarker, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil || !bytes.Equal(marker, afterMarker) {
		t.Fatalf("marker changed: %v", err)
	}
}

func TestInspectLocalRewriteRecoveryReportsLockWhenStateMissing(t *testing.T) {
	src, backup, _, _, _, _, _ := multiLocalPublishFixture(t)
	lock := rewriteLockPath(backup)
	if err := os.WriteFile(lock, []byte(`{"version":1,"source_dir":"`+src+`","backup_dir":"`+backup+`","head_ref":"refs/heads/master"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(backup + ".rewrite-state.json"); err != nil {
		t.Fatal(err)
	}
	report, err := inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("expected lock-only report, got error: %v", err)
	}
	if !report.LockPresent || report.LockGuidance == "" || report.Phase != "lock-held-state-missing" {
		t.Fatalf("unexpected report: %+v", report)
	}
	if report.LocalRefs != "unknown" || report.HeadState != "unknown" {
		t.Fatalf("expected unknown refs/head: %+v", report)
	}
	if report.LockMetadataError == "" {
		t.Fatalf("expected state read error detail: %+v", report)
	}
	if err := os.WriteFile(backup+".rewrite-state.json", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	report, err = inspectLocalRewriteRecovery(src, backup)
	if err != nil {
		t.Fatalf("expected lock-only unreadable report, got error: %v", err)
	}
	if report.Phase != "lock-held-state-unreadable" || !report.LockPresent || report.LockGuidance == "" {
		t.Fatalf("unexpected report: %+v", report)
	}
	if report.LockMetadataError == "" {
		t.Fatalf("expected parse error detail: %+v", report)
	}
}
