package sanitize

import (
	"strings"
	"testing"
)

func TestPlanPublishLeaseMatch(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{
		{Ref: "refs/heads/main", OldTip: "oldmain", NewTip: "newmain", Status: "changed"},
		{Ref: "refs/heads/dev", OldTip: "samedev", NewTip: "samedev", Status: "unchanged"},
	}}
	obs := map[string]ObservedRemoteRef{
		"refs/heads/main": {OID: "oldmain"},
		"refs/heads/dev":  {OID: "samedev"},
	}
	plan, err := PlanPublishLease(dryRun, obs)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("entries=%d", len(plan.Entries))
	}
	// sorted by ref
	if plan.Entries[0].Ref != "refs/heads/dev" || plan.Entries[0].ExpectedRemoteOID != "samedev" || plan.Entries[0].NewTip != "samedev" || plan.Entries[0].Status != "unchanged" {
		t.Fatalf("entry0=%+v", plan.Entries[0])
	}
	if plan.Entries[1].Ref != "refs/heads/main" || plan.Entries[1].ExpectedRemoteOID != "oldmain" || plan.Entries[1].NewTip != "newmain" || plan.Entries[1].Status != "changed" {
		t.Fatalf("entry1=%+v", plan.Entries[1])
	}
}

func TestPlanPublishLeaseFailsClosedOnMismatch(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: "oldmain", NewTip: "newmain", Status: "changed"}}}
	_, err := PlanPublishLease(dryRun, map[string]ObservedRemoteRef{"refs/heads/main": {OID: "moved"}})
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnMissingRemote(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: "oldmain", NewTip: "newmain", Status: "changed"}}}
	_, err := PlanPublishLease(dryRun, map[string]ObservedRemoteRef{})
	if err == nil || !strings.Contains(err.Error(), "missing observed remote ref") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnExtraRemote(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: "oldmain", NewTip: "newmain", Status: "changed"}}}
	obs := map[string]ObservedRemoteRef{
		"refs/heads/main":  {OID: "oldmain"},
		"refs/heads/extra": {OID: "x"},
	}
	_, err := PlanPublishLease(dryRun, obs)
	if err == nil || !strings.Contains(err.Error(), "unexpected observed remote ref") {
		t.Fatalf("err=%v", err)
	}
}

func TestPlanPublishLeaseFailsClosedOnSymbolicRemote(t *testing.T) {
	dryRun := LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: "oldmain", NewTip: "newmain", Status: "changed"}}}
	_, err := PlanPublishLease(dryRun, map[string]ObservedRemoteRef{"refs/heads/main": {OID: "oldmain", Symref: "refs/heads/other"}})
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
	_, err := PlanPublishLease(LocalApplyDryRun{Entries: []LocalApplyDryRunEntry{{Ref: "refs/heads/main", OldTip: "oldmain", NewTip: "oldmain", Status: "changed"}}}, map[string]ObservedRemoteRef{"refs/heads/main": {OID: "oldmain"}})
	if err == nil || !strings.Contains(err.Error(), "identical tips") {
		t.Fatalf("err=%v", err)
	}
}
