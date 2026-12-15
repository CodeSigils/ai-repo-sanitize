package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type cliResult struct {
	code           int
	stdout, stderr []byte
}

func invokeCLI(t *testing.T, command string, args []string, env []string) cliResult {
	t.Helper()
	cmd := exec.Command(command, args...)
	cmd.Env = env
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
	return cliResult{code, stdout.Bytes(), stderr.Bytes()}
}

func TestReadOnlyDifferentialFixtures(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "sanitize")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	repoRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(repoRoot, "src"))
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	initWork := func(name string, args ...string) string {
		t.Helper()
		path := filepath.Join(root, name)
		arguments := append([]string{"init", "-q", "--initial-branch=main"}, args...)
		git(append(arguments, path)...)
		git("-C", path, "config", "user.name", "Fixture")
		git("-C", path, "config", "user.email", "fixture@example.invalid")
		return path
	}
	clean := initWork("clean")
	git("-C", clean, "commit", "--allow-empty", "-qm", "ordinary", "-m", "Co-authored-by: Human")
	detached := initWork("detached")
	git("-C", detached, "commit", "--allow-empty", "-qm", "Καλημέρα 世界", "-m", "Co-authored-by: Claude")
	git("-C", detached, "checkout", "-q", "--detach")
	shallowSource := initWork("shallow-source")
	git("-C", shallowSource, "commit", "--allow-empty", "-qm", "older", "-m", "Co-authored-by: Claude")
	git("-C", shallowSource, "commit", "--allow-empty", "-qm", "newer")
	shallow := filepath.Join(root, "shallow")
	git("clone", "-q", "--depth=1", "file://"+shallowSource, shallow)
	if got := git("-C", shallow, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Fatalf("fixture is not shallow: %s", got)
	}
	empty := initWork("empty")
	bare := filepath.Join(root, "bare.git")
	git("init", "-q", "--bare", bare)
	invalid := initWork("invalid")
	git("-C", invalid, "commit", "--allow-empty", "-qm", "base")
	tree := git("-C", invalid, "rev-parse", "HEAD^{tree}")
	parent := git("-C", invalid, "rev-parse", "HEAD")
	cmd := exec.Command("git", "-C", invalid, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader("tree " + tree + "\nparent " + parent + "\nauthor Fixture <fixture@example.invalid> 1700000000 +0000\ncommitter Fixture <fixture@example.invalid> 1700000000 +0000\n\ninvalid-\xff\xfe\n\nCo-authored-by: Claude\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	git("-C", invalid, "update-ref", "refs/heads/main", strings.TrimSpace(string(out)))
	sha256 := filepath.Join(root, "sha256")
	shaInit := exec.Command("git", "init", "-q", "--initial-branch=main", "--object-format=sha256", sha256)
	shaSupported := shaInit.Run() == nil
	if shaSupported {
		git("-C", sha256, "config", "user.name", "Fixture")
		git("-C", sha256, "config", "user.email", "fixture@example.invalid")
		git("-C", sha256, "commit", "--allow-empty", "-qm", "sha256", "-m", "Co-authored-by: Claude")
	}
	fixtures := []struct {
		name, path string
		supported  bool
	}{
		{"clean", clean, true}, {"detached-unicode", detached, true}, {"shallow", shallow, true}, {"empty", empty, true}, {"bare", bare, true},
		{"missing", filepath.Join(root, "missing"), true}, {"invalid", invalid, true}, {"sha256", sha256, shaSupported},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			if !fixture.supported {
				t.Skip("installed Git does not support SHA-256 repositories")
			}
			for _, mode := range []string{"check", "preview"} {
				for _, format := range []string{"text", "json"} {
					args := []string{mode, "--path", fixture.path, "--format", format}
					py := invokeCLI(t, "python3", append([]string{"-m", "ai_repo_sanitize.cli"}, args...), env)
					goResult := invokeCLI(t, bin, args, env)
					if py.code != goResult.code {
						t.Errorf("%s/%s exit Python=%d Go=%d; Python stderr=%s Go stderr=%s", mode, format, py.code, goResult.code, py.stderr, goResult.stderr)
						continue
					}
					if len(py.stdout) == 0 && len(goResult.stdout) == 0 {
						continue
					}
					if format == "json" {
						var a, b any
						if err := json.Unmarshal(py.stdout, &a); err != nil {
							t.Errorf("Python JSON: %v", err)
							continue
						}
						if err := json.Unmarshal(goResult.stdout, &b); err != nil {
							t.Errorf("Go JSON: %v", err)
							continue
						}
						if !reflect.DeepEqual(a, b) {
							t.Errorf("%s JSON Python=%s Go=%s", mode, py.stdout, goResult.stdout)
						}
					} else if !bytes.Equal(py.stdout, goResult.stdout) {
						t.Errorf("%s text Python=%q Go=%q", mode, py.stdout, goResult.stdout)
					}
				}
			}
		})
	}
}
