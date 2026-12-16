package sanitize

import (
	"bytes"
	"fmt"
	"strings"
)

// RewriteMapEntry records the experimental rewrite-plan outcome for one commit.
// It is read-only evidence for Python-free rewrite planning and is not wired
// into Rewrite() or any CLI.
type RewriteMapEntry struct {
	OldSHA         string
	NewSHA         string
	Changed        bool
	MessageChanged bool
	ParentsChanged bool
}

// planLinearRewriteMap computes an isolated staging rewrite map for a linear
// (single-parent/zero-parent) commit history snapshot. It reads source commits
// in topological oldest->newest order, remaps parent headers when ancestors
// changed, strips attribution from messages when needed, and writes only
// candidate commit objects to stagingDir. It performs no source ref updates and
// does not invoke git-filter-repo.
func planLinearRewriteMap(sourceDir, stagingDir string) ([]RewriteMapEntry, map[string]string, error) {
	if err := requireRepo(sourceDir); err != nil {
		return nil, nil, err
	}
	if err := requireRepo(stagingDir); err != nil {
		return nil, nil, err
	}
	ids, err := checkedCommitIDsTopoReverse(sourceDir)
	if err != nil {
		return nil, nil, err
	}
	entries := []RewriteMapEntry{}
	oldToNew := map[string]string{}
	for _, sha := range strings.Fields(string(ids)) {
		obj, err := readCommitObject(sourceDir, sha)
		if err != nil {
			return nil, nil, err
		}
		parents, err := commitParents(obj.Headers)
		if err != nil {
			return nil, nil, fmt.Errorf("commit %s: %w", sha, err)
		}
		if len(parents) > 1 {
			return nil, nil, fmt.Errorf("commit %s: merge commits are unsupported by experimental linear rewrite map", sha)
		}
		headers := append([]byte(nil), obj.Headers...)
		parentsChanged := false
		if len(parents) == 1 {
			parent := parents[0]
			mapped, ok := oldToNew[parent]
			if !ok {
				// Parent not rewritten; but it must exist in processed snapshot.
				// If we haven't seen it, fail closed (snapshot/order issue).
				// A parent may be unchanged and thus absent from oldToNew; treat as identity.
				// To distinguish "not seen" from "seen but unchanged", track seen.
				return nil, nil, fmt.Errorf("commit %s: parent %s missing from rewrite map (snapshot/order mismatch)", sha, parent)
			}
			if mapped != parent {
				headers = replaceCommitParent(headers, parent, mapped)
				parentsChanged = true
			}
		}
		stripped := stripAttribution(obj.Message)
		messageChanged := !bytes.Equal(obj.Message, stripped)
		changed := messageChanged || parentsChanged
		newSHA := sha
		if changed {
			newSHA, _, err = rewriteCommitMessageInStaging(stagingDir, CommitObject{Raw: obj.Raw, Headers: headers, Message: obj.Message}, stripped)
			if err != nil {
				return nil, nil, fmt.Errorf("commit %s: %w", sha, err)
			}
		}
		oldToNew[sha] = newSHA
		entries = append(entries, RewriteMapEntry{
			OldSHA:         sha,
			NewSHA:         newSHA,
			Changed:        changed,
			MessageChanged: messageChanged,
			ParentsChanged: parentsChanged,
		})
	}
	return entries, oldToNew, nil
}

func commitParents(headers []byte) ([]string, error) {
	parents := []string{}
	for _, line := range bytes.Split(headers, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		if bytes.HasPrefix(line, []byte("parent ")) {
			parent := string(line[len("parent "):])
			if strings.TrimSpace(parent) == "" {
				return nil, fmt.Errorf("empty parent header")
			}
			parents = append(parents, parent)
		}
	}
	return parents, nil
}

func replaceCommitParent(headers []byte, oldParent, newParent string) []byte {
	oldLine := []byte("parent " + oldParent)
	newLine := []byte("parent " + newParent)
	lines := bytes.Split(headers, []byte("\n"))
	for i, line := range lines {
		if bytes.Equal(line, oldLine) {
			lines[i] = newLine
		}
	}
	return bytes.Join(lines, []byte("\n"))
}
