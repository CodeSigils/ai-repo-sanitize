package sanitize

import (
	"bytes"
	"fmt"
	"strings"
)

// RewriteEngineResult is experimental, non-wired evidence from a local
// branch+lightweight-tag rewrite apply. It is not a canonical Rewrite() result.
type RewriteEngineResult struct {
	Branches []StagingRewriteResult
	Tags     []StagingTagRewriteResult
}

// applyBranchAndLightweightTagRewriteToSource is an experimental, non-wired
// local rewrite path for the narrow scope already proven in staging:
// local branches + lightweight commit tags only. It fails closed on unsupported
// ref scope, dirty worktree, missing/changed snapshots, verification errors,
// and ref-transaction uncertainty.
//
// Safety contract:
//   - no push, no publish, no CLI wiring, no cutover
//   - snapshot-bound: source refs/HEAD scope must remain unchanged until CAS tx
//   - verifies staging branch rewrite results before mutation
//   - verifies lightweight tag remap targets before mutation
//   - transfers needed rewritten commit objects before ref mutation
//   - applies all known local branch and lightweight-tag refs in one CAS
//     transaction, including unchanged refs (expected-old-value guard)
//   - cannot freeze creation of new refs outside the known ref set; callers must
//     inspect repository state on uncertainty
func applyBranchAndLightweightTagRewriteToSource(sourceDir, stagingDir string) (RewriteEngineResult, error) {
	var res RewriteEngineResult
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return res, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return res, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return res, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return res, err
	}

	beforeRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return res, err
	}
	scope := classifyRefScope(beforeRefs)
	if len(scope.Remotes) > 0 || len(scope.Notes) > 0 || len(scope.Replace) > 0 || len(scope.Symbolic) > 0 || len(scope.Other) > 0 {
		return res, fmt.Errorf("unsupported ref scope for local branch+tag apply: %s", scope.UnsupportedSummary())
	}
	if len(scope.Branches) == 0 {
		return res, fmt.Errorf("no local branch refs in snapshot")
	}

	branchResults, tagResults, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(sourceDir, stagingDir)
	if err != nil {
		return res, err
	}
	res.Branches = branchResults
	res.Tags = tagResults

	plan, err := planBranchAndTagApply(sourceDir, stagingDir, beforeRefs, branchResults, tagResults)
	if err != nil {
		return res, err
	}

	if err := requireCleanWorktree(sourceDir); err != nil {
		return res, fmt.Errorf("worktree changed during apply verification: %w", err)
	}

	// Transfer needed rewritten objects before ref mutation.
	needed := []string{}
	seenSHA := map[string]bool{}
	for _, br := range branchResults {
		for _, e := range br.Entries {
			if e.OldSHA == e.NewSHA || seenSHA[e.NewSHA] {
				continue
			}
			seenSHA[e.NewSHA] = true
			needed = append(needed, e.NewSHA)
		}
	}
	if len(needed) > 0 {
		objs, err := readCommitObjectsBatch(stagingDir, needed)
		if err != nil {
			return res, fmt.Errorf("read staging objects for transfer: %w", err)
		}
		raws := make([][]byte, len(objs))
		for i, obj := range objs {
			raws[i] = obj.Raw
		}
		if _, err := writeCommitObjectsToStagingBatch(sourceDir, raws); err != nil {
			return res, fmt.Errorf("transfer rewritten objects to source: %w", err)
		}
	}

	if len(plan.Updates) == 0 {
		return res, nil
	}
	if err := atomicUpdateRefs(sourceDir, plan.Updates); err != nil {
		return res, err
	}

	// Post-verify: source refs now match new tips/OIDs and ref set is unchanged.
	after, err := refFingerprint(sourceDir)
	if err != nil {
		return res, fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): %w; updates=%s", err, formatRefUpdates(plan.Updates))
	}
	if len(after) != len(beforeRefs) {
		return res, fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): ref count changed (%d -> %d); updates=%s", len(beforeRefs), len(after), formatRefUpdates(plan.Updates))
	}
	for name, before := range beforeRefs {
		got, ok := after[name]
		if !ok {
			return res, fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): missing ref %s; updates=%s", name, formatRefUpdates(plan.Updates))
		}
		if got.symref != before.symref {
			return res, fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): symref changed for %s; updates=%s", name, formatRefUpdates(plan.Updates))
		}
	}
	for name := range after {
		if _, ok := beforeRefs[name]; !ok {
			return res, fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): unexpected new ref %s; updates=%s", name, formatRefUpdates(plan.Updates))
		}
	}
	for _, u := range plan.Updates {
		got := after[u.Ref]
		if got.oid != u.New {
			return res, fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): tip mismatch for %s: got %s want %s; updates=%s", u.Ref, got.oid, u.New, formatRefUpdates(plan.Updates))
		}
	}

	return res, nil
}

