package sanitize

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// localApplyPlan is a non-mutating dry-run plan for snapshot-bound local branch
// apply. Experimental, non-wired.
type localApplyPlan struct {
	Updates []refUpdate
}

func planStagingBranchApply(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) (localApplyPlan, error) {
	scope := classifyRefScope(beforeRefs)
	if scope.HasUnsupported {
		return localApplyPlan{}, fmt.Errorf("unsupported ref scope for local branch apply: %s", scope.UnsupportedSummary())
	}
	branchRefs := map[string]bool{}
	for _, ref := range scope.Branches {
		branchRefs[ref] = true
	}
	if len(branchRefs) == 0 {
		return localApplyPlan{}, fmt.Errorf("no local branch refs in snapshot")
	}
	if len(results) != len(branchRefs) {
		return localApplyPlan{}, fmt.Errorf("rewrite results do not match snapshot branch scope: got %d results for %d branches", len(results), len(branchRefs))
	}
	seen := map[string]bool{}
	byRef := map[string]StagingRewriteResult{}
	for _, res := range results {
		name := strings.TrimSpace(res.Branch)
		if name == "" {
			return localApplyPlan{}, fmt.Errorf("rewrite result has empty branch name")
		}
		ref := "refs/heads/" + name
		if seen[ref] {
			return localApplyPlan{}, fmt.Errorf("duplicate rewrite result for %s", ref)
		}
		seen[ref] = true
		before, ok := beforeRefs[ref]
		if !ok {
			return localApplyPlan{}, fmt.Errorf("rewrite result does not match snapshot branch scope: %s", ref)
		}
		if res.OldTip != before.oid {
			return localApplyPlan{}, fmt.Errorf("snapshot tip mismatch for %s: snapshot=%s result=%s", ref, before.oid, res.OldTip)
		}
		byRef[ref] = res
	}
	for ref := range branchRefs {
		if !seen[ref] {
			return localApplyPlan{}, fmt.Errorf("missing rewrite result for snapshot branch: %s", ref)
		}
	}

	afterRefs, err := refFingerprint(sourceDir)
	if err != nil {
		return localApplyPlan{}, err
	}
	if !sameRefFingerprint(beforeRefs, afterRefs) {
		return localApplyPlan{}, fmt.Errorf("source refs changed before apply (snapshot mismatch)")
	}

	for _, ref := range scope.Branches {
		res := byRef[ref]
		if err := verifyStagingRewriteResult(sourceDir, stagingDir, res); err != nil {
			return localApplyPlan{}, fmt.Errorf("verify before apply (%s): %w", res.Branch, err)
		}
	}
	afterRefs, err = refFingerprint(sourceDir)
	if err != nil {
		return localApplyPlan{}, err
	}
	if !sameRefFingerprint(beforeRefs, afterRefs) {
		return localApplyPlan{}, fmt.Errorf("source refs changed during apply verification (snapshot mismatch)")
	}

	updates := make([]refUpdate, 0, len(scope.Branches))
	for _, ref := range scope.Branches {
		res := byRef[ref]
		// Include unchanged refs too so the transaction CAS-checks every known
		// source branch ref. This does not freeze creation of new refs.
		updates = append(updates, refUpdate{Ref: ref, Old: res.OldTip, New: res.NewTip})
	}
	return localApplyPlan{Updates: updates}, nil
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
	head, err := localHeadRef(sourceDir)
	if err != nil {
		return err
	}
	return applyStagingRewriteForHead(sourceDir, stagingDir, results, beforeRefs, head)
}

