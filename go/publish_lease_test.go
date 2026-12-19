package sanitize

import (
	"encoding/json"
	"strings"
	"testing"
)

const oldMain = "1111111111111111111111111111111111111111"
const newMain = "2222222222222222222222222222222222222222"
const sameDev = "3333333333333333333333333333333333333333"

func TestPlanPublishLeaseMatch(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{
		{Ref: "refs/heads/main", OldTip: oldMain, NewTip: newMain, Status: "changed"},
		{Ref: "refs/heads/dev", OldTip: sameDev, NewTip: sameDev, Status: "unchanged"},
	}}
	obs := map[string]ObservedRemoteRef{
		"refs/heads/main": {OID: oldMain},
		"refs/heads/dev":  {OID: sameDev},
	}
	plan, err := PlanPublishLease(dryRun, obs)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("entries=%d", len(plan.Entries))
	}
	// sorted by ref
	if plan.Entries[0].Ref != "refs/heads/dev" || plan.Entries[0].ExpectedRemoteOID != sameDev || plan.Entries[0].NewTip != sameDev || plan.Entries[0].Status != "unchanged" {
		t.Fatalf("entry0=%+v", plan.Entries[0])
	}
	if plan.Entries[1].Ref != "refs/heads/main" || plan.Entries[1].ExpectedRemoteOID != oldMain || plan.Entries[1].NewTip != newMain || plan.Entries[1].Status != "changed" {
		t.Fatalf("entry1=%+v", plan.Entries[1])
	}
}

func TestPlanPublishLeaseFailsClosedOnMismatch(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: oldMain, NewTip: newMain, Status: "changed"}}}
	_, err := PlanPublishLease(dryRun, map[string]ObservedRemoteRef{"refs/heads/main": {OID: sameDev}})
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnMissingRemote(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: oldMain, NewTip: newMain, Status: "changed"}}}
	_, err := PlanPublishLease(dryRun, map[string]ObservedRemoteRef{})
	if err == nil || !strings.Contains(err.Error(), "missing observed remote ref") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnExtraRemote(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: oldMain, NewTip: newMain, Status: "changed"}}}
	obs := map[string]ObservedRemoteRef{
		"refs/heads/main":  {OID: oldMain},
		"refs/heads/extra": {OID: sameDev},
	}
	_, err := PlanPublishLease(dryRun, obs)
	if err == nil || !strings.Contains(err.Error(), "unexpected observed remote ref") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnSymbolicRemote(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: oldMain, NewTip: newMain, Status: "changed"}}}
	_, err := PlanPublishLease(dryRun, map[string]ObservedRemoteRef{"refs/heads/main": {OID: oldMain, Symref: "refs/heads/other"}})
	if err == nil || !strings.Contains(err.Error(), "symbolic") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnEmpty(t *testing.T) {
	_, err := PlanPublishLease(LocalApplyDryRun{}, map[string]ObservedRemoteRef{})
	if err == nil || !strings.Contains(err.Error(), "at least one") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnBadEntry(t *testing.T) {
	_, err := PlanPublishLease(LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: oldMain, NewTip: oldMain, Status: "changed"}}}, map[string]ObservedRemoteRef{"refs/heads/main": {OID: oldMain}})
	if err == nil || !strings.Contains(err.Error(), "identical tips") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseRejectsInvalidIdentifiers(t *testing.T) {
	for _, tc := range []struct{ ref, old, new, observed string }{
		{"refs/heads/", oldMain, newMain, oldMain},
		{"refs/heads/a..b", oldMain, newMain, oldMain},
		{"refs/heads/a.lock", oldMain, newMain, oldMain},
		{"refs/heads/a b", oldMain, newMain, oldMain},
		{"refs/heads/main", "oldmain", newMain, "oldmain"},
		{"refs/heads/main", oldMain, "newmain", oldMain},
		{"refs/heads/main", oldMain, newMain, "oldmain"},
		{"refs/heads/main", strings.Repeat("0", 40), newMain, strings.Repeat("0", 40)},
	} {
		dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: tc.ref, OldTip: tc.old, NewTip: tc.new, Status: "changed"}}}
		if _, err := PlanPublishLease(dryRun, map[string]ObservedRemoteRef{tc.ref: {OID: tc.observed}}); err == nil {
			t.Errorf("accepted invalid identifiers: %+v", tc)
		}
	}
}

func observedHeadsFromRepo(t *testing.T, dir string) map[string]ObservedRemoteRef {
	t.Helper()
	refs, err := refFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]ObservedRemoteRef{}
	for name, info := range refs {
		if !strings.HasPrefix(name, "refs/heads/") {
			continue
		}
		out[name] = ObservedRemoteRef{OID: info.oid, Symref: info.symref}
	}
	return out
}

