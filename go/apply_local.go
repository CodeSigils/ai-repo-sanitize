package sanitize

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// LocalApplyPlan is a non-mutating dry-run plan for snapshot-bound local branch
// apply. Experimental, non-wired.
type LocalApplyPlan struct {
	Updates []refUpdate
}

func planStagingBranchApply(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) (LocalApplyPlan, error) {
	scope := classifyRefScope(beforeRefs)
	if scope.HasUnsupported {
		return LocalApplyPlan{}, fmt.Errorf("unsupported ref scope for local branch apply: %s", scope.UnsupportedSummary())
	}
	branchRefs := map[string]bool{}
	for _, ref := range scope.Branches {
		branchRefs[ref] = true
	}
	if len(branchRefs) == 0 {
		return LocalApplyPlan{}, fmt.Errorf("no local branch refs in snapshot")
	}
	if len(results) != len(branchRefs) {
		return LocalApplyPlan{}, fmt.Errorf("rewrite results do not match snapshot branch scope: got %d results for %d branches", len(results), len(branchRefs))
	}
	seen := map[string]bool{}
	byRef := map[string]StagingRewriteResult{}
	for _, res := range results {
		name := strings.TrimSpace(res.Branch)
		if name == "" {
			return LocalApplyPlan{}, fmt.Errorf("rewrite result has empty branch name")
		}
		ref := "refs/heads/" + name
		if seen[ref] {
			return LocalApplyPlan{}, fmt.Errorf("duplicate rewrite result for %s", ref)
		}
		seen[ref] = true
		before, ok := beforeRefs[ref]
		if !ok {
			return LocalApplyPlan{}, fmt.Errorf("rewrite result does not match snapshot branch scope: %s", ref)
		}
		if res.OldTip != before.oid {
			return LocalApplyPlan{}, fmt.Errorf("snapshot tip mismatch for %s: snapshot=%s result=%s", ref, before.oid, res.OldTip)
		}
		byRef[ref] = res
	}
	for ref := range branchRefs {
		if !seen[ref] {
			return LocalApplyPlan{}, fmt.Errorf("missing rewrite result for snapshot branch: %s", ref)
		}
	}

	afterRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return LocalApplyPlan{}, err
	}
	if !sameRefFingerprint(beforeRefs, afterRefs) {
		return LocalApplyPlan{}, fmt.Errorf("source refs changed before apply (snapshot mismatch)")
	}

	for _, ref := range scope.Branches {
		res := byRef[ref]
		if err := verifyStagingRewriteResult(sourceDir, stagingDir, res); err != nil {
			return LocalApplyPlan{}, fmt.Errorf("verify before apply (%s): %w", res.Branch, err)
		}
	}

	updates := make([]refUpdate, 0, len(scope.Branches))
	for _, ref := range scope.Branches {
		res := byRef[ref]
		// Include unchanged refs too so the transaction CAS-checks every known
		// source branch ref. This does not freeze creation of new refs.
		updates = append(updates, refUpdate{Ref: ref, Old: res.OldTip, New: res.NewTip})
	}
	return LocalApplyPlan{Updates: updates}, nil
}

