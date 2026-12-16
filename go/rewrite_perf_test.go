package sanitize

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func makeLinearRepo(b *testing.B, n int) string {
	b.Helper()
	dir := b.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			b.Fatalf("git %v: %v: %s", args, err, out)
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
			msg = msg + "\n\nCo-authored-by: Claude <noreply@anthropic.com>"
		}
		run("commit", "--allow-empty", "-m", msg)
	}
	return dir
}

func makeMergeHeavyRepo(b *testing.B, merges int) string {
	b.Helper()
	dir := b.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			b.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "--initial-branch", "master")
	run("config", "user.name", "Test")
	run("config", "user.email", "t@example.com")
	run("config", "commit.gpgsign", "false")
	run("commit", "--allow-empty", "-m", "root")
	for i := 0; i < merges; i++ {
		run("checkout", "-q", "-b", fmt.Sprintf("side-%d", i), "master")
		msg := fmt.Sprintf("side %d\n\nCo-authored-by: Claude <noreply@anthropic.com>", i)
		run("commit", "--allow-empty", "-m", msg)
		run("checkout", "-q", "master")
		run("commit", "--allow-empty", "-m", fmt.Sprintf("main %d", i))
		run("merge", "--no-ff", "-m", fmt.Sprintf("merge %d", i), fmt.Sprintf("side-%d", i))
	}
	_ = filepath.Separator
	return dir
}

func BenchmarkPlanRewriteMapLinear200(b *testing.B) {
	src := makeLinearRepo(b, 200)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		staging := filepath.Join(b.TempDir(), "staging")
		cmd := exec.Command("git", "init", "-q", "--initial-branch", "master", staging)
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("init staging: %v: %s", err, out)
		}
		if _, _, err := planRewriteMap(src, staging); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPlanRewriteMapMergeHeavy50(b *testing.B) {
	src := makeMergeHeavyRepo(b, 50)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		staging := filepath.Join(b.TempDir(), "staging")
		cmd := exec.Command("git", "init", "-q", "--initial-branch", "master", staging)
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("init staging: %v: %s", err, out)
		}
		if _, _, err := planRewriteMap(src, staging); err != nil {
			b.Fatal(err)
		}
	}
}
