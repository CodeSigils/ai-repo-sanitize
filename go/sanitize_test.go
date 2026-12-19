package sanitize

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedAttributionFixtures(t *testing.T) {
	data, err := os.ReadFile("../tests/fixtures/attribution-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string `json:"name"`
		Input    string `json:"input"`
		InputHex string `json:"input_hex"`
		Match    bool   `json:"match"`
		Clean    string `json:"clean"`
		CleanHex string `json:"clean_hex"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			message, clean := []byte(c.Input), []byte(c.Clean)
			if c.InputHex != "" {
				message, err = hex.DecodeString(c.InputHex)
				if err != nil {
					t.Fatal(err)
				}
			}
			if c.CleanHex != "" {
				clean, err = hex.DecodeString(c.CleanHex)
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := hasAttribution(message); got != c.Match {
				t.Errorf("match=%v want %v", got, c.Match)
			}
			program := "import sys, textwrap; ns = {}; exec('def transform(message):\\n' + textwrap.indent(sys.argv[1], '    '), ns); sys.stdout.buffer.write(ns['transform'](bytes.fromhex(sys.argv[2])))"
			out, err := exec.Command("python3", "-c", program, callback, hex.EncodeToString(message)).Output()
			if err != nil {
				t.Fatalf("callback: %v", err)
			}
			if !bytes.Equal(out, clean) {
				t.Errorf("callback=%q want %q", out, clean)
			}
			if got := stripAttribution(message); !bytes.Equal(got, clean) {
				t.Errorf("stripAttribution=%q want %q", got, clean)
			}
		})
	}
}

func TestMatchingAgreesWithPythonOracle(t *testing.T) {
	cases := [][]byte{
		[]byte("Co-authored-by: CLAUDE\r\n"), []byte("Co-authored-by: human\n"),
		[]byte("Generated\vwith tool"), []byte("Assisted withfoobar"),
		[]byte("subject\n\xff\xfe Co-authored-by: codex"), []byte("ultraworked with"),
	}
	for _, message := range cases {
		cmd := exec.Command("python3", "-c", "import sys; sys.path.insert(0, '../src'); from ai_repo_sanitize.patterns import has_attribution; print(int(has_attribution(bytes.fromhex(sys.argv[1]))))", hex.EncodeToString(message))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("python oracle: %v", err)
		}
		want := strings.TrimSpace(string(out)) == "1"
		if got := hasAttribution(message); got != want {
			t.Errorf("%q: go=%v python=%v", message, got, want)
		}
	}
}

func TestStripAttributionMatchesPythonOracle(t *testing.T) {
	cases := [][]byte{
		[]byte(""),
		[]byte("subject\n"),
		[]byte("subject\n\nCo-authored-by: Claude <noreply@anthropic.com>\n"),
		[]byte("subject\r\n\r\nCo-authored-by: Cursor\r\n"),
		[]byte("subject\n\nCo-authored-by: Human <human@example.invalid>\n"),
		[]byte("subject\n\nGenerated with tool\n\n\n"),
		[]byte("Assisted with tool\n"),
		[]byte("subject\n\xff\xfe Co-authored-by: codex\n"),
		[]byte("Co-authored-by: sisyphus-dev-ai <sisyphus-dev-ai@users.noreply.github.com>\n"),
		[]byte("docs: note\n\nCo-authored-by: Sisyphus <clio-agent@sisyphuslabs.ai>\n"),
	}
	for _, message := range cases {
		cmd := exec.Command("python3", "-c", "import sys; sys.path.insert(0, '../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(message))
		want, err := cmd.Output()
		if err != nil {
			t.Fatalf("python oracle: %v", err)
		}
		if got := stripAttribution(message); !bytes.Equal(got, want) {
			t.Errorf("message=%q\n got=%q\nwant=%q", message, got, want)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	if len(args) > 0 && (args[0] == "init" || args[0] == "clone") {
		// Keep tests deterministic in environments with global commit signing.
		target := dir
		if args[0] == "clone" {
			target = args[len(args)-1]
			if !filepath.IsAbs(target) {
				target = filepath.Join(dir, target)
			}
		} else {
			// git init may take a target directory as last non-flag arg.
			for i := len(args) - 1; i >= 1; i-- {
				a := args[i]
				if strings.HasPrefix(a, "-") {
					continue
				}
				// skip values for flags that take a value
				if i > 0 && (args[i-1] == "-b" || args[i-1] == "--initial-branch" || args[i-1] == "--template" || args[i-1] == "--separate-git-dir" || args[i-1] == "--object-format" || args[i-1] == "--ref-format") {
					continue
				}
				cand := a
				if !filepath.IsAbs(cand) {
					cand = filepath.Join(dir, cand)
				}
				if info, err := os.Stat(cand); err == nil && info.IsDir() {
					target = cand
				}
				break
			}
		}
		cfg := exec.Command("git", "-C", target, "config", "commit.gpgsign", "false")
		if out, err := cfg.CombinedOutput(); err != nil {
			t.Fatalf("git config commit.gpgsign false: %v: %s", err, out)
		}
		cfg2 := exec.Command("git", "-C", target, "config", "tag.gpgsign", "false")
		if out, err := cfg2.CombinedOutput(); err != nil {
			t.Fatalf("git config tag.gpgsign false: %v: %s", err, out)
		}
	}
	return strings.TrimSpace(string(out))
}

func TestAttributionByteContract(t *testing.T) {
	cases := []struct {
		message []byte
		want    bool
	}{
		{[]byte("Co-authored-by: Claude <x>"), true},
		{[]byte("Co-authored-by: Human <x>"), false},
		{[]byte("Assisted withfoobar"), false},
		{[]byte("GENERATED\vWITH tool"), true},
		{[]byte("Co-authored-by: \xff\xff CODEx"), true},
		{[]byte("ordinary message"), false},
	}
	for _, c := range cases {
		if got := hasAttribution(c.message); got != c.want {
			t.Errorf("%q: got %v want %v", c.message, got, c.want)
		}
	}
}

func TestCheckPreviewAllRefs(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "clean")
	runGit(t, work, "switch", "-qc", "side")
	runGit(t, work, "commit", "--allow-empty", "-qm", "flagged", "-m", "Co-authored-by: Claude <fixture@example.invalid>")
	runGit(t, work, "switch", "-q", "main")
	count, matches, err := Check(work)
	if err != nil || count != 2 || len(matches) != 1 || matches[0].Subject != "flagged" {
		t.Fatalf("check: count=%d matches=%v error=%v", count, matches, err)
	}
	preview, err := Preview(work)
	if err != nil || len(preview) != 1 || preview[0] != matches[0] {
		t.Fatalf("preview: %v error=%v", preview, err)
	}
}

func TestCheckRejectsRequiredCommitOutsideSnapshot(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	unreachable := runGit(t, work, "commit-tree", tree, "-m", "unreachable")
	if _, _, err := check(work, unreachable); err == nil || !strings.Contains(err.Error(), "absent from scan snapshot") {
		t.Fatalf("expected refusal: %v", err)
	}
}

func TestCheckRejectsNULInCommitMessage(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "base")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	parent := runGit(t, work, "rev-parse", "HEAD")
	cmd := exec.Command("git", "hash-object", "--literally", "-t", "commit", "-w", "--stdin")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader("tree " + tree + "\nparent " + parent + "\nauthor Fixture <fixture@example.invalid> 1700000000 +0000\ncommitter Fixture <fixture@example.invalid> 1700000000 +0000\n\nclean\x00\nCo-authored-by: Claude\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "update-ref", "refs/heads/main", strings.TrimSpace(string(out)))
	if _, _, err := Check(work); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("expected NUL error, got %v", err)
	}
	if _, err := Preview(work); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("expected preview NUL error, got %v", err)
	}
	before := runGit(t, work, "rev-parse", "HEAD")
	if _, err := Rewrite(Plan{Work: work, Branch: "main"}); err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("expected rewrite NUL error, got %v", err)
	}
	if got := runGit(t, work, "rev-parse", "HEAD"); got != before {
		t.Fatal("rewrite changed malformed history")
	}
}

func TestScansUseVerifiedCommitSnapshotWhenRefChanges(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "base", "-m", "Co-authored-by: Claude")
	original := runGit(t, work, "rev-parse", "HEAD")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	cmd := exec.Command("git", "hash-object", "--literally", "-t", "commit", "-w", "--stdin")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader("tree " + tree + "\nparent " + original + "\nauthor Fixture <fixture@example.invalid> 1700000000 +0000\ncommitter Fixture <fixture@example.invalid> 1700000000 +0000\n\nclean\x00\nCo-authored-by: Claude\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	malformed := strings.TrimSpace(string(out))
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\n\"$TEST_REAL_GIT\" \"$@\" || exit $?\nif [ \"$4\" = cat-file ]; then \"$TEST_REAL_GIT\" -C \"$3\" update-ref refs/heads/main \"$TEST_NEW_REF\"; fi\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(wrapper), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("TEST_NEW_REF", malformed)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	count, matches, err := Check(work)
	if err != nil || count != 1 || len(matches) != 1 || matches[0].SHA != original {
		t.Fatalf("count=%d matches=%v err=%v", count, matches, err)
	}
	if got := runGit(t, work, "rev-parse", "HEAD"); got != malformed {
		t.Fatal("fixture did not change ref during scan")
	}
	runGit(t, work, "update-ref", "refs/heads/main", original)
	preview, err := Preview(work)
	if err != nil || len(preview) != 1 || preview[0].SHA != original {
		t.Fatalf("preview=%v err=%v", preview, err)
	}
	if got := runGit(t, work, "rev-parse", "HEAD"); got != malformed {
		t.Fatal("fixture did not change ref during preview")
	}
}

func TestReplacementRefsAreRejectedAndCannotAlterSnapshot(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "flagged", "-m", "Co-authored-by: Claude")
	original := runGit(t, work, "rev-parse", "HEAD")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	replacement := runGit(t, work, "commit-tree", tree, "-m", "clean")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\n\"$TEST_REAL_GIT\" \"$@\" || exit $?\nif [ \"$4\" = cat-file ]; then \"$TEST_REAL_GIT\" -C \"$3\" update-ref \"refs/replace/$TEST_ORIGINAL\" \"$TEST_REPLACEMENT\"; fi\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(wrapper), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_REAL_GIT", realGit)
	t.Setenv("TEST_ORIGINAL", original)
	t.Setenv("TEST_REPLACEMENT", replacement)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	count, matches, err := Check(work)
	if err != nil || count != 1 || len(matches) != 1 || matches[0].SHA != original {
		t.Fatalf("count=%d matches=%v err=%v", count, matches, err)
	}
	if _, err := Preview(work); err == nil || !strings.Contains(err.Error(), "replacement refs") {
		t.Fatalf("expected replacement refusal: %v", err)
	}
	if _, _, err := Check(work); err == nil || !strings.Contains(err.Error(), "replacement refs") {
		t.Fatalf("expected replacement refusal: %v", err)
	}
}

func TestPreviewRejectsInvalidUTF8(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "initial")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	parent := runGit(t, work, "rev-parse", "HEAD")
	cmd := exec.Command("git", "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Dir = work
	raw := "tree " + tree + "\nparent " + parent + "\nauthor Fixture <fixture@example.invalid> 1700000000 +0000\ncommitter Fixture <fixture@example.invalid> 1700000000 +0000\n\ninvalid-\xff\n\nCo-authored-by: Claude\n"
	cmd.Stdin = bytes.NewReader([]byte(raw))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "update-ref", "refs/heads/main", strings.TrimSpace(string(out)))
	if _, err := Preview(work); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("expected UTF-8 error, got %v", err)
	}
	if _, err := Rewrite(Plan{Work: work, Branch: "main"}); err == nil {
		t.Fatal("rewrite must stop when preview cannot be decoded")
	}
}

func TestRewriteRequiresBackupBeforeMutation(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "message", "-m", "Co-authored-by: Claude")
	before := runGit(t, work, "rev-parse", "HEAD")
	_, err := Rewrite(Plan{Work: work, Branch: "master", Remote: "/missing", Push: true})
	if err == nil || !strings.Contains(err.Error(), "backup") {
		t.Fatalf("expected backup error: %v", err)
	}
	if after := runGit(t, work, "rev-parse", "HEAD"); after != before {
		t.Fatal("history changed despite rejected request")
	}
}

func TestNudgeRejectsInvalidRemoteBeforeRewrite(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "message", "-m", "Co-authored-by: Claude")
	before := runGit(t, work, "rev-parse", "HEAD")
	backup := filepath.Join(root, "backup.git")
	_, err := Rewrite(Plan{Work: work, Branch: "master", Remote: filepath.Join(root, "local.git"), Backup: backup, Nudge: true})
	if err == nil || !strings.Contains(err.Error(), "--nudge-cache requires") {
		t.Fatalf("expected nudge preflight error: %v", err)
	}
	if after := runGit(t, work, "rev-parse", "HEAD"); after != before {
		t.Fatal("history changed despite rejected request")
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should not have been created: %v", err)
	}
}

func TestRewriteEndToEndLocalRemote(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", remote)
	runGit(t, root, "clone", "-q", remote, "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	if err := os.WriteFile(filepath.Join(work, "file"), []byte("test\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", "file")
	runGit(t, work, "commit", "-qm", "first", "-m", "Co-authored-by: Claude <fixture@example.invalid>")
	runGit(t, work, "commit", "--allow-empty", "-qm", "second", "-m", "Co-authored-by: Human <human@example.invalid>")
	runGit(t, work, "push", "-q", "-u", "origin", "master")
	before := runGit(t, work, "rev-parse", "master^{tree}")
	backup := filepath.Join(root, "backup.git")
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Pushed || report.Before != before || report.After != before || len(report.Preview) != 1 {
		t.Fatalf("bad report: %+v", report)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatal(err)
	}
	log := runGit(t, root, "--git-dir", remote, "log", "--format=%B")
	if strings.Contains(log, "Claude") || !strings.Contains(log, "Co-authored-by: Human") {
		t.Fatalf("unexpected messages: %s", log)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "master^{tree}"); got != before {
		t.Fatal("tree changed")
	}
}
