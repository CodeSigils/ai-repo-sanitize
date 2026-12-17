package sanitize

import (
	"fmt"
	"os"
)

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
	before, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, err
	}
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
	if err := applyStagingRewriteToSourceBranches(sourceDir, staging, results, before); err != nil {
		return nil, err
	}
	return plan.Entries, nil
}
