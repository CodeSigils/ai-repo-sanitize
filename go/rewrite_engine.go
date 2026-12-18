package sanitize

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

// RewriteEngineResult describes an experimental local branch+lightweight-tag
// rewrite apply outcome. It is not a publish receipt.
type RewriteEngineResult struct {
	Branches []StagingRewriteResult
	Tags     []StagingTagRewriteResult
}

// applyBranchAndLightweightTagRewriteToSource is an experimental non-wired local
// rewrite path for refs/heads/* and lightweight commit tags only.
//
// Safety contract (disposable-repo evidence only):
//   - refuses dirty worktrees, unsupported ref scope, detached/unborn HEAD, and
//     missing/changed HEAD snapshot binding
//   - verifies staging branch/tag rewrite results against the captured source
//   - verifies the full union of branch-reachable and tag-reachable rewritten
//     commit graphs (including tag-only ancestry) before ref mutation
//   - transfers needed rewritten commit objects before ref updates
//   - applies one compare-and-swap ref transaction over all known branch and
//     lightweight-tag refs (including unchanged refs)
//   - rechecks clean worktree and HEAD before the ref transaction; this narrows
//     but does not eliminate concurrent mutation races
//   - cannot freeze creation of new refs; post-verify reports uncertainty
//
// It does not publish, does not wire Rewrite()/CLI, and is not a cutover path.
func applyBranchAndLightweightTagRewriteToSource(sourceDir, stagingDir string) (RewriteEngineResult, error) {
	return applyBranchAndLightweightTagRewriteToSourceWithHook(sourceDir, stagingDir, nil)
}

// BranchTagRewriteBeforeApply is called after the engine has verified the
// snapshot-bound plan and before any object/ref mutation. It may persist a
// recovery marker; returning an error aborts before mutation.
type BranchTagRewriteBeforeApply func(entries []LocalApplyDryRunEntry, result RewriteEngineResult) error

func applyBranchAndLightweightTagRewriteToSourceWithHook(sourceDir, stagingDir string, beforeApply BranchTagRewriteBeforeApply) (RewriteEngineResult, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return RewriteEngineResult{}, err
	}
	head, err := localHeadRef(sourceDir)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	before, err := refFingerprint(sourceDir)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	scope := classifyRefScope(before)
	if len(scope.Remotes) > 0 || len(scope.Notes) > 0 || len(scope.Replace) > 0 || len(scope.Symbolic) > 0 || len(scope.Other) > 0 {
		return RewriteEngineResult{}, fmt.Errorf("unsupported ref scope for local branch+tag rewrite: %s", engineUnsupportedScopeSummary(scope))
	}
	if len(scope.Branches) == 0 {
		return RewriteEngineResult{}, fmt.Errorf("no local branch refs found")
	}
	if err := requireHeadInSnapshot(head, before); err != nil {
		return RewriteEngineResult{}, err
	}

	branches, tags, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(sourceDir, stagingDir)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("HEAD changed during rewrite planning: %w", err)
	}
	updates, oldToNew, err := planBranchAndTagApply(sourceDir, stagingDir, before, branches, tags)
	if err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("HEAD changed during apply verification: %w", err)
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("worktree changed during apply verification: %w", err)
	}

	entries := make([]LocalApplyDryRunEntry, 0, len(updates))
	for _, u := range updates {
		status := "changed"
		if u.Old == u.New {
			status = "unchanged"
		}
		entries = append(entries, LocalApplyDryRunEntry{Ref: u.Ref, OldTip: u.Old, NewTip: u.New, Status: status})
	}
	if beforeApply != nil {
		if err := beforeApply(entries, RewriteEngineResult{Branches: branches, Tags: tags}); err != nil {
			return RewriteEngineResult{}, err
		}
	}

	// Transfer needed rewritten commit objects before ref mutation. This mutates
	// object storage but not refs; if it fails, refs remain unchanged.
	needed := []string{}
	seenSHA := map[string]bool{}
	for _, e := range oldToNewEntries(oldToNew) {
		if e.old == e.new || seenSHA[e.new] {
			continue
		}
		seenSHA[e.new] = true
		needed = append(needed, e.new)
	}
	if len(needed) > 0 {
		objs, err := readCommitObjectsBatch(stagingDir, needed)
		if err != nil {
			return RewriteEngineResult{}, fmt.Errorf("read staging objects for transfer: %w", err)
		}
		raws := make([][]byte, len(objs))
		for i, obj := range objs {
			raws[i] = obj.Raw
		}
		if _, err := writeCommitObjectsToStagingBatch(sourceDir, raws); err != nil {
			return RewriteEngineResult{}, fmt.Errorf("transfer objects to source: %w", err)
		}
	}

	if err := requireCleanWorktree(sourceDir); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("worktree changed before ref transaction (objects may have been transferred; refs were not updated): %w", err)
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("HEAD changed before ref transaction (objects may have been transferred; refs were not updated): %w", err)
	}

	if err := atomicUpdateRefs(sourceDir, updates); err != nil {
		return RewriteEngineResult{}, err
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return RewriteEngineResult{}, fmt.Errorf("post-apply HEAD verification failed (refs may have changed; verify before retry): %w; updates=%s", err, formatRefUpdates(updates))
	}
	if err := verifyPostApplyRefs(sourceDir, before, updates); err != nil {
		return RewriteEngineResult{}, err
	}
	return RewriteEngineResult{Branches: branches, Tags: tags}, nil
}

