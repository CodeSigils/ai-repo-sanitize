package sanitize

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Commit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

func git(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func isLinkedWorktree(dir string) (bool, error) {
	gitDirOut, err := git(dir, "rev-parse", "--git-dir")
	if err != nil {
		return false, fmt.Errorf("cannot determine git dir: %w", err)
	}
	commonOut, err := git(dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return false, fmt.Errorf("cannot determine git common dir: %w", err)
	}
	gitDir := strings.TrimSpace(string(gitDirOut))
	commonDir := strings.TrimSpace(string(commonOut))
	if gitDir == "" || commonDir == "" {
		return false, fmt.Errorf("git dir metadata is empty")
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(dir, commonDir)
	}
	gitDir = filepath.Clean(gitDir)
	commonDir = filepath.Clean(commonDir)
	return gitDir != commonDir, nil
}

func hasObjectAlternates(dir string) (bool, error) {
	out, err := git(dir, "rev-parse", "--git-path", "objects/info/alternates")
	if err != nil {
		return false, fmt.Errorf("cannot determine alternates path: %w", err)
	}
	rel := strings.TrimSpace(string(out))
	if rel == "" {
		return false, nil
	}
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("cannot read alternates file %s: %w", path, err)
	}
	for _, line := range strings.Split(string(content), "\n") {
		if strings.TrimSpace(line) != "" {
			return true, nil
		}
	}
	return false, nil
}

