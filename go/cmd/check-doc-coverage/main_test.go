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
	bin := filepath.Join(root, "check-doc-coverage")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	fixture := filepath.Join(root, "repository")
	if err := os.MkdirAll(filepath.Join(fixture, "scripts"), 0755); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../../scripts/check-doc-coverage.py")
	if err != nil {
		t.Fatal(err)
	}
	pyPath := filepath.Join(fixture, "scripts", "check-doc-coverage.py")
	if err := os.WriteFile(pyPath, script, 0644); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = fixture
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=master")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	git("add", "scripts")
	git("commit", "-qm", "base")
	git("branch", "baseline")
	if err := os.WriteFile(filepath.Join(fixture, "scripts", "new.py"), []byte("pass\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", "scripts/new.py")
	git("commit", "-qm", "code")
	git("branch", "code")
	if err := os.WriteFile(filepath.Join(fixture, "README.md"), []byte("docs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", "README.md")
	git("commit", "-qm", "docs")
	for _, args := range [][]string{{"--base", "baseline", "--head", "code"}, {"--base", "baseline", "--head", "HEAD"}, {"--base", "baseline", "--head", "baseline"}, {"--base", "missing", "--head", "HEAD"}, {"--bad"}, {"--base"}} {
		invoke := func(name string, arguments ...string) ([]byte, []byte, int) {
			t.Helper()
			cmd := exec.Command(name, arguments...)
			cmd.Dir = fixture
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
		pyout, pyerr, pycode := invoke("python3", append([]string{pyPath}, args...)...)
		goout, goerr, gocode := invoke(bin, args...)
		if pycode != gocode || !bytes.Equal(pyout, goout) || !bytes.Equal(pyerr, goerr) {
			t.Errorf("args=%q Python=(%d,%q,%q) Go=(%d,%q,%q)", args, pycode, pyout, pyerr, gocode, goout, goerr)
		}
	}
}
