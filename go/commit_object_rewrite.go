package sanitize

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	shas, err := writeCommitObjectsToStagingBatch(stagingDir, [][]byte{raw})
	if err != nil {
		return "", err
	}
	return shas[0], nil
}

// writeCommitObjectsToStagingBatch writes raw commit objects into an isolated
// staging git repository and returns resulting SHAs in input order. It writes
// objects only; it does not update refs. Experimental, non-wired.
func writeCommitObjectsToStagingBatch(stagingDir string, raws [][]byte) ([]string, error) {
	if len(raws) == 0 {
		return nil, nil
	}
	tmp, err := os.MkdirTemp("", "ai-repo-sanitize-objects-*")
	if err != nil {
		return nil, fmt.Errorf("create temp object dir: %w", err)
	}
	defer os.RemoveAll(tmp)
	var stdin bytes.Buffer
	for i, raw := range raws {
		p := filepath.Join(tmp, fmt.Sprintf("%d.bin", i))
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			return nil, fmt.Errorf("write temp commit object: %w", err)
		}
		// --stdin-paths accepts Git's C-quoted path format. Quote every
		// pathname so embedded newlines cannot split a single file into two.
		stdin.WriteByte('"')
		for _, c := range []byte(p) {
			switch {
			case c == '\\' || c == '"':
				stdin.WriteByte('\\')
				stdin.WriteByte(c)
			case c < 0x20 || c == 0x7f:
				fmt.Fprintf(&stdin, "\\%03o", c)
			default:
				stdin.WriteByte(c)
			}
		}
		stdin.WriteByte('"')
		stdin.WriteByte('\n')
	}
	cmd := exec.Command("git", "--no-replace-objects", "-C", stagingDir, "hash-object", "-w", "-t", "commit", "--stdin-paths")
	cmd.Stdin = &stdin
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("git hash-object batch commit: %w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("git hash-object batch commit: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != len(raws) {
		return nil, fmt.Errorf("git hash-object batch commit returned %d shas for %d objects", len(lines), len(raws))
	}
	shas := make([]string, len(lines))
	for i, line := range lines {
		sha := strings.TrimSpace(line)
		if sha == "" {
			return nil, fmt.Errorf("git hash-object batch commit returned empty SHA")
		}
		shas[i] = sha
	}
	return shas, nil
}

// rewriteCommitMessageInStaging is an experimental, non-wired helper that
// builds a candidate rewritten commit object (message only) and stores it in an
// isolated staging repository. It returns the new SHA and parsed candidate
// object. It does not mutate source refs and is not wired into Rewrite() or any
// CLI.
func rewriteCommitMessageInStaging(stagingDir string, obj CommitObject, message []byte) (string, CommitObject, error) {
	raw, err := buildRewrittenCommitObject(obj, message)
	if err != nil {
		return "", CommitObject{}, err
	}
	sha, err := writeCommitObjectToStaging(stagingDir, raw)
	if err != nil {
		return "", CommitObject{}, err
	}
	written, err := parseCommitObject(raw)
	if err != nil {
		return "", CommitObject{}, err
	}
	return sha, written, nil
}
