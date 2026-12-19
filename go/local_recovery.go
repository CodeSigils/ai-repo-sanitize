package sanitize

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
)

// localRecoveryReport describes observed local refs only. It is not a recovery
// command, an atomic snapshot, or evidence of remote state.
type localRecoveryReport struct {
	Phase             string
	LocalRefs         string // matches-backup, original, rewritten, unchanged, mixed, or diverged
	HeadState         string // matches, changed, or detached
	WorktreeDirty     bool
	LockPresent       bool
	LockPath          string
	LockReadable      bool
	LockMetadataError string
	LockGuidance      string
}

type localPublishRecoveryReport struct {
	Local          localRecoveryReport
	RemoteBranches string // original, rewritten, mixed, or diverged
}

// inspectLocalPublishRecovery observes only an explicitly named local bare
// remote. It does not fetch, push, retry, or establish an atomic snapshot.
func inspectLocalPublishRecovery(sourceDir, backupDir, remoteDir string) (localPublishRecoveryReport, error) {
	var report localPublishRecoveryReport
	if !filepath.IsAbs(remoteDir) {
		return report, fmt.Errorf("local remote path must be absolute")
	}
	backup, err := filepath.EvalSymlinks(backupDir)
	if err != nil {
		return report, err
	}
	remote, err := filepath.EvalSymlinks(remoteDir)
	if err != nil {
		return report, err
	}
	marker, err := readLocalPublishState(backup + ".rewrite-state.json")
	if err != nil {
		return report, fmt.Errorf("read recovery state: %w", err)
	}
	local, err := inspectLocalRewriteRecovery(sourceDir, backup)
	if err != nil {
		return report, err
	}
	var state struct {
		Phase     string                  `json:"phase"`
		RemoteDir string                  `json:"remote_dir"`
		Entries   []LocalApplyDryRunEntry `json:"entries"`
		LeasePlan PublishLeasePlan        `json:"lease_plan"`
	}
	if err := json.Unmarshal(marker, &state); err != nil {
		return report, fmt.Errorf("parse recovery state: %w", err)
	}
	if (state.Phase != "publish-started" && state.Phase != "completed") || state.RemoteDir != remote {
		return report, fmt.Errorf("recovery state does not match local publish target")
	}
	bare, err := git(remote, "rev-parse", "--is-bare-repository")
	if err != nil || strings.TrimSpace(string(bare)) != "true" {
		return report, fmt.Errorf("local remote must be a bare repository")
	}
	if err := requireSupportedObjectFormat(remote); err != nil {
		return report, err
	}
	alternates, err := hasObjectAlternates(remote)
	if err != nil {
		return report, err
	}
	if alternates {
		return report, fmt.Errorf("local remote object alternates are unsupported")
	}
	partial, err := hasPartialClone(remote)
	if err != nil {
		return report, err
	}
	if partial {
		return report, fmt.Errorf("partial local remote is unsupported")
	}
	for _, other := range []string{sourceDir, backup} {
		same, err := sameGitObjectStore(remote, other)
		if err != nil {
			return report, err
		}
		if same {
			return report, fmt.Errorf("local remote must have an independent object store")
		}
	}
	if _, err := git(remote, "--no-replace-objects", "fsck", "--full", "--no-reflogs"); err != nil {
		return report, fmt.Errorf("verify local remote objects: %w", err)
	}
	backupRefs, err := ObserveLocalBranchRefs(backup)
	if err != nil {
		return report, err
	}
	plan, err := PlanPublishLease(LocalApplyDryRun{Entries: state.Entries}, backupRefs)
	if err != nil || !reflect.DeepEqual(plan, state.LeasePlan) {
		return report, fmt.Errorf("recovery lease plan does not match backup")
	}
	for _, entry := range plan.Entries {
		if entry.Status != "changed" {
			return report, fmt.Errorf("unchanged refs are unsupported in local publish recovery")
		}
	}
	observed, err := ObserveLocalBranchRefs(remote)
	if err != nil {
		return report, err
	}
	currentMarker, err := readLocalPublishState(backup + ".rewrite-state.json")
	if err != nil {
		return report, err
	}
	if !bytes.Equal(marker, currentMarker) {
		return report, fmt.Errorf("recovery state changed during inspection")
	}
	report.Local = local
	if len(observed) != len(plan.Entries) {
		report.RemoteBranches = "diverged"
		return report, nil
	}
	allOld, allNew, allRecognized := true, true, true
	for _, entry := range plan.Entries {
		ref, ok := observed[entry.Ref]
		if !ok || ref.Symref != "" {
			report.RemoteBranches = "diverged"
			return report, nil
		}
		old, new := ref.OID == entry.ExpectedRemoteOID, ref.OID == entry.NewTip
		allOld = allOld && old
		allNew = allNew && new
		allRecognized = allRecognized && (old || new)
	}
	switch {
	case allOld:
		report.RemoteBranches = "original"
	case allNew:
		report.RemoteBranches = "rewritten"
	case allRecognized:
		report.RemoteBranches = "mixed"
	default:
		report.RemoteBranches = "diverged"
	}
	return report, nil
}

