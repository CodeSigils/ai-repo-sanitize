package sanitize

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
)

func readLocalPublishState(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, (4<<20)+1))
	closeErr := f.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(data) > 4<<20 {
		return nil, fmt.Errorf("recovery state exceeds size limit")
	}
	return data, nil
}

func requireNoLocalURLRewrites(dir string) error {
	cmd := exec.Command("git", "-C", dir, "config", "--local", "--get-regexp", `^url\..*\.(insteadof|pushinsteadof)$`)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil
		}
		return fmt.Errorf("inspect local URL rewrite configuration: %w", err)
	}
	if len(out) > 0 {
		return fmt.Errorf("local Git URL rewrites are unsupported for local publish")
	}
	return nil
}

func verifyLocalPublishGraph(source, backup string, dryRun LocalApplyDryRun, mapping []RewriteMapEntry) error {
	if len(mapping) == 0 {
		return fmt.Errorf("recovery state has no rewrite map")
	}
	staging, err := os.MkdirTemp("", "ai-repo-sanitize-backup-verify-*")
	if err != nil {
		return fmt.Errorf("create backup verification clone: %w", err)
	}
	defer os.RemoveAll(staging)
	if err := cloneForStaging(backup, staging); err != nil {
		return fmt.Errorf("clone backup for verification: %w", err)
	}
	for _, entry := range dryRun.Entries {
		if err := updateStagingRef(staging, entry.Ref, entry.OldTip); err != nil {
			return fmt.Errorf("prepare backup ref %s: %w", entry.Ref, err)
		}
	}
	for _, entry := range dryRun.Entries {
		result := StagingRewriteResult{Branch: strings.TrimPrefix(entry.Ref, "refs/heads/"), OldTip: entry.OldTip, NewTip: entry.NewTip, Entries: mapping}
		if err := verifyStagingRewriteResult(staging, source, result); err != nil {
			return fmt.Errorf("verify publish graph for %s: %w", entry.Ref, err)
		}
	}
	return nil
}

