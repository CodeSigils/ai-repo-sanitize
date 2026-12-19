package sanitize

import (
	"bytes"
	"testing"
)

func FuzzParseCommitObject(f *testing.F) {
	f.Add([]byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\n\nmsg\n"))
	f.Add([]byte("tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nparent 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nauthor A <a@b> 1 +0000\ncommitter A <a@b> 1 +0000\n\n\n"))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, raw []byte) {
		obj, err := parseCommitObject(raw)
		if err != nil {
			return
		}
		if !bytes.Equal(obj.Raw, raw) {
			t.Fatalf("raw not preserved")
		}
		got := append(append(append([]byte(nil), obj.Headers...), []byte("\n\n")...), obj.Message...)
		if !bytes.Equal(got, raw) {
			t.Fatalf("round trip mismatch")
		}
		if bytes.IndexByte(obj.Headers, 0) >= 0 || bytes.IndexByte(obj.Message, 0) >= 0 {
			t.Fatalf("NUL byte accepted")
		}
	})
}

func FuzzStripAttribution(f *testing.F) {
	f.Add([]byte("subject\n\nCo-authored-by: Claude <noreply@anthropic.com>\n"))
	f.Add([]byte("subject\n\n\xc2\xa0\n"))
	f.Add([]byte(""))
	f.Add([]byte("Co-authored-by: Codex <x>\n"))
	f.Fuzz(func(t *testing.T, msg []byte) {
		out := stripAttribution(msg)
		if hasAttribution(out) {
			t.Fatalf("attribution remained: %q", out)
		}
		// Idempotent.
		if !bytes.Equal(stripAttribution(out), out) {
			t.Fatalf("not idempotent: %q", out)
		}
		// Python-like invariant: result is empty or ends with newline.
		if len(out) > 0 && out[len(out)-1] != '\n' {
			t.Fatalf("missing trailing newline: %q", out)
		}
	})
}

func FuzzParseRefFingerprintOutput(f *testing.F) {
	f.Add([]byte("refs/heads/master\x001111111111111111111111111111111111111111\x00\n"))
	f.Add([]byte(""))
	f.Add([]byte("refs/heads/a\x001111111111111111111111111111111111111111\x00\nrefs/tags/v1\x002222222222222222222222222222222222222222\x00\n"))
	f.Fuzz(func(t *testing.T, out []byte) {
		refs, err := parseRefFingerprintOutput(out)
		if err != nil {
			return
		}
		for name, info := range refs {
			if name == "" {
				t.Fatalf("empty ref name")
			}
			_ = info.oid
			_ = info.symref
		}
	})
}