// applyStagingRewriteToSourceBranches applies verified staging-rewrite results
// to local source branch refs as a single compare-and-swap transaction.
// Experimental, non-wired: no publish, no backup orchestration, no CLI.
//
// Safety contract:
//   - requires an exact, duplicate-free match between snapshot local-branch scope
//     and results before any object transfer or ref update
//   - verifies every result against source/staging before mutation
//   - applies all branch ref updates (including unchanged refs) in one CAS
//     transaction so unchanged known branches are also protected by expected old values
//   - cannot freeze creation of new refs; callers must treat ref-creation races as
//     outside this transaction's guarantee and verify repository state
//   - on transaction/post-apply verification failure, refs may already have changed;
//     callers must not retry blindly without inspection
func applyStagingRewriteToSourceBranches(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) error {
	plan, err := planStagingBranchApply(sourceDir, stagingDir, results, beforeRefs)
	if err != nil {
		return err
	}
	updates := plan.Updates
	needsObjectTransfer := false
	byRef := map[string]StagingRewriteResult{}
	for _, res := range results {
		byRef["refs/heads/"+strings.TrimSpace(res.Branch)] = res
	}
	for _, ref := range updates {
		res := byRef[ref.Ref]
		if res.NewTip != res.OldTip {
			needsObjectTransfer = true
			break
		}
	}
	if !needsObjectTransfer {
		return nil
	}

	// Transfer needed rewritten objects into source object store before ref
	// transaction. This mutates object storage but not refs; if it fails, refs
	// remain unchanged.
	needed := []string{}
	seenSHA := map[string]bool{}
	for _, ref := range updates {
		res := byRef[ref.Ref]
		for _, e := range res.Entries {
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
			return fmt.Errorf("read staging objects for transfer: %w", err)
		}
		raws := make([][]byte, len(objs))
		for i, obj := range objs {
			raws[i] = obj.Raw
		}
		if _, err := writeCommitObjectsToStagingBatch(sourceDir, raws); err != nil {
			return fmt.Errorf("transfer objects to source: %w", err)
		}
	}

	if err := atomicUpdateRefs(sourceDir, updates); err != nil {
		return err
	}

	// Post-verify: source refs now match new tips. Failure here means refs may
	// already have been updated by the transaction.
	postRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): %w; updates=%s", err, formatRefUpdates(updates))
	}
	if len(postRefs) != len(beforeRefs) {
		return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): ref set changed (possible new ref creation outside transaction); updates=%s", formatRefUpdates(updates))
	}
	for name, before := range beforeRefs {
		after, ok := postRefs[name]
		if !ok {
			return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): missing ref %s; updates=%s", name, formatRefUpdates(updates))
		}
		res, isBranch := byRef[name]
		wantOID := before.oid
		if isBranch {
			wantOID = res.NewTip
		} else if after != before {
			return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): non-branch ref changed %s; updates=%s", name, formatRefUpdates(updates))
		}
		if after.oid != wantOID || after.symref != before.symref {
			return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): ref mismatch %s got=%s want=%s; updates=%s", name, after.oid, wantOID, formatRefUpdates(updates))
		}
	}
	for name := range postRefs {
		if _, ok := beforeRefs[name]; !ok {
			return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): unexpected new ref %s (transaction cannot freeze new ref creation); updates=%s", name, formatRefUpdates(updates))
		}
	}
	return nil
}

// PlanLocalBranchApply is a read-only verified preflight. It returns the exact
// CAS updates (including unchanged known branch refs) that a local apply would
// attempt, without transferring objects or mutating refs.
// Experimental, non-wired.
func PlanLocalBranchApply(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) (LocalApplyPlan, error) {
	return planStagingBranchApply(sourceDir, stagingDir, results, beforeRefs)
}

// LocalApplyPreflight is a read-only summary of a planned local branch apply.
// It does not mutate source refs or objects.
type LocalApplyPreflight struct {
	Scope             RefScopeReport
	PlannedBranches   []string
	ChangedBranches   []string
	UnchangedBranches []string
	TotalUpdates      int
}

// PlanLocalBranchApplyPreflight validates a snapshot-bound local apply plan and
// returns a read-only summary. It performs no ref/object mutations.
func PlanLocalBranchApplyPreflight(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) (LocalApplyPreflight, error) {
	plan, err := planStagingBranchApply(sourceDir, stagingDir, results, beforeRefs)
	if err != nil {
		return LocalApplyPreflight{}, err
	}
	scope := classifyRefScope(beforeRefs)
	out := LocalApplyPreflight{Scope: scope, TotalUpdates: len(plan.Updates)}
	for _, u := range plan.Updates {
		name := strings.TrimPrefix(u.Ref, "refs/heads/")
		out.PlannedBranches = append(out.PlannedBranches, name)
		if u.Old != u.New {
			out.ChangedBranches = append(out.ChangedBranches, name)
		} else {
			out.UnchangedBranches = append(out.UnchangedBranches, name)
		}
	}
	sort.Strings(out.PlannedBranches)
	sort.Strings(out.ChangedBranches)
	sort.Strings(out.UnchangedBranches)
	return out, nil
}

// PreflightLocalBranchRewrite is a read-only end-to-end preflight: it captures a
// source ref snapshot, performs staging rewrite planning in a temporary clone,
// and returns a local-apply preflight summary. It does not mutate source refs or
// source objects; temporary staging data is removed on return. Experimental, non-wired.
func PreflightLocalBranchRewrite(sourceDir string) (LocalApplyPreflight, error) {
	before, err := refFingerprint(sourceDir)
	if err != nil {
		return LocalApplyPreflight{}, err
	}
	stagingDir, err := os.MkdirTemp("", "ai-repo-sanitize-preflight-*")
	if err != nil {
		return LocalApplyPreflight{}, fmt.Errorf("create temp staging dir: %w", err)
	}
	defer os.RemoveAll(stagingDir)
	results, err := rewriteAllBranchesInStagingClone(sourceDir, stagingDir)
	if err != nil {
		return LocalApplyPreflight{}, err
	}
	return PlanLocalBranchApplyPreflight(sourceDir, stagingDir, results, before)
}
