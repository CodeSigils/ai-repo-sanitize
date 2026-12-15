package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

type failedOutput struct{ short bool }

func (w failedOutput) Write(p []byte) (int, error) {
	if w.short {
		return 0, nil
	}
	return 0, io.ErrClosedPipe
}

func TestOutputFailuresReturnError(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=main", work)
	git("-C", work, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "clean")
	for _, args := range [][]string{{"--version"}, {"check", "--path", work, "--format", "json"}, {"preview", "--path", work, "--format", "text"}} {
		for _, short := range []bool{false, true} {
			if code := runWithOutput(args, failedOutput{short: short}); code != 1 {
				t.Errorf("args=%q short=%v exit=%d, want 1", args, short, code)
			}
		}
	}
}

func TestCLIReadOnlyContract(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "sanitize")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	work := filepath.Join(root, "work")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=main", work)
	git("-C", work, "config", "user.name", "Fixture")
	git("-C", work, "config", "user.email", "fixture@example.invalid")
	git("-C", work, "commit", "--allow-empty", "-qm", "flagged", "-m", "Co-authored-by: Claude")
	git("-C", work, "switch", "-qc", "side")
	git("-C", work, "commit", "--allow-empty", "-qm", "human", "-m", "Co-authored-by: Human")
	git("-C", work, "switch", "-q", "main")
	repoRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"check", "preview"} {
		cmd := exec.Command(bin, mode, "--path", work, "--format", "json")
		out, err := cmd.Output()
		if mode == "check" {
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 1 {
				t.Fatalf("check exit: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(out, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["command"] != mode || payload["scope"] != "all_refs" || payload["schema_version"] != float64(1) {
			t.Fatalf("%s: %s", mode, out)
		}
		python := exec.Command("python3", "-m", "ai_repo_sanitize.cli", mode, "--path", work, "--format", "json")
		python.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(repoRoot, "src"))
		pythonOut, pythonErr := python.Output()
		if mode == "check" {
			exit, ok := pythonErr.(*exec.ExitError)
			if !ok || exit.ExitCode() != 1 {
				t.Fatalf("python check exit: %v", pythonErr)
			}
		} else if pythonErr != nil {
			t.Fatal(pythonErr)
		}
		var expected map[string]any
		if err := json.Unmarshal(pythonOut, &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(payload, expected) {
			t.Fatalf("%s Go=%s Python=%s", mode, out, pythonOut)
		}
	}
	cmd := exec.Command(bin, "rewrite", "--format", "json")
	if err := cmd.Run(); err == nil {
		t.Fatal("rewrite must reject --format")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 {
		t.Fatalf("usage exit: %v", err)
	}
}
