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
	bin := filepath.Join(root, "check-doc-claims")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	fixture := filepath.Join(root, "repository")
	if err := os.MkdirAll(filepath.Join(fixture, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "src", "exists.py"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../../scripts/check-doc-claims.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{
		"`src/exists.py` `src/` `uv sync --locked`\n",
		"`src/missing.py` `src/missing.py` `pyproject.toml` `https://example.invalid`\n",
		"`src/exists.py`, `src/absent.py!` `src/${name}`\n",
	} {
		if err := os.WriteFile(filepath.Join(fixture, "README.md"), []byte(doc), 0644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"--root", fixture}, {"--unknown"}, {"--root"}} {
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
			pyout, pyerr, pycode := invoke("python3", append([]string{script}, args...)...)
			goout, goerr, gocode := invoke(bin, args...)
			if pycode != gocode || !bytes.Equal(pyout, goout) || !bytes.Equal(pyerr, goerr) {
				t.Errorf("doc=%q args=%q Python=(%d,%q,%q) Go=(%d,%q,%q)", doc, args, pycode, pyout, pyerr, gocode, goout, goerr)
			}
		}
	}
}
