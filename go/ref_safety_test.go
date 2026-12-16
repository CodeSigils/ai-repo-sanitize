package sanitize

import "testing"

func TestUnexpectedRefChangesDetectsAddedDeletedChanged(t *testing.T) {
	before := map[string]refInfo{
		"refs/heads/master": {oid: "aaa"},
		"refs/heads/keep":   {oid: "bbb"},
	}
	after := map[string]refInfo{
		"refs/heads/master": {oid: "ccc"}, // changed but allowed below
		"refs/heads/new":    {oid: "ddd"}, // added
	}
	allowed := map[string]struct{}{"refs/heads/master": {}}
	got := unexpectedRefChanges(before, after, allowed)
	want := []string{"added refs/heads/new", "deleted refs/heads/keep"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestUnexpectedRefChangesRejectsUnexpectedOIDChange(t *testing.T) {
	before := map[string]refInfo{"refs/heads/master": {oid: "aaa"}}
	after := map[string]refInfo{"refs/heads/master": {oid: "bbb"}}
	got := unexpectedRefChanges(before, after, map[string]struct{}{})
	if len(got) != 1 || got[0] != "changed refs/heads/master" {
		t.Fatalf("got %v", got)
	}
}

func TestUnexpectedRefChangesReportsReplacementRef(t *testing.T) {
	before := map[string]refInfo{}
	after := map[string]refInfo{"refs/replace/abc": {oid: "ddd"}}
	got := unexpectedRefChanges(before, after, map[string]struct{}{})
	// added + replacement ref present (deduped by logic)
	if len(got) != 1 || got[0] != "added refs/replace/abc" {
		t.Fatalf("got %v", got)
	}
}

func TestParseRefFingerprintOutputRejectsMalformedLine(t *testing.T) {
	_, err := parseRefFingerprintOutput([]byte("refs/heads/master only-two-fields\n"))
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestParseRefFingerprintOutputParsesEmpty(t *testing.T) {
	refs, err := parseRefFingerprintOutput([]byte("\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 0 {
		t.Fatalf("got %#v", refs)
	}
}
