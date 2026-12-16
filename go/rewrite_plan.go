package sanitize

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// MessageRewriteCandidate is a read-only rewrite-plan entry for a commit whose
// message would change under attribution stripping. It is experimental evidence
// for Python-free rewrite planning and is not wired into Rewrite() or any CLI.
type MessageRewriteCandidate struct {
	SHA      string
	Original []byte
	Stripped []byte
}

// planMessageRewrites computes message-rewrite candidates from a verified
// commit snapshot. It is read-only: it performs no object writes, no ref
// updates, and does not invoke git-filter-repo.
func planMessageRewrites(dir string) ([]MessageRewriteCandidate, error) {
	if err := requireRepo(dir); err != nil {
		return nil, err
	}
	ids, err := checkedCommitIDs(dir)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "--no-replace-objects", "-C", dir, "log", "--no-walk=unsorted", "--stdin", "--format=%H%x00%B%x00")
	cmd.Stdin = bytes.NewReader(ids)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(pipe)
	candidates := []MessageRewriteCandidate{}
	var readErr error
	for {
		sha, err := reader.ReadBytes(0)
		if err == io.EOF && len(bytes.TrimSpace(sha)) == 0 {
			break
		}
		if err != nil {
			readErr = err
			break
		}
		message, err := reader.ReadBytes(0)
		if err != nil {
			readErr = err
			break
		}
		sha = bytes.TrimSpace(sha[:len(sha)-1])
		message = message[:len(message)-1]
		stripped := stripAttribution(message)
		if !bytes.Equal(message, stripped) {
			candidates = append(candidates, MessageRewriteCandidate{SHA: string(sha), Original: append([]byte(nil), message...), Stripped: append([]byte(nil), stripped...)})
		}
	}
	if readErr != nil {
		_ = pipe.Close()
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git log: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if readErr != nil {
		return nil, readErr
	}
	return candidates, nil
}