func inspectLocalRewriteRecovery(sourceDir, backupDir string) (localRecoveryReport, error) {
	var report localRecoveryReport
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return report, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return report, err
	}
	backup, err := filepath.EvalSymlinks(backupDir)
	if err != nil {
		// Lock-held interruption can leave lock present before backup dir exists.
		lockPath := rewriteLockPath(backupDir)
		if _, lerr := os.Lstat(lockPath); lerr == nil {
			report.LockPresent = true
			report.LockPath = lockPath
			report.LockGuidance = "lock present: do not auto-delete; inspect refs, markers, and process evidence; remove manually only after confirming no active rewrite owns it"
			b, readErr := os.ReadFile(lockPath)
			if readErr != nil {
				report.LockMetadataError = fmt.Sprintf("read rewrite lock: %v", readErr)
			} else {
				var lockInfo rewriteLockInfo
				if jerr := json.Unmarshal(b, &lockInfo); jerr != nil {
					report.LockMetadataError = fmt.Sprintf("parse rewrite lock: %v", jerr)
				} else {
					report.LockReadable = true
				}
			}
			report.Phase = "lock-held-backup-missing"
			report.LocalRefs = "unknown"
			report.HeadState = "unknown"
			if report.LockMetadataError != "" {
				report.LockMetadataError += "; "
			}
			report.LockMetadataError += fmt.Sprintf("inspect backup: %v", err)
			return report, nil
		}
		return report, fmt.Errorf("resolve backup: %w", err)
	}
	lockPath := rewriteLockPath(backup)
	report.LockPath = lockPath
	var lockInfo rewriteLockInfo
	if _, err := os.Lstat(lockPath); err == nil {
		report.LockPresent = true
		report.LockGuidance = "lock present: do not auto-delete; inspect refs, markers, and process evidence; remove manually only after confirming no active rewrite owns it"
		b, readErr := os.ReadFile(lockPath)
		if readErr != nil {
			report.LockMetadataError = fmt.Sprintf("read rewrite lock: %v", readErr)
		} else if err := json.Unmarshal(b, &lockInfo); err != nil {
			report.LockMetadataError = fmt.Sprintf("parse rewrite lock: %v", err)
		} else {
			report.LockReadable = true
		}
	} else if !os.IsNotExist(err) {
		return report, fmt.Errorf("inspect rewrite lock: %w", err)
	}
	bare, err := git(backup, "rev-parse", "--is-bare-repository")
	if err != nil || strings.TrimSpace(string(bare)) != "true" {
		return report, fmt.Errorf("local backup must be a bare repository")
	}
	if err := requireSupportedObjectFormat(backup); err != nil {
		return report, err
	}
	alternates, err := hasObjectAlternates(backup)
	if err != nil {
		return report, err
	}
	if alternates {
		return report, fmt.Errorf("backup object alternates are unsupported")
	}
	partial, err := hasPartialClone(backup)
	if err != nil {
		return report, err
	}
	if partial {
		return report, fmt.Errorf("partial backup is unsupported")
	}
	same, err := sameGitObjectStore(sourceDir, backup)
	if err != nil {
		return report, err
	}
	if same {
		return report, fmt.Errorf("backup must have an independent object store")
	}
	if _, err := git(backup, "--no-replace-objects", "fsck", "--full", "--no-reflogs"); err != nil {
		return report, fmt.Errorf("verify backup objects: %w", err)
	}
	data, err := readLocalPublishState(backup + ".rewrite-state.json")
	if err != nil {
		if report.LockPresent {
			report.Phase = "lock-held-state-missing"
			report.LocalRefs = "unknown"
			report.HeadState = "unknown"
			if report.LockMetadataError != "" {
				report.LockMetadataError += "; "
			}
			report.LockMetadataError += fmt.Sprintf("read recovery state: %v", err)
			return report, nil
		}
		return report, fmt.Errorf("read recovery state: %w", err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		WorkDir string                  `json:"work_dir"`
		HeadRef string                  `json:"head_ref"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		if report.LockPresent {
			report.Phase = "lock-held-state-unreadable"
			report.LocalRefs = "unknown"
			report.HeadState = "unknown"
			if report.LockMetadataError != "" {
				report.LockMetadataError += "; "
			}
			report.LockMetadataError += fmt.Sprintf("parse recovery state: %v", err)
			return report, nil
		}
		return report, fmt.Errorf("parse recovery state: %w", err)
	}
	switch state.Phase {
	case "backup-ready", "local-apply-started", "publish-started", "completed":
	default:
		return report, fmt.Errorf("unsupported recovery phase %q", state.Phase)
	}
	root, err := git(sourceDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return report, err
	}
	source, err := filepath.EvalSymlinks(strings.TrimSuffix(string(root), "\n"))
	if err != nil {
		return report, err
	}
	if state.WorkDir != source {
		return report, fmt.Errorf("recovery state does not match source worktree")
	}
	if !validBranchRef(state.HeadRef) {
		return report, fmt.Errorf("recovery state has invalid HEAD")
	}
	if err := requireHeadSnapshot(backup, state.HeadRef); err != nil {
		return report, fmt.Errorf("backup HEAD differs from recovery state: %w", err)
	}
	currentHead, err := localHeadRef(source)
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return report, err
		}
		if _, verifyErr := git(source, "--no-replace-objects", "rev-parse", "--verify", "HEAD^{commit}"); verifyErr != nil {
			return report, fmt.Errorf("cannot inspect detached HEAD: %w", verifyErr)
		}
		report.HeadState = "detached"
	} else if currentHead == state.HeadRef {
		report.HeadState = "matches"
	} else {
		report.HeadState = "changed"
	}
	if report.LockPresent && report.LockReadable {
		var mismatches []string
		if lockInfo.Version != 1 {
			mismatches = append(mismatches, fmt.Sprintf("version=%d", lockInfo.Version))
		}
		if lockInfo.BackupDir != backup {
			mismatches = append(mismatches, "backup_dir")
		}
		if lockInfo.SourceDir != source {
			mismatches = append(mismatches, "source_dir")
		}
		if lockInfo.HeadRef != state.HeadRef {
			mismatches = append(mismatches, "head_ref")
		}
		if len(mismatches) > 0 {
			report.LockMetadataError = "lock metadata mismatch: " + strings.Join(mismatches, ", ")
		}
	}
	backupFingerprint, err := refFingerprint(backup)
	if err != nil {
		return report, err
	}
	backupScope := classifyRefScope(backupFingerprint)
	if len(backupScope.Branches) == 0 || len(backupScope.Remotes) > 0 || len(backupScope.Notes) > 0 || len(backupScope.Replace) > 0 || len(backupScope.Symbolic) > 0 || len(backupScope.Other) > 0 {
		return report, fmt.Errorf("unsupported backup ref scope")
	}
	backupRefs := make(map[string]ObservedRemoteRef, len(backupFingerprint))
	for name, ref := range backupFingerprint {
		if !validBranchOrTagRef(name) || !validLeaseOID(ref.oid) {
			return report, fmt.Errorf("invalid backup ref %q", name)
		}
		if ref.symref != "" {
			return report, fmt.Errorf("symbolic backup ref not supported: %s", name)
		}
		backupRefs[name] = ObservedRemoteRef{OID: ref.oid, Symref: ref.symref}
	}
	refs, err := refFingerprint(source)
	if err != nil {
		return report, err
	}
	status, err := git(source, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	if err != nil {
		return report, fmt.Errorf("inspect worktree: %w", err)
	}
	report.Phase = state.Phase
	report.WorktreeDirty = len(status) != 0
	if state.Phase == "backup-ready" {
		if len(state.Entries) != 0 {
			return localRecoveryReport{}, fmt.Errorf("backup-ready state unexpectedly contains ref updates")
		}
		if len(refs) != len(backupRefs) {
			report.LocalRefs = "diverged"
			return report, nil
		}
		for name, original := range backupRefs {
			current, ok := refs[name]
			if !ok || original.Symref != "" || current.symref != "" || current.oid != original.OID {
				report.LocalRefs = "diverged"
				return report, nil
			}
		}
		report.LocalRefs = "matches-backup"
		return report, nil
	}
	if _, err := planLocalRewriteLease(LocalApplyDryRun{Entries: state.Entries}, backupRefs); err != nil {
		return localRecoveryReport{}, fmt.Errorf("recovery plan does not match backup: %w", err)
	}
	if len(refs) != len(state.Entries) {
		report.LocalRefs = "diverged"
		return report, nil
	}
	allOld, allNew, allRecognized := true, true, true
	for _, entry := range state.Entries {
		current, ok := refs[entry.Ref]
		if !ok || current.symref != "" {
			report.LocalRefs = "diverged"
			return report, nil
		}
		old, new := current.oid == entry.OldTip, current.oid == entry.NewTip
		allOld = allOld && old
		allNew = allNew && new
		allRecognized = allRecognized && (old || new)
	}
	switch {
	case allOld && allNew:
		report.LocalRefs = "unchanged"
	case allOld:
		report.LocalRefs = "original"
	case allNew:
		report.LocalRefs = "rewritten"
	case allRecognized:
		report.LocalRefs = "mixed"
	default:
		report.LocalRefs = "diverged"
	}
	return report, nil
}
