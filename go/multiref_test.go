package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteMultipleRefsPreservesCommitTrees(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
		runGit(t, work, "add", name)
	}
	write("base", "base\n")
	runGit(t, work, "commit", "-qm", "base", "-m", "Co-authored-by: Claude")
	base := runGit(t, work, "rev-parse", "HEAD")
	write("main", "main\n")
	runGit(t, work, "commit", "-qm", "main change", "-m", "Co-authored-by: Human <human@example.invalid>")
	runGit(t, work, "switch", "-qc", "side", base)
	write("side", "side\n")
	runGit(t, work, "commit", "-qm", "side change", "-m", "Generated with tool")
	runGit(t, work, "tag", "-a", "fixture-tag", "-m", "fixture tag")
	oldSide := runGit(t, work, "rev-parse", "refs/heads/side")
	runGit(t, work, "switch", "-q", "master")
	runGit(t, work, "merge", "--no-ff", "-qm", "merge side", "side")
	oldHeads := strings.Fields(runGit(t, work, "rev-list", "--all"))
	if len(oldHeads) != 4 {
		t.Fatalf("fixture has %d commits, want 4", len(oldHeads))
	}
	trees := make(map[string]string, len(oldHeads))
	for _, sha := range oldHeads {
		trees[sha] = runGit(t, work, "rev-parse", sha+"^{tree}")
	}
	report, err := Rewrite(Plan{Work: work, Branch: "master"})
	if err != nil {
		t.Fatal(err)
	}
	if report.Pushed || len(report.Preview) != 2 {
		t.Fatalf("unexpected report: %+v", report)
	}
	data, err := os.ReadFile(filepath.Join(work, ".git", "filter-repo", "commit-map"))
	if err != nil {
		t.Fatal(err)
	}
	mapping := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] != "old" {
			mapping[fields[0]] = fields[1]
		}
	}
	for old, expectedTree := range trees {
		updated, ok := mapping[old]
		if !ok || strings.Trim(updated, "0") == "" {
			t.Fatalf("missing rewritten commit for %s", old)
		}
		if got := runGit(t, work, "rev-parse", updated+"^{tree}"); got != expectedTree {
			t.Fatalf("tree for %s changed: %s vs %s", old, got, expectedTree)
		}
	}
	if got := runGit(t, work, "rev-parse", "refs/heads/side"); got != mapping[oldSide] {
		t.Fatal("side branch does not point at rewritten side commit")
	}
	if got := runGit(t, work, "rev-parse", "refs/tags/fixture-tag^{commit}"); got != mapping[oldSide] {
		t.Fatal("tag does not point at rewritten side commit")
	}
	count, matches, err := Check(work)
	if err != nil || count != 4 || len(matches) != 0 {
		t.Fatalf("post-rewrite check: count=%d matches=%v err=%v", count, matches, err)
	}
	log := runGit(t, work, "log", "--all", "--format=%B")
	if !strings.Contains(log, "Co-authored-by: Human") || strings.Contains(log, "Co-authored-by: Claude") || strings.Contains(log, "Generated with tool") {
		t.Fatalf("unexpected rewritten messages: %s", log)
	}
}