type branchTagApplyPlan struct {
	Updates []refUpdate
}

func planBranchAndTagApply(sourceDir, stagingDir string, beforeRefs map[string]refInfo, branchResults []StagingRewriteResult, tagResults []StagingTagRewriteResult) (branchTagApplyPlan, error) {
	scope := classifyRefScope(beforeRefs)
	if len(scope.Remotes) > 0 || len(scope.Notes) > 0 || len(scope.Replace) > 0 || len(scope.Symbolic) > 0 || len(scope.Other) > 0 {
		return branchTagApplyPlan{}, fmt.Errorf("unsupported ref scope for local branch+tag apply: %s", scope.UnsupportedSummary())
	}
	branchRefs := map[string]bool{}
	for _, ref := range scope.Branches {
		branchRefs[ref] = true
	}
	tagRefs := map[string]bool{}
	for _, ref := range scope.Tags {
		tagRefs[ref] = true
	}
	if len(branchRefs) == 0 {
		return branchTagApplyPlan{}, fmt.Errorf("no local branch refs in snapshot")
	}
	if len(branchResults) != len(branchRefs) {
		return branchTagApplyPlan{}, fmt.Errorf("branch rewrite results do not match snapshot branch scope: got %d results for %d branches", len(branchResults), len(branchRefs))
	}
	if len(tagResults) != len(tagRefs) {
		return branchTagApplyPlan{}, fmt.Errorf("tag rewrite results do not match snapshot tag scope: got %d results for %d tags", len(tagResults), len(tagRefs))
	}

	seenBranches := map[string]bool{}
	branchByRef := map[string]StagingRewriteResult{}
	for _, br := range branchResults {
		name := strings.TrimSpace(br.Branch)
		if name == "" {
			return branchTagApplyPlan{}, fmt.Errorf("rewrite result has empty branch name")
		}
		ref := "refs/heads/" + name
		if seenBranches[ref] {
			return branchTagApplyPlan{}, fmt.Errorf("duplicate rewrite result for %s", ref)
		}
		seenBranches[ref] = true
		before, ok := beforeRefs[ref]
		if !ok {
			return branchTagApplyPlan{}, fmt.Errorf("rewrite result does not match snapshot branch scope: %s", ref)
		}
		if br.OldTip != before.oid {
			return branchTagApplyPlan{}, fmt.Errorf("snapshot tip mismatch for %s: snapshot=%s result=%s", ref, before.oid, br.OldTip)
		}
		branchByRef[ref] = br
	}
	for ref := range branchRefs {
		if !seenBranches[ref] {
			return branchTagApplyPlan{}, fmt.Errorf("missing rewrite result for snapshot branch: %s", ref)
		}
	}

	seenTags := map[string]bool{}
	tagByRef := map[string]StagingTagRewriteResult{}
	for _, tr := range tagResults {
		ref := strings.TrimSpace(tr.Tag)
		if ref == "" {
			return branchTagApplyPlan{}, fmt.Errorf("tag rewrite result has empty ref")
		}
		if seenTags[ref] {
			return branchTagApplyPlan{}, fmt.Errorf("duplicate tag rewrite result for %s", ref)
		}
		seenTags[ref] = true
		before, ok := beforeRefs[ref]
		if !ok || !strings.HasPrefix(ref, "refs/tags/") {
			return branchTagApplyPlan{}, fmt.Errorf("tag rewrite result does not match snapshot tag scope: %s", ref)
		}
		if tr.OldOID != before.oid {
			return branchTagApplyPlan{}, fmt.Errorf("snapshot tag mismatch for %s: snapshot=%s result=%s", ref, before.oid, tr.OldOID)
		}
		tagByRef[ref] = tr
	}
	for ref := range tagRefs {
		if !seenTags[ref] {
			return branchTagApplyPlan{}, fmt.Errorf("missing tag rewrite result for snapshot tag: %s", ref)
		}
	}

	afterRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return branchTagApplyPlan{}, err
	}
	if !sameRefFingerprint(beforeRefs, afterRefs) {
		return branchTagApplyPlan{}, fmt.Errorf("source refs changed before apply (snapshot mismatch)")
	}

	for _, ref := range scope.Branches {
		br := branchByRef[ref]
		if err := verifyStagingRewriteResult(sourceDir, stagingDir, br); err != nil {
			return branchTagApplyPlan{}, fmt.Errorf("verify before apply (%s): %w", br.Branch, err)
		}
	}
	if err := verifyStagingTagRewriteResults(sourceDir, stagingDir, beforeRefs, branchResults, tagResults); err != nil {
		return branchTagApplyPlan{}, err
	}

	afterRefs, err = refFingerprint(sourceDir)
	if err != nil {
		return branchTagApplyPlan{}, err
	}
	if !sameRefFingerprint(beforeRefs, afterRefs) {
		return branchTagApplyPlan{}, fmt.Errorf("source refs changed during apply verification (snapshot mismatch)")
	}

	updates := make([]refUpdate, 0, len(scope.Branches)+len(scope.Tags))
	for _, ref := range scope.Branches {
		br := branchByRef[ref]
		updates = append(updates, refUpdate{Ref: ref, Old: br.OldTip, New: br.NewTip})
	}
	for _, ref := range scope.Tags {
		tr := tagByRef[ref]
		updates = append(updates, refUpdate{Ref: ref, Old: tr.OldOID, New: tr.NewOID})
	}
	return branchTagApplyPlan{Updates: updates}, nil
}

