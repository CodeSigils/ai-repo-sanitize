package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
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

func TestPreflightCommandReadOnlyJSON(t *testing.T) {
	work := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=main", work)
	git("-C", work, "config", "user.name", "Fixture")
	git("-C", work, "config", "user.email", "fixture@example.invalid")
	git("-C", work, "config", "commit.gpgsign", "false")
	git("-C", work, "commit", "--allow-empty", "-qm", "flagged", "-m", "Co-authored-by: Claude")
	git("-C", work, "switch", "-qc", "side")
	git("-C", work, "commit", "--allow-empty", "-qm", "clean")
	git("-C", work, "switch", "-q", "main")
	before, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if code := runWithOutput([]string{"preflight", "--path", work, "--format", "json"}, &out); code != 0 {
		t.Fatalf("exit=%d out=%s", code, out.String())
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out.String()), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["command"] != "preflight" || payload["schema_version"] != float64(1) || payload["scope"] != "local_branch_refs" {
		t.Fatalf("payload=%v", payload)
	}
	if payload["total_updates"] != float64(2) {
		t.Fatalf("total_updates=%v", payload["total_updates"])
	}
	changed, _ := payload["changed_branches"].([]any)
	// main has attribution; side is clean but its parent is rewritten (parent remap cascade), so both change.
	if len(changed) != 2 || changed[0] != "main" || changed[1] != "side" {
		t.Fatalf("changed=%v", payload["changed_branches"])
	}
	unchanged, _ := payload["unchanged_branches"].([]any)
	if len(unchanged) != 0 {
		t.Fatalf("unchanged=%v", payload["unchanged_branches"])
	}
	after, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("refs changed: before=%v after=%v", before, after)
	}
}

func TestPreflightCommandReadOnlyText(t *testing.T) {
	work := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=main", work)
	git("-C", work, "config", "user.name", "Fixture")
	git("-C", work, "config", "user.email", "fixture@example.invalid")
	git("-C", work, "config", "commit.gpgsign", "false")
	git("-C", work, "commit", "--allow-empty", "-qm", "flagged", "-m", "Co-authored-by: Claude")
	git("-C", work, "switch", "-qc", "side")
	git("-C", work, "commit", "--allow-empty", "-qm", "clean")
	git("-C", work, "switch", "-q", "main")
	before, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if code := runWithOutput([]string{"preflight", "--path", work, "--format", "text"}, &out); code != 0 {
		t.Fatalf("exit=%d out=%s", code, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"planned branches: 2",
		"changed branches: 2",
		"unchanged branches: 0",
		"total updates: 2",
		"ref scope: branches=2 tags=0 remotes=0 notes=0 replace=0 symbolic=0 other=0 unsupported=false",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in output:\n%s", want, text)
		}
	}
	after, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("refs changed: before=%v after=%v", before, after)
	}
}

func refSnapshot(dir string) (map[string]string, error) {
	out, err := exec.Command("git", "-C", dir, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads").Output()
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			return nil, io.ErrUnexpectedEOF
		}
		m[parts[0]] = parts[1]
	}
	return m, nil
}

func TestPreflightCommandFailsClosedOnUnsupportedTag(t *testing.T) {
	work := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=main", work)
	git("-C", work, "config", "user.name", "Fixture")
	git("-C", work, "config", "user.email", "fixture@example.invalid")
	git("-C", work, "config", "commit.gpgsign", "false")
	git("-C", work, "commit", "--allow-empty", "-qm", "clean")
	git("-C", work, "tag", "v1")
	before, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}
	// include tags in snapshot for mutation check
	tagOut, err := exec.Command("git", "-C", work, "for-each-ref", "--format=%(refname) %(objectname)", "refs/tags").Output()
	if err != nil {
		t.Fatal(err)
	}
	beforeTag := strings.TrimSpace(string(tagOut))

	var out strings.Builder
	code := runWithOutput([]string{"preflight", "--path", work, "--format", "json"}, &out)
	if code != 1 {
		t.Fatalf("exit=%d out=%s", code, out.String())
	}
	if strings.TrimSpace(out.String()) != "" {
		t.Fatalf("expected no JSON report on failure, got: %s", out.String())
	}
	after, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("branch refs changed: before=%v after=%v", before, after)
	}
	tagOut2, err := exec.Command("git", "-C", work, "for-each-ref", "--format=%(refname) %(objectname)", "refs/tags").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(tagOut2)) != beforeTag {
		t.Fatalf("tag refs changed: before=%q after=%q", beforeTag, string(tagOut2))
	}
}

func TestPreflightCommandFailsClosedOnUnsupportedRemoteRef(t *testing.T) {
	work := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch=main", work)
	git("-C", work, "config", "user.name", "Fixture")
	git("-C", work, "config", "user.email", "fixture@example.invalid")
	git("-C", work, "config", "commit.gpgsign", "false")
	git("-C", work, "commit", "--allow-empty", "-qm", "clean")
	head := strings.TrimSpace(string(mustGitOut(t, work, "rev-parse", "HEAD")))
	git("-C", work, "update-ref", "refs/remotes/origin/main", head)
	before, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	code := runWithOutput([]string{"preflight", "--path", work, "--format", "text"}, &out)
	if code != 1 {
		t.Fatalf("exit=%d out=%s", code, out.String())
	}
	after, err := refSnapshot(work)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("branch refs changed: before=%v after=%v", before, after)
	}
}

