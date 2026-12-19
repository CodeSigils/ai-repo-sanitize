package sanitize

import (
	"bytes"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteCommitObjectsWithSpecialTempPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses pathname characters unsupported on Windows")
	}
	staging := initStagingRepo(t)
	base := t.TempDir()
	tmp := filepath.Join(base, "line\nquote\"backslash\\")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	raw := []byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor Test <t@example.com> 1 +0000\ncommitter Test <t@example.com> 1 +0000\n\nmessage\n")
	shas, err := writeCommitObjectsToStagingBatch(staging, [][]byte{raw})
	if err != nil {
		t.Fatal(err)
	}
	if len(shas) != 1 {
		t.Fatalf("got %d objects, want 1", len(shas))
	}
	cmd := exec.Command("git", "-C", staging, "cat-file", "commit", shas[0])
	got, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("stored object differs: got %q want %q", got, raw)
	}
}

func initStagingRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	return dir
}

func TestRewriteCommitMessageInStagingPreservesHeaders(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "subject\n\nCo-authored-by: Claude <noreply@anthropic.com>\n\nHuman note")
	sha := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	obj, err := readCommitObject(src, sha)
	if err != nil {
		t.Fatal(err)
	}
	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")

	staging := initStagingRepo(t)
	stripped := stripAttribution(obj.Message)
	newSHA, written, err := rewriteCommitMessageInStaging(staging, obj, stripped)
	if err != nil {
		t.Fatal(err)
	}
	if newSHA == sha {
		t.Fatalf("expected different SHA when message changes")
	}
	if !bytes.Equal(written.Headers, obj.Headers) {
		t.Fatalf("headers changed\n got: %q\nwant: %q", written.Headers, obj.Headers)
	}
	if !bytes.Equal(written.Message, stripped) {
		t.Fatalf("message mismatch\n got: %q\nwant: %q", written.Message, stripped)
	}
	if bytes.Contains(written.Message, []byte("Co-authored-by: Claude")) {
		t.Fatalf("attribution not removed: %q", written.Message)
	}
	if !bytes.Contains(written.Message, []byte("Human note")) {
		t.Fatalf("human note lost: %q", written.Message)
	}

	// Differential oracle: Python strip_attribution over same raw message.
	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(obj.Message))
	wantStripped, err := py.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stripped, wantStripped) {
		t.Fatalf("stripped mismatch vs python\n got: %q\nwant: %q", stripped, wantStripped)
	}

	// Source repo unchanged (no ref updates, no object mutation required).
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
	// Candidate object was written only to staging, not source.
	if err := exec.Command("git", "-C", src, "cat-file", "-e", newSHA+"^{commit}").Run(); err == nil {
		t.Fatalf("source repo unexpectedly contains staged candidate object %s", newSHA)
	}
	// Staging has no refs created by helper.
	stagingRefs := strings.TrimSpace(runGit(t, staging, "for-each-ref", "--format=%(refname) %(objectname)"))
	if stagingRefs != "" {
		t.Fatalf("staging refs unexpectedly changed: %q", stagingRefs)
	}
}

func TestRewriteCommitMessageInStagingInvalidUTF8ByteSafe(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "base")

	tree := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD^{tree}"))
	parent := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	var raw bytes.Buffer
	raw.WriteString("tree " + tree + "\n")
	raw.WriteString("parent " + parent + "\n")
	raw.WriteString("author Test <t@example.com> 1 +0000\n")
	raw.WriteString("committer Test <t@example.com> 1 +0000\n")
	raw.WriteString("\n")
	raw.Write([]byte("subject \xff\n\nCo-authored-by: codex <codex@users.noreply.github.com>\n"))

	obj, err := parseCommitObject(raw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	staging := initStagingRepo(t)
	stripped := stripAttribution(obj.Message)
	_, written, err := rewriteCommitMessageInStaging(staging, obj, stripped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(written.Headers, obj.Headers) {
		t.Fatalf("headers changed")
	}
	if !bytes.Contains(written.Message, []byte{0xff}) {
		t.Fatalf("invalid UTF-8 byte lost: %q", written.Message)
	}
	if bytes.Contains(written.Message, []byte("Co-authored-by: codex")) {
		t.Fatalf("attribution not stripped: %q", written.Message)
	}

	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(obj.Message))
	wantStripped, err := py.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stripped, wantStripped) {
		t.Fatalf("python mismatch\n got: %q\nwant: %q", stripped, wantStripped)
	}
}

func TestRewriteCommitMessageInStagingFailsClosedOnNUL(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "base")
	sha := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	obj, err := readCommitObject(src, sha)
	if err != nil {
		t.Fatal(err)
	}
	staging := initStagingRepo(t)
	_, _, err = rewriteCommitMessageInStaging(staging, obj, []byte("bad\x00msg\n"))
	if err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("expected NUL error, got %v", err)
	}
}

func TestBuildRewrittenCommitObjectRejectsMalformedHeaderChange(t *testing.T) {
	// Guard: helper must not produce an object with altered headers.
	obj := CommitObject{
		Headers: []byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000"),
		Message: []byte("old\n"),
	}
	rebuilt, err := buildRewrittenCommitObject(obj, []byte("new\n"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseCommitObject(rebuilt)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(parsed.Headers, obj.Headers) {
		t.Fatalf("headers changed")
	}
	if string(parsed.Message) != "new\n" {
		t.Fatalf("message=%q", parsed.Message)
	}
	_ = filepath.Separator
}

func TestWriteCommitObjectsToStagingBatchMatchesSingle(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q")
	raws := [][]byte{
		[]byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n" +
			"author T <t@example.com> 1 +0000\n" +
			"committer T <t@example.com> 1 +0000\n\nmsg one\n"),
		[]byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n" +
			"parent 0000000000000000000000000000000000000001\n" +
			"author T <t@example.com> 2 +0000\n" +
			"committer T <t@example.com> 2 +0000\n\nmsg two\n"),
	}
	got, err := writeCommitObjectsToStagingBatch(dir, raws)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(raws) {
		t.Fatalf("len=%d", len(got))
	}
	for i, raw := range raws {
		d2 := t.TempDir()
		run2 := func(args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = d2
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v: %s", args, err, out)
			}
		}
		run2("init", "-q")
		cmd := exec.Command("git", "-C", d2, "hash-object", "-w", "-t", "commit", "--stdin")
		cmd.Stdin = bytes.NewReader(raw)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		wantSHA := strings.TrimSpace(string(out))
		if got[i] != wantSHA {
			t.Fatalf("sha mismatch[%d]: got %s want %s", i, got[i], wantSHA)
		}
		obj, err := readCommitObject(dir, got[i])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(obj.Raw, raw) {
			t.Fatalf("raw mismatch[%d]", i)
		}
	}
}

func TestWriteCommitObjectsToStagingBatchFailsClosedOnBadRepo(t *testing.T) {
	_, err := writeCommitObjectsToStagingBatch(t.TempDir(), [][]byte{[]byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n\nauthor T <t@example.com> 1 +0000\ncommitter T <t@example.com> 1 +0000\n\nm\n")})
	if err == nil {
		t.Fatal("expected error")
	}
}
