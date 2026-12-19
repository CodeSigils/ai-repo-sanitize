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

func TestVerifyStagingRewriteResultSubprocessCountLinear(t *testing.T) {
	n := 50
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
	run("commit", "--allow-empty", "-m", "root")
	for i := 0; i < n-1; i++ {
		msg := fmt.Sprintf("commit %d", i)
		if i%10 == 0 {
			msg += "\n\nCo-authored-by: Claude <noreply@anthropic.com>"
		}
		run("commit", "--allow-empty", "-m", msg)
	}
	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	countFile := filepath.Join(bin, "count")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\necho x >> " + strconv.Quote(countFile) + "\nexec " + strconv.Quote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := verifyStagingRewriteResult(src, staging, res); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("git_subprocess_count=%d commits=%d", strings.Count(string(b), "\n"), n)
}
