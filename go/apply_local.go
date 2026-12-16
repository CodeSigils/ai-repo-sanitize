package sanitize

import (
	"fmt"
	"strings"
)

// applyStagingRewriteToSourceBranches applies verified staging-rewrite results
// to local source branch refs as a single compare-and-swap transaction.
// Experimental, non-wired: no publish, no backup orchestration, no CLI.
func applyStagingRewriteToSourceBranches(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) error {
	if len(results) == 0 {
		return fmt.Errorf("no rewrite results")
	}
	afterRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return err
	}
	if len(afterRefs) != len(beforeRefs) {
		return fmt.Errorf("source refs changed before apply (snapshot mismatch)")
	}
	for name, before := range beforeRefs {
		after, ok := afterRefs[name]
		if !ok || after != before {
			return fmt.Errorf("source ref changed before apply (snapshot mismatch): %s", name)
		}
	}
	updates := []refUpdate{}
	for _, res := range results {
		if err := verifyStagingRewriteResult(sourceDir, stagingDir, res); err != nil {
			return fmt.Errorf("verify before apply (%s): %w", res.Branch, err)
		}
		ref := "refs/heads/" + res.Branch
		before, ok := beforeRefs[ref]
		if !ok {
			return fmt.Errorf("source ref missing from snapshot: %s", ref)
		}
		if before.oid != res.OldTip {
			return fmt.Errorf("snapshot tip mismatch for %s: snapshot=%s result=%s", ref, before.oid, res.OldTip)
		}
		if res.NewTip != res.OldTip {
			updates = append(updates, refUpdate{Ref: ref, Old: res.OldTip, New: res.NewTip})
		}
	}
	if len(updates) == 0 {
		return nil
	}
	// Transfer needed rewritten objects into source object store (no ref updates).
	seen := map[string]bool{}
	for _, res := range results {
		for _, e := range res.Entries {
			if e.OldSHA == e.NewSHA || seen[e.NewSHA] {
				continue
			}
			seen[e.NewSHA] = true
			obj, err := readCommitObject(stagingDir, e.NewSHA)
			if err != nil {
				return fmt.Errorf("read staging object %s: %w", e.NewSHA, err)
			}
			if _, err := writeCommitObjectToStaging(sourceDir, obj.Raw); err != nil {
				return fmt.Errorf("transfer object %s to source: %w", e.NewSHA, err)
			}
		}
	}
	if err := atomicUpdateRefs(sourceDir, updates); err != nil {
		return err
	}
	// Post-verify: source refs now match new tips.
	for _, res := range results {
		got, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", "refs/heads/"+res.Branch+"^{commit}")
		if err != nil {
			return fmt.Errorf("post-apply verify %s: %w", res.Branch, err)
		}
		if strings.TrimSpace(string(got)) != res.NewTip {
			return fmt.Errorf("post-apply tip mismatch for %s: got %s want %s", res.Branch, strings.TrimSpace(string(got)), res.NewTip)
		}
	}
	return nil
}
