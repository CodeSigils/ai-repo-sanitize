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

// planRewriteMap computes an isolated staging rewrite map for a commit-history
// snapshot. It reads source commits in topological oldest->newest order, remaps
// parent headers (including merge commits) when ancestors changed, strips
// attribution from messages when needed, and writes only candidate commit
// objects to stagingDir. It performs no source ref updates and does not invoke
// git-filter-repo.
func planRewriteMap(sourceDir, stagingDir string) ([]RewriteMapEntry, map[string]string, error) {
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
		headers := append([]byte(nil), obj.Headers...)
		parentsChanged := false
		for _, parent := range parents {
			mapped, ok := oldToNew[parent]
			if !ok {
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

// planLinearRewriteMap is a compatibility alias for the experimental
// isolated-staging rewrite-map prototype. It now supports merge commits.
func planLinearRewriteMap(sourceDir, stagingDir string) ([]RewriteMapEntry, map[string]string, error) {
	return planRewriteMap(sourceDir, stagingDir)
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
