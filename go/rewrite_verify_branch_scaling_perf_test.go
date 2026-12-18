package sanitize

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestVerifyStagingRewriteResultPerBranchSubprocessCount(t *testing.T) {
	// Measurement helper (not a perf gate): shows repeated per-branch verification work.
	const commits = 50
	const branches = 10
	src := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = src
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q", "--initial-branch", "master")
	run("config", "user.name", "Test")
	run("config", "user.email", "t@example.com")
	run("config", "commit.gpgsign", "false")
	run("config", "tag.gpgsign", "false")
	run("commit", "--allow-empty", "-m", "root")
	for i := 0; i < commits-1; i++ {
		msg := fmt.Sprintf("commit %d", i)
		if i%10 == 0 {
			msg += "\n\nCo-authored-by: Claude <noreply@anthropic.com>"
		}
		run("commit", "--allow-empty", "-m", msg)
	}
	for i := 0; i < branches; i++ {
		run("branch", fmt.Sprintf("b%02d", i))
	}

	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != branches+1 { // master + b00..b09
		t.Fatalf("results=%d want %d", len(results), branches+1)
	}

	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	scope := classifyRefScope(before)

	bin := t.TempDir()
	countFile := filepath.Join(bin, "count")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\n" + "echo x >> " + strconv.Quote(countFile) + "\n" + "exec " + strconv.Quote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Current per-branch pattern.
	for _, res := range results {
		if err := verifyStagingRewriteResult(src, staging, res); err != nil {
			t.Fatalf("verify %s: %v", res.Branch, err)
		}
	}
	b, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	perBranch := strings.Count(string(b), "\n")

	// Reset counter and measure union verifier.
	if err := os.WriteFile(countFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = verifyBranchAndTagRewriteGraph(src, staging, before, scope, results, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	union := strings.Count(string(b), "\n")
	t.Logf("commits=%d branches=%d per_branch_git_subprocesses=%d union_git_subprocesses=%d", commits, len(results), perBranch, union)
}
