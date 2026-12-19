package sanitize

import (
	"bytes"
	"encoding/hex"
	"os/exec"
	"strings"
	"testing"
)

func TestPlanMessageRewritesMatchesPythonOracle(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")

	messages := []string{
		"clean subject\n\nbody\n",
		"human\n\nCo-authored-by: Alice <alice@example.com>\n",
		"ai\n\nCo-authored-by: Claude <noreply@anthropic.com>\n",
		"mix\n\nCo-authored-by: Alice <alice@example.com>\nCo-authored-by: Codex <codex@users.noreply.github.com>\n",
		"generated\n\nGenerated with tool\n\n\n",
	}
	for _, msg := range messages {
		cmd := exec.Command("git", "-C", dir, "commit", "--allow-empty", "-m", msg)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("commit %q: %v: %s", msg, err, out)
		}
	}

	plan, err := planMessageRewrites(dir)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]MessageRewriteCandidate{}
	for _, c := range plan {
		got[c.SHA] = c
	}

	// Build expected set from Python oracle over all reachable commits.
	idsOut := runGit(t, dir, "rev-list", "--all")
	for _, sha := range strings.Fields(idsOut) {
		msgOut, err := exec.Command("git", "-C", dir, "cat-file", "commit", sha).Output()
		if err != nil {
			t.Fatalf("cat-file %s: %v", sha, err)
		}
		// commit object: headers + blank line + message
		idx := bytes.Index(msgOut, []byte("\n\n"))
		if idx < 0 {
			t.Fatalf("no message boundary for %s", sha)
		}
		message := msgOut[idx+2:]
		py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(message))
		wantStripped, err := py.Output()
		if err != nil {
			t.Fatalf("python oracle for %s: %v", sha, err)
		}
		changed := !bytes.Equal(message, wantStripped)
		c, ok := got[sha]
		if changed != ok {
			t.Fatalf("sha %s changed=%v present=%v", sha, changed, ok)
		}
		if !changed {
			continue
		}
		if !bytes.Equal(c.Original, message) {
			t.Fatalf("sha %s original mismatch", sha)
		}
		if !bytes.Equal(c.Stripped, wantStripped) {
			t.Fatalf("sha %s stripped mismatch:\n got: %q\nwant: %q", sha, c.Stripped, wantStripped)
		}
	}

	if len(got) != 3 {
		t.Fatalf("expected 3 candidates (ai,mix,generated), got %d", len(got))
	}
}

func TestPlanMessageRewritesByteSafeInvalidUTF8(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "base")

	// Craft a commit object with invalid UTF-8 and an attribution trailer.
	msg := []byte("subject \xff\n\nCo-authored-by: codex <codex@users.noreply.github.com>\n")
	tree := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD^{tree}"))
	parent := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	var obj bytes.Buffer
	obj.WriteString("tree " + tree + "\n")
	obj.WriteString("parent " + parent + "\n")
	obj.WriteString("author Test <t@example.com> 1 +0000\n")
	obj.WriteString("committer Test <t@example.com> 1 +0000\n")
	obj.WriteString("\n")
	obj.Write(msg)

	cmd := exec.Command("git", "-C", dir, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = bytes.NewReader(obj.Bytes())
	shaOut, err := cmd.Output()
	if err != nil {
		t.Fatalf("hash-object: %v", err)
	}
	sha := strings.TrimSpace(string(shaOut))
	runGit(t, dir, "update-ref", "refs/heads/master", sha)

	plan, err := planMessageRewrites(dir)
	if err != nil {
		t.Fatalf("planMessageRewrites: %v", err)
	}
	if len(plan) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(plan))
	}
	if plan[0].SHA != sha {
		t.Fatalf("sha=%s want %s", plan[0].SHA, sha)
	}

	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(plan[0].Original))
	want, err := py.Output()
	if err != nil {
		t.Fatalf("python oracle: %v", err)
	}
	if !bytes.Equal(plan[0].Stripped, want) {
		t.Fatalf("stripped mismatch:\n got: %q\nwant: %q", plan[0].Stripped, want)
	}
	if !bytes.Contains(plan[0].Original, []byte{0xff}) {
		t.Fatalf("expected invalid UTF-8 byte preserved in original")
	}
	if bytes.Contains(plan[0].Stripped, []byte("Co-authored-by: codex")) {
		t.Fatalf("attribution not stripped")
	}
}

func TestPlanMessageRewritesFailsClosedOnNULCommitObject(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "base")

	tree := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD^{tree}"))
	parent := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	cmd := exec.Command("git", "-C", dir, "hash-object", "--literally", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader("tree " + tree + "\nparent " + parent + "\nauthor Test <t@example.com> 1 +0000\ncommitter Test <t@example.com> 1 +0000\n\nsubject\x00\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	shaOut, err := cmd.Output()
	if err != nil {
		t.Fatalf("hash-object: %v", err)
	}
	sha := strings.TrimSpace(string(shaOut))
	runGit(t, dir, "update-ref", "refs/heads/master", sha)

	_, err = planMessageRewrites(dir)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("expected NUL error, got %v", err)
	}
}

func TestPlanMessageRewritesCleanRepo(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "clean")
	runGit(t, dir, "commit", "--allow-empty", "-m", "also clean\n\nCo-authored-by: Alice <alice@example.com>")

	plan, err := planMessageRewrites(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 0 {
		t.Fatalf("expected no candidates, got %d", len(plan))
	}
}