func applyStagingRewriteForHead(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo, head string) error {
	if err := requireHeadInSnapshot(head, beforeRefs); err != nil {
		return err
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return err
	}
	plan, err := planStagingBranchApply(sourceDir, stagingDir, results, beforeRefs)
	if err != nil {
		return err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return fmt.Errorf("worktree changed during apply verification: %w", err)
	}
	updates := plan.Updates
	byRef := map[string]StagingRewriteResult{}
	for _, res := range results {
		byRef["refs/heads/"+strings.TrimSpace(res.Branch)] = res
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
	if err := requireCleanWorktree(sourceDir); err != nil {
		return fmt.Errorf("worktree changed before ref transaction (objects may have been transferred; refs were not updated): %w", err)
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return fmt.Errorf("HEAD changed before ref transaction (objects may have been transferred; refs were not updated): %w", err)
	}

	if err := atomicUpdateRefs(sourceDir, updates); err != nil {
		return err
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return fmt.Errorf("post-apply HEAD verification failed (refs may have changed; verify before retry): %w; updates=%s", err, formatRefUpdates(updates))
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

// LocalApplyPreflight is a read-only summary of a planned local branch apply.
// It does not mutate source refs or objects.
type LocalApplyPreflight struct {
	Scope             RefScopeReport
	PlannedBranches   []string
	ChangedBranches   []string
	UnchangedBranches []string
	TotalUpdates      int
}

// LocalApplyDryRunEntry is one snapshot-bound CAS ref update in a dry-run plan.
// It describes intent only; no ref/object mutation or push is performed.
type LocalApplyDryRunEntry struct {
	Ref    string `json:"ref"`
	OldTip string `json:"old_tip"`
	NewTip string `json:"new_tip"`
	Status string `json:"status"` // changed|unchanged
}

// LocalApplyDryRun is a read-only, snapshot-bound local branch apply plan.
// It exposes the exact CAS update set (including unchanged refs) without
// mutating refs/objects and without any publish/push/lease action.
type LocalApplyDryRun struct {
	Scope   RefScopeReport          `json:"scope"`
	Entries []LocalApplyDryRunEntry `json:"entries"`
}

// planLocalBranchApplyPreflight validates a snapshot-bound local apply plan and
// returns a read-only summary. It performs no ref/object mutations.
func planLocalBranchApplyPreflight(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) (LocalApplyPreflight, error) {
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

// planLocalBranchApplyDryRun validates a snapshot-bound local apply plan and
// returns the exact CAS update set. It performs no ref/object mutations and no
// publish/push/lease action.
func planLocalBranchApplyDryRun(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) (LocalApplyDryRun, error) {
	plan, err := planStagingBranchApply(sourceDir, stagingDir, results, beforeRefs)
	if err != nil {
		return LocalApplyDryRun{}, err
	}
	scope := classifyRefScope(beforeRefs)
	out := LocalApplyDryRun{Scope: scope, Entries: make([]LocalApplyDryRunEntry, 0, len(plan.Updates))}
	for _, u := range plan.Updates {
		status := "unchanged"
		if u.Old != u.New {
			status = "changed"
		}
		out.Entries = append(out.Entries, LocalApplyDryRunEntry{Ref: u.Ref, OldTip: u.Old, NewTip: u.New, Status: status})
	}
	sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Ref < out.Entries[j].Ref })
	return out, nil
}

// PlanLocalBranchApplyDryRun is an exported read-only dry-run for a snapshot-
// bound local branch apply plan. It returns the exact CAS ref update set
// (including unchanged refs) without mutating refs/objects and without
// publish/push/lease action. Experimental, non-wired.
func PlanLocalBranchApplyDryRun(sourceDir, stagingDir string, results []StagingRewriteResult, beforeRefs map[string]refInfo) (LocalApplyDryRun, error) {
	return planLocalBranchApplyDryRun(sourceDir, stagingDir, results, beforeRefs)
}

// ObservedRemoteRef is an explicit observed remote ref state supplied by caller.
// No network fetch is performed by this package.
type ObservedRemoteRef struct {
	OID    string `json:"oid"`
	Symref string `json:"symref,omitempty"`
}

// PublishLeaseEntry is one deterministic publish-lease expectation.
// It is plan data only; no push is performed.
type PublishLeaseEntry struct {
	Ref               string `json:"ref"`
	ExpectedRemoteOID string `json:"expected_remote_old_tip"`
	NewTip            string `json:"new_tip"`
	Status            string `json:"status"` // changed|unchanged
}

// PublishLeasePlan is a read-only publish/lease dry-run plan derived from a
// local apply dry-run and an explicitly observed remote ref state.
// It performs no network access, no push, and no ref mutation.
type PublishLeasePlan struct {
	Entries []PublishLeaseEntry `json:"entries"`
}

// ObserveLocalBranchRefs reads local branch refs from dir as an observed ref-state map.
// Read-only; no network fetch/push; no ref mutation. Intended for local snapshot/
// bare-repo evidence inputs to PlanPublishLease.
func ObserveLocalBranchRefs(dir string) (map[string]ObservedRemoteRef, error) {
	refs, err := refFingerprint(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]ObservedRemoteRef{}
	for name, info := range refs {
		if !strings.HasPrefix(name, "refs/heads/") {
			continue
		}
		out[name] = ObservedRemoteRef{OID: info.oid, Symref: info.symref}
	}
	return out, nil
}

// LocalPublishLeaseDryRun is a read-only composition of a local rewrite dry-run
// and a publish-lease dry-run against an explicitly observed local snapshot.
// No network access, no push/fetch, no ref/object mutation.
type LocalPublishLeaseDryRun struct {
	LocalDryRun LocalApplyDryRun `json:"local_dry_run"`
	LeasePlan   PublishLeasePlan `json:"lease_plan"`
}

// FormatLocalPublishLeaseDryRun renders a deterministic human-readable report
// for a local publish-lease dry-run. It is evidence/output formatting only:
// no network access, no push/fetch, no ref/object mutation.
func FormatLocalPublishLeaseDryRun(r LocalPublishLeaseDryRun) string {
	var b strings.Builder
	b.WriteString("publish lease dry-run (NO PUSH; no network; no mutation)\n")
	fmt.Fprintf(&b, "local_dry_run_entries=%d\n", len(r.LocalDryRun.Entries))
	fmt.Fprintf(&b, "lease_entries=%d\n", len(r.LeasePlan.Entries))
	for _, e := range r.LeasePlan.Entries {
		fmt.Fprintf(&b, "ref=%s expected_remote_old_tip=%s new_tip=%s status=%s\n", e.Ref, e.ExpectedRemoteOID, e.NewTip, e.Status)
	}
	return b.String()
}

// PlanLocalPublishLeaseDryRun composes a local rewrite dry-run (sourceDir) with
// a publish-lease dry-run against a local observed-ref snapshot directory
// (observedRemoteDir, e.g. a local bare repo snapshot). It performs no network
// access, no fetch/push, and no ref/object mutation. Experimental, non-wired.
func PlanLocalPublishLeaseDryRun(sourceDir, observedRemoteDir string) (LocalPublishLeaseDryRun, error) {
	dryRun, err := PreflightLocalBranchRewriteDryRun(sourceDir)
	if err != nil {
		return LocalPublishLeaseDryRun{}, err
	}
	observed, err := ObserveLocalBranchRefs(observedRemoteDir)
	if err != nil {
		return LocalPublishLeaseDryRun{}, err
	}
	lease, err := PlanPublishLease(dryRun, observed)
	if err != nil {
		return LocalPublishLeaseDryRun{}, err
	}
	return LocalPublishLeaseDryRun{LocalDryRun: dryRun, LeasePlan: lease}, nil
}

// PlanPublishLease computes a deterministic publish/lease dry-run plan.
// It fails closed unless observedRemote contains exactly the same ref set as
// dryRun (by ref name), every observed ref is a non-symbolic OID, and every
// observed OID matches the local pre-rewrite old tip (the expected lease).
// Unchanged refs are lease-checked too. No network fetch, no push, no mutation.
func PlanPublishLease(dryRun LocalApplyDryRun, observedRemote map[string]ObservedRemoteRef) (PublishLeasePlan, error) {
	return planPublishLease(dryRun, observedRemote, validBranchRef, "publish lease")
}

func planLocalRewriteLease(dryRun LocalApplyDryRun, observed map[string]ObservedRemoteRef) (PublishLeasePlan, error) {
	return planPublishLease(dryRun, observed, validBranchOrTagRef, "local rewrite lease")
}

func planPublishLease(dryRun LocalApplyDryRun, observedRemote map[string]ObservedRemoteRef, validRef func(string) bool, label string) (PublishLeasePlan, error) {
	if len(dryRun.Entries) == 0 {
		return PublishLeasePlan{}, fmt.Errorf("%s requires at least one dry-run entry", label)
	}
	seen := map[string]bool{}
	entries := make([]PublishLeaseEntry, 0, len(dryRun.Entries))
	for _, e := range dryRun.Entries {
		ref := e.Ref
		if ref == "" {
			return PublishLeasePlan{}, fmt.Errorf("%s: dry-run entry has empty ref", label)
		}
		if !validRef(ref) {
			return PublishLeasePlan{}, fmt.Errorf("%s: unsupported ref %q", label, ref)
		}
		if strings.TrimSpace(e.OldTip) == "" || strings.TrimSpace(e.NewTip) == "" {
			return PublishLeasePlan{}, fmt.Errorf("%s: missing tip for %s", label, ref)
		}
		if !validLeaseOID(e.OldTip) || !validLeaseOID(e.NewTip) {
			return PublishLeasePlan{}, fmt.Errorf("%s: invalid SHA-1 tip for %s", label, ref)
		}
		if e.Status != "changed" && e.Status != "unchanged" {
			return PublishLeasePlan{}, fmt.Errorf("%s: invalid status %q for %s", label, e.Status, ref)
		}
		if e.Status == "changed" && e.OldTip == e.NewTip {
			return PublishLeasePlan{}, fmt.Errorf("%s: changed entry has identical tips for %s", label, ref)
		}
		if e.Status == "unchanged" && e.OldTip != e.NewTip {
			return PublishLeasePlan{}, fmt.Errorf("%s: unchanged entry has different tips for %s", label, ref)
		}
		if seen[ref] {
			return PublishLeasePlan{}, fmt.Errorf("%s: duplicate dry-run ref %s", label, ref)
		}
		seen[ref] = true
		obs, ok := observedRemote[ref]
		if !ok {
			return PublishLeasePlan{}, fmt.Errorf("%s: missing observed remote ref %s", label, ref)
		}
		if strings.TrimSpace(obs.Symref) != "" {
			return PublishLeasePlan{}, fmt.Errorf("%s: symbolic remote ref not supported %s -> %s", label, ref, obs.Symref)
		}
		if strings.TrimSpace(obs.OID) == "" {
			return PublishLeasePlan{}, fmt.Errorf("%s: missing observed remote oid for %s", label, ref)
		}
		if !validLeaseOID(obs.OID) {
			return PublishLeasePlan{}, fmt.Errorf("%s: invalid observed SHA-1 oid for %s", label, ref)
		}
		if obs.OID != e.OldTip {
			return PublishLeasePlan{}, fmt.Errorf("%s mismatch for %s: expected remote old tip %s, observed %s", label, ref, e.OldTip, obs.OID)
		}
		entries = append(entries, PublishLeaseEntry{Ref: ref, ExpectedRemoteOID: e.OldTip, NewTip: e.NewTip, Status: e.Status})
	}
	for ref := range observedRemote {
		if !seen[ref] {
			return PublishLeasePlan{}, fmt.Errorf("%s: unexpected observed remote ref %s", label, ref)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Ref < entries[j].Ref })
	return PublishLeasePlan{Entries: entries}, nil
}

func validLeaseOID(oid string) bool {
	return len(oid) == 40 && isHexOID([]byte(oid)) && strings.Trim(oid, "0") != ""
}

func validBranchRef(ref string) bool {
	return validRefWithPrefix(ref, "refs/heads/")
}

func validTagRef(ref string) bool {
	return validRefWithPrefix(ref, "refs/tags/")
}

func validBranchOrTagRef(ref string) bool {
	return validBranchRef(ref) || validTagRef(ref)
}

func validRefWithPrefix(ref, prefix string) bool {
	if !strings.HasPrefix(ref, prefix) || strings.HasSuffix(ref, ".") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") {
		return false
	}
	for _, c := range ref {
		if c <= ' ' || c == 0x7f || strings.ContainsRune("~^:?*[\\", c) {
			return false
		}
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// PreflightLocalBranchRewrite is a read-only end-to-end preflight: it captures a
// source ref snapshot, performs staging rewrite planning in a temporary clone,
// and returns a local-apply preflight summary. It does not mutate source refs or
// source objects; temporary staging data is removed on return. Experimental, non-wired.
func PreflightLocalBranchRewrite(sourceDir string) (LocalApplyPreflight, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return LocalApplyPreflight{}, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return LocalApplyPreflight{}, err
	}
	head, err := localHeadRef(sourceDir)
	if err != nil {
		return LocalApplyPreflight{}, err
	}
	before, err := refFingerprint(sourceDir)
	if err != nil {
		return LocalApplyPreflight{}, err
	}
	if err := requireHeadInSnapshot(head, before); err != nil {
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
	plan, err := planLocalBranchApplyPreflight(sourceDir, stagingDir, results, before)
	if err != nil {
		return LocalApplyPreflight{}, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return LocalApplyPreflight{}, fmt.Errorf("worktree changed during preflight: %w", err)
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return LocalApplyPreflight{}, fmt.Errorf("HEAD changed during preflight: %w", err)
	}
	return plan, nil
}

// PreflightLocalBranchRewriteDryRun is a read-only end-to-end dry-run: it
// captures a source ref snapshot, performs staging rewrite planning in a
// temporary clone, and returns the exact CAS ref update set (including unchanged
// refs). It does not mutate source refs/objects and performs no publish/push/
// lease action. Temporary staging data is removed on return. Experimental, non-wired.
func PreflightLocalBranchRewriteDryRun(sourceDir string) (LocalApplyDryRun, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return LocalApplyDryRun{}, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return LocalApplyDryRun{}, err
	}
	head, err := localHeadRef(sourceDir)
	if err != nil {
		return LocalApplyDryRun{}, err
	}
	before, err := refFingerprint(sourceDir)
	if err != nil {
		return LocalApplyDryRun{}, err
	}
	if err := requireHeadInSnapshot(head, before); err != nil {
		return LocalApplyDryRun{}, err
	}
	stagingDir, err := os.MkdirTemp("", "ai-repo-sanitize-preflight-*")
	if err != nil {
		return LocalApplyDryRun{}, fmt.Errorf("create temp staging dir: %w", err)
	}
	defer os.RemoveAll(stagingDir)
	results, err := rewriteAllBranchesInStagingClone(sourceDir, stagingDir)
	if err != nil {
		return LocalApplyDryRun{}, err
	}
	plan, err := planLocalBranchApplyDryRun(sourceDir, stagingDir, results, before)
	if err != nil {
		return LocalApplyDryRun{}, err
	}
	if err := requireCleanWorktree(sourceDir); err != nil {
		return LocalApplyDryRun{}, fmt.Errorf("worktree changed during preflight: %w", err)
	}
	if err := requireHeadSnapshot(sourceDir, head); err != nil {
		return LocalApplyDryRun{}, fmt.Errorf("HEAD changed during preflight: %w", err)
	}
	return plan, nil
}
