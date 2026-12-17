package sanitize

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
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
func gitCommonDir(dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", fmt.Errorf("cannot determine git common dir for %s: %w", dir, err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", fmt.Errorf("git common dir is empty for %s", dir)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = filepath.Clean(resolved)
	} else {
		return "", fmt.Errorf("cannot resolve git common dir %s: %w", p, err)
	}
	return p, nil
}

func sameGitObjectStore(sourceDir, stagingDir string) (bool, error) {
	src, err := gitCommonDir(sourceDir)
	if err != nil {
		return false, err
	}
	dst, err := gitCommonDir(stagingDir)
	if err != nil {
		return false, err
	}
	if src == dst {
		return true, nil
	}
	objectDir := func(dir string) (os.FileInfo, error) {
		out, err := git(dir, "rev-parse", "--git-path", "objects")
		if err != nil {
			return nil, fmt.Errorf("determine object directory: %w", err)
		}
		path := strings.TrimSpace(string(out))
		if path == "" {
			return nil, fmt.Errorf("empty object directory")
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("stat object directory: %w", err)
		}
		return info, nil
	}
	srcObjects, err := objectDir(sourceDir)
	if err != nil {
		return false, err
	}
	dstObjects, err := objectDir(stagingDir)
	if err != nil {
		return false, err
	}
	return os.SameFile(srcObjects, dstObjects), nil
}

// Selected repository-routing and config-injection overrides can make staging
// access unexpected object stores, refs, or hook/filter configuration even when
// the Git common directories differ.
func requireIsolatedStagingEnvironment() error {
	for _, name := range []string{
		"GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_COMMON_DIR",
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_CONFIG_PARAMETERS",
		"GIT_CONFIG_COUNT",
	} {
		if os.Getenv(name) != "" {
			return fmt.Errorf("unsupported Git environment override for staging: %s", name)
		}
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
			return fmt.Errorf("unsupported Git environment override for staging: %s", key)
		}
	}
	return nil
}

func planRewriteMap(sourceDir, stagingDir string) ([]RewriteMapEntry, map[string]string, error) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		return nil, nil, err
	}
	if err := requireRepo(sourceDir); err != nil {
		return nil, nil, err
	}
	if err := requireCompleteHistory(sourceDir); err != nil {
		return nil, nil, err
	}
	if err := requireRepo(stagingDir); err != nil {
		return nil, nil, err
	}
	same, err := sameGitObjectStore(sourceDir, stagingDir)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot verify staging isolation: %w", err)
	}
	if same {
		return nil, nil, fmt.Errorf("staging dir must not share object store with source: %s", sourceDir)
	}
	_, shaList, err := revListCommitIDs(sourceDir, "--all", "--reverse", "--topo-order")
	if err != nil {
		return nil, nil, err
	}
	if len(shaList) == 0 {
		return nil, nil, fmt.Errorf("no reachable commits to scan")
	}
	objs, err := readCommitObjectsBatch(sourceDir, shaList)
	if err != nil {
		return nil, nil, err
	}
	entries := []RewriteMapEntry{}
	oldToNew := map[string]string{}
	for i, sha := range shaList {
		obj := objs[i]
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
