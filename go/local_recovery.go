package sanitize

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// localRecoveryReport describes observed local refs only. It is not a recovery
// command, an atomic snapshot, or evidence of remote state.
type localRecoveryReport struct {
	Phase         string
	LocalRefs     string // matches-backup, original, rewritten, unchanged, mixed, or diverged
	WorktreeDirty bool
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
		return report, fmt.Errorf("resolve backup: %w", err)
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
		return report, fmt.Errorf("read recovery state: %w", err)
	}
	var state struct {
		Phase   string                  `json:"phase"`
		WorkDir string                  `json:"work_dir"`
		Entries []LocalApplyDryRunEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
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
	backupFingerprint, err := refFingerprint(backup)
	if err != nil {
		return report, err
	}
	backupScope := classifyRefScope(backupFingerprint)
	if backupScope.HasUnsupported || len(backupScope.Branches) == 0 {
		return report, fmt.Errorf("unsupported backup ref scope")
	}
	backupRefs := make(map[string]ObservedRemoteRef, len(backupFingerprint))
	for name, ref := range backupFingerprint {
		if !validBranchRef(name) || !validLeaseOID(ref.oid) {
			return report, fmt.Errorf("invalid backup ref %q", name)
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
	if _, err := PlanPublishLease(LocalApplyDryRun{Entries: state.Entries}, backupRefs); err != nil {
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