type oldNew struct{ old, new string }

func oldToNewEntries(m map[string]string) []oldNew {
	out := make([]oldNew, 0, len(m))
	for old, neu := range m {
		out = append(out, oldNew{old: old, new: neu})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].old < out[j].old })
	return out
}

func planBranchAndTagApply(sourceDir, stagingDir string, before map[string]refInfo, branches []StagingRewriteResult, tags []StagingTagRewriteResult) ([]refUpdate, map[string]string, error) {
	scope := classifyRefScope(before)
	if len(scope.Remotes) > 0 || len(scope.Notes) > 0 || len(scope.Replace) > 0 || len(scope.Symbolic) > 0 || len(scope.Other) > 0 {
		return nil, nil, fmt.Errorf("unsupported ref scope for local branch+tag rewrite: %s", engineUnsupportedScopeSummary(scope))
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
		return nil, nil, fmt.Errorf("no local branch refs in snapshot")
	}
	if len(branches) != len(branchRefs) {
		return nil, nil, fmt.Errorf("rewrite results do not match snapshot branch scope: got %d results for %d branches", len(branches), len(branchRefs))
	}
	if len(tags) != len(tagRefs) {
		return nil, nil, fmt.Errorf("rewrite results do not match snapshot tag scope: got %d results for %d tags", len(tags), len(tagRefs))
	}

	seenBranches := map[string]bool{}
	branchByRef := map[string]StagingRewriteResult{}
	for _, res := range branches {
		name := strings.TrimSpace(res.Branch)
		if name == "" {
			return nil, nil, fmt.Errorf("rewrite result has empty branch name")
		}
		ref := "refs/heads/" + name
		if seenBranches[ref] {
			return nil, nil, fmt.Errorf("duplicate rewrite result for %s", ref)
		}
		seenBranches[ref] = true
		b, ok := before[ref]
		if !ok {
			return nil, nil, fmt.Errorf("rewrite result does not match snapshot branch scope: %s", ref)
		}
		if res.OldTip != b.oid {
			return nil, nil, fmt.Errorf("snapshot tip mismatch for %s: snapshot=%s result=%s", ref, b.oid, res.OldTip)
		}
		branchByRef[ref] = res
	}
	for ref := range branchRefs {
		if !seenBranches[ref] {
			return nil, nil, fmt.Errorf("missing rewrite result for snapshot branch: %s", ref)
		}
	}

	seenTags := map[string]bool{}
	tagByRef := map[string]StagingTagRewriteResult{}
	for _, res := range tags {
		name := strings.TrimSpace(res.Tag)
		if name == "" {
			return nil, nil, fmt.Errorf("rewrite result has empty tag name")
		}
		ref := name
		if !strings.HasPrefix(ref, "refs/tags/") {
			ref = "refs/tags/" + name
		}
		if seenTags[ref] {
			return nil, nil, fmt.Errorf("duplicate rewrite result for %s", ref)
		}
		seenTags[ref] = true
		b, ok := before[ref]
		if !ok {
			return nil, nil, fmt.Errorf("rewrite result does not match snapshot tag scope: %s", ref)
		}
		if res.OldOID != b.oid {
			return nil, nil, fmt.Errorf("snapshot target mismatch for %s: snapshot=%s result=%s", ref, b.oid, res.OldOID)
		}
		tagByRef[ref] = res
	}
	for ref := range tagRefs {
		if !seenTags[ref] {
			return nil, nil, fmt.Errorf("missing rewrite result for snapshot tag: %s", ref)
		}
	}

	after, err := refFingerprint(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	if !sameRefFingerprint(before, after) {
		return nil, nil, fmt.Errorf("source refs changed before apply (snapshot mismatch)")
	}

	oldToNew, err := verifyBranchAndTagRewriteGraph(sourceDir, stagingDir, before, scope, branches, tags)
	if err != nil {
		return nil, nil, err
	}
	after, err = refFingerprint(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	if !sameRefFingerprint(before, after) {
		return nil, nil, fmt.Errorf("source refs changed during apply verification (snapshot mismatch)")
	}

	updates := make([]refUpdate, 0, len(branchRefs)+len(tagRefs))
	branchNames := append([]string{}, scope.Branches...)
	sort.Strings(branchNames)
	for _, ref := range branchNames {
		res := branchByRef[ref]
		updates = append(updates, refUpdate{Ref: ref, Old: res.OldTip, New: res.NewTip})
	}
	tagNames := append([]string{}, scope.Tags...)
	sort.Strings(tagNames)
	for _, ref := range tagNames {
		res := tagByRef[ref]
		updates = append(updates, refUpdate{Ref: ref, Old: res.OldOID, New: res.NewOID})
	}
	return updates, oldToNew, nil
}

func verifyBranchAndTagRewriteGraph(sourceDir, stagingDir string, before map[string]refInfo, scope RefScopeReport, branches []StagingRewriteResult, tags []StagingTagRewriteResult) (map[string]string, error) {
	oldToNew := map[string]string{}
	newToOlds := map[string][]string{}
	for _, res := range branches {
		for _, e := range res.Entries {
			if strings.TrimSpace(e.OldSHA) == "" || strings.TrimSpace(e.NewSHA) == "" {
				return nil, fmt.Errorf("rewrite result entry has empty SHA")
			}
			if prev, ok := oldToNew[e.OldSHA]; ok && prev != e.NewSHA {
				return nil, fmt.Errorf("conflicting rewrite map entry for %s", e.OldSHA)
			}
			oldToNew[e.OldSHA] = e.NewSHA
			newToOlds[e.NewSHA] = append(newToOlds[e.NewSHA], e.OldSHA)
			if !e.Changed && e.OldSHA != e.NewSHA {
				return nil, fmt.Errorf("unchanged entry maps %s to %s", e.OldSHA, e.NewSHA)
			}
		}
	}
	// Validate tips/tags against map and snapshot.
	sourceStarts := []string{}
	stagingStarts := []string{}
	for _, ref := range scope.Branches {
		res, err := branchByRef(branches, ref)
		if err != nil {
			return nil, err
		}
		mappedTip, ok := oldToNew[res.OldTip]
		if !ok {
			return nil, fmt.Errorf("old tip %s missing from rewrite map (%s)", res.OldTip, ref)
		}
		if mappedTip != res.NewTip {
			return nil, fmt.Errorf("new tip mismatch for %s: result=%s map=%s", ref, res.NewTip, mappedTip)
		}
		sourceStarts = append(sourceStarts, res.OldTip)
		stagingStarts = append(stagingStarts, res.NewTip)
		if err := verifyRefTip(sourceDir, ref, res.OldTip); err != nil {
			return nil, err
		}
		if err := verifyRefTip(stagingDir, ref, res.NewTip); err != nil {
			return nil, err
		}
	}
	for _, ref := range scope.Tags {
		res, err := tagByRefResult(tags, ref)
		if err != nil {
			return nil, err
		}
		b := before[ref]
		if b.oid != res.OldOID {
			return nil, fmt.Errorf("snapshot target mismatch for %s: snapshot=%s result=%s", ref, b.oid, res.OldOID)
		}
		mapped, ok := oldToNew[res.OldOID]
		if !ok {
			return nil, fmt.Errorf("tag target %s missing from rewrite map (%s)", res.OldOID, ref)
		}
		if mapped != res.NewOID {
			return nil, fmt.Errorf("tag %s target mismatch: result=%s map=%s", ref, res.NewOID, mapped)
		}
		if err := verifyRefTip(sourceDir, ref, res.OldOID); err != nil {
			return nil, err
		}
		if err := verifyRefTip(stagingDir, ref, res.NewOID); err != nil {
			return nil, err
		}
		sourceStarts = append(sourceStarts, res.OldOID)
		stagingStarts = append(stagingStarts, res.NewOID)
	}

	// Verify full union of reachable commit graphs (covers tag-only ancestry).
	sourceReachable, err := listReachableCommits(sourceDir, sourceStarts)
	if err != nil {
		return nil, fmt.Errorf("list source reachable commits: %w", err)
	}
	stagingReachable, err := listReachableCommits(stagingDir, stagingStarts)
	if err != nil {
		return nil, fmt.Errorf("list staging reachable commits: %w", err)
	}
	stagingObjs, err := readCommitObjectsBatch(stagingDir, stagingReachable)
	if err != nil {
		return nil, fmt.Errorf("read staging commits: %w", err)
	}
	sourceNeed := []string{}
	sourceSeen := map[string]bool{}
	for _, sha := range stagingReachable {
		for _, origSHA := range newToOlds[sha] {
			if !sourceSeen[origSHA] {
				sourceSeen[origSHA] = true
				sourceNeed = append(sourceNeed, origSHA)
			}
		}
	}
	// Only originals referenced by rewritten commits are needed for body/header
	// comparison. Source-reachable mapping is validated below without object reads.
	sourceObjs, err := readCommitObjectsBatch(sourceDir, sourceNeed)
	if err != nil {
		return nil, fmt.Errorf("read source commits: %w", err)
	}
	sourceBySHA := map[string]CommitObject{}
	for i, sha := range sourceNeed {
		sourceBySHA[sha] = sourceObjs[i]
	}

	seenNew := map[string]bool{}
	for i, sha := range stagingReachable {
		seenNew[sha] = true
		obj := stagingObjs[i]
		if hasAttribution(obj.Message) {
			return nil, fmt.Errorf("attribution remains in rewritten commit %s", sha)
		}
		origSHAs := newToOlds[sha]
		if len(origSHAs) == 0 {
			return nil, fmt.Errorf("staging commit %s missing from rewrite map", sha)
		}
		for _, origSHA := range origSHAs {
			mapped := oldToNew[origSHA]
			if mapped != sha {
				return nil, fmt.Errorf("staging commit %s does not match mapped SHA %s for original %s", sha, mapped, origSHA)
			}
			srcObj, ok := sourceBySHA[origSHA]
			if !ok {
				return nil, fmt.Errorf("source commit %s missing from batch read", origSHA)
			}
			wantMsg := stripAttribution(srcObj.Message)
			if !bytes.Equal(obj.Message, wantMsg) {
				return nil, fmt.Errorf("message mismatch for rewritten commit %s (orig %s)", sha, origSHA)
			}
			srcParents, err := commitParents(srcObj.Headers)
			if err != nil {
				return nil, fmt.Errorf("source commit %s parents: %w", origSHA, err)
			}
			gotParents, err := commitParents(obj.Headers)
			if err != nil {
				return nil, fmt.Errorf("staging commit %s parents: %w", sha, err)
			}
			if len(gotParents) != len(srcParents) {
				return nil, fmt.Errorf("parent count mismatch for rewritten commit %s (orig %s)", sha, origSHA)
			}
			wantHeaders := srcObj.Headers
			for j := range srcParents {
				wantParent := oldToNew[srcParents[j]]
				if wantParent == "" {
					return nil, fmt.Errorf("source parent %s missing from rewrite map for commit %s", srcParents[j], origSHA)
				}
				if gotParents[j] != wantParent {
					return nil, fmt.Errorf("parent mismatch for rewritten commit %s (orig %s)", sha, origSHA)
				}
				if wantParent != srcParents[j] {
					wantHeaders = replaceCommitParent(wantHeaders, srcParents[j], wantParent)
				}
			}
			if !bytes.Equal(obj.Headers, wantHeaders) {
				return nil, fmt.Errorf("headers mismatch for rewritten commit %s (orig %s)", sha, origSHA)
			}
		}
	}

	for _, oldSHA := range sourceReachable {
		newSHA, ok := oldToNew[oldSHA]
		if !ok {
			return nil, fmt.Errorf("source commit %s missing from rewrite map", oldSHA)
		}
		if !seenNew[newSHA] {
			return nil, fmt.Errorf("mapped commit %s (orig %s) not reachable from rewritten branch/tag targets", newSHA, oldSHA)
		}
	}
	return oldToNew, nil
}

func listReachableCommits(dir string, starts []string) ([]string, error) {
	if len(starts) == 0 {
		return nil, fmt.Errorf("no refs to walk")
	}
	args := []string{"--reverse", "--topo-order"}
	seen := map[string]bool{}
	for _, s := range starts {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		args = append(args, s)
	}
	_, shas, err := revListCommitIDs(dir, args...)
	if err != nil {
		return nil, err
	}
	return shas, nil
}

func verifyRefTip(dir, ref, want string) error {
	got, err := git(dir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return fmt.Errorf("ref %s in %s: %w", ref, dir, err)
	}
	if strings.TrimSpace(string(got)) != want {
		return fmt.Errorf("ref %s tip mismatch in %s: got %s want %s", ref, dir, strings.TrimSpace(string(got)), want)
	}
	return nil
}

func branchByRef(results []StagingRewriteResult, ref string) (StagingRewriteResult, error) {
	name := strings.TrimPrefix(ref, "refs/heads/")
	for _, res := range results {
		if res.Branch == name {
			return res, nil
		}
	}
	return StagingRewriteResult{}, fmt.Errorf("missing branch rewrite result for %s", ref)
}

func tagByRefResult(results []StagingTagRewriteResult, ref string) (StagingTagRewriteResult, error) {
	name := strings.TrimPrefix(ref, "refs/tags/")
	for _, res := range results {
		if res.Tag == ref || res.Tag == name {
			return res, nil
		}
	}
	return StagingTagRewriteResult{}, fmt.Errorf("missing tag rewrite result for %s", ref)
}

func engineUnsupportedScopeSummary(r RefScopeReport) string {
	parts := []string{}
	if len(r.Remotes) > 0 {
		parts = append(parts, fmt.Sprintf("remotes=%d", len(r.Remotes)))
	}
	if len(r.Notes) > 0 {
		parts = append(parts, fmt.Sprintf("notes=%d", len(r.Notes)))
	}
	if len(r.Replace) > 0 {
		parts = append(parts, fmt.Sprintf("replace=%d", len(r.Replace)))
	}
	if len(r.Symbolic) > 0 {
		parts = append(parts, fmt.Sprintf("symbolic=%d", len(r.Symbolic)))
	}
	if len(r.Other) > 0 {
		parts = append(parts, fmt.Sprintf("other=%d", len(r.Other)))
	}
	return strings.Join(parts, ",")
}
func verifyPostApplyRefs(sourceDir string, before map[string]refInfo, updates []refUpdate) error {
	post, err := refFingerprint(sourceDir)
	if err != nil {
		return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): %w; updates=%s", err, formatRefUpdates(updates))
	}
	want := map[string]refInfo{}
	for k, v := range before {
		want[k] = v
	}
	for _, u := range updates {
		r := want[u.Ref]
		r.oid = u.New
		want[u.Ref] = r
	}
	if len(post) != len(want) {
		return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): ref set changed (possible new ref creation outside transaction); updates=%s", formatRefUpdates(updates))
	}
	for name, expected := range want {
		got, ok := post[name]
		if !ok {
			return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): missing ref %s; updates=%s", name, formatRefUpdates(updates))
		}
		if got != expected {
			return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): ref mismatch %s got=%v want=%v; updates=%s", name, got, expected, formatRefUpdates(updates))
		}
	}
	for name := range post {
		if _, ok := want[name]; !ok {
			return fmt.Errorf("post-apply verification failed after ref transaction (refs may have changed; verify before retry): unexpected new ref %s (transaction cannot freeze new ref creation); updates=%s", name, formatRefUpdates(updates))
		}
	}
	return nil
}
