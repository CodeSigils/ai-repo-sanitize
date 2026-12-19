package sanitize

import (
	"bytes"
	"fmt"
	"strings"
)

// verifyStagingRewriteResult performs read-only verification of an experimental
// staging-clone rewrite result. It does not mutate source or staging refs and is
// not wired into Rewrite() or any CLI.
func verifyStagingRewriteResult(sourceDir, stagingDir string, result StagingRewriteResult) error {
	if strings.TrimSpace(result.Branch) == "" {
		return fmt.Errorf("branch name is required")
	}
	if err := requireRepo(sourceDir); err != nil {
		return fmt.Errorf("source repo: %w", err)
	}
	if err := requireRepo(stagingDir); err != nil {
		return fmt.Errorf("staging repo: %w", err)
	}
	if strings.TrimSpace(result.OldTip) == "" || strings.TrimSpace(result.NewTip) == "" {
		return fmt.Errorf("rewrite result tips are required")
	}

	oldToNew := map[string]string{}
	newToOlds := map[string][]string{}
	for _, e := range result.Entries {
		if strings.TrimSpace(e.OldSHA) == "" || strings.TrimSpace(e.NewSHA) == "" {
			return fmt.Errorf("rewrite result entry has empty SHA")
		}
		if prev, ok := oldToNew[e.OldSHA]; ok && prev != e.NewSHA {
			return fmt.Errorf("conflicting rewrite map entry for %s", e.OldSHA)
		}
		oldToNew[e.OldSHA] = e.NewSHA
		newToOlds[e.NewSHA] = append(newToOlds[e.NewSHA], e.OldSHA)
		if !e.Changed && e.OldSHA != e.NewSHA {
			return fmt.Errorf("unchanged entry maps %s to %s", e.OldSHA, e.NewSHA)
		}
	}

	mappedTip, ok := oldToNew[result.OldTip]
	if !ok {
		return fmt.Errorf("old tip %s missing from rewrite map", result.OldTip)
	}
	if mappedTip != result.NewTip {
		return fmt.Errorf("new tip mismatch: result=%s map=%s", result.NewTip, mappedTip)
	}

	sourceTip, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", "refs/heads/"+result.Branch+"^{commit}")
	if err != nil {
		return fmt.Errorf("source branch %q: %w", result.Branch, err)
	}
	if strings.TrimSpace(string(sourceTip)) != result.OldTip {
		return fmt.Errorf("source branch %q tip mismatch: got %s want %s", result.Branch, strings.TrimSpace(string(sourceTip)), result.OldTip)
	}

	stagingTip, err := git(stagingDir, "--no-replace-objects", "rev-parse", "--verify", "refs/heads/"+result.Branch+"^{commit}")
	if err != nil {
		return fmt.Errorf("staging branch %q: %w", result.Branch, err)
	}
	if strings.TrimSpace(string(stagingTip)) != result.NewTip {
		return fmt.Errorf("staging branch %q tip mismatch: got %s want %s", result.Branch, strings.TrimSpace(string(stagingTip)), result.NewTip)
	}

	reachable, err := git(stagingDir, "--no-replace-objects", "rev-list", "--reverse", result.NewTip)
	if err != nil {
		return fmt.Errorf("list staging reachable commits: %w", err)
	}
	reachableSHAs := strings.Fields(string(reachable))
	stagingObjs, err := readCommitObjectsBatch(stagingDir, reachableSHAs)
	if err != nil {
		return fmt.Errorf("read staging commits: %w", err)
	}
	// Batch-read source originals referenced by reachable rewritten commits.
	sourceNeed := []string{}
	sourceSeen := map[string]bool{}
	for _, sha := range reachableSHAs {
		for _, origSHA := range newToOlds[sha] {
			if !sourceSeen[origSHA] {
				sourceSeen[origSHA] = true
				sourceNeed = append(sourceNeed, origSHA)
			}
		}
	}
	sourceObjs, err := readCommitObjectsBatch(sourceDir, sourceNeed)
	if err != nil {
		return fmt.Errorf("read source commits: %w", err)
	}
	sourceBySHA := map[string]CommitObject{}
	for i, sha := range sourceNeed {
		sourceBySHA[sha] = sourceObjs[i]
	}
	seen := map[string]bool{}
	for i, sha := range reachableSHAs {
		seen[sha] = true
		obj := stagingObjs[i]
		if hasAttribution(obj.Message) {
			return fmt.Errorf("attribution remains in rewritten commit %s", sha)
		}
		origSHAs := newToOlds[sha]
		if len(origSHAs) == 0 {
			return fmt.Errorf("staging commit %s missing from rewrite map", sha)
		}
		for _, origSHA := range origSHAs {
			mapped := oldToNew[origSHA]
			if mapped != sha {
				return fmt.Errorf("staging commit %s does not match mapped SHA %s for original %s", sha, mapped, origSHA)
			}
			srcObj, ok := sourceBySHA[origSHA]
			if !ok {
				return fmt.Errorf("read source commit %s: missing from batch read", origSHA)
			}
			wantMsg := stripAttribution(srcObj.Message)
			if !bytes.Equal(obj.Message, wantMsg) {
				return fmt.Errorf("message mismatch for rewritten commit %s (orig %s)", sha, origSHA)
			}
			srcParents, err := commitParents(srcObj.Headers)
			if err != nil {
				return fmt.Errorf("source commit %s parents: %w", origSHA, err)
			}
			gotParents, err := commitParents(obj.Headers)
			if err != nil {
				return fmt.Errorf("staging commit %s parents: %w", sha, err)
			}
			if len(gotParents) != len(srcParents) {
				return fmt.Errorf("parent count mismatch for rewritten commit %s (orig %s)", sha, origSHA)
			}
			wantHeaders := srcObj.Headers
			for i := range srcParents {
				wantParent := oldToNew[srcParents[i]]
				if wantParent == "" {
					return fmt.Errorf("source parent %s missing from rewrite map for commit %s", srcParents[i], origSHA)
				}
				if gotParents[i] != wantParent {
					return fmt.Errorf("parent mismatch for rewritten commit %s (orig %s)", sha, origSHA)
				}
				if wantParent != srcParents[i] {
					wantHeaders = replaceCommitParent(wantHeaders, srcParents[i], wantParent)
				}
			}
			if !bytes.Equal(obj.Headers, wantHeaders) {
				return fmt.Errorf("headers mismatch for rewritten commit %s (orig %s)", sha, origSHA)
			}
		}
	}

	oldReachable, err := git(sourceDir, "--no-replace-objects", "rev-list", "--reverse", result.OldTip)
	if err != nil {
		return fmt.Errorf("list source reachable commits: %w", err)
	}
	for _, oldSHA := range strings.Fields(string(oldReachable)) {
		newSHA, ok := oldToNew[oldSHA]
		if !ok {
			return fmt.Errorf("source commit %s missing from rewrite map", oldSHA)
		}
		if !seen[newSHA] {
			return fmt.Errorf("mapped commit %s (orig %s) not reachable from rewritten tip %s", newSHA, oldSHA, result.NewTip)
		}
	}
	return nil
}
