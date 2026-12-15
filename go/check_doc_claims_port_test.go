package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runDocClaimsPort(t *testing.T, name string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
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

func TestCheckDocClaimsPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}
	script := filepath.Join("..", "scripts", "check-doc-claims.py")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("python script missing: %v", err)
	}

	t.Run("pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "src", "ok.py"), []byte("x = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See `src/ok.py`.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runDocClaimsPort(t, "python", python, script, "--root", root)
		goExit, goOut := runDocClaimsPort(t, "go", "go", "run", "./cmd/check-doc-claims", "--root", root)
		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 0 {
			t.Fatalf("expected pass, got %d\n%s", pyExit, pyOut)
		}
		if strings.TrimSpace(pyOut) != strings.TrimSpace(goOut) {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("missing-path", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See `src/missing.py`.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runDocClaimsPort(t, "python", python, script, "--root", root)
		goExit, goOut := runDocClaimsPort(t, "go", "go", "run", "./cmd/check-doc-claims", "--root", root)
		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected fail exit 1, got %d\n%s", pyExit, pyOut)
		}
		for _, want := range []string{"FAIL:", "README.md: documented path does not exist: src/missing.py", "check-doc-claims: FAIL (1 documented path(s) missing)"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("invalid-arg-exit-code", func(t *testing.T) {
		root := t.TempDir()
		pyExit, pyOut := runDocClaimsPort(t, "python", python, script, "--root", root, "--bogus")
		goExit, goOut := runDocClaimsPort(t, "go", "go", "run", "./cmd/check-doc-claims", "--root", root, "--bogus")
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
