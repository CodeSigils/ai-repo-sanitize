package sanitize

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type rewriteLockInfo struct {
	Version   int    `json:"version"`
	SourceDir string `json:"source_dir"`
	BackupDir string `json:"backup_dir"`
	HeadRef   string `json:"head_ref"`
	PID       int    `json:"pid"`
	Host      string `json:"host"`
	CreatedAt string `json:"created_at"`
}

func rewriteLockPath(backup string) string {
	return backup + ".rewrite.lock"
}

func acquireRewriteLock(lockPath string, info rewriteLockInfo) error {
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("rewrite lock already exists (inspect before retry): %s", lockPath)
		}
		return fmt.Errorf("create rewrite lock: %w", err)
	}
	_, writeErr := f.Write(b)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(lockPath)
		if writeErr != nil {
			return fmt.Errorf("write rewrite lock: %w", writeErr)
		}
		if syncErr != nil {
			return fmt.Errorf("sync rewrite lock: %w", syncErr)
		}
		return fmt.Errorf("close rewrite lock: %w", closeErr)
	}
	d, err := os.Open(filepath.Dir(lockPath))
	if err != nil {
		_ = os.Remove(lockPath)
		return fmt.Errorf("open lock dir: %w", err)
	}
	syncErr = d.Sync()
	closeErr = d.Close()
	if syncErr != nil {
		_ = os.Remove(lockPath)
		return fmt.Errorf("sync lock dir: %w", syncErr)
	}
	if closeErr != nil {
		_ = os.Remove(lockPath)
		return fmt.Errorf("close lock dir: %w", closeErr)
	}
	return nil
}

func releaseRewriteLock(lockPath string) error {
	if err := os.Remove(lockPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove rewrite lock: %w", err)
	}
	return nil
}

// rewriteLocalBranches composes the experimental branch-only staging and local
// apply path. It does not create a backup, publish, or provide crash recovery;
// callers must use disposable repositories. It is not connected to the CLI.
func rewriteLocalBranches(sourceDir string) ([]LocalApplyDryRunEntry, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return nil, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return nil, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return nil, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return nil, err
	}
	head, err := localHeadRef(sourceDir)
	if err != nil {
		return nil, err
	}
	before, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, err
	}
	if err := requireHeadInSnapshot(head, before); err != nil {
		return nil, err
	}
	return rewriteLocalBranchesFromSnapshot(sourceDir, before, head, nil)
}

func rewriteLocalBranchesFromSnapshot(sourceDir string, before map[string]refInfo, head string, beforeApply func([]LocalApplyDryRunEntry, []RewriteMapEntry) error) ([]LocalApplyDryRunEntry, error) {
	staging, err := os.MkdirTemp("", "ai-repo-sanitize-local-rewrite-*")
	if err != nil {
		return nil, fmt.Errorf("create temp staging dir: %w", err)
	}
	defer os.RemoveAll(staging)
	results, err := rewriteAllBranchesInStagingClone(sourceDir, staging)
	if err != nil {
		return nil, err
	}
	plan, err := planLocalBranchApplyDryRun(sourceDir, staging, results, before)
	if err != nil {
		return nil, err
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return nil, fmt.Errorf("HEAD changed during rewrite planning: %w", err)
	}
	if beforeApply != nil {
		if err := beforeApply(plan.Entries, results[0].Entries); err != nil {
			return nil, err
		}
	}
	if err := applyStagingRewriteForHead(sourceDir, staging, results, before, head); err != nil {
		return nil, err
	}
	return plan.Entries, nil
}

