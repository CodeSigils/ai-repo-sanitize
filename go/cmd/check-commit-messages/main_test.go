package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "check-commit-messages")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(repo, "scripts", "check-commit-messages.py")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	git("commit", "--allow-empty", "-qm", "base")
	git("branch", "baseline")
	git("commit", "--allow-empty", "-qm", "fix: missing labels")
	git("-c", "user.name=dependabot[bot]", "commit", "--allow-empty", "-qm", "chore: bot")
	invoke := func(name string, args ...string) ([]byte, []byte, int) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(repo, "src"))
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			if e, ok := err.(*exec.ExitError); ok {
				code = e.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		return stdout.Bytes(), stderr.Bytes(), code
	}
	compare := func(args ...string) {
		t.Helper()
		a, b, c := invoke("python3", append([]string{script}, args...)...)
		x, y, z := invoke(bin, args...)
		if c != z || !bytes.Equal(a, x) || !bytes.Equal(b, y) {
			t.Errorf("args=%q Python=(%d,%q,%q) Go=(%d,%q,%q)", args, c, a, b, z, x, y)
		}
	}
	file := filepath.Join(root, "message")
	for _, message := range []string{"docs: ok\n", "fix: change\n\nwhat: reason\nwhy: benefit\n", "fix(scope)!: missing\n\nGenerated with tool\n", "ci: empty\n\nwhat:\nwhy:\n"} {
		if err := os.WriteFile(file, []byte(message), 0644); err != nil {
			t.Fatal(err)
		}
		compare("--message-file", file)
		compare("--message-file", file, "--allow-bodyless")
	}
	compare("--base", "baseline", "--head", "HEAD")
	compare("--base", "baseline", "--head", "HEAD", "--allow-bodyless")
}
