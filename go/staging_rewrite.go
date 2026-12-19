package sanitize

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Staging needs objects and refs, not a checkout. An empty template and an
// explicit hooks override prevent inherited hooks and checkout filters running.
func cloneForStaging(sourceDir, stagingDir string) error {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return err
	}
	source, err := filepath.Abs(sourceDir)
	if err != nil {
		return err
	}
	staging, err := filepath.Abs(stagingDir)
	if err != nil {
		return err
	}
	templateDir, err := os.MkdirTemp("", "ai-repo-sanitize-template-*")
	if err != nil {
		return fmt.Errorf("create staging template: %w", err)
	}
	defer os.RemoveAll(templateDir)
	cmd := exec.Command("git", "-c", "core.hooksPath="+os.DevNull, "clone", "--quiet", "--no-hardlinks", "--no-checkout", "--template="+templateDir, "--", source, staging)
	cmd.Dir = templateDir
	cmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=file", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git clone staging: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func updateStagingRef(stagingDir string, args ...string) error {
	_, err := git(stagingDir, append([]string{"-c", "core.hooksPath=" + os.DevNull, "update-ref"}, args...)...)
	return err
}

// StagingRewriteResult is experimental, non-wired evidence from an isolated
// staging-clone rewrite. It does not represent a source-repo rewrite or publish.
type StagingRewriteResult struct {
	Branch  string
	OldTip  string
	NewTip  string
	Entries []RewriteMapEntry
}

// rewriteBranchInStagingClone clones sourceDir into stagingDir, computes a
// rewrite map from the source snapshot, stores changed commit objects in the
// staging clone, and updates only the target local branch ref inside the
// staging clone. It never updates source refs and never pushes.
func rewriteBranchInStagingClone(sourceDir, stagingDir, branch string) (StagingRewriteResult, error) {
	res := StagingRewriteResult{Branch: branch}
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return res, err
	}
	if strings.TrimSpace(branch) == "" {
		return res, fmt.Errorf("branch name is required")
	}
	if err := requireRepo(sourceDir); err != nil {
		return res, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return res, err
	}
	// Read old tip from source using no-replace-objects; fail closed when missing.
	oldTipOut, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return res, fmt.Errorf("source branch %q: %w", branch, err)
	}
	res.OldTip = strings.TrimSpace(string(oldTipOut))

	// Create isolated disposable staging clone (local only). No hardlinks keeps
	// staging objects independent for this experiment.
	if err := cloneForStaging(sourceDir, stagingDir); err != nil {
		return res, err
	}

	entries, oldToNew, err := planRewriteMap(sourceDir, stagingDir)
	if err != nil {
		return res, err
	}
	res.Entries = entries
	newTip, ok := oldToNew[res.OldTip]
	if !ok {
		return res, fmt.Errorf("source tip %s missing from rewrite map (stale snapshot/ref mismatch)", res.OldTip)
	}
	res.NewTip = newTip

	// Fail closed if staging ref moved from the expected old tip.
	stagingTipOut, err := git(stagingDir, "--no-replace-objects", "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return res, fmt.Errorf("staging branch %q: %w", branch, err)
	}
	stagingTip := strings.TrimSpace(string(stagingTipOut))
	if stagingTip != res.OldTip {
		return res, fmt.Errorf("staging branch %q moved: expected %s got %s", branch, res.OldTip, stagingTip)
	}

	if newTip != res.OldTip {
		// Update only the staging-local branch ref with expected-old-value guard.
		if err := updateStagingRef(stagingDir, "refs/heads/"+branch, newTip, res.OldTip); err != nil {
			return res, fmt.Errorf("update staging ref %q: %w", branch, err)
		}
	}
	return res, nil
}

// rewriteAllBranchesInStagingClone rewrites all local branch refs in an
// isolated staging clone using one shared rewrite map. It fails closed when
// unsupported/non-branch refs are present (tags/notes/remotes/custom/replace).
// It never updates source refs and never pushes.
func rewriteAllBranchesInStagingClone(sourceDir, stagingDir string) ([]StagingRewriteResult, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return nil, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return nil, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return nil, err
	}
	refs, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, err
	}
	scope := classifyRefScope(refs)
	if scope.HasUnsupported {
		return nil, fmt.Errorf("unsupported ref scope for branch-only staging rewrite: %s", scope.UnsupportedSummary())
	}
	branches := append([]string{}, scope.Branches...)
	if len(branches) == 0 {
		return nil, fmt.Errorf("no local branch refs found")
	}

	if err := cloneForStaging(sourceDir, stagingDir); err != nil {
		return nil, err
	}
	// Clone creates local branch only for checked-out HEAD; ensure all source
	// local branches exist in staging at their source tips before planning/update.
	for _, ref := range branches {
		oldTipOut, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("source branch %q: %w", strings.TrimPrefix(ref, "refs/heads/"), err)
		}
		oldTip := strings.TrimSpace(string(oldTipOut))
		if err := updateStagingRef(stagingDir, ref, oldTip); err != nil {
			return nil, fmt.Errorf("prepare staging ref %q: %w", ref, err)
		}
	}

	entries, oldToNew, err := planRewriteMap(sourceDir, stagingDir)
	if err != nil {
		return nil, err
	}
	afterRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, err
	}
	if len(afterRefs) != len(refs) {
		return nil, fmt.Errorf("source refs changed during staging rewrite planning")
	}
	for name, before := range refs {
		after, ok := afterRefs[name]
		if !ok || after != before {
			return nil, fmt.Errorf("source ref changed during staging rewrite planning: %s", name)
		}
	}

	results := make([]StagingRewriteResult, 0, len(branches))
	for _, ref := range branches {
		branch := strings.TrimPrefix(ref, "refs/heads/")
		res := StagingRewriteResult{Branch: branch, Entries: entries}
		oldTipOut, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("source branch %q: %w", branch, err)
		}
		res.OldTip = strings.TrimSpace(string(oldTipOut))
		newTip, ok := oldToNew[res.OldTip]
		if !ok {
			return nil, fmt.Errorf("source tip %s for branch %q missing from rewrite map (stale snapshot/ref mismatch)", res.OldTip, branch)
		}
		res.NewTip = newTip
		stagingTipOut, err := git(stagingDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("staging branch %q: %w", branch, err)
		}
		stagingTip := strings.TrimSpace(string(stagingTipOut))
		if stagingTip != res.OldTip {
			return nil, fmt.Errorf("staging branch %q moved: expected %s got %s", branch, res.OldTip, stagingTip)
		}
		if newTip != res.OldTip {
			if err := updateStagingRef(stagingDir, ref, newTip, res.OldTip); err != nil {
				return nil, fmt.Errorf("update staging ref %q: %w", branch, err)
			}
		}
		results = append(results, res)
	}
	finalRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, err
	}
	if len(finalRefs) != len(refs) {
		return nil, fmt.Errorf("source refs changed during staging rewrite (result is snapshot-bound only)")
	}
	for name, before := range refs {
		after, ok := finalRefs[name]
		if !ok || after != before {
			return nil, fmt.Errorf("source ref changed during staging rewrite (result is snapshot-bound only): %s", name)
		}
	}
	return results, nil
}