// rewriteLocalBranchesWithBackup is a local-only disposable-repository experiment.
// The backup is a separate mirror of the exact source ref snapshot. It does not
// publish or establish crash/power-loss recovery and is not connected to the CLI.
func rewriteLocalBranchesWithBackup(sourceDir, backupDir string) ([]LocalApplyDryRunEntry, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return nil, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return nil, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return nil, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return nil, err
	}
	head, err := localHeadRef(sourceDir)
	if err != nil {
		return nil, err
	}
	root, err := git(sourceDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("determine source worktree root: %w", err)
	}
	source, err := filepath.EvalSymlinks(strings.TrimSuffix(string(root), "\n"))
	if err != nil {
		return nil, fmt.Errorf("resolve source: %w", err)
	}
	backup, err := filepath.Abs(backupDir)
	if err != nil {
		return nil, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(backup))
	if err != nil {
		return nil, fmt.Errorf("resolve backup parent: %w", err)
	}
	backup = filepath.Join(parent, filepath.Base(backup))
	rel, err := filepath.Rel(source, backup)
	if err != nil {
		return nil, err
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return nil, fmt.Errorf("backup must be outside source worktree")
	}
	for _, path := range []string{backup, backup + ".rewrite-state.json", backup + ".rewrite-state.json.tmp"} {
		if _, err := os.Lstat(path); err == nil {
			return nil, fmt.Errorf("backup or recovery state already exists: %s", path)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	before, err := refFingerprint(source)
	if err != nil {
		return nil, err
	}
	scope := classifyRefScope(before)
	if scope.HasUnsupported {
		return nil, fmt.Errorf("unsupported ref scope for branch-only local rewrite")
	}
	if len(scope.Branches) == 0 {
		return nil, fmt.Errorf("no local branch refs found")
	}
	if err := requireHeadInSnapshot(head, before); err != nil {
		return nil, err
	}
	template, err := os.MkdirTemp("", "ai-repo-sanitize-backup-template-*")
	if err != nil {
		return nil, fmt.Errorf("create backup template: %w", err)
	}
	defer os.RemoveAll(template)
	cmd := exec.Command("git", "-c", "core.hooksPath="+os.DevNull, "clone", "--mirror", "--no-hardlinks", "--template="+template, "--", source, backup)
	cmd.Dir = template
	cmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=file", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("clone local backup (inspect destination before retry): %w: %s", err, strings.TrimSpace(string(out)))
	}
	if _, err := git(backup, "--no-replace-objects", "fsck", "--full", "--no-reflogs"); err != nil {
		return nil, fmt.Errorf("verify backup objects (inspect backup before retry): %w", err)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil {
		return nil, fmt.Errorf("inspect backup refs: %w", err)
	}
	currentRefs, err := refFingerprint(source)
	if err != nil {
		return nil, err
	}
	if !sameRefFingerprint(before, backupRefs) || !sameRefFingerprint(before, currentRefs) {
		return nil, fmt.Errorf("source or backup refs changed during backup; refusing rewrite")
	}
	if err := requireHeadSnapshot(source, head); err != nil {
		return nil, fmt.Errorf("source HEAD changed during backup: %w", err)
	}
	if err := requireHeadSnapshot(backup, head); err != nil {
		return nil, fmt.Errorf("backup HEAD does not match source: %w", err)
	}
	if err := writeState(backup, map[string]any{"phase": "backup-ready", "work_dir": source, "head_ref": head}); err != nil {
		return nil, err
	}
	var rewriteMap []RewriteMapEntry
	entries, err := rewriteLocalBranchesFromSnapshot(source, before, head, func(entries []LocalApplyDryRunEntry, mapping []RewriteMapEntry) error {
		rewriteMap = mapping
		return writeState(backup, map[string]any{"phase": "local-apply-started", "work_dir": source, "head_ref": head, "entries": entries, "rewrite_map": mapping})
	})
	if err != nil {
		return nil, fmt.Errorf("local rewrite failed; inspect backup, worktree and refs before retrying: %w", err)
	}
	if err := writeState(backup, map[string]any{"phase": "completed", "work_dir": source, "head_ref": head, "entries": entries, "rewrite_map": rewriteMap}); err != nil {
		return nil, err
	}
	return entries, nil
}

// rewriteBranchesAndLightweightTagsWithBackup is a local-only disposable-repository
// experiment for the experimental branch+tag engine. The backup is a separate
// mirror of the exact source ref snapshot. It records recovery markers around the
// local apply but does not publish, establish crash/power-loss recovery, or wire
// the engine into the CLI.
func rewriteBranchesAndLightweightTagsWithBackup(sourceDir, backupDir string) (RewriteEngineResult, error) {
	return rewriteBranchesAndLightweightTagsWithBackupWithHook(sourceDir, backupDir, nil)
}

func rewriteBranchesAndLightweightTagsWithBackupWithHook(sourceDir, backupDir string, beforeApply BranchTagRewriteBeforeApply) (RewriteEngineResult, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return RewriteEngineResult{}, err
	}
	head, err := localHeadRef(sourceDir)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	root, err := git(sourceDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return RewriteEngineResult{}, fmt.Errorf("determine source worktree root: %w", err)
	}
	source, err := filepath.EvalSymlinks(strings.TrimSuffix(string(root), "\n"))
	if err != nil {
		return RewriteEngineResult{}, fmt.Errorf("resolve source: %w", err)
	}
	backup, err := filepath.Abs(backupDir)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(backup))
	if err != nil {
		return RewriteEngineResult{}, fmt.Errorf("resolve backup parent: %w", err)
	}
	backup = filepath.Join(parent, filepath.Base(backup))
	rel, err := filepath.Rel(source, backup)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return RewriteEngineResult{}, fmt.Errorf("backup must be outside source worktree")
	}
	lockPath := rewriteLockPath(backup)
	for _, path := range []string{backup, backup + ".rewrite-state.json", backup + ".rewrite-state.json.tmp", lockPath} {
		if _, err := os.Lstat(path); err == nil {
			return RewriteEngineResult{}, fmt.Errorf("backup or recovery state already exists: %s", path)
		} else if !os.IsNotExist(err) {
			return RewriteEngineResult{}, err
		}
	}
	host, _ := os.Hostname()
	lock := rewriteLockInfo{
		Version:   1,
		SourceDir: source,
		BackupDir: backup,
		HeadRef:   head,
		PID:       os.Getpid(),
		Host:      host,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := acquireRewriteLock(lockPath, lock); err != nil {
		return RewriteEngineResult{}, err
	}
	started := false
	completed := false
	defer func() {
		if started && !completed {
			return
		}
		_ = releaseRewriteLock(lockPath)
	}()
	before, err := refFingerprint(source)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	scope := classifyRefScope(before)
	if len(scope.Remotes) > 0 || len(scope.Notes) > 0 || len(scope.Replace) > 0 || len(scope.Symbolic) > 0 || len(scope.Other) > 0 {
		return RewriteEngineResult{}, fmt.Errorf("unsupported ref scope for local branch+tag rewrite: %s", engineUnsupportedScopeSummary(scope))
	}
	if len(scope.Branches) == 0 {
		return RewriteEngineResult{}, fmt.Errorf("no local branch refs found")
	}
	if err := requireHeadInSnapshot(head, before); err != nil {
		return RewriteEngineResult{}, err
	}
	template, err := os.MkdirTemp("", "ai-repo-sanitize-backup-template-*")
	if err != nil {
		return RewriteEngineResult{}, fmt.Errorf("create backup template: %w", err)
	}
	defer os.RemoveAll(template)
	cmd := exec.Command("git", "-c", "core.hooksPath="+os.DevNull, "clone", "--mirror", "--no-hardlinks", "--template="+template, "--", source, backup)
	cmd.Dir = template
	cmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=file", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("clone local backup (inspect destination before retry): %w: %s", err, strings.TrimSpace(string(out)))
	}
	if _, err := git(backup, "--no-replace-objects", "fsck", "--full", "--no-reflogs"); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("verify backup objects (inspect backup before retry): %w", err)
	}
	backupRefs, err := refFingerprint(backup)
	if err != nil {
		return RewriteEngineResult{}, fmt.Errorf("inspect backup refs: %w", err)
	}
	currentRefs, err := refFingerprint(source)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	if !sameRefFingerprint(before, backupRefs) || !sameRefFingerprint(before, currentRefs) {
		return RewriteEngineResult{}, fmt.Errorf("source or backup refs changed during backup; refusing rewrite")
	}
	if err := requireHeadSnapshot(source, head); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("source HEAD changed during backup: %w", err)
	}
	if err := requireHeadSnapshot(backup, head); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("backup HEAD does not match source: %w", err)
	}
	lockMeta := map[string]any{"lock_path": lockPath, "lock": lock}
	if err := writeState(backup, map[string]any{"phase": "backup-ready", "work_dir": source, "head_ref": head, "lock_path": lockPath, "lock": lock}); err != nil {
		return RewriteEngineResult{}, err
	}
	_ = lockMeta
	staging, err := os.MkdirTemp("", "ai-repo-sanitize-local-bt-rewrite-*")
	if err != nil {
		return RewriteEngineResult{}, fmt.Errorf("create temp staging dir: %w", err)
	}
	defer os.RemoveAll(staging)

	var entries []LocalApplyDryRunEntry
	res, err := applyBranchAndLightweightTagRewriteToSourceWithHook(source, staging, func(planned []LocalApplyDryRunEntry, result RewriteEngineResult) error {
		entries = planned
		if err := writeState(backup, map[string]any{"phase": "local-apply-started", "work_dir": source, "head_ref": head, "entries": planned, "lock_path": lockPath, "lock": lock}); err != nil {
			return err
		}
		started = true
		if beforeApply != nil {
			return beforeApply(planned, result)
		}
		return nil
	})
	if err != nil {
		return RewriteEngineResult{}, fmt.Errorf("local rewrite failed; inspect backup, worktree and refs before retrying: %w", err)
	}
	if err := writeState(backup, map[string]any{"phase": "completed", "work_dir": source, "head_ref": head, "entries": entries, "lock_path": lockPath, "lock": lock}); err != nil {
		return RewriteEngineResult{}, err
	}
	completed = true
	if err := releaseRewriteLock(lockPath); err != nil {
		return RewriteEngineResult{}, err
	}
	return res, nil
}
