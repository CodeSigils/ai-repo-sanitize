package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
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
