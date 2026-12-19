package sanitize

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// maxCommitObjectBytes is a fail-closed allocation guard for commit-object
// reads. Real commit objects are small (headers + message); this limit is
// intentionally generous while preventing absurd allocations from malformed or
// hostile metadata.
var maxCommitObjectBytes = 16 << 20

// CommitObject is a read-only, byte-preserving split of a raw Git commit
// object. It is experimental evidence for Python-free rewrite planning and is
// not wired into Rewrite() or any CLI.
type CommitObject struct {
	Raw     []byte
	Headers []byte
	Message []byte
}

func isHexOID(b []byte) bool {
	if len(b) != 40 && len(b) != 64 {
		return false
	}
	for _, c := range b {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func hasNonEmptyHeaderValue(line []byte, key string) bool {
	prefix := []byte(key + " ")
	if !bytes.HasPrefix(line, prefix) {
		return false
	}
	return len(line) > len(prefix)
}

func looksLikeIdent(v []byte) bool {
	// Minimal fail-closed ident shape: "Name <email> <unix-seconds> <tz>"
	lt := bytes.IndexByte(v, '<')
	gt := bytes.IndexByte(v, '>')
	if lt < 1 || gt < lt+2 || gt+2 > len(v) {
		return false
	}
	if v[lt-1] != ' ' {
		return false
	}
	rest := v[gt+1:]
	if len(rest) < 3 || rest[0] != ' ' {
		return false
	}
	rest = rest[1:]
	sp := bytes.IndexByte(rest, ' ')
	if sp <= 0 || sp+1 >= len(rest) {
		return false
	}
	ts := rest[:sp]
	tz := rest[sp+1:]
	for _, c := range ts {
		if c < '0' || c > '9' {
			return false
		}
	}
	if len(tz) != 5 {
		return false
	}
	if tz[0] != '+' && tz[0] != '-' {
		return false
	}
	for _, c := range tz[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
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
	// Basic required-header presence checks (byte-level, no normalization).
	hasTree := false
	hasAuthor := false
	hasCommitter := false
	for _, line := range bytes.Split(headers, []byte("\n")) {
		if len(line) == 0 {
			return CommitObject{}, fmt.Errorf("commit object contains empty header line")
		}
		if line[0] == ' ' {
			// No supported header in this prototype allows continuation lines.
			return CommitObject{}, fmt.Errorf("commit object contains orphan continuation header line")
		}
		if bytes.HasPrefix(line, []byte("tree ")) {
			value := line[len("tree "):]
			if !isHexOID(value) {
				return CommitObject{}, fmt.Errorf("commit object has malformed tree header")
			}
			if hasTree {
				return CommitObject{}, fmt.Errorf("commit object has duplicate tree header")
			}
			hasTree = true
			continue
		}
		if bytes.HasPrefix(line, []byte("parent ")) {
			value := line[len("parent "):]
			if !isHexOID(value) {
				return CommitObject{}, fmt.Errorf("commit object has malformed parent header")
			}
			continue
		}
		if bytes.HasPrefix(line, []byte("author ")) {
			if !hasNonEmptyHeaderValue(line, "author") {
				return CommitObject{}, fmt.Errorf("commit object has empty author header")
			}
			if !looksLikeIdent(line[len("author "):]) {
				return CommitObject{}, fmt.Errorf("commit object has malformed author header")
			}
			if hasAuthor {
				return CommitObject{}, fmt.Errorf("commit object has duplicate author header")
			}
			hasAuthor = true
			continue
		}
		if bytes.HasPrefix(line, []byte("committer ")) {
			if !hasNonEmptyHeaderValue(line, "committer") {
				return CommitObject{}, fmt.Errorf("commit object has empty committer header")
			}
			if !looksLikeIdent(line[len("committer "):]) {
				return CommitObject{}, fmt.Errorf("commit object has malformed committer header")
			}
			if hasCommitter {
				return CommitObject{}, fmt.Errorf("commit object has duplicate committer header")
			}
			hasCommitter = true
			continue
		}
		if bytes.HasPrefix(line, []byte("gpgsig ")) || bytes.Equal(line, []byte("gpgsig")) || bytes.HasPrefix(line, []byte("gpgsig-")) {
			return CommitObject{}, fmt.Errorf("commit object contains unsupported signature header")
		}
		if bytes.HasPrefix(line, []byte("mergetag ")) {
			return CommitObject{}, fmt.Errorf("commit object contains unsupported mergetag header")
		}
		// Fail closed on unknown/unsupported non-continuation headers for this
		// prototype safety gate; encoding/extra-header policy is not proven.
		if bytes.IndexByte(line, ' ') < 0 {
			return CommitObject{}, fmt.Errorf("commit object has malformed header line")
		}
		return CommitObject{}, fmt.Errorf("commit object contains unsupported header: %s", strings.SplitN(string(line), " ", 2)[0])
	}
	if !hasTree {
		return CommitObject{}, fmt.Errorf("commit object missing tree header")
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
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return CommitObject{}, fmt.Errorf("git cat-file commit %s: %w", strings.TrimSpace(sha), err)
	}
	if err := cmd.Start(); err != nil {
		return CommitObject{}, fmt.Errorf("git cat-file commit %s: %w", strings.TrimSpace(sha), err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, int64(maxCommitObjectBytes)+1))
	closeErr := stdout.Close()
	waitErr := cmd.Wait()
	if len(out) > maxCommitObjectBytes {
		return CommitObject{}, fmt.Errorf("commit %s: object size exceeds limit %d", strings.TrimSpace(sha), maxCommitObjectBytes)
	}
	if readErr != nil {
		return CommitObject{}, fmt.Errorf("read git cat-file commit %s: %w", strings.TrimSpace(sha), readErr)
	}
	if closeErr != nil {
		return CommitObject{}, fmt.Errorf("close git cat-file commit %s: %w", strings.TrimSpace(sha), closeErr)
	}
	if waitErr != nil {
		return CommitObject{}, fmt.Errorf("git cat-file commit %s: %w", strings.TrimSpace(sha), waitErr)
	}
	obj, err := parseCommitObject(out)
	if err != nil {
		return CommitObject{}, fmt.Errorf("commit %s: %w", strings.TrimSpace(sha), err)
	}
	return obj, nil
}

func readCommitObjectsBatch(dir string, shas []string) ([]CommitObject, error) {
	if len(shas) == 0 {
		return nil, nil
	}
	cmd := exec.Command("git", "--no-replace-objects", "-C", dir, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(stdout)
	objs := make([]CommitObject, 0, len(shas))
	for i, sha := range shas {
		headerLine, err := reader.ReadString('\n')
		if err != nil {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch header for %s: %w: %s", sha, err, strings.TrimSpace(stderr.String()))
		}
		headerLine = strings.TrimSuffix(headerLine, "\n")
		parts := strings.SplitN(headerLine, " ", 3)
		if len(parts) == 2 && parts[1] == "missing" {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: missing object %s", sha)
		}
		if len(parts) != 3 {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: malformed header %q", headerLine)
		}
		if parts[0] != sha {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: unexpected object %q for %s", parts[0], sha)
		}
		if parts[1] != "commit" {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: expected commit for %s, got %s", sha, parts[1])
		}
		size, err := strconv.Atoi(parts[2])
		if err != nil || size < 0 {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: invalid size for %s: %q", sha, parts[2])
		}
		if size > maxCommitObjectBytes {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: object %s size %d exceeds limit %d", sha, size, maxCommitObjectBytes)
		}
		raw := make([]byte, size+1)
		if _, err := io.ReadFull(reader, raw); err != nil {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: read %s: %w", sha, err)
		}
		if raw[size] != '\n' {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("git cat-file --batch: missing trailing newline for %s", sha)
		}
		raw = raw[:size]
		obj, err := parseCommitObject(raw)
		if err != nil {
			_ = stdout.Close()
			_ = cmd.Wait()
			return nil, fmt.Errorf("commit %s: %w", sha, err)
		}
		_ = i
		objs = append(objs, obj)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return objs, nil
}
