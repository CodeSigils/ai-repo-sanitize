package sanitize

import "testing"

func TestClassifyRefScope(t *testing.T) {
	refs := map[string]refInfo{
		"refs/heads/master":     {oid: "a"},
		"refs/tags/v1":          {oid: "b"},
		"refs/remotes/origin/x": {oid: "c"},
		"refs/notes/commits":    {oid: "d"},
		"refs/replace/abc":      {oid: "e"},
		"refs/heads/sym":        {oid: "f", symref: "refs/heads/master"},
		"refs/custom/weird":     {oid: "g"},
	}
	r := classifyRefScope(refs)
	if !r.HasUnsupported {
		t.Fatal("expected unsupported")
	}
	if len(r.Branches) != 1 || r.Branches[0] != "refs/heads/master" {
		t.Fatalf("branches=%v", r.Branches)
	}
	if len(r.Tags) != 1 {
		t.Fatalf("tags=%v", r.Tags)
	}
	if len(r.Remotes) != 1 {
		t.Fatalf("remotes=%v", r.Remotes)
	}
	if len(r.Notes) != 1 {
		t.Fatalf("notes=%v", r.Notes)
	}
	if len(r.Replace) != 1 {
		t.Fatalf("replace=%v", r.Replace)
	}
	if len(r.Symbolic) != 1 {
		t.Fatalf("symbolic=%v", r.Symbolic)
	}
	if len(r.Other) != 1 {
		t.Fatalf("other=%v", r.Other)
	}
	if got := r.UnsupportedSummary(); got == "" {
		t.Fatal("empty summary")
	}
}