func TestPlanPublishLeaseMatchesRealLocalBareRepoSnapshot(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "feature")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	// Bare repo is a local observed-remote snapshot (no network, no remote-tracking refs in src).
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-q")
	runGit(t, remote, "fetch", "-q", src, "+refs/heads/*:refs/heads/*")

	dryRun, err := PreflightLocalBranchRewriteDryRun(src)
	if err != nil {
		t.Fatal(err)
	}
	observed := observedHeadsFromRepo(t, remote)
	plan, err := PlanPublishLease(dryRun, observed)
	if err != nil {
		t.Fatalf("PlanPublishLease: %v", err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(plan.Entries))
	}
	for _, e := range plan.Entries {
		obs, ok := observed[e.Ref]
		if !ok {
			t.Fatalf("missing observed ref %s", e.Ref)
		}
		if e.ExpectedRemoteOID != obs.OID {
			t.Fatalf("lease OID mismatch for %s: %s != %s", e.Ref, e.ExpectedRemoteOID, obs.OID)
		}
		if e.Status == "changed" && e.NewTip == e.ExpectedRemoteOID {
			t.Fatalf("changed ref %s has same tip", e.Ref)
		}
	}
}

func TestPlanPublishLeaseFailsClosedOnRealLocalBareRepoDrift(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-q")
	runGit(t, remote, "fetch", "-q", src, "+refs/heads/*:refs/heads/*")

	dryRun, err := PreflightLocalBranchRewriteDryRun(src)
	if err != nil {
		t.Fatal(err)
	}
	observed := observedHeadsFromRepo(t, remote)
	// Simulate remote drift by advancing the bare repo ref via local fetch (no network).
	other := t.TempDir()
	runGit(t, other, "init", "-q", "--initial-branch", "master")
	runGit(t, other, "config", "user.name", "Test")
	runGit(t, other, "config", "user.email", "t@example.com")
	runGit(t, other, "config", "commit.gpgsign", "false")
	runGit(t, other, "commit", "--allow-empty", "-m", "other")
	runGit(t, remote, "fetch", "-q", other, "+HEAD:refs/heads/master")
	drifted := observedHeadsFromRepo(t, remote)
	stale := map[string]ObservedRemoteRef{"refs/heads/master": {OID: drifted["refs/heads/master"].OID}}
	if stale["refs/heads/master"].OID == observed["refs/heads/master"].OID {
		t.Fatal("expected remote drift")
	}
	_, err = PlanPublishLease(dryRun, stale)
	if err == nil || !strings.Contains(err.Error(), "lease mismatch") {
		t.Fatalf("expected mismatch error, got %v", err)
	}
}

func TestObserveLocalBranchRefsReadsLocalSnapshotOnly(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	runGit(t, dir, "checkout", "-b", "feature")
	runGit(t, dir, "commit", "--allow-empty", "-m", "feat")
	runGit(t, dir, "tag", "v1")
	master := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/master"))
	feature := strings.TrimSpace(runGit(t, dir, "rev-parse", "refs/heads/feature"))

	obs, err := ObserveLocalBranchRefs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 2 {
		t.Fatalf("len=%d obs=%+v", len(obs), obs)
	}
	if obs["refs/heads/master"].OID != master || obs["refs/heads/master"].Symref != "" {
		t.Fatalf("master=%+v", obs["refs/heads/master"])
	}
	if obs["refs/heads/feature"].OID != feature || obs["refs/heads/feature"].Symref != "" {
		t.Fatalf("feature=%+v", obs["refs/heads/feature"])
	}
	if _, ok := obs["refs/tags/v1"]; ok {
		t.Fatalf("tag should be ignored: %+v", obs["refs/tags/v1"])
	}
}

func TestPlanLocalPublishLeaseDryRunMatchesLocalBareSnapshot(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "feature")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main")

	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-q")
	runGit(t, src, "push", "-q", remote, "refs/heads/master:refs/heads/master", "refs/heads/feature:refs/heads/feature")
	beforeMaster := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	beforeFeature := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/feature"))

	plan, err := PlanLocalPublishLeaseDryRun(src, remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LocalDryRun.Entries) != 2 || len(plan.LeasePlan.Entries) != 2 {
		t.Fatalf("entries=%d/%d", len(plan.LocalDryRun.Entries), len(plan.LeasePlan.Entries))
	}
	observed, err := ObserveLocalBranchRefs(remote)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range plan.LeasePlan.Entries {
		obs, ok := observed[e.Ref]
		if !ok {
			t.Fatalf("missing observed ref %s", e.Ref)
		}
		if e.ExpectedRemoteOID != obs.OID {
			t.Fatalf("lease expected %s got %s for %s", e.ExpectedRemoteOID, obs.OID, e.Ref)
		}
	}
	if got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master")); got != beforeMaster {
		t.Fatalf("master ref mutated: before=%s after=%s", beforeMaster, got)
	}
	if got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/feature")); got != beforeFeature {
		t.Fatalf("feature ref mutated: before=%s after=%s", beforeFeature, got)
	}
}

