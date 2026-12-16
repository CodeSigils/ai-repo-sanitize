package sanitize

import (
	"fmt"
	"os/exec"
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
