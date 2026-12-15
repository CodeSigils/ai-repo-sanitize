package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runDocCoverage(t *testing.T, name string, dir string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
	return exitErr.ExitCode(), string(out)
}

func initCoverageRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	run("git", "init", "--initial-branch", "master")
	run("git", "config", "user.name", "Tester")
	run("git", "config", "user.email", "t@example.com")
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "a.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", ".")
	run("git", "commit", "-m", "base")
	return root
}

func TestCheckDocCoveragePortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}
	script, err := filepath.Abs(filepath.Join("..", "scripts", "check-doc-coverage.py"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("python script missing: %v", err)
	}
	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "check-doc-coverage")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/check-doc-coverage")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	t.Run("code-with-docs-no-warning", func(t *testing.T) {
		root := initCoverageRepo(t)
		if err := os.WriteFile(filepath.Join(root, "src", "a.py"), []byte("x = 2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("base\nchanged\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "-C", root, "add", ".")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		cmd = exec.Command("git", "-C", root, "commit", "-m", "change")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		pyExit, pyOut := runDocCoverage(t, "python", root, python, script, "--root", root, "--base", "HEAD^", "--head", "HEAD")
		goExit, goOut := runDocCoverage(t, "go", root, bin, "--base", "HEAD^", "--head", "HEAD")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if strings.Contains(pyOut, "::warning::") || strings.Contains(goOut, "::warning::") {
			t.Fatalf("unexpected warning\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
		if strings.TrimSpace(pyOut) != strings.TrimSpace(goOut) {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("code-without-docs-warns", func(t *testing.T) {
		root := initCoverageRepo(t)
		if err := os.WriteFile(filepath.Join(root, "src", "a.py"), []byte("x = 2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "-C", root, "add", ".")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		cmd = exec.Command("git", "-C", root, "commit", "-m", "change")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		pyExit, pyOut := runDocCoverage(t, "python", root, python, script, "--root", root, "--base", "HEAD^", "--head", "HEAD")
		goExit, goOut := runDocCoverage(t, "go", root, bin, "--base", "HEAD^", "--head", "HEAD")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "::warning::code changed without a matching docs change: src/a.py"
		if !strings.Contains(pyOut, want) || !strings.Contains(goOut, want) {
			t.Fatalf("missing warning\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
		if !strings.Contains(pyOut, "1 changed file(s), 0 blocking findings") {
			t.Fatalf("python summary missing:\n%s", pyOut)
		}
		if !strings.Contains(goOut, "1 changed file(s), 0 blocking findings") {
			t.Fatalf("go summary missing:\n%s", goOut)
		}
	})

	t.Run("invalid-arg-exit-code", func(t *testing.T) {
		root := t.TempDir()
		pyExit, pyOut := runDocCoverage(t, "python", root, python, script, "--bogus")
		goExit, goOut := runDocCoverage(t, "go", root, bin, "--bogus")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, want := range []string{"usage error"} {
			if !strings.Contains(pyOut, want) || !strings.Contains(goOut, want) {
				t.Fatalf("missing %q\npython:\n%s\ngo:\n%s", want, pyOut, goOut)
			}
		}
	})
}