func TestPlanLocalPublishLeaseDryRunFailsClosedOnObservedDrift(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "-q")
	runGit(t, src, "push", "-q", remote, "refs/heads/master:refs/heads/master")

	// Drift observed remote after "observed" state would have been valid.
	driftSrc := t.TempDir()
	runGit(t, driftSrc, "init", "-q", "--initial-branch", "master")
	runGit(t, driftSrc, "config", "user.name", "Test")
	runGit(t, driftSrc, "config", "user.email", "t@example.com")
	runGit(t, driftSrc, "commit", "--allow-empty", "-m", "other")
	runGit(t, driftSrc, "push", "-q", "-f", remote, "HEAD:refs/heads/master")

	_, err := PlanLocalPublishLeaseDryRun(src, remote)
	if err == nil || !strings.Contains(err.Error(), "lease mismatch") {
		t.Fatalf("expected lease mismatch, got %v", err)
	}
}

func TestFormatLocalPublishLeaseDryRun(t *testing.T) {
	report := LocalPublishLeaseDryRun{
		LocalDryRun: LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{
			{Ref: "refs/heads/main", OldTip: "old1", NewTip: "new1", Status: "changed"},
			{Ref: "refs/heads/dev", OldTip: "old2", NewTip: "old2", Status: "unchanged"},
		}},
		LeasePlan: PublishLeasePlan{Entries: []PublishLeaseEntry{
			{Ref: "refs/heads/dev", ExpectedRemoteOID: "old2", NewTip: "old2", Status: "unchanged"},
			{Ref: "refs/heads/main", ExpectedRemoteOID: "old1", NewTip: "new1", Status: "changed"},
		}},
	}
	got := FormatLocalPublishLeaseDryRun(report)
	want := "publish lease dry-run (NO PUSH; no network; no mutation)\n" +
		"local_dry_run_entries=2\n" +
		"lease_entries=2\n" +
		"ref=refs/heads/dev expected_remote_old_tip=old2 new_tip=old2 status=unchanged\n" +
		"ref=refs/heads/main expected_remote_old_tip=old1 new_tip=new1 status=changed\n"
	if got != want {
		t.Fatalf("unexpected format:\n%s", got)
	}
	if !strings.Contains(got, "NO PUSH") {
		t.Fatalf("missing NO PUSH marker: %q", got)
	}
}

func TestLocalPublishLeaseDryRunJSONShape(t *testing.T) {
	r := LocalPublishLeaseDryRun{
		LocalDryRun: LocalApplyDryRun{
			Scope: RefScopeReport{Branches: []string{"refs/heads/main"}},
			Entries: []LocalApplyDryRunEntry{
				{Ref: "refs/heads/main", OldTip: "old1", NewTip: "new1", Status: "changed"},
			},
		},
		LeasePlan: PublishLeasePlan{
			Entries: []PublishLeaseEntry{
				{Ref: "refs/heads/main", ExpectedRemoteOID: "old1", NewTip: "new1", Status: "changed"},
			},
		},
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	// Top-level keys locked.
	for _, k := range []string{"local_dry_run", "lease_plan"} {
		if _, ok := got[k]; !ok {
			t.Fatalf("missing key %q in %s", k, string(b))
		}
	}
	if len(got) != 2 {
		t.Fatalf("unexpected top-level keys: %s", string(b))
	}

	local := got["local_dry_run"].(map[string]any)
	if _, ok := local["scope"]; !ok {
		t.Fatalf("missing local_dry_run.scope: %s", string(b))
	}
	entries, ok := local["entries"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("unexpected local_dry_run.entries: %s", string(b))
	}
	e0 := entries[0].(map[string]any)
	for _, k := range []string{"ref", "old_tip", "new_tip", "status"} {
		if _, ok := e0[k]; !ok {
			t.Fatalf("missing local_dry_run.entries[0].%s: %s", k, string(b))
		}
	}
	if e0["ref"] != "refs/heads/main" || e0["old_tip"] != "old1" || e0["new_tip"] != "new1" || e0["status"] != "changed" {
		t.Fatalf("unexpected local_dry_run.entries[0]: %s", string(b))
	}

	lease := got["lease_plan"].(map[string]any)
	leaseEntries, ok := lease["entries"].([]any)
	if !ok || len(leaseEntries) != 1 {
		t.Fatalf("unexpected lease_plan.entries: %s", string(b))
	}
	le0 := leaseEntries[0].(map[string]any)
	for _, k := range []string{"ref", "expected_remote_old_tip", "new_tip", "status"} {
		if _, ok := le0[k]; !ok {
			t.Fatalf("missing lease_plan.entries[0].%s: %s", k, string(b))
		}
	}
	if le0["expected_remote_old_tip"] != "old1" {
		t.Fatalf("unexpected expected_remote_old_tip: %s", string(b))
	}

	// Symref omitempty: observed ref without symref omits field.
	obsB, err := json.Marshal(ObservedRemoteRef{OID: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(obsB), "symref") {
		t.Fatalf("symref should be omitted when empty: %s", string(obsB))
	}
	obsB2, err := json.Marshal(ObservedRemoteRef{OID: "abc", Symref: "refs/heads/main"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(obsB2), `"symref":"refs/heads/main"`) {
		t.Fatalf("symref should be present when set: %s", string(obsB2))
	}
}
