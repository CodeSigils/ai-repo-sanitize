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

func TestPlanRewriteMapSubprocessCountLinear200(t *testing.T) {
	// Measurement helper (not a perf gate): counts git subprocess invocations.
	n := 200
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = src
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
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
	staging := filepath.Join(dir, "staging")
	run2 := func(args ...string) {
		cmd := exec.Command("git", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run2("init", "-q", "--initial-branch", "master", staging)

	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	countFile := filepath.Join(dir, "count")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\n" +
		"echo x >> " + strconv.Quote(countFile) + "\n" +
		"exec " + strconv.Quote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := os.Getenv("PATH")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+oldPath)

	if _, _, err := planRewriteMap(src, staging); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Count(string(b), "\n")
	t.Logf("git_subprocess_count=%d commits=%d", lines, n)
}
