package sanitize

import "testing"

func TestAnalyzeRewriteScope(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	runGit(t, dir, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	r, err := analyzeRewriteScope(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.ReachableCommits != 2 {
		t.Fatalf("commits=%d", r.ReachableCommits)
	}
	if r.CandidateMessages != 1 {
		t.Fatalf("candidates=%d", r.CandidateMessages)
	}
	if r.RefScope.HasUnsupported {
		t.Fatalf("unexpected unsupported: %+v", r.RefScope)
	}
	if len(r.RefScope.Branches) != 1 {
		t.Fatalf("branches=%v", r.RefScope.Branches)
	}
}

func TestAnalyzeRewriteScopeReportsUnsupportedRefs(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "root")
	runGit(t, dir, "tag", "v1")
	r, err := analyzeRewriteScope(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !r.RefScope.HasUnsupported {
		t.Fatal("expected unsupported")
	}
	if len(r.RefScope.Tags) != 1 {
		t.Fatalf("tags=%v", r.RefScope.Tags)
	}
}
