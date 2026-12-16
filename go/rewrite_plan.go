package sanitize

import (
	"bytes"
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
	candidates := []MessageRewriteCandidate{}
	for _, sha := range strings.Fields(string(ids)) {
		obj, err := readCommitObject(dir, sha)
		if err != nil {
			return nil, err
		}
		stripped := stripAttribution(obj.Message)
		if !bytes.Equal(obj.Message, stripped) {
			candidates = append(candidates, MessageRewriteCandidate{
				SHA:      sha,
				Original: append([]byte(nil), obj.Message...),
				Stripped: append([]byte(nil), stripped...),
			})
		}
	}
	return candidates, nil
}
