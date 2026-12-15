package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runValidateDocs(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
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

func writeValidateFixture(t *testing.T, root, reviewDate string, brokenLink bool) {
	t.Helper()
	docs := []string{"README.md", "CONTRIBUTING.md", "SECURITY.md", "MAINTENANCE.md", "RESEARCH.md", "ROADMAP.md", "AGENTS.md", "docs/README.md", "docs/reference/ci-workflow-map.md", "docs/tutorial-first-scan.md"}
	commands := []string{"uv run ty check", "uv run ruff check .", "uv run pytest", "uv run python scripts/validate-docs.py"}
	hookCommands := []string{"uv run ruff check .", "uv run ty check", "uv run python scripts/validate-docs.py", "uv run python scripts/check-doc-claims.py"}
	workflowScripts := [][2]string{{"ci.yml", "check-commit-messages.py"}, {"ci.yml", "check-doc-claims.py"}, {"ci.yml", "check-doc-coverage.py"}, {"ci.yml", "validate-docs.py"}, {"pr-hygiene.yml", "check-pr-hygiene.py"}, {"pr-readiness.yml", "check-pr-readiness.py"}, {"release.yml", "check-doc-claims.py"}, {"release.yml", "validate-docs.py"}, {"url-audit.yml", "verify-urls.py"}}
	for _, d := range []string{".github/workflows", ".githooks", "docs/reference", "scripts"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var ci strings.Builder
	ci.WriteString("name: validate\n\njobs:\n  quality:\n    steps:\n")
	for _, c := range commands {
		ci.WriteString("      - run: " + c + "\n")
	}
	if err := os.WriteFile(filepath.Join(root, ".github/workflows/ci.yml"), []byte(ci.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, pair := range workflowScripts {
		wf := filepath.Join(root, ".github/workflows", pair[0])
		f, err := os.OpenFile(wf, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("      - run: python3 scripts/" + pair[1] + "\n"); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		scriptPath := filepath.Join(root, "scripts", pair[1])
		if err := os.WriteFile(scriptPath, []byte("#!/usr/bin/env python3\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".githooks/pre-commit"), []byte(strings.Join(hookCommands, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range docs {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		var body strings.Builder
		body.WriteString("> Last reviewed: " + reviewDate + "\n\n# Doc\n\n")
		if name == "README.md" || name == "CONTRIBUTING.md" {
			for _, c := range commands {
				body.WriteString("```sh\n" + c + "\n```\n")
			}
		}
		if name == "docs/reference/ci-workflow-map.md" {
			for _, pair := range workflowScripts {
				body.WriteString("<!-- ci-script-map: workflow=.github/workflows/" + pair[0] + " script=scripts/" + pair[1] + " -->\n")
			}
		}
		if brokenLink && name == "README.md" {
			body.WriteString("See [missing-file](nonexistent-target.md).\n")
		}
		body.WriteString("\n")
		if err := os.WriteFile(path, []byte(body.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestValidateDocsPortMatchesPython(t *testing.T) {
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		t.Skip("python3 not available")
	}
	script, err := filepath.Abs(filepath.Join("..", "scripts", "validate-docs.py"))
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
	bin := filepath.Join(t.TempDir(), "validate-docs")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/validate-docs")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go port: %v\n%s", err, out)
	}

	today := "2026-12-15"
	t.Run("clean-fixture-pass", func(t *testing.T) {
		root := t.TempDir()
		writeValidateFixture(t, root, today, false)
		pyExit, pyOut := runValidateDocs(t, root, python, script, "--root", root, "--today", today)
		goExit, goOut := runValidateDocs(t, root, bin, "--root", root, "--today", today)
		if pyExit != goExit || pyExit != 0 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		want := "validate-docs: PASS - docs and gates agree"
		if strings.TrimSpace(pyOut) != want || strings.TrimSpace(goOut) != want {
			t.Fatalf("output mismatch\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("broken-link-fails", func(t *testing.T) {
		root := t.TempDir()
		writeValidateFixture(t, root, today, true)
		pyExit, pyOut := runValidateDocs(t, root, python, script, "--root", root, "--today", today)
		goExit, goOut := runValidateDocs(t, root, bin, "--root", root, "--today", today)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		needle := "README.md: internal link target does not exist: nonexistent-target.md"
		if !strings.Contains(pyOut, needle) || !strings.Contains(goOut, needle) {
			t.Fatalf("missing finding\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("stale-review-fails", func(t *testing.T) {
		root := t.TempDir()
		writeValidateFixture(t, root, "2000-01-01", false)
		pyExit, pyOut := runValidateDocs(t, root, python, script, "--root", root, "--today", today)
		goExit, goOut := runValidateDocs(t, root, bin, "--root", root, "--today", today)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if !strings.Contains(pyOut, "last reviewed") || !strings.Contains(goOut, "last reviewed") {
			t.Fatalf("missing stale finding\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("workflow-map-drift-fails", func(t *testing.T) {
		root := t.TempDir()
		writeValidateFixture(t, root, today, false)
		ciPath := filepath.Join(root, ".github/workflows/ci.yml")
		f, err := os.OpenFile(ciPath, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("      - run: python3 scripts/extra-unmapped.py\n"); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "scripts/extra-unmapped.py"), []byte("#!/usr/bin/env python3\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runValidateDocs(t, root, python, script, "--root", root, "--today", today)
		goExit, goOut := runValidateDocs(t, root, bin, "--root", root, "--today", today)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		needle := "workflow script is not mapped: .github/workflows/ci.yml -> scripts/extra-unmapped.py"
		if !strings.Contains(pyOut, needle) || !strings.Contains(goOut, needle) {
			t.Fatalf("missing workflow-map drift finding\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("mapped-script-not-invoked-fails", func(t *testing.T) {
		root := t.TempDir()
		writeValidateFixture(t, root, today, false)
		ciPath := filepath.Join(root, ".github/workflows/ci.yml")
		content, err := os.ReadFile(ciPath)
		if err != nil {
			t.Fatal(err)
		}
		updated := strings.Replace(string(content), "      - run: python3 scripts/check-doc-claims.py\n", "", 1)
		if updated == string(content) {
			t.Fatal("expected workflow script line to replace")
		}
		if err := os.WriteFile(ciPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runValidateDocs(t, root, python, script, "--root", root, "--today", today)
		goExit, goOut := runValidateDocs(t, root, bin, "--root", root, "--today", today)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		needle := "mapped script is not invoked by workflow: .github/workflows/ci.yml -> scripts/check-doc-claims.py"
		if !strings.Contains(pyOut, needle) || !strings.Contains(goOut, needle) {
			t.Fatalf("missing mapped-not-invoked finding\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("workflow-map-missing-entry-fails", func(t *testing.T) {
		root := t.TempDir()
		writeValidateFixture(t, root, today, false)
		mapPath := filepath.Join(root, "docs/reference/ci-workflow-map.md")
		content, err := os.ReadFile(mapPath)
		if err != nil {
			t.Fatal(err)
		}
		marker := "<!-- ci-script-map: workflow=.github/workflows/ci.yml script=scripts/check-doc-claims.py -->\n"
		updated := strings.Replace(string(content), marker, "", 1)
		if updated == string(content) {
			t.Fatal("expected workflow-map marker to replace")
		}
		if err := os.WriteFile(mapPath, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		pyExit, pyOut := runValidateDocs(t, root, python, script, "--root", root, "--today", today)
		goExit, goOut := runValidateDocs(t, root, bin, "--root", root, "--today", today)
		if pyExit != goExit || pyExit != 1 {
			t.Fatalf("exit mismatch python=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		needle := "CI workflow map is missing entry: .github/workflows/ci.yml -> scripts/check-doc-claims.py"
		if !strings.Contains(pyOut, needle) || !strings.Contains(goOut, needle) {
			t.Fatalf("missing workflow-map entry finding\npython:\n%s\ngo:\n%s", pyOut, goOut)
		}
	})

	t.Run("invalid-arg-exit-code", func(t *testing.T) {
		root := t.TempDir()
		pyExit, pyOut := runValidateDocs(t, root, python, script, "--bogus")
		goExit, goOut := runValidateDocs(t, root, bin, "--bogus")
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
