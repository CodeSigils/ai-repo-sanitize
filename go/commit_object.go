package sanitize

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// CommitObject is a read-only, byte-preserving split of a raw Git commit
// object. It is experimental evidence for Python-free rewrite planning and is
// not wired into Rewrite() or any CLI.
type CommitObject struct {
	Raw     []byte
	Headers []byte
	Message []byte
}

// parseCommitObject splits a raw commit object into header and message bytes.
// It preserves bytes exactly; callers may reconstruct the object as
// Headers + "\n" + Message. It fails closed on malformed objects.
func parseCommitObject(raw []byte) (CommitObject, error) {
	if bytes.IndexByte(raw, 0) >= 0 {
		return CommitObject{}, fmt.Errorf("commit object contains NUL byte")
	}
	idx := bytes.Index(raw, []byte("\n\n"))
	if idx < 0 {
		return CommitObject{}, fmt.Errorf("commit object missing header/message separator")
	}
	headers := raw[:idx]
	message := raw[idx+2:]
	if !bytes.HasPrefix(headers, []byte("tree ")) {
		return CommitObject{}, fmt.Errorf("commit object missing tree header")
	}
	// Basic required-header presence checks (byte-level, no normalization).
	hasAuthor := false
	hasCommitter := false
	for _, line := range bytes.Split(headers, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("author ")) {
			hasAuthor = true
		}
		if bytes.HasPrefix(line, []byte("committer ")) {
			hasCommitter = true
		}
		// continuation lines for multiline headers start with space
		if len(line) == 0 {
			return CommitObject{}, fmt.Errorf("commit object contains empty header line")
		}
		if bytes.HasPrefix(line, []byte("gpgsig ")) || bytes.Equal(line, []byte("gpgsig")) || bytes.HasPrefix(line, []byte("gpgsig-")) {
			return CommitObject{}, fmt.Errorf("commit object contains unsupported signature header")
		}
		if bytes.HasPrefix(line, []byte("mergetag ")) {
			return CommitObject{}, fmt.Errorf("commit object contains unsupported mergetag header")
		}
	}
	if !hasAuthor || !hasCommitter {
		return CommitObject{}, fmt.Errorf("commit object missing author/committer header")
	}
	return CommitObject{Raw: append([]byte(nil), raw...), Headers: append([]byte(nil), headers...), Message: append([]byte(nil), message...)}, nil
}

// readCommitObject reads a raw commit object by SHA without replacement-object
// lookup. It is read-only and not wired into Rewrite() or any CLI.
func readCommitObject(dir, sha string) (CommitObject, error) {
	cmd := exec.Command("git", "--no-replace-objects", "-C", dir, "cat-file", "commit", sha)
	out, err := cmd.Output()
	if err != nil {
		return CommitObject{}, fmt.Errorf("git cat-file commit %s: %w", strings.TrimSpace(sha), err)
	}
	obj, err := parseCommitObject(out)
	if err != nil {
		return CommitObject{}, fmt.Errorf("commit %s: %w", strings.TrimSpace(sha), err)
	}
	return obj, nil
}
