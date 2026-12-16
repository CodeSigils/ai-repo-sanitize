package sanitize

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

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
	if strings.TrimSpace(branch) == "" {
		return res, fmt.Errorf("branch name is required")
	}
	if err := requireRepo(sourceDir); err != nil {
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
	cmd := exec.Command("git", "clone", "--quiet", "--no-hardlinks", "--", sourceDir, stagingDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return res, fmt.Errorf("git clone staging: %w: %s", err, strings.TrimSpace(string(out)))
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
		if _, err := git(stagingDir, "update-ref", "refs/heads/"+branch, newTip, res.OldTip); err != nil {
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
	if err := requireRepo(sourceDir); err != nil {
		return nil, err
	}
	refs, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, err
	}
	branches := make([]string, 0, len(refs))
	for name, info := range refs {
		if strings.HasPrefix(name, "refs/heads/") {
			if info.symref != "" {
				return nil, fmt.Errorf("symbolic branch ref is unsupported: %s", name)
			}
			branches = append(branches, name)
			continue
		}
		return nil, fmt.Errorf("unsupported ref present for branch-only staging rewrite: %s", name)
	}
	if len(branches) == 0 {
		return nil, fmt.Errorf("no local branch refs found")
	}
	sort.Strings(branches)

	cmd := exec.Command("git", "clone", "--quiet", "--no-hardlinks", "--", sourceDir, stagingDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git clone staging: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// Clone creates local branch only for checked-out HEAD; ensure all source
	// local branches exist in staging at their source tips before planning/update.
	for _, ref := range branches {
		oldTipOut, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("source branch %q: %w", strings.TrimPrefix(ref, "refs/heads/"), err)
		}
		oldTip := strings.TrimSpace(string(oldTipOut))
		if _, err := git(stagingDir, "update-ref", ref, oldTip); err != nil {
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
			if _, err := git(stagingDir, "update-ref", ref, newTip, res.OldTip); err != nil {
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
