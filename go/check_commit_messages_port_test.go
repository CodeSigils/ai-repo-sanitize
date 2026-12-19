package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runCommitMessages(t *testing.T, dir string, env []string, args ...string) (int, string) {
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

func initCommitRepo(t *testing.T) string {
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
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("git", "add", ".")
	run("git", "commit", "-m", "chore: base", "-m", "what: base", "-m", "why: base")
	return root
}

func TestCheckCommitMessagesPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}
	script, err := filepath.Abs(filepath.Join("..", "scripts", "check-commit-messages.py"))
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
	pyEnv := []string{"PYTHONPATH=" + filepath.Join(goDir, "..", "src")}
	bin := filepath.Join(t.TempDir(), "check-commit-messages")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/check-commit-messages")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	t.Run("message-file-pass", func(t *testing.T) {
		dir := t.TempDir()
		msg := filepath.Join(dir, "msg.txt")
		if err := os.WriteFile(msg, []byte("fix: thing\n\nwhat: fix it\nwhy: needed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", msg)
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", msg)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 1 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("message-file-missing-body-fails", func(t *testing.T) {
		dir := t.TempDir()
		msg := filepath.Join(dir, "msg.txt")
		if err := os.WriteFile(msg, []byte("fix: thing\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", msg)
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", msg)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, needle := range []string{"requires a non-empty what: paragraph", "requires a non-empty why: paragraph"} {
			if !strings.Contains(pyOut, needle) || !strings.Contains(goOut, needle) {
				t.Fatalf("missing %q\npython:\n%s\ngo:\n%s", needle, pyOut, goOut)
			}
		}
	})

	t.Run("range-mode-fails-on-attribution", func(t *testing.T) {
		root := initCommitRepo(t)
		if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("base\nmore\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "-C", root, "add", ".")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		cmd = exec.Command("git", "-C", root, "commit", "-m", "fix: change", "-m", "what: changed", "-m", "why: needed", "-m", "Co-authored-by: Claude <noreply@anthropic.com>")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		pyExit, pyOut := runCommitMessages(t, root, pyEnv, python, script, "--base", "HEAD^", "--head", "HEAD")
		goExit, goOut := runCommitMessages(t, root, nil, bin, "--base", "HEAD^", "--head", "HEAD")
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if !strings.Contains(pyOut, "contains an AI-attribution trailer") || !strings.Contains(goOut, "contains an AI-attribution trailer") {
			t.Fatalf("missing attribution finding\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("allow-bodyless-message-file-pass", func(t *testing.T) {
		dir := t.TempDir()
		msg := filepath.Join(dir, "msg.txt")
		if err := os.WriteFile(msg, []byte("fix: thing\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", msg, "--allow-bodyless")
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", msg, "--allow-bodyless")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 1 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("dependabot-author-bodyless-range-pass", func(t *testing.T) {
		root := initCommitRepo(t)
		if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("base\nmore\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"git", "-C", root, "add", "."},
			{"git", "-C", root, "-c", "user.name=dependabot[bot]", "-c", "user.email=49699333+dependabot[bot]@users.noreply.github.com", "commit", "-m", "chore: bump dep"},
		} {
			cmd := exec.Command(args[0], args[1:]...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
		pyExit, pyOut := runCommitMessages(t, root, pyEnv, python, script, "--base", "HEAD^", "--head", "HEAD")
		goExit, goOut := runCommitMessages(t, root, nil, bin, "--base", "HEAD^", "--head", "HEAD")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 1 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("message-file-allow-bodyless-pass", func(t *testing.T) {
		dir := t.TempDir()
		msg := filepath.Join(dir, "msg.txt")
		if err := os.WriteFile(msg, []byte("fix: subject only\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", msg, "--allow-bodyless")
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", msg, "--allow-bodyless")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 1 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("invalid-args-exit-code", func(t *testing.T) {
		dir := t.TempDir()
		msg := filepath.Join(dir, "msg.txt")
		if err := os.WriteFile(msg, []byte("fix: thing\n\nwhat: x\nwhy: y\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, _ := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", msg, "--base", "HEAD", "--head", "HEAD")
		goExit, _ := runCommitMessages(t, dir, nil, bin, "--message-file", msg, "--base", "HEAD", "--head", "HEAD")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d", pyExit, goExit)
		}
	})

	t.Run("missing-args-exit-code", func(t *testing.T) {
		dir := t.TempDir()
		pyExit, _ := runCommitMessages(t, dir, pyEnv, python, script)
		goExit, _ := runCommitMessages(t, dir, nil, bin)
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d", pyExit, goExit)
		}
	})

	t.Run("unknown-flag-exit-code", func(t *testing.T) {
		dir := t.TempDir()
		msg := filepath.Join(dir, "msg.txt")
		if err := os.WriteFile(msg, []byte("fix: thing\n\nwhat: x\nwhy: y\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, _ := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", msg, "--bogus")
		goExit, _ := runCommitMessages(t, dir, nil, bin, "--message-file", msg, "--bogus")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d", pyExit, goExit)
		}
	})

	t.Run("base-without-head-exit-code", func(t *testing.T) {
		root := initCommitRepo(t)
		pyExit, _ := runCommitMessages(t, root, pyEnv, python, script, "--base", "HEAD")
		goExit, _ := runCommitMessages(t, root, nil, bin, "--base", "HEAD")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d", pyExit, goExit)
		}
	})

	t.Run("head-without-base-exit-code", func(t *testing.T) {
		root := initCommitRepo(t)
		pyExit, _ := runCommitMessages(t, root, pyEnv, python, script, "--head", "HEAD")
		goExit, _ := runCommitMessages(t, root, nil, bin, "--head", "HEAD")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d", pyExit, goExit)
		}
	})

	t.Run("missing-message-file-read-error", func(t *testing.T) {
		dir := t.TempDir()
		missing := filepath.Join(dir, "nope.txt")
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", missing)
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", missing)
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, needle := range []string{"could not read messages", "no such file or directory"} {
			if !strings.Contains(strings.ToLower(pyOut), needle) || !strings.Contains(strings.ToLower(goOut), needle) {
				t.Fatalf("missing %q\npython:\n%s\ngo:\n%s", needle, pyOut, goOut)
			}
		}
	})

	t.Run("bad-revision-range-read-error", func(t *testing.T) {
		root := initCommitRepo(t)
		pyExit, pyOut := runCommitMessages(t, root, pyEnv, python, script, "--base", "NOPE", "--head", "HEAD")
		goExit, goOut := runCommitMessages(t, root, nil, bin, "--base", "NOPE", "--head", "HEAD")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, needle := range []string{"could not read messages", "unknown revision"} {
			if !strings.Contains(strings.ToLower(pyOut), needle) || !strings.Contains(strings.ToLower(goOut), needle) {
				t.Fatalf("missing %q\npython:\n%s\ngo:\n%s", needle, pyOut, goOut)
			}
		}
	})

	t.Run("message-file-directory-read-error", func(t *testing.T) {
		dir := t.TempDir()
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", dir)
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", dir)
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		for _, needle := range []string{"could not read messages", "is a directory"} {
			if !strings.Contains(strings.ToLower(pyOut), needle) || !strings.Contains(strings.ToLower(goOut), needle) {
				t.Fatalf("missing %q\npython:\n%s\ngo:\n%s", needle, pyOut, goOut)
			}
		}
	})

	t.Run("range-outside-git-repo-read-error", func(t *testing.T) {
		dir := t.TempDir()
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--base", "HEAD", "--head", "HEAD")
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--base", "HEAD", "--head", "HEAD")
		if pyExit != goExit || pyExit != 2 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyOut != goOut {
			t.Fatalf("output mismatch:\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
		for _, needle := range []string{"could not read messages", "not a git repository"} {
			if !strings.Contains(strings.ToLower(pyOut), needle) {
				t.Fatalf("missing %q\npython:\n%s\ngo:\n%s", needle, pyOut, goOut)
			}
		}
	})

	t.Run("message-file-crlf-and-no-final-newline-pass", func(t *testing.T) {
		dir := t.TempDir()
		crlf := filepath.Join(dir, "crlf.txt")
		if err := os.WriteFile(crlf, []byte("fix: thing\r\n\r\nwhat: x\r\nwhy: y\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", crlf)
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", crlf)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("crlf exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 1 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("crlf output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}

		noNL := filepath.Join(dir, "nonl.txt")
		if err := os.WriteFile(noNL, []byte("fix: thing\n\nwhat: x\nwhy: y"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut = runCommitMessages(t, dir, pyEnv, python, script, "--message-file", noNL)
		goExit, goOut = runCommitMessages(t, dir, nil, bin, "--message-file", noNL)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("no-final-newline exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("no-final-newline output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("message-file-utf8-bom-pass", func(t *testing.T) {
		dir := t.TempDir()
		bom := filepath.Join(dir, "bom.txt")
		if err := os.WriteFile(bom, append([]byte{0xEF, 0xBB, 0xBF}, []byte("fix: thing\n\nwhat: x\nwhy: y\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", bom)
		goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", bom)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 1 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("range-empty-base-equals-head-pass", func(t *testing.T) {
		root := initCommitRepo(t)
		pyExit, pyOut := runCommitMessages(t, root, pyEnv, python, script, "--base", "HEAD", "--head", "HEAD")
		goExit, goOut := runCommitMessages(t, root, nil, bin, "--base", "HEAD", "--head", "HEAD")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 0 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("range-multi-commit-pass", func(t *testing.T) {
		root := initCommitRepo(t)
		for i, msg := range []string{"fix: one", "fix: two"} {
			name := filepath.Join(root, "f.txt")
			if err := os.WriteFile(name, []byte(msg+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{
				{"git", "-C", root, "add", "."},
				{"git", "-C", root, "commit", "-m", msg, "-m", "what: " + msg, "-m", "why: needed"},
			} {
				cmd := exec.Command(args[0], args[1:]...)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %v\n%s", args, err, out)
				}
			}
			_ = i
		}
		pyExit, pyOut := runCommitMessages(t, root, pyEnv, python, script, "--base", "HEAD~2", "--head", "HEAD")
		goExit, goOut := runCommitMessages(t, root, nil, bin, "--base", "HEAD~2", "--head", "HEAD")
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "check-commit-messages: PASS: checked 2 commit(s)"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("message-file-unicode-line-separators-parity", func(t *testing.T) {
		for name, sep := range map[string]string{
			"line-separator-u2028":      "\u2028",
			"paragraph-separator-u2029": "\u2029",
			"nel-u0085":                 "\u0085",
			"carriage-return":           "\r",
			"vertical-tab":              "\v",
			"form-feed":                 "\f",
			"file-separator":            "\x1c",
			"group-separator":           "\x1d",
			"record-separator":          "\x1e",
		} {
			sep := sep
			name := name
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				msg := filepath.Join(dir, name+".txt")
				message := "fix: thing\n\nwhat: done" + sep + "why: needed\n"
				if err := os.WriteFile(msg, []byte(message), 0o644); err != nil {
					t.Fatal(err)
				}
				pyExit, pyOut := runCommitMessages(t, dir, pyEnv, python, script, "--message-file", msg)
				goExit, goOut := runCommitMessages(t, dir, nil, bin, "--message-file", msg)
				if pyExit != goExit {
					t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
				}
				if pyOut != goOut {
					t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
				}
			})
		}
	})
}
