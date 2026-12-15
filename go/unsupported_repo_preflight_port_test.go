package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(t *testing.T, dir string, env []string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("%v\n%s", err, out)
	}
	return exitErr.ExitCode(), string(out)
}

func TestUnsupportedRepoPreflightPortMatchesPython(t *testing.T) {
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

	t.Run("bare-repo-check-refused", func(t *testing.T) {
		root := t.TempDir()
		bare := filepath.Join(root, "repo.git")
		cmd := exec.Command("git", "init", "--bare", bare)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init --bare: %v\n%s", err, out)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", bare)
		goExit, goOut := runCLI(t, root, nil, bin, "check", "--path", bare)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "bare repository is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("sha256-repo-check-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		cmd := exec.Command("git", "init", "--object-format=sha256", repo)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init --object-format=sha256: %v\n%s", err, out)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, root, nil, bin, "check", "--path", repo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "unsupported repository object format", "sha256"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("linked-worktree-check-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		worktree := filepath.Join(root, "wt")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
			{"git", "-C", repo, "worktree", "add", "-b", "wtbranch", worktree},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", worktree)
		goExit, goOut := runCLI(t, root, nil, bin, "check", "--path", worktree)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "linked worktree is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("partial-clone-check-refused", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src")
		clone := filepath.Join(root, "clone")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", src},
			{"git", "-C", src, "config", "user.name", "Tester"},
			{"git", "-C", src, "config", "user.email", "t@example.com"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "init"},
			{"git", "-C", src, "config", "uploadpack.allowfilter", "true"},
			{"git", "-C", src, "config", "uploadpack.allowanysha1inwant", "true"},
			{"git", "clone", "--filter=blob:none", "--no-checkout", "file://" + src, clone},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", clone)
		goExit, goOut := runCLI(t, root, nil, bin, "check", "--path", clone)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "partial clone / promisor remote is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("object-alternates-check-refused", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src")
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", src},
			{"git", "-C", src, "config", "user.name", "Tester"},
			{"git", "-C", src, "config", "user.email", "t@example.com"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "init"},
			{"git", "init", "--initial-branch", "master", repo},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		alt := filepath.Join(repo, ".git", "objects", "info", "alternates")
		if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(alt, []byte(filepath.Join(src, ".git", "objects")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, root, nil, bin, "check", "--path", repo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "repository with object alternates is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("env-object-alternates-check-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		env := []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES=/tmp/objects"}
		pyExit, pyOut := runCLI(t, root, append(pyEnv, env...), python, "-m", "ai_repo_sanitize.cli", "check", "--path", repo)
		goExit, goOut := runCLI(t, root, env, bin, "check", "--path", repo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "repository with object alternates is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("bare-repo-preview-refused", func(t *testing.T) {
		root := t.TempDir()
		bare := filepath.Join(root, "repo.git")
		cmd := exec.Command("git", "init", "--bare", bare)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init --bare: %v\n%s", err, out)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", bare)
		goExit, goOut := runCLI(t, root, nil, bin, "preview", "--path", bare)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "bare repository is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("sha256-repo-preview-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		cmd := exec.Command("git", "init", "--object-format=sha256", repo)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init --object-format=sha256: %v\n%s", err, out)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, root, nil, bin, "preview", "--path", repo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "unsupported repository object format", "sha256"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("linked-worktree-preview-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		worktree := filepath.Join(root, "wt")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
			{"git", "-C", repo, "worktree", "add", "-b", "wtbranch", worktree},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", worktree)
		goExit, goOut := runCLI(t, root, nil, bin, "preview", "--path", worktree)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "linked worktree is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("partial-clone-preview-refused", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src")
		clone := filepath.Join(root, "clone")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", src},
			{"git", "-C", src, "config", "user.name", "Tester"},
			{"git", "-C", src, "config", "user.email", "t@example.com"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "init"},
			{"git", "-C", src, "config", "uploadpack.allowfilter", "true"},
			{"git", "-C", src, "config", "uploadpack.allowanysha1inwant", "true"},
			{"git", "clone", "--filter=blob:none", "--no-checkout", "file://" + src, clone},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", clone)
		goExit, goOut := runCLI(t, root, nil, bin, "preview", "--path", clone)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "partial clone / promisor remote is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("object-alternates-preview-refused", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src")
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", src},
			{"git", "-C", src, "config", "user.name", "Tester"},
			{"git", "-C", src, "config", "user.email", "t@example.com"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "init"},
			{"git", "init", "--initial-branch", "master", repo},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		alt := filepath.Join(src, ".git", "objects")
		info := filepath.Join(repo, ".git", "objects", "info")
		if err := os.MkdirAll(info, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(alt+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, root, nil, bin, "preview", "--path", repo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "repository with object alternates is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("env-object-alternates-preview-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		env := []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES=/tmp/objects"}
		pyExit, pyOut := runCLI(t, root, append(pyEnv, env...), python, "-m", "ai_repo_sanitize.cli", "preview", "--path", repo)
		goExit, goOut := runCLI(t, root, env, bin, "preview", "--path", repo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "repository with object alternates is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("detached-head-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Test"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
			{"git", "-C", repo, "checkout", "--detach"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", repo, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", repo, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "cannot rewrite with detached HEAD"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("unborn-head-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		cmd := exec.Command("git", "init", "--initial-branch", "master", repo)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", repo, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", repo, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "unborn HEAD"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("missing-branch-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "T"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", repo, "--branch", "nope")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", repo, "--branch", "nope")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "target branch", "nope", "does not exist", "rewrite requires an existing local branch"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("shallow-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src")
		clone := filepath.Join(root, "shallow")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", src},
			{"git", "-C", src, "config", "user.name", "T"},
			{"git", "-C", src, "config", "user.email", "t@example.com"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "first"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "second"},
			{"git", "clone", "--depth=1", "file://" + src, clone},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", clone, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", clone, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "cannot rewrite a shallow repository"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("dirty-worktree-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "T"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("dirty\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", repo, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", repo, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "cannot rewrite with staged, unstaged, or untracked changes"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("bare-repo-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		bare := filepath.Join(root, "repo.git")
		cmd := exec.Command("git", "init", "--bare", bare)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init --bare: %v\n%s", err, out)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", bare, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", bare, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "bare repository is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("sha256-repo-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		cmd := exec.Command("git", "init", "--object-format=sha256", repo)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init --object-format=sha256: %v\n%s", err, out)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", repo, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", repo, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "unsupported repository object format", "sha256"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("linked-worktree-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		worktree := filepath.Join(root, "wt")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", repo},
			{"git", "-C", repo, "config", "user.name", "Tester"},
			{"git", "-C", repo, "config", "user.email", "t@example.com"},
			{"git", "-C", repo, "commit", "--allow-empty", "-m", "init"},
			{"git", "-C", repo, "worktree", "add", "-b", "wtbranch", worktree},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", worktree, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", worktree, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "linked worktree is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("object-alternates-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src")
		repo := filepath.Join(root, "repo")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", src},
			{"git", "-C", src, "config", "user.name", "Tester"},
			{"git", "-C", src, "config", "user.email", "t@example.com"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "init"},
			{"git", "init", "--initial-branch", "master", repo},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		alt := filepath.Join(src, ".git", "objects")
		info := filepath.Join(repo, ".git", "objects", "info")
		if err := os.MkdirAll(info, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(alt+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", repo, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", repo, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "repository with object alternates is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("env-object-alternates-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		repo := filepath.Join(root, "repo")
		cmd := exec.Command("git", "init", "--initial-branch", "master", repo)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
		altEnv := []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES=/tmp/objects"}
		pyAltEnv := append(append([]string{}, pyEnv...), altEnv...)

		pyExit, pyOut := runCLI(t, root, pyAltEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", repo, "--branch", "master")
		goExit, goOut := runCLI(t, root, altEnv, bin, "rewrite", "--path", repo, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "repository with object alternates is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("partial-clone-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src")
		clone := filepath.Join(root, "clone")
		for _, args := range [][]string{
			{"git", "init", "--initial-branch", "master", src},
			{"git", "-C", src, "config", "user.name", "Tester"},
			{"git", "-C", src, "config", "user.email", "t@example.com"},
			{"git", "-C", src, "commit", "--allow-empty", "-m", "init"},
			{"git", "-C", src, "config", "uploadpack.allowfilter", "true"},
			{"git", "-C", src, "config", "uploadpack.allowanysha1inwant", "true"},
			{"git", "clone", "--filter=blob:none", "--no-checkout", "file://" + src, clone},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", clone, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", clone, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "partial clone / promisor remote is not supported"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("non-git-path-check-refused", func(t *testing.T) {
		root := t.TempDir()
		notRepo := filepath.Join(root, "not-a-repo")
		if err := os.MkdirAll(notRepo, 0o755); err != nil {
			t.Fatal(err)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "check", "--path", notRepo)
		goExit, goOut := runCLI(t, root, nil, bin, "check", "--path", notRepo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "not a git repository"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("non-git-path-preview-refused", func(t *testing.T) {
		root := t.TempDir()
		notRepo := filepath.Join(root, "not-a-repo")
		if err := os.MkdirAll(notRepo, 0o755); err != nil {
			t.Fatal(err)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "preview", "--path", notRepo)
		goExit, goOut := runCLI(t, root, nil, bin, "preview", "--path", notRepo)

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "not a git repository"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})

	t.Run("non-git-path-rewrite-refused", func(t *testing.T) {
		root := t.TempDir()
		notRepo := filepath.Join(root, "not-a-repo")
		if err := os.MkdirAll(notRepo, 0o755); err != nil {
			t.Fatal(err)
		}

		pyExit, pyOut := runCLI(t, root, pyEnv, python, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", notRepo, "--branch", "master")
		goExit, goOut := runCLI(t, root, nil, bin, "rewrite", "--path", notRepo, "--branch", "master")

		if pyExit != goExit {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 1 {
			t.Fatalf("expected exit 1, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for _, want := range []string{"error:", "not a git repository"} {
			if !strings.Contains(pyOut, want) {
				t.Fatalf("python output missing %q:\n%s", want, pyOut)
			}
			if !strings.Contains(goOut, want) {
				t.Fatalf("go output missing %q:\n%s", want, goOut)
			}
		}
	})
}
