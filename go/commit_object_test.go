package sanitize

import (
	"bytes"
	"encoding/hex"
	"os/exec"
	"strings"
	"testing"
)

func TestParseCommitObjectPreservesRawBytes(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "subject\n\nbody line")

	sha := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	raw, err := exec.Command("git", "-C", dir, "cat-file", "commit", sha).Output()
	if err != nil {
		t.Fatal(err)
	}
	obj, err := parseCommitObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(obj.Raw, raw) {
		t.Fatalf("raw mismatch")
	}
	got := append(append(append([]byte(nil), obj.Headers...), []byte("\n\n")...), obj.Message...)
	if !bytes.Equal(got, raw) {
		t.Fatalf("reconstruct mismatch:\n got: %q\nwant: %q", got, raw)
	}
	if !bytes.Contains(obj.Headers, []byte("tree ")) || !bytes.Contains(obj.Headers, []byte("\nauthor ")) || !bytes.Contains(obj.Headers, []byte("\ncommitter ")) {
		t.Fatalf("missing required headers: %q", obj.Headers)
	}
	if !bytes.Equal(obj.Message, []byte("subject\n\nbody line\n")) {
		t.Fatalf("unexpected message: %q", obj.Message)
	}
}

func TestParseCommitObjectStripsOnlyMessagePreservingHeaders(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "subject\n\nCo-authored-by: Claude <noreply@anthropic.com>\n\nHuman note")

	sha := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	obj, err := readCommitObject(dir, sha)
	if err != nil {
		t.Fatal(err)
	}
	stripped := stripAttribution(obj.Message)
	rebuilt := append(append(append([]byte(nil), obj.Headers...), []byte("\n\n")...), stripped...)

	// Differential oracle: Python strip_attribution over same raw message.
	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(obj.Message))
	wantStripped, err := py.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stripped, wantStripped) {
		t.Fatalf("stripped mismatch:\n got: %q\nwant: %q", stripped, wantStripped)
	}

	// Headers must remain byte-identical after message-only replacement.
	rebuiltObj, err := parseCommitObject(rebuilt)
	if err != nil {
		t.Fatalf("parse rebuilt: %v", err)
	}
	if !bytes.Equal(rebuiltObj.Headers, obj.Headers) {
		t.Fatalf("headers changed:\n got: %q\nwant: %q", rebuiltObj.Headers, obj.Headers)
	}
	if !bytes.Contains(rebuiltObj.Message, []byte("Human note")) {
		t.Fatalf("human note lost: %q", rebuiltObj.Message)
	}
	if bytes.Contains(rebuiltObj.Message, []byte("Co-authored-by: Claude")) {
		t.Fatalf("attribution not removed: %q", rebuiltObj.Message)
	}
}

func TestParseCommitObjectInvalidUTF8ByteSafe(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "base")

	tree := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD^{tree}"))
	parent := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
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
	if !bytes.Contains(obj.Message, []byte{0xff}) {
		t.Fatalf("invalid UTF-8 byte lost")
	}
	stripped := stripAttribution(obj.Message)
	if bytes.Contains(stripped, []byte("Co-authored-by: codex")) {
		t.Fatalf("attribution not stripped")
	}
	rebuilt := append(append(append([]byte(nil), obj.Headers...), []byte("\n\n")...), stripped...)
	rebuiltObj, err := parseCommitObject(rebuilt)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rebuiltObj.Headers, obj.Headers) {
		t.Fatalf("headers changed")
	}
}

func TestParseCommitObjectFailsClosed(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "missing separator", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n", want: "missing header/message separator"},
		{name: "missing tree", raw: "parent 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "missing tree header"},
		{name: "missing author", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "missing author/committer header"},
		{name: "missing committer", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\n\nmsg\n", want: "missing author/committer header"},
		{name: "signed gpgsig", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\ngpgsig -----BEGIN PGP SIGNATURE-----\n fake\n -----END PGP SIGNATURE-----\n\nmsg\n", want: "unsupported signature header"},
		{name: "signed gpgsig-sha256", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\ngpgsig-sha256 -----BEGIN PGP SIGNATURE-----\n fake\n -----END PGP SIGNATURE-----\n\nmsg\n", want: "unsupported signature header"},
		{name: "bad tree oid", raw: "tree not-an-oid\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "malformed tree header"},
		{name: "empty author", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor \ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "empty author header"},
		{name: "empty committer", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter \n\nmsg\n", want: "empty committer header"},
		{name: "malformed parent oid", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nparent nope\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "malformed parent header"},
		{name: "unsupported encoding header", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\nencoding ISO-8859-1\n\nmsg\n", want: "unsupported header"},
		{name: "malformed author identity", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor not-an-ident\ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "malformed author header"},
		{name: "duplicate author", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\nauthor B <b@b> 2 +0000\ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "duplicate author header"},
		{name: "duplicate committer", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\ncommitter B <b@b> 2 +0000\n\nmsg\n", want: "duplicate committer header"},
		{name: "orphan continuation", raw: "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n orphan\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\n\nmsg\n", want: "orphan continuation header line"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseCommitObject([]byte(tt.raw))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v want %q", err, tt.want)
			}
		})
	}

	_, err := parseCommitObject([]byte("tree abc\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\n\nm\x00sg\n"))
	if err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("expected NUL error, got %v", err)
	}
}

func TestReadCommitObjectFailsClosedMissingSHA(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "--initial-branch", "master")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "t@example.com")
	runGit(t, dir, "commit", "--allow-empty", "-m", "base")

	_, err := readCommitObject(dir, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestReadCommitObjectRejectsOversizedObject(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("config", "user.name", "Test")
	run("config", "user.email", "t@example.com")
	run("commit", "--allow-empty", "-m", "hello")
	sha := run("rev-parse", "HEAD")

	old := maxCommitObjectBytes
	maxCommitObjectBytes = 10
	t.Cleanup(func() { maxCommitObjectBytes = old })

	if _, err := readCommitObject(dir, sha); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected size limit error, got %v", err)
	}
	if _, err := readCommitObjectsBatch(dir, []string{sha}); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected batch size limit error, got %v", err)
	}
}