func mustGitOut(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func TestPreflightCommandNoAttributionAllUnchanged(t *testing.T) {
	work := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch", "master")
	git("config", "user.name", "Test")
	git("config", "user.email", "t@example.com")
	git("config", "commit.gpgsign", "false")
	git("commit", "--allow-empty", "-m", "root")
	git("commit", "--allow-empty", "-m", "clean")

	beforeMaster := strings.TrimSpace(string(mustGitOut(t, work, "rev-parse", "refs/heads/master")))

	var out strings.Builder
	code := runWithOutput([]string{"preflight", "--path", work, "--format", "json"}, &out)
	if code != 0 {
		t.Fatalf("exit=%d out=%s", code, out.String())
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out.String())
	}
	if got["command"] != "preflight" || got["scope"] != "local_branch_refs" {
		t.Fatalf("unexpected payload: %#v", got)
	}
	if got["total_updates"].(float64) != 1 {
		t.Fatalf("total_updates=%v", got["total_updates"])
	}
	changed, _ := got["changed_branches"].([]any)
	unchanged, _ := got["unchanged_branches"].([]any)
	if len(changed) != 0 || len(unchanged) != 1 || unchanged[0].(string) != "master" {
		t.Fatalf("changed=%#v unchanged=%#v", changed, unchanged)
	}

	afterMaster := strings.TrimSpace(string(mustGitOut(t, work, "rev-parse", "refs/heads/master")))
	if beforeMaster != afterMaster {
		t.Fatalf("master changed: before=%s after=%s", beforeMaster, afterMaster)
	}
}

func TestPreflightCommandNoAttributionAllUnchangedText(t *testing.T) {
	work := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch", "master")
	git("config", "user.name", "Test")
	git("config", "user.email", "t@example.com")
	git("config", "commit.gpgsign", "false")
	git("commit", "--allow-empty", "-m", "root")
	git("commit", "--allow-empty", "-m", "clean")

	beforeMaster := strings.TrimSpace(string(mustGitOut(t, work, "rev-parse", "refs/heads/master")))

	var out strings.Builder
	code := runWithOutput([]string{"preflight", "--path", work, "--format", "text"}, &out)
	if code != 0 {
		t.Fatalf("exit=%d out=%s", code, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"planned branches: 1",
		"changed branches: 0",
		"unchanged branches: 1",
		"total updates: 1",
		"ref scope: branches=1 tags=0 remotes=0 notes=0 replace=0 symbolic=0 other=0 unsupported=false",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in output:\n%s", want, text)
		}
	}

	afterMaster := strings.TrimSpace(string(mustGitOut(t, work, "rev-parse", "refs/heads/master")))
	if beforeMaster != afterMaster {
		t.Fatalf("master changed: before=%s after=%s", beforeMaster, afterMaster)
	}
}

func TestPreflightCommandFailsClosedOnBlockedGitEnv(t *testing.T) {
	work := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "--initial-branch", "master")
	git("config", "user.name", "Test")
	git("config", "user.email", "t@example.com")
	git("config", "commit.gpgsign", "false")
	git("commit", "--allow-empty", "-m", "root")
	beforeMaster := strings.TrimSpace(string(mustGitOut(t, work, "rev-parse", "refs/heads/master")))

	cases := []struct{ name, value string }{
		{"GIT_OBJECT_DIRECTORY", "/tmp/not-allowed"},
		{"GIT_ALTERNATE_OBJECT_DIRECTORIES", "/tmp/not-allowed"},
		{"GIT_COMMON_DIR", "/tmp/not-allowed"},
		{"GIT_DIR", "/tmp/not-allowed"},
		{"GIT_WORK_TREE", "/tmp/not-allowed"},
		{"GIT_INDEX_FILE", "/tmp/not-allowed"},
		{"GIT_CONFIG_PARAMETERS", "'user.name=bad'"},
		{"GIT_CONFIG_COUNT", "1"},
		{"GIT_CONFIG_KEY_0", "user.name"},
		{"GIT_CONFIG_VALUE_0", "bad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			var out strings.Builder
			code := runWithOutput([]string{"preflight", "--path", work, "--format", "json"}, &out)
			if code != 1 {
				t.Fatalf("exit=%d out=%s", code, out.String())
			}
			if strings.Contains(out.String(), "\"command\":\"preflight\"") {
				t.Fatalf("expected no preflight report on env refusal: %s", out.String())
			}
			// Verify ref unchanged using a git command without the blocked env var.
			cmd := exec.Command("git", "-C", work, "rev-parse", "refs/heads/master")
			var filtered []string
			for _, e := range os.Environ() {
				if strings.HasPrefix(e, tc.name+"=") {
					continue
				}
				filtered = append(filtered, e)
			}
			cmd.Env = filtered
			b, err := cmd.Output()
			if err != nil {
				t.Fatalf("rev-parse after refusal: %v", err)
			}
			afterMaster := strings.TrimSpace(string(b))
			if beforeMaster != afterMaster {
				t.Fatalf("master changed: before=%s after=%s", beforeMaster, afterMaster)
			}
		})
	}
}
