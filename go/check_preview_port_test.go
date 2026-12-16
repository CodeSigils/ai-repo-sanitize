package sanitize

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCheckPreviewPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\\n%s", err, out)
	}

	makeClean := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "feat: clean commit"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\\n%s", args, err, out)
			}
		}
		return repo
	}

	makeAttributed := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\\n%s", args, err, out)
			}
		}
		msg := "feat: thing\\n\\nCo-authored-by: Claude <noreply@anthropic.com>\\n"
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\\n%s", err, out)
		}
		return repo
	}

	t.Run("clean-check-pass", func(t *testing.T) {
		repo := makeClean(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\\npython:\\n%s\\ngo:\\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "1 commit(s) scanned across all refs, 0 with AI attribution"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\\npython:\\n%s\\ngo:\\n%s", pyOut, goOut)
		}
	})

	t.Run("clean-preview-pass", func(t *testing.T) {
		repo := makeClean(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\\npython:\\n%s\\ngo:\\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "0 commit(s) would change across all refs:"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\\npython:\\n%s\\ngo:\\n%s", pyOut, goOut)
		}
	})

	t.Run("attributed-check-reports", func(t *testing.T) {
		repo := makeAttributed(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\\npython:\\n%s\\ngo:\\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) scanned across all refs, 1 with AI attribution", "feat: thing"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\\n%s", want, goOut)
			}
		}
	})

	t.Run("attributed-preview-reports", func(t *testing.T) {
		repo := makeAttributed(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\\npython:\\n%s\\ngo:\\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: thing"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\\n%s", want, goOut)
			}
		}
	})
}

func parseJSONOutput(t *testing.T, name, out string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &v); err != nil {
		t.Fatalf("%s: invalid json: %v\n%s", name, err, out)
	}
	return v
}

func TestCheckPreviewJSONPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	makeClean := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "feat: clean commit"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		return repo
	}

	makeAttributed := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		msg := "feat: thing\n\nCo-authored-by: Claude <noreply@anthropic.com>\n"
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
		return repo
	}

	t.Run("clean-check-json-pass", func(t *testing.T) {
		repo := makeClean(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		want := map[string]any{"command": "check", "offending_commits": []any{}, "scanned_commit_count": float64(1), "schema_version": float64(1), "scope": "all_refs"}
		if !reflect.DeepEqual(pyJSON, want) {
			t.Fatalf("unexpected json: %#v", pyJSON)
		}
	})

	t.Run("clean-preview-json-pass", func(t *testing.T) {
		repo := makeClean(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		want := map[string]any{"command": "preview", "matching_commits": []any{}, "schema_version": float64(1), "scope": "all_refs"}
		if !reflect.DeepEqual(pyJSON, want) {
			t.Fatalf("unexpected json: %#v", pyJSON)
		}
	})

	t.Run("attributed-check-json-reports", func(t *testing.T) {
		repo := makeAttributed(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["command"] != "check" || pyJSON["schema_version"] != float64(1) || pyJSON["scope"] != "all_refs" || pyJSON["scanned_commit_count"] != float64(1) {
			t.Fatalf("unexpected envelope: %#v", pyJSON)
		}
		commits, ok := pyJSON["offending_commits"].([]any)
		if !ok || len(commits) != 1 {
			t.Fatalf("unexpected offending_commits: %#v", pyJSON["offending_commits"])
		}
		entry, ok := commits[0].(map[string]any)
		if !ok || entry["subject"] != "feat: thing" {
			t.Fatalf("unexpected commit entry: %#v", commits[0])
		}
		sha, _ := entry["sha"].(string)
		if len(sha) != 40 {
			t.Fatalf("unexpected sha: %q", sha)
		}
	})

	t.Run("attributed-preview-json-reports", func(t *testing.T) {
		repo := makeAttributed(t)
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["command"] != "preview" || pyJSON["schema_version"] != float64(1) || pyJSON["scope"] != "all_refs" {
			t.Fatalf("unexpected envelope: %#v", pyJSON)
		}
		commits, ok := pyJSON["matching_commits"].([]any)
		if !ok || len(commits) != 1 {
			t.Fatalf("unexpected matching_commits: %#v", pyJSON["matching_commits"])
		}
		entry, ok := commits[0].(map[string]any)
		if !ok || entry["subject"] != "feat: thing" {
			t.Fatalf("unexpected commit entry: %#v", commits[0])
		}
		sha, _ := entry["sha"].(string)
		if len(sha) != 40 {
			t.Fatalf("unexpected sha: %q", sha)
		}
	})
}

func TestCLIVersionPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "--version")
	goExit, goOut := runCLI(t, root, nil, bin, "--version")
	if pyExit != goExit || pyExit != 0 {
		t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
	}
	if strings.TrimSpace(pyOut) != strings.TrimSpace(goOut) {
		t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
	}
	if !strings.Contains(pyOut, "ai-repo-sanitize") {
		t.Fatalf("unexpected version output: %q", pyOut)
	}
}

func TestCLIParseErrorPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()

	t.Run("unknown-command-exit-code", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "nope")
		goExit, goOut := runCLI(t, root, nil, bin, "nope")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
	})

	t.Run("invalid-format-exit-code", func(t *testing.T) {
		repo := filepath.Join(root, "repo-format")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "bad")
		goExit, goOut := runCLI(t, root, nil, bin, "check", "--path", repo, "--format", "bad")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
	})

	t.Run("help-exit-code", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "--help")
		goExit, goOut := runCLI(t, root, nil, bin, "--help")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, want := range []string{"check", "preview", "rewrite"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("subcommand-help-exit-code", func(t *testing.T) {
		for _, cmdName := range []string{"check", "preview", "rewrite"} {
			pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", cmdName, "--help")
			goExit, goOut := runCLI(t, root, nil, bin, cmdName, "--help")
			if pyExit != goExit || pyExit != 0 {
				t.Fatalf("%s: exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", cmdName, pyExit, goExit, pyOut, goOut)
			}
		}
	})

	t.Run("unknown-flag-exit-code", func(t *testing.T) {
		repo := filepath.Join(root, "repo-flag")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		for _, cmdName := range []string{"check", "preview", "rewrite"} {
			args := []string{cmdName, "--path", repo, "--bogus"}
			pyArgs := append([]string{python, "-m", "ai_repo_sanitize.cli"}, args...)
			pyExit, pyOut := runCLI(t, root, pyEnv, pyArgs...)
			goArgs := append([]string{bin}, args...)
			goExit, goOut := runCLI(t, root, nil, goArgs...)
			if pyExit != goExit || pyExit != 2 {
				t.Fatalf("%s: exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", cmdName, pyExit, goExit, pyOut, goOut)
			}
		}
	})
}

func TestCheckPreviewMultiCommitOrderPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	for _, args := range [][]string{
		{"git", "init", "--initial-branch", "master", repo},
		{"git", "-C", repo, "config", "user.name", "Tester"},
		{"git", "-C", repo, "config", "user.email", "t@example.com"},
	} {
		cmd := exec.Command(args[0], args[1:]...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	msgs := []string{
		"feat: first\n\nCo-authored-by: Claude <noreply@anthropic.com>\n",
		"feat: clean middle\n",
		"feat: third\n\nCo-authored-by: Claude <noreply@anthropic.com>\n",
	}
	for _, msg := range msgs {
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	t.Run("check-text-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"3 commit(s) scanned across all refs, 2 with AI attribution", "feat: third", "feat: first"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
		if strings.Index(pyOut, "feat: third") > strings.Index(pyOut, "feat: first") {
			t.Fatalf("expected third before first (reverse chronological):\n%s", pyOut)
		}
		if strings.Contains(pyOut, "clean middle") {
			t.Fatalf("clean commit should not be reported:\n%s", pyOut)
		}
	})

	t.Run("preview-text-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) would change across all refs:", "feat: third", "feat: first"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
		if strings.Index(pyOut, "feat: third") > strings.Index(pyOut, "feat: first") {
			t.Fatalf("expected third before first (reverse chronological):\n%s", pyOut)
		}
	})

	t.Run("check-json-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 2 {
			t.Fatalf("expected 2 commits: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		second, _ := commits[1].(map[string]any)
		if first["subject"] != "feat: third" || second["subject"] != "feat: first" {
			t.Fatalf("unexpected order: %#v", commits)
		}
	})

	t.Run("preview-json-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 2 {
			t.Fatalf("expected 2 commits: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		second, _ := commits[1].(map[string]any)
		if first["subject"] != "feat: third" || second["subject"] != "feat: first" {
			t.Fatalf("unexpected order: %#v", commits)
		}
	})
}

func TestCheckPreviewMultiRefOrderPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "branch", "other")
	commit("2026-01-02T00:00:00Z", "feat: master bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	run("git", "-C", repo, "checkout", "-q", "other")
	commit("2026-01-03T00:00:00Z", "feat: other bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	run("git", "-C", repo, "checkout", "-q", "master")

	t.Run("check-text-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"3 commit(s) scanned across all refs, 2 with AI attribution", "feat: other bad", "feat: master bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
		if strings.Index(pyOut, "feat: other bad") > strings.Index(pyOut, "feat: master bad") {
			t.Fatalf("expected other before master (reverse chronological):\n%s", pyOut)
		}
		if strings.Contains(pyOut, "base clean") {
			t.Fatalf("clean commit should not be reported:\n%s", pyOut)
		}
	})

	t.Run("preview-text-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) would change across all refs:", "feat: other bad", "feat: master bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
		if strings.Index(pyOut, "feat: other bad") > strings.Index(pyOut, "feat: master bad") {
			t.Fatalf("expected other before master (reverse chronological):\n%s", pyOut)
		}
	})

	t.Run("check-json-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(3) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 2 {
			t.Fatalf("expected 2 commits: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		second, _ := commits[1].(map[string]any)
		if first["subject"] != "feat: other bad" || second["subject"] != "feat: master bad" {
			t.Fatalf("unexpected order: %#v", commits)
		}
	})

	t.Run("preview-json-order", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 2 {
			t.Fatalf("expected 2 commits: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		second, _ := commits[1].(map[string]any)
		if first["subject"] != "feat: other bad" || second["subject"] != "feat: master bad" {
			t.Fatalf("unexpected order: %#v", commits)
		}
	})
}

func TestCheckPreviewTagRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	commit("2026-01-02T00:00:00Z", "feat: tagged bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	run("git", "-C", repo, "tag", "v1-bad")
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: tagged bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: tagged bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: tagged bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: tagged bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})
}

func TestCheckPreviewAnnotatedTagRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	commit("2026-01-02T00:00:00Z", "feat: annotated tagged bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	run("git", "-C", repo, "tag", "-a", "v1-annotated-bad", "-m", "annotated release tag")
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: annotated tagged bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: annotated tagged bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyPayload := parseJSONOutput(t, "python", pyOut)
		goPayload := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyPayload, goPayload) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyPayload, goPayload)
		}
		if pyPayload["schema_version"] != float64(1) || pyPayload["command"] != "check" || pyPayload["scope"] != "all_refs" || pyPayload["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected json payload: %#v", pyPayload)
		}
		offending := pyPayload["offending_commits"].([]any)
		if len(offending) != 1 || offending[0].(map[string]any)["subject"] != "feat: annotated tagged bad" {
			t.Fatalf("unexpected offending commits: %#v", offending)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyPayload := parseJSONOutput(t, "python", pyOut)
		goPayload := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyPayload, goPayload) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyPayload, goPayload)
		}
		if pyPayload["schema_version"] != float64(1) || pyPayload["command"] != "preview" || pyPayload["scope"] != "all_refs" {
			t.Fatalf("unexpected json payload: %#v", pyPayload)
		}
		matching := pyPayload["matching_commits"].([]any)
		if len(matching) != 1 || matching[0].(map[string]any)["subject"] != "feat: annotated tagged bad" {
			t.Fatalf("unexpected matching commits: %#v", matching)
		}
	})
}

func TestCheckPreviewNoteRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) string {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
		out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	bad := commit("2026-01-02T00:00:00Z", "feat: noted bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	run("git", "-C", repo, "update-ref", "refs/notes/custom", bad)
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: noted bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: noted bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: noted bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: noted bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})
}

func TestCheckPreviewRemoteTrackingRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) string {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
		out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	bad := commit("2026-01-02T00:00:00Z", "feat: remote-tracking bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	run("git", "-C", repo, "update-ref", "refs/remotes/origin/hidden", bad)
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: remote-tracking bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: remote-tracking bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: remote-tracking bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: remote-tracking bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})
}

func TestCheckPreviewPullRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) string {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
		shaCmd := exec.Command("git", "-C", repo, "rev-parse", "HEAD")
		out, err := shaCmd.Output()
		if err != nil {
			t.Fatalf("rev-parse: %v", err)
		}
		return strings.TrimSpace(string(out))
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	bad := commit("2026-01-02T00:00:00Z", "feat: pullref bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "update-ref", "refs/pull/1/head", bad)
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: pullref bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		if !strings.Contains(pyOut, "1 commit(s) would change across all refs:") || !strings.Contains(pyOut, "feat: pullref bad") {
			t.Fatalf("output missing expected text:\n%s", pyOut)
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: pullref bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		entry, _ := commits[0].(map[string]any)
		if entry["subject"] != "feat: pullref bad" {
			t.Fatalf("unexpected commit: %#v", entry)
		}
	})
}

func TestCheckPreviewEmptyRepoPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	run("git", "init", "--initial-branch", "master", repo)

	for _, sub := range []string{"check", "preview"} {
		sub := sub
		t.Run(sub, func(t *testing.T) {
			pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", sub, "--path", repo)
			goExit, goOut := runCLI(t, repo, nil, bin, sub, "--path", repo)
			if pyExit != goExit || pyExit != 1 {
				t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
			}
			if pyOut != goOut {
				t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
			}
			if !strings.Contains(pyOut, "error: no reachable commits to scan") {
				t.Fatalf("unexpected output:\n%s", pyOut)
			}
		})
		t.Run(sub+"-json", func(t *testing.T) {
			pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", sub, "--path", repo, "--format", "json")
			goExit, goOut := runCLI(t, repo, nil, bin, sub, "--path", repo, "--format", "json")
			if pyExit != goExit || pyExit != 1 {
				t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
			}
			if pyOut != goOut {
				t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
			}
			if !strings.Contains(pyOut, "error: no reachable commits to scan") {
				t.Fatalf("unexpected output:\n%s", pyOut)
			}
		})
	}
}

func TestCheckPreviewKeepAroundRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	commit("2026-01-02T00:00:00Z", "feat: keep-around bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	bad := strings.TrimSpace(string(func() []byte {
		out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatalf("rev-parse: %v", err)
		}
		return out
	}()))
	run("git", "-C", repo, "update-ref", "refs/keep-around/incident", bad)
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: keep-around bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: keep-around bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		if first["subject"] != "feat: keep-around bad" {
			t.Fatalf("unexpected commit: %#v", first)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		if first["subject"] != "feat: keep-around bad" {
			t.Fatalf("unexpected commit: %#v", first)
		}
	})
}

func TestCheckPreviewStashRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	commit("2026-01-02T00:00:00Z", "feat: stash bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	bad := strings.TrimSpace(string(func() []byte {
		out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatalf("rev-parse: %v", err)
		}
		return out
	}()))
	run("git", "-C", repo, "update-ref", "refs/stash", bad)
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: stash bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: stash bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		if first["subject"] != "feat: stash bad" {
			t.Fatalf("unexpected commit: %#v", first)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		if first["subject"] != "feat: stash bad" {
			t.Fatalf("unexpected commit: %#v", first)
		}
	})
}

func TestCheckPreviewBisectRefScanPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}

	goDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "ai-repo-sanitize")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/ai-repo-sanitize")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	commit := func(date, msg string) {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-m", msg)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}

	run("git", "init", "--initial-branch", "master", repo)
	run("git", "-C", repo, "config", "user.name", "Tester")
	run("git", "-C", repo, "config", "user.email", "t@example.com")
	commit("2026-01-01T00:00:00Z", "feat: base clean")
	run("git", "-C", repo, "checkout", "-q", "-b", "hidden")
	commit("2026-01-02T00:00:00Z", "feat: bisect bad\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	bad := strings.TrimSpace(string(func() []byte {
		out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatalf("rev-parse: %v", err)
		}
		return out
	}()))
	run("git", "-C", repo, "update-ref", "refs/bisect/bad", bad)
	run("git", "-C", repo, "checkout", "-q", "master")
	run("git", "-C", repo, "branch", "-D", "hidden")

	t.Run("check-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"2 commit(s) scanned across all refs, 1 with AI attribution", "feat: bisect bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("preview-text", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch\npython:\n%q\ngo:\n%q", pyOut, goOut)
		}
		for _, want := range []string{"1 commit(s) would change across all refs:", "feat: bisect bad"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("output missing %q:\n%s", want, pyOut)
			}
		}
	})

	t.Run("check-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "check", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		if pyJSON["scanned_commit_count"] != float64(2) {
			t.Fatalf("unexpected scanned_commit_count: %#v", pyJSON["scanned_commit_count"])
		}
		commits := pyJSON["offending_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		if first["subject"] != "feat: bisect bad" {
			t.Fatalf("unexpected commit: %#v", first)
		}
	})

	t.Run("preview-json", func(t *testing.T) {
		pyExit, pyOut := runCLI(t, repo, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo, "--format", "json")
		goExit, goOut := runCLI(t, repo, nil, bin, "preview", "--path", repo, "--format", "json")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		pyJSON := parseJSONOutput(t, "python", pyOut)
		goJSON := parseJSONOutput(t, "go", goOut)
		if !reflect.DeepEqual(pyJSON, goJSON) {
			t.Fatalf("json mismatch\npython: %#v\ngo: %#v", pyJSON, goJSON)
		}
		commits := pyJSON["matching_commits"].([]any)
		if len(commits) != 1 {
			t.Fatalf("expected 1 commit: %#v", commits)
		}
		first, _ := commits[0].(map[string]any)
		if first["subject"] != "feat: bisect bad" {
			t.Fatalf("unexpected commit: %#v", first)
		}
	})
}