func verifyStagingTagRewriteResults(sourceDir, stagingDir string, beforeRefs map[string]refInfo, branchResults []StagingRewriteResult, tagResults []StagingTagRewriteResult) error {
	// Build old->new map from branch results (single shared map was used).
	oldToNew := map[string]string{}
	newToOlds := map[string][]string{}
	for _, br := range branchResults {
		for _, e := range br.Entries {
			if strings.TrimSpace(e.OldSHA) == "" || strings.TrimSpace(e.NewSHA) == "" {
				return fmt.Errorf("rewrite result entry has empty SHA")
			}
			if prev, ok := oldToNew[e.OldSHA]; ok && prev != e.NewSHA {
				return fmt.Errorf("conflicting rewrite map entry for %s", e.OldSHA)
			}
			oldToNew[e.OldSHA] = e.NewSHA
			newToOlds[e.NewSHA] = append(newToOlds[e.NewSHA], e.OldSHA)
		}
	}
	for _, tr := range tagResults {
		ref := tr.Tag
		before, ok := beforeRefs[ref]
		if !ok {
			return fmt.Errorf("tag ref missing from snapshot: %s", ref)
		}
		if before.symref != "" {
			return fmt.Errorf("unsupported symbolic tag ref: %s", ref)
		}
		typOut, err := git(sourceDir, "--no-replace-objects", "cat-file", "-t", before.oid)
		if err != nil {
			return fmt.Errorf("resolve source tag target type %s (%s): %w", ref, before.oid, err)
		}
		if strings.TrimSpace(string(typOut)) != "commit" {
			return fmt.Errorf("unsupported source tag object type for %s: %s", ref, strings.TrimSpace(string(typOut)))
		}
		sourceTag, err := git(sourceDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return fmt.Errorf("source tag %q: %w", ref, err)
		}
		if strings.TrimSpace(string(sourceTag)) != tr.OldOID {
			return fmt.Errorf("source tag %q tip mismatch: got %s want %s", ref, strings.TrimSpace(string(sourceTag)), tr.OldOID)
		}
		stagingTag, err := git(stagingDir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			return fmt.Errorf("staging tag %q: %w", ref, err)
		}
		if strings.TrimSpace(string(stagingTag)) != tr.NewOID {
			return fmt.Errorf("staging tag %q mismatch: got %s want %s", ref, strings.TrimSpace(string(stagingTag)), tr.NewOID)
		}
		wantNew, ok := oldToNew[tr.OldOID]
		if !ok {
			return fmt.Errorf("tag target %s for %s missing from rewrite map", tr.OldOID, ref)
		}
		if wantNew != tr.NewOID {
			return fmt.Errorf("tag %s remap mismatch: result=%s map=%s", ref, tr.NewOID, wantNew)
		}
		// Verify rewritten target commit object exists and is attribution-clean.
		obj, err := readCommitObject(stagingDir, tr.NewOID)
		if err != nil {
			return fmt.Errorf("read rewritten tag target %s (%s): %w", ref, tr.NewOID, err)
		}
		if hasAttribution(obj.Message) {
			return fmt.Errorf("attribution remains in rewritten tag target %s (%s)", ref, tr.NewOID)
		}
		// For changed targets, confirm message/parents match mapped source original.
		if tr.NewOID != tr.OldOID {
			origSHAs := newToOlds[tr.NewOID]
			found := false
			for _, origSHA := range origSHAs {
				if origSHA == tr.OldOID {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("tag target mapping missing original %s for %s -> %s", tr.OldOID, ref, tr.NewOID)
			}
			srcObj, err := readCommitObject(sourceDir, tr.OldOID)
			if err != nil {
				return fmt.Errorf("read source tag target %s (%s): %w", ref, tr.OldOID, err)
			}
			wantMsg := stripAttribution(srcObj.Message)
			if !bytes.Equal(obj.Message, wantMsg) {
				return fmt.Errorf("message mismatch for rewritten tag target %s (orig %s)", ref, tr.OldOID)
			}
			srcParents, err := commitParents(srcObj.Headers)
			if err != nil {
				return fmt.Errorf("source tag target %s parents: %w", tr.OldOID, err)
			}
			gotParents, err := commitParents(obj.Headers)
			if err != nil {
				return fmt.Errorf("rewritten tag target %s parents: %w", tr.NewOID, err)
			}
			if len(gotParents) != len(srcParents) {
				return fmt.Errorf("parent count mismatch for rewritten tag target %s (orig %s)", ref, tr.OldOID)
			}
			for i := range srcParents {
				wantParent := oldToNew[srcParents[i]]
				if wantParent == "" {
					return fmt.Errorf("source parent %s missing from rewrite map for tag target %s", srcParents[i], tr.OldOID)
				}
				if gotParents[i] != wantParent {
					return fmt.Errorf("parent mismatch for rewritten tag target %s (orig %s)", ref, tr.OldOID)
				}
			}
		} else {
			// Unchanged target: ensure original is in map to itself.
			if oldToNew[tr.OldOID] != tr.OldOID {
				return fmt.Errorf("unchanged tag target %s mapped unexpectedly to %s", tr.OldOID, oldToNew[tr.OldOID])
			}
		}
	}
	return nil
}