// publishLocalLeasePlan is a disposable-local-repository experiment. The
// caller supplies a previously verified plan and an explicit bare repository.
// It is not connected to the CLI and does not provide production recovery.
func publishLocalLeasePlan(sourceDir, backupDir, remoteDir string, dryRun LocalApplyDryRun, plan PublishLeasePlan, report io.Writer) error {
	if report == nil {
		return fmt.Errorf("publish lease report writer is required")
	}
	if len(plan.Entries) == 0 || len(dryRun.Entries) == 0 {
		return fmt.Errorf("publish plan is empty")
	}
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return err
	}
	if err := requireRepo(sourceDir); err != nil {
		return err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return err
	}
	if err := requireNoLocalURLRewrites(sourceDir); err != nil {
		return err
	}
	if !filepath.IsAbs(remoteDir) {
		return fmt.Errorf("local remote path must be absolute")
	}
	remote, err := filepath.EvalSymlinks(remoteDir)
	if err != nil {
		return fmt.Errorf("resolve local remote: %w", err)
	}
	bare, err := git(remote, "rev-parse", "--is-bare-repository")
	if err != nil || strings.TrimSpace(string(bare)) != "true" {
		return fmt.Errorf("local remote must be a bare repository")
	}
	if err := requireSupportedObjectFormat(remote); err != nil {
		return err
	}
	remoteAlternates, err := hasObjectAlternates(remote)
	if err != nil {
		return err
	}
	if remoteAlternates {
		return fmt.Errorf("local remote object alternates are unsupported")
	}
	remotePartial, err := hasPartialClone(remote)
	if err != nil {
		return err
	}
	if remotePartial {
		return fmt.Errorf("partial local remote is unsupported")
	}
	backup, err := filepath.EvalSymlinks(backupDir)
	if err != nil {
		return fmt.Errorf("resolve local backup: %w", err)
	}
	bare, err = git(backup, "rev-parse", "--is-bare-repository")
	if err != nil || strings.TrimSpace(string(bare)) != "true" {
		return fmt.Errorf("local backup must be a bare repository")
	}
	if err := requireSupportedObjectFormat(backup); err != nil {
		return err
	}
	alternates, err := hasObjectAlternates(backup)
	if err != nil {
		return err
	}
	if alternates {
		return fmt.Errorf("backup object alternates are unsupported")
	}
	partial, err := hasPartialClone(backup)
	if err != nil {
		return err
	}
	if partial {
		return fmt.Errorf("partial backup is unsupported")
	}
	for _, other := range []string{sourceDir, remote} {
		same, err := sameGitObjectStore(backup, other)
		if err != nil {
			return fmt.Errorf("verify backup isolation: %w", err)
		}
		if same {
			return fmt.Errorf("backup must have an independent object store")
		}
	}
	same, err := sameGitObjectStore(sourceDir, remote)
	if err != nil {
		return fmt.Errorf("verify local remote isolation: %w", err)
	}
	if same {
		return fmt.Errorf("local remote must have an independent object store")
	}
	if _, err := git(backup, "--no-replace-objects", "fsck", "--full", "--no-reflogs"); err != nil {
		return fmt.Errorf("verify backup objects: %w", err)
	}
	stateData, err := readLocalPublishState(backup + ".rewrite-state.json")
	if err != nil {
		return fmt.Errorf("read backup recovery state: %w", err)
	}
	var state struct {
		Phase      string                  `json:"phase"`
		WorkDir    string                  `json:"work_dir"`
		HeadRef    string                  `json:"head_ref"`
		Entries    []LocalApplyDryRunEntry `json:"entries"`
		RewriteMap []RewriteMapEntry       `json:"rewrite_map"`
	}
	err = json.Unmarshal(stateData, &state)
	if err != nil {
		return fmt.Errorf("read backup recovery state: %w", err)
	}
	root, err := git(sourceDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	source, err := filepath.EvalSymlinks(strings.TrimSuffix(string(root), "\n"))
	if err != nil {
		return err
	}
	if state.Phase != "completed" || state.WorkDir != source || !reflect.DeepEqual(state.Entries, dryRun.Entries) {
		return fmt.Errorf("backup recovery state does not match local rewrite plan")
	}
	if !validBranchRef(state.HeadRef) {
		return fmt.Errorf("backup recovery state has invalid HEAD")
	}
	if err := requireHeadSnapshot(sourceDir, state.HeadRef); err != nil {
		return fmt.Errorf("source HEAD differs from rewrite snapshot: %w", err)
	}
	if err := requireHeadSnapshot(backup, state.HeadRef); err != nil {
		return fmt.Errorf("backup HEAD differs from rewrite snapshot: %w", err)
	}
	backupRefs, err := ObserveLocalBranchRefs(backup)
	if err != nil {
		return err
	}
	backupPlan, err := PlanPublishLease(dryRun, backupRefs)
	if err != nil || !reflect.DeepEqual(backupPlan, plan) {
		return fmt.Errorf("backup refs do not match publish plan")
	}
	observed, err := ObserveLocalBranchRefs(remote)
	if err != nil {
		return err
	}
	want, err := PlanPublishLease(dryRun, observed)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(plan, want) {
		return fmt.Errorf("publish lease plan does not match verified dry-run and remote snapshot")
	}
	refs, err := refFingerprint(sourceDir)
	if err != nil {
		return err
	}
	scope := classifyRefScope(refs)
	if scope.HasUnsupported || len(scope.Branches) != len(plan.Entries) {
		return fmt.Errorf("source ref scope does not match publish plan")
	}
	for _, entry := range plan.Entries {
		if entry.Status != "changed" {
			return fmt.Errorf("unchanged refs are unsupported for local publish: %s", entry.Ref)
		}
		if info, ok := refs[entry.Ref]; !ok || info.oid != entry.NewTip {
			return fmt.Errorf("source ref does not match verified publish tip: %s", entry.Ref)
		}
	}
	if err := verifyLocalPublishGraph(sourceDir, backup, dryRun, state.RewriteMap); err != nil {
		return err
	}
	verifiedRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return err
	}
	if !sameRefFingerprint(refs, verifiedRefs) {
		return fmt.Errorf("source refs changed during publish graph verification")
	}
	verifiedBackup, err := ObserveLocalBranchRefs(backup)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(backupRefs, verifiedBackup) {
		return fmt.Errorf("backup refs changed during publish graph verification")
	}
	if err := requireHeadSnapshot(sourceDir, state.HeadRef); err != nil {
		return fmt.Errorf("source HEAD changed during publish graph verification: %w", err)
	}
	if err := requireHeadSnapshot(backup, state.HeadRef); err != nil {
		return fmt.Errorf("backup HEAD changed during publish graph verification: %w", err)
	}
	var output strings.Builder
	output.WriteString("local publish plan (push follows; disposable local remote only)\n")
	for _, entry := range plan.Entries {
		fmt.Fprintf(&output, "ref=%s expected_remote_old_tip=%s new_tip=%s status=%s\n", entry.Ref, entry.ExpectedRemoteOID, entry.NewTip, entry.Status)
	}
	text := output.String()
	if n, err := io.WriteString(report, text); err != nil {
		return fmt.Errorf("write publish plan: %w", err)
	} else if n != len(text) {
		return fmt.Errorf("write publish plan: %w", io.ErrShortWrite)
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return fmt.Errorf("source worktree changed after publish report: %w", err)
	}
	if err := requireNoLocalURLRewrites(sourceDir); err != nil {
		return err
	}
	if err := requireHeadSnapshot(sourceDir, state.HeadRef); err != nil {
		return fmt.Errorf("source HEAD changed after publish report: %w", err)
	}
	if err := requireHeadSnapshot(backup, state.HeadRef); err != nil {
		return fmt.Errorf("backup HEAD changed after publish report: %w", err)
	}
	currentRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return err
	}
	if !sameRefFingerprint(refs, currentRefs) {
		return fmt.Errorf("source refs changed after publish report")
	}
	currentBackup, err := ObserveLocalBranchRefs(backup)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(backupRefs, currentBackup) {
		return fmt.Errorf("backup refs changed after publish report")
	}
	currentState, err := readLocalPublishState(backup + ".rewrite-state.json")
	if err != nil {
		return fmt.Errorf("recheck backup recovery state: %w", err)
	}
	if !bytes.Equal(stateData, currentState) {
		return fmt.Errorf("backup recovery state changed after publish report")
	}
	if err := writeState(backup, map[string]any{"phase": "publish-started", "work_dir": source, "head_ref": state.HeadRef, "remote_dir": remote, "entries": dryRun.Entries, "rewrite_map": state.RewriteMap, "lease_plan": plan}); err != nil {
		return err
	}
	startedState, err := readLocalPublishState(backup + ".rewrite-state.json")
	if err != nil {
		return fmt.Errorf("read publish-started recovery state: %w", err)
	}
	var recorded struct {
		Phase      string                  `json:"phase"`
		WorkDir    string                  `json:"work_dir"`
		HeadRef    string                  `json:"head_ref"`
		RemoteDir  string                  `json:"remote_dir"`
		Entries    []LocalApplyDryRunEntry `json:"entries"`
		RewriteMap []RewriteMapEntry       `json:"rewrite_map"`
		LeasePlan  PublishLeasePlan        `json:"lease_plan"`
	}
	if err := json.Unmarshal(startedState, &recorded); err != nil {
		return fmt.Errorf("parse publish-started recovery state: %w", err)
	}
	if recorded.Phase != "publish-started" || recorded.WorkDir != source || recorded.HeadRef != state.HeadRef || recorded.RemoteDir != remote || !reflect.DeepEqual(recorded.Entries, dryRun.Entries) || !reflect.DeepEqual(recorded.RewriteMap, state.RewriteMap) || !reflect.DeepEqual(recorded.LeasePlan, plan) {
		return fmt.Errorf("publish-started recovery state does not match verified plan")
	}
	args := []string{"-C", sourceDir, "push", "--atomic", "--no-follow-tags", "--recurse-submodules=no"}
	for _, entry := range plan.Entries {
		args = append(args, "--force-with-lease="+entry.Ref+":"+entry.ExpectedRemoteOID)
	}
	args = append(args, "--", remote)
	for _, entry := range plan.Entries {
		args = append(args, entry.NewTip+":"+entry.Ref)
	}
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=file", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("local publish outcome uncertain; inspect remote before retrying: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := requireHeadSnapshot(sourceDir, state.HeadRef); err != nil {
		return fmt.Errorf("local publish verification failed; remote may have changed; inspect before retrying: %w", err)
	}
	if err := requireHeadSnapshot(backup, state.HeadRef); err != nil {
		return fmt.Errorf("local publish verification failed; remote may have changed; inspect before retrying: %w", err)
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return fmt.Errorf("local publish verification failed; remote may have changed; inspect before retrying: %w", err)
	}
	postSource, err := refFingerprint(sourceDir)
	if err != nil {
		return fmt.Errorf("local publish verification failed; remote may have changed; inspect before retrying: %w", err)
	}
	if !sameRefFingerprint(refs, postSource) {
		return fmt.Errorf("source refs changed during publish; remote may have changed; inspect before retrying")
	}
	postBackup, err := ObserveLocalBranchRefs(backup)
	if err != nil {
		return fmt.Errorf("local publish verification failed; remote may have changed; inspect before retrying: %w", err)
	}
	if !reflect.DeepEqual(backupRefs, postBackup) {
		return fmt.Errorf("backup refs changed during publish; remote may have changed; inspect before retrying")
	}
	postState, err := readLocalPublishState(backup + ".rewrite-state.json")
	if err != nil {
		return fmt.Errorf("local publish verification failed; remote may have changed; inspect before retrying: %w", err)
	}
	if !bytes.Equal(startedState, postState) {
		return fmt.Errorf("recovery state changed during publish; remote may have changed; inspect before retrying")
	}
	post, err := ObserveLocalBranchRefs(remote)
	if err != nil {
		return fmt.Errorf("local publish verification failed; inspect remote before retrying: %w", err)
	}
	if len(post) != len(plan.Entries) {
		return fmt.Errorf("local publish verification failed; remote ref set changed; inspect remote before retrying")
	}
	for _, entry := range plan.Entries {
		if ref, ok := post[entry.Ref]; !ok || ref.OID != entry.NewTip || ref.Symref != "" {
			return fmt.Errorf("local publish verification failed for %s; inspect remote before retrying", entry.Ref)
		}
	}
	if err := writeState(backup, map[string]any{"phase": "completed", "work_dir": source, "head_ref": state.HeadRef, "remote_dir": remote, "entries": dryRun.Entries, "rewrite_map": state.RewriteMap, "lease_plan": plan, "pushed": true}); err != nil {
		return err
	}
	return nil
}
