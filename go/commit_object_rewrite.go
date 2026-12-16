package sanitize

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// buildRewrittenCommitObject replaces only the message bytes of a parsed commit
// object. Headers are preserved byte-for-byte. This is experimental, non-wired
// evidence for Python-free rewrite planning; it does not write objects or
// update refs.
func buildRewrittenCommitObject(obj CommitObject, message []byte) ([]byte, error) {
	if bytes.IndexByte(message, 0) >= 0 {
		return nil, fmt.Errorf("commit message contains NUL byte")
	}
	rebuilt := append(append(append([]byte(nil), obj.Headers...), []byte("\n\n")...), message...)
	parsed, err := parseCommitObject(rebuilt)
	if err != nil {
		return nil, fmt.Errorf("rewritten commit object invalid: %w", err)
	}
	if !bytes.Equal(parsed.Headers, obj.Headers) {
		return nil, fmt.Errorf("rewritten commit object changed headers")
	}
	return rebuilt, nil
}

// writeCommitObjectToStaging writes a raw commit object into an isolated
// staging git repository and returns the resulting SHA. It writes an object
// only; it does not update refs. The staging repo must be disposable and must
// not be the source repo.
func writeCommitObjectToStaging(stagingDir string, raw []byte) (string, error) {
	cmd := exec.Command("git", "--no-replace-objects", "-C", stagingDir, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git hash-object commit: %w", err)
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", fmt.Errorf("git hash-object commit returned empty SHA")
	}
	return sha, nil
}

// rewriteCommitMessageInStaging is an experimental, non-wired helper that
// builds a candidate rewritten commit object (message only) and stores it in an
// isolated staging repository. It returns the new SHA and parsed candidate
// object read back from the staging repo. It does not mutate source refs and is
// not wired into Rewrite() or any CLI.
func rewriteCommitMessageInStaging(stagingDir string, obj CommitObject, message []byte) (string, CommitObject, error) {
	raw, err := buildRewrittenCommitObject(obj, message)
	if err != nil {
		return "", CommitObject{}, err
	}
	sha, err := writeCommitObjectToStaging(stagingDir, raw)
	if err != nil {
		return "", CommitObject{}, err
	}
	written, err := readCommitObject(stagingDir, sha)
	if err != nil {
		return "", CommitObject{}, err
	}
	if !bytes.Equal(written.Headers, obj.Headers) {
		return "", CommitObject{}, fmt.Errorf("staged commit headers changed")
	}
	if !bytes.Equal(written.Message, message) {
		return "", CommitObject{}, fmt.Errorf("staged commit message mismatch")
	}
	return sha, written, nil
}
