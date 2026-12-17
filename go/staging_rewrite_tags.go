package sanitize

import (
	"fmt"
	"strings"
)

type StagingTagRewriteResult struct {
	Tag    string
	OldOID string
	NewOID string
}

// rewriteBranchesAndLightweightCommitTagsInStagingClone is an experimental,
// non-wired staging rewrite. It rewrites local branches and lightweight tags
// whose targets are commits. It fails closed on annotated tags, symbolic refs,
// remotes, notes, replace refs, custom refs, or tag targets that are not commits
// in the rewritten map. It never updates source refs and never pushes.
func rewriteBranchesAndLightweightCommitTagsInStagingClone(sourceDir, stagingDir string) ([]StagingRewriteResult, []StagingTagRewriteResult, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return nil, nil, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return nil, nil, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return nil, nil, err
	}
	refs, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	scope := classifyRefScope(refs)
	// Allow only branches and tags at ref-scope level; tags validated below.
	if len(scope.Remotes) > 0 || len(scope.Notes) > 0 || len(scope.Replace) > 0 || len(scope.Symbolic) > 0 || len(scope.Other) > 0 {
		return nil, nil, fmt.Errorf("unsupported ref scope for branch+lightweight-tag staging rewrite: %s", scope.UnsupportedSummary())
	}
	branches := append([]string{}, scope.Branches...)
	if len(branches) == 0 {
		return nil, nil, fmt.Errorf("no local branch refs found")
	}
	// Validate tags are lightweight commit tags.
	for _, ref := range scope.Tags {
		info := refs[ref]
		if info.symref != "" {
			return nil, nil, fmt.Errorf("unsupported symbolic tag ref: %s", ref)
		}
		typOut, err := git(sourceDir, "--no-replace-objects", "cat-file", "-t", info.oid)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve tag target type %s (%s): %w", ref, info.oid, err)
		}
		typ := strings.TrimSpace(string(typOut))
		if typ != "commit" {
			return nil, nil, fmt.Errorf("unsupported tag object type for %s: %s (only lightweight commit tags supported)", ref, typ)
		}
	}

	if err := cloneForStaging(sourceDir, stagingDir); err != nil {
		return nil, nil, err
	}
	// Ensure all source local branches exist in staging at source tips.
	for _, ref := range branches {
		oldTipOut, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return nil, nil, fmt.Errorf("source branch %q: %w", strings.TrimPrefix(ref, "refs/heads/"), err)
		}
		oldTip := strings.TrimSpace(string(oldTipOut))
		if err := updateStagingRef(stagingDir, ref, oldTip); err != nil {
			return nil, nil, fmt.Errorf("prepare staging ref %q: %w", ref, err)
		}
	}
	// Ensure lightweight commit tags exist in staging at source OIDs.
	for _, ref := range scope.Tags {
		info := refs[ref]
		if err := updateStagingRef(stagingDir, ref, info.oid); err != nil {
			return nil, nil, fmt.Errorf("prepare staging tag %q: %w", ref, err)
		}
	}

	entries, oldToNew, err := planRewriteMap(sourceDir, stagingDir)
	if err != nil {
		return nil, nil, err
	}
	afterRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	if len(afterRefs) != len(refs) {
		return nil, nil, fmt.Errorf("source refs changed during staging rewrite planning")
	}
	for name, before := range refs {
		after, ok := afterRefs[name]
		if !ok || after != before {
			return nil, nil, fmt.Errorf("source ref changed during staging rewrite planning: %s", name)
		}
	}

	results := make([]StagingRewriteResult, 0, len(branches))
	for _, ref := range branches {
		branch := strings.TrimPrefix(ref, "refs/heads/")
		res := StagingRewriteResult{Branch: branch, Entries: entries}
		oldTipOut, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return nil, nil, fmt.Errorf("source branch %q: %w", branch, err)
		}
		res.OldTip = strings.TrimSpace(string(oldTipOut))
		newTip, ok := oldToNew[res.OldTip]
		if !ok {
			return nil, nil, fmt.Errorf("source tip %s for branch %q missing from rewrite map (stale snapshot/ref mismatch)", res.OldTip, branch)
		}
		res.NewTip = newTip
		stagingTipOut, err := git(stagingDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return nil, nil, fmt.Errorf("staging branch %q: %w", branch, err)
		}
		stagingTip := strings.TrimSpace(string(stagingTipOut))
		if stagingTip != res.OldTip {
			return nil, nil, fmt.Errorf("staging branch %q moved: expected %s got %s", branch, res.OldTip, stagingTip)
		}
		if newTip != res.OldTip {
			if err := updateStagingRef(stagingDir, ref, newTip, res.OldTip); err != nil {
				return nil, nil, fmt.Errorf("update staging ref %q: %w", branch, err)
			}
		}
		results = append(results, res)
	}

	tagResults := make([]StagingTagRewriteResult, 0, len(scope.Tags))
	for _, ref := range scope.Tags {
		info := refs[ref]
		oldOID := info.oid
		newOID, ok := oldToNew[oldOID]
		if !ok {
			return nil, nil, fmt.Errorf("tag target %s for %s missing from rewrite map (not a rewritten commit)", oldOID, ref)
		}
		stagingTagOut, err := git(stagingDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			// Tag may not have been copied by clone; but we created it above. Treat as mismatch.
			return nil, nil, fmt.Errorf("staging tag %q: %w", ref, err)
		}
		stagingTag := strings.TrimSpace(string(stagingTagOut))
		if stagingTag != oldOID {
			return nil, nil, fmt.Errorf("staging tag %q moved: expected %s got %s", ref, oldOID, stagingTag)
		}
		if newOID != oldOID {
			if err := updateStagingRef(stagingDir, ref, newOID, oldOID); err != nil {
				return nil, nil, fmt.Errorf("update staging tag %q: %w", ref, err)
			}
		}
		tagResults = append(tagResults, StagingTagRewriteResult{Tag: ref, OldOID: oldOID, NewOID: newOID})
	}

	finalRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	if len(finalRefs) != len(refs) {
		return nil, nil, fmt.Errorf("source refs changed during staging rewrite (result is snapshot-bound only)")
	}
	for name, before := range refs {
		after, ok := finalRefs[name]
		if !ok || after != before {
			return nil, nil, fmt.Errorf("source ref changed during staging rewrite (result is snapshot-bound only): %s", name)
		}
	}
	return results, tagResults, nil
}