func hasEnvObjectAlternates() bool {
	return strings.TrimSpace(os.Getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES")) != ""
}

func hasPartialClone(dir string) (bool, error) {
	checks := [][]string{
		{"config", "--local", "--get", "extensions.partialclone"},
		{"config", "--local", "--get-regexp", `^remote\..*\.promisor$`},
		{"config", "--local", "--get-regexp", `^remote\..*\.partialclonefilter$`},
	}
	for _, args := range checks {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
				continue // key absent
			}
			return false, fmt.Errorf("cannot determine partial-clone configuration (%s): %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}
		if strings.TrimSpace(string(out)) != "" {
			return true, nil
		}
	}
	return false, nil
}

func requireSupportedObjectFormat(dir string) error {
	out, err := git(dir, "rev-parse", "--show-object-format")
	if err != nil {
		return fmt.Errorf("cannot determine repository object format: %s", dir)
	}
	format := strings.TrimSpace(string(out))
	if format != "sha1" {
		return fmt.Errorf("unsupported repository object format %q: %s", format, dir)
	}
	return nil
}

func requireCompleteHistory(dir string) error {
	out, err := git(dir, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return fmt.Errorf("check repository depth: %w", err)
	}
	switch strings.TrimSpace(string(out)) {
	case "true":
		return fmt.Errorf("cannot rewrite a shallow repository; obtain complete history first")
	case "false":
		return nil
	default:
		return fmt.Errorf("cannot determine whether repository is shallow")
	}
}

func requireCleanWorktree(dir string) error {
	status, err := git(dir, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	if err != nil {
		return fmt.Errorf("check working tree: %w", err)
	}
	if len(status) != 0 {
		return fmt.Errorf("cannot rewrite with staged, unstaged, or untracked changes; preserve them outside the work tree first")
	}
	return nil
}

func localHeadRef(dir string) (string, error) {
	out, err := git(dir, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		return "", fmt.Errorf("cannot determine attached HEAD: %w", err)
	}
	ref := strings.TrimSuffix(string(out), "\n")
	if !validBranchRef(ref) {
		return "", fmt.Errorf("HEAD does not reference a supported local branch")
	}
	return ref, nil
}

func requireHeadSnapshot(dir, expected string) error {
	current, err := localHeadRef(dir)
	if err != nil {
		return err
	}
	if current != expected {
		return fmt.Errorf("HEAD changed: expected %s, got %s", expected, current)
	}
	return nil
}

func requireHeadInSnapshot(head string, refs map[string]refInfo) error {
	ref, ok := refs[head]
	if !ok || ref.symref != "" || !validLeaseOID(ref.oid) {
		return fmt.Errorf("HEAD branch is absent or unsupported in ref snapshot: %s", head)
	}
	return nil
}

func requireRepo(dir string) error {
	out, err := git(dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		bare, bareErr := git(dir, "rev-parse", "--is-bare-repository")
		if bareErr == nil && strings.TrimSpace(string(bare)) == "true" {
			return fmt.Errorf("bare repository is not supported: %s", dir)
		}
		return fmt.Errorf("not a git repository: %s", dir)
	}
	if err := requireSupportedObjectFormat(dir); err != nil {
		return err
	}
	linked, err := isLinkedWorktree(dir)
	if err != nil {
		return err
	}
	if linked {
		return fmt.Errorf("linked worktree is not supported: %s", dir)
	}
	if hasEnvObjectAlternates() {
		return fmt.Errorf("repository with object alternates is not supported: %s", dir)
	}
	alternates, err := hasObjectAlternates(dir)
	if err != nil {
		return err
	}
	if alternates {
		return fmt.Errorf("repository with object alternates is not supported: %s", dir)
	}
	partial, err := hasPartialClone(dir)
	if err != nil {
		return fmt.Errorf("cannot determine partial-clone configuration: %w", err)
	}
	if partial {
		return fmt.Errorf("partial clone / promisor remote is not supported: %s", dir)
	}
	return nil
}

func checkedCommitIDs(dir string) ([]byte, error) {
	return checkedCommitIDsWithArgs(dir, "--all")
}

func checkedCommitIDsTopoReverse(dir string) ([]byte, error) {
	return checkedCommitIDsWithArgs(dir, "--all", "--reverse", "--topo-order")
}

func revListCommitIDs(dir string, revListArgs ...string) ([]byte, []string, error) {
	replacements, err := git(dir, "--no-replace-objects", "for-each-ref", "--format=%(refname)", "refs/replace/")
	if err != nil {
		return nil, nil, fmt.Errorf("could not inspect Git replacement refs: %w", err)
	}
	if len(bytes.TrimSpace(replacements)) != 0 {
		return nil, nil, fmt.Errorf("replacement refs are present; refusing scan")
	}
	args := append([]string{"--no-replace-objects", "rev-list"}, revListArgs...)
	ids, err := git(dir, args...)
	if err != nil {
		return nil, nil, err
	}
	commits := strings.Fields(string(ids))
	return ids, commits, nil
}

func checkedCommitIDsWithArgs(dir string, revListArgs ...string) ([]byte, error) {
	ids, commits, err := revListCommitIDs(dir, revListArgs...)
	if err != nil {
		return nil, err
	}
	if len(commits) == 0 {
		return nil, fmt.Errorf("no reachable commits to scan")
	}
	cmd := exec.Command("git", "--no-replace-objects", "-C", dir, "cat-file", "--batch")
	cmd.Stdin = bytes.NewReader(ids)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(pipe)
	var scanErr error
	for _, sha := range commits {
		header, err := reader.ReadString('\n')
		if err != nil {
			scanErr = fmt.Errorf("read commit header: %w", err)
			break
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[0] != sha || fields[1] != "commit" {
			scanErr = fmt.Errorf("unexpected git cat-file response for %s", sha)
			break
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			scanErr = fmt.Errorf("invalid commit size for %s", sha)
			break
		}
		buffer := make([]byte, 32*1024)
		for size > 0 {
			n := int64(len(buffer))
			if size < n {
				n = size
			}
			if _, err := io.ReadFull(reader, buffer[:n]); err != nil {
				scanErr = fmt.Errorf("read commit %s: %w", sha, err)
				break
			}
			if bytes.IndexByte(buffer[:n], 0) >= 0 {
				scanErr = fmt.Errorf("commit %s contains NUL bytes; refusing incomplete scan", sha)
				break
			}
			size -= n
		}
		if scanErr != nil {
			break
		}
		separator, err := reader.ReadByte()
		if err != nil || separator != '\n' {
			scanErr = fmt.Errorf("invalid git cat-file separator for %s", sha)
			break
		}
	}
	if scanErr != nil {
		pipe.Close()
	}
	waitErr := cmd.Wait()
	if scanErr != nil {
		return nil, scanErr
	}
	if waitErr != nil {
		return nil, fmt.Errorf("git cat-file: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return ids, nil
}

func Check(dir string) (int, []Commit, error) {
	return check(dir, "")
}

func check(dir, requiredCommit string) (int, []Commit, error) {
	if err := requireRepo(dir); err != nil {
		return 0, nil, err
	}
	ids, err := checkedCommitIDs(dir)
	if err != nil {
		return 0, nil, err
	}
	if requiredCommit != "" {
		found := false
		for _, sha := range strings.Fields(string(ids)) {
			if sha == requiredCommit {
				found = true
				break
			}
		}
		if !found {
			return 0, nil, fmt.Errorf("verified branch tip is absent from scan snapshot; refusing to continue")
		}
	}
	cmd := exec.Command("git", "--no-replace-objects", "-C", dir, "log", "--no-walk=unsorted", "--stdin", "--format=%H%x00%B%x00")
	cmd.Stdin = bytes.NewReader(ids)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return 0, nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	reader := bufio.NewReader(pipe)
	commits := []Commit{}
	count := 0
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
		count++
		if hasAttribution(message) {
			subject := message
			if i := bytes.IndexAny(subject, "\r\n"); i >= 0 {
				subject = subject[:i]
			}
			commits = append(commits, Commit{string(sha), string([]rune(string(subject)))})
		}
	}
	if readErr != nil {
		_ = pipe.Close()
	}
	if err := cmd.Wait(); err != nil {
		return 0, nil, fmt.Errorf("git log: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if readErr != nil {
		return 0, nil, readErr
	}
	return count, commits, nil
}

func Preview(dir string) ([]Commit, error) {
	if err := requireRepo(dir); err != nil {
		return nil, err
	}
	ids, err := checkedCommitIDs(dir)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "--no-replace-objects", "-C", dir, "log", "--no-walk=unsorted", "--stdin", "--format=%H %s", "-i", "-E", "--grep="+gitPattern)
	cmd.Stdin = bytes.NewReader(ids)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if !utf8.Valid(out) {
		return nil, fmt.Errorf("git log preview contains invalid UTF-8")
	}
	commits := []Commit{}
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		sha, subject, _ := strings.Cut(line, " ")
		commits = append(commits, Commit{sha, subject})
	}
	return commits, nil
}

func tree(dir, branch string) (string, error) {
	out, err := git(dir, "rev-parse", "-q", "--verify", "refs/heads/"+branch+"^{tree}")
	return strings.TrimSpace(string(out)), err
}

func branchTrees(dir string) (map[string]string, error) {
	out, err := git(dir, "for-each-ref", "--format=%(refname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	trees := make(map[string]string)
	for _, ref := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if ref == "" {
			continue
		}
		value, err := git(dir, "rev-parse", "--verify", ref+"^{tree}")
		if err != nil {
			return nil, fmt.Errorf("read tree for %s: %w", ref, err)
		}
		trees[ref] = strings.TrimSpace(string(value))
	}
	return trees, nil
}

func verifyBranchTrees(dir string, before map[string]string) error {
	for ref, expected := range before {
		value, err := git(dir, "rev-parse", "--verify", ref+"^{tree}")
		if err != nil {
			return fmt.Errorf("branch %s missing after rewrite: %w", ref, err)
		}
		if actual := strings.TrimSpace(string(value)); actual != expected {
			return fmt.Errorf("tree changed for branch %s during rewrite (%s -> %s); refusing to continue", ref, expected, actual)
		}
	}
	return nil
}

func absolute(path string) (string, error) { return filepath.Abs(path) }
