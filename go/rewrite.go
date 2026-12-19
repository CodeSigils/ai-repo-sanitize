package sanitize

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

type Plan struct {
	Work, Branch, Remote, Backup string
	Push, Nudge                  bool
}
type Report struct {
	Preview          []Commit
	Before, After    string
	Pushed           bool
	Contributors     []string
	HaveContributors bool
}

var cloneMirror = func(remote, backup string) error {
	_, err := git(filepath.Dir(backup), "clone", "--mirror", "--", remote, backup)
	return err
}

var fetchContributors = contributors

var rewriteNudge = nudge

var findFilterRepo = func() (string, error) {
	if p, err := exec.LookPath("git-filter-repo"); err == nil {
		return p, nil
	}
	for _, py := range []string{"python3", "python"} {
		if p, err := exec.LookPath(py); err == nil {
			candidate := filepath.Join(filepath.Dir(p), "git-filter-repo")
			if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("git-filter-repo not found; install it first, e.g. `uv tool install git-filter-repo` or `pip install git-filter-repo`")
}

func statePath(backup string) (string, error) {
	abs, err := absolute(backup)
	if err != nil {
		return "", err
	}
	return abs + ".rewrite-state.json", nil
}

func writeState(backup string, fields map[string]any) error {
	if err := writeStateFile(backup, fields); err != nil {
		return fmt.Errorf("could not write rewrite state for phase %v; inspect the backup, worktree and remote before retrying: %w", fields["phase"], err)
	}
	return nil
}

func writeStateFile(backup string, fields map[string]any) error {
	if backup == "" {
		return nil
	}
	path, err := statePath(backup)
	if err != nil {
		return err
	}
	absBackup, err := absolute(backup)
	if err != nil {
		return err
	}
	payload := map[string]any{"version": 1, "backup_dir": absBackup}
	for k, v := range fields {
		payload[k] = v
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write through symlink: %s", path)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular recovery marker: %s", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(b)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(tmp)
		return writeErr
	}
	if syncErr != nil {
		_ = os.Remove(tmp)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil
	}
	syncErr = d.Sync()
	closeErr = d.Close()
	if syncErr != nil {
		return nil
	}
	if closeErr != nil {
		return nil
	}
	return nil
}

func Rewrite(p Plan) (Report, error) {
	r := Report{}
	var expectedRemote, backupSource string
	var backedUpRefs map[string]refInfo
	work, err := absolute(p.Work)
	if err != nil {
		return r, err
	}
	if err = requireRepo(work); err != nil {
		return r, err
	}
	if err := requireCompleteHistory(work); err != nil {
		return r, err
	}
	if err := requireCleanWorktree(work); err != nil {
		return r, err
	}
	if p.Push && p.Remote == "" {
		return r, fmt.Errorf("--push requires --remote-url")
	}
	if p.Push && !filepath.IsAbs(p.Remote) && !strings.Contains(p.Remote, ":") {
		return r, fmt.Errorf("--push requires an absolute local path or a full remote URL")
	}
	if (p.Push || p.Nudge) && p.Backup == "" {
		return r, fmt.Errorf("rewrite with --push/--nudge-cache requires --backup-dir")
	}
	if p.Nudge {
		if _, _, ok := githubTarget(p.Remote); !ok {
			return r, fmt.Errorf("--nudge-cache requires a github.com HTTPS or SSH remote URL")
		}
		if _, err := exec.LookPath("gh"); err != nil {
			return r, fmt.Errorf("--nudge-cache requires the gh CLI")
		}
	}
	if _, err := git(work, "symbolic-ref", "-q", "HEAD"); err != nil {
		return r, fmt.Errorf("cannot rewrite with detached HEAD; check out the target branch first")
	}
	if _, err := git(work, "--no-replace-objects", "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return r, fmt.Errorf("cannot rewrite a repository with unborn HEAD; create an initial commit first")
	}
	beforeTree, err := tree(work, p.Branch)
	if err != nil || beforeTree == "" {
		if _, refErr := git(work, "--no-replace-objects", "rev-parse", "--verify", "--quiet", "refs/heads/"+p.Branch+"^{commit}"); refErr != nil {
			return r, fmt.Errorf("target branch %q does not exist in %s; rewrite requires an existing local branch", p.Branch, work)
		}
		return r, fmt.Errorf("target branch %q cannot be resolved to a tree in %s", p.Branch, work)
	}
	r.Before = beforeTree
	if p.Backup != "" {
		if p.Remote == "" {
			return r, fmt.Errorf("--backup-dir requires --remote-url")
		}
		backup, err := absolute(p.Backup)
		if err != nil {
			return r, err
		}
		state, err := statePath(backup)
		if err != nil {
			return r, err
		}
		if _, err := os.Lstat(state); err == nil {
			return r, fmt.Errorf("rewrite recovery marker already exists: %s", state)
		} else if !os.IsNotExist(err) {
			return r, err
		}
		if _, err := os.Lstat(state + ".tmp"); err == nil {
			return r, fmt.Errorf("rewrite recovery temporary file already exists: %s", state+".tmp")
		} else if !os.IsNotExist(err) {
			return r, err
		}
		if _, err := os.Lstat(backup); err == nil {
			return r, fmt.Errorf("backup mirror already exists: %s", backup)
		} else if !os.IsNotExist(err) {
			return r, err
		}
		if err := os.MkdirAll(filepath.Dir(backup), 0755); err != nil {
			return r, err
		}
		if err := cloneMirror(p.Remote, backup); err != nil {
			return r, err
		}
		backedUpRefs, err = refFingerprint(work)
		if err != nil {
			return r, err
		}
		backupRefs, err := refFingerprint(backup)
		if err != nil {
			return r, err
		}
		const prefix = "refs/sanitize-backup/"
		for ref := range backupRefs {
			if strings.HasPrefix(ref, prefix) {
				return r, fmt.Errorf("backup contains reserved local snapshot namespace")
			}
		}
		if _, err := git(backup, "-c", "core.hooksPath="+os.DevNull, "fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--", work, "+refs/*:refs/sanitize-backup/*"); err != nil {
			return r, fmt.Errorf("backup local refs: %w", err)
		}
		saved, err := refFingerprint(backup)
		if err != nil {
			return r, err
		}
		for ref, info := range backedUpRefs {
			if saved[prefix+strings.TrimPrefix(ref, "refs/")].oid != info.oid {
				return r, fmt.Errorf("local ref snapshot does not match backup: %s", ref)
			}
		}
		if _, err := git(backup, "--no-replace-objects", "fsck", "--full", "--no-reflogs"); err != nil {
			return r, fmt.Errorf("verify backup objects: %w", err)
		}
		if p.Push || p.Nudge {
			backupSource, err = remoteURL(backup, false)
			if err != nil {
				return r, fmt.Errorf("backup source: %w", err)
			}
			if err := verifyOrigin(work, backupSource); err != nil {
				return r, err
			}
			if p.Nudge {
				wantOwner, wantRepo, _ := githubTarget(p.Remote)
				owner, repo, ok := githubTarget(backupSource)
				if !ok || owner != wantOwner || repo != wantRepo {
					return r, fmt.Errorf("backup source does not match the GitHub API target")
				}
			}
			ref := "refs/heads/" + p.Branch
			backupTip, err := git(backup, "rev-parse", "--verify", ref+"^{commit}")
			if err != nil {
				return r, fmt.Errorf("backup lacks branch %q: %w", p.Branch, err)
			}
			localTip, err := git(work, "rev-parse", "--verify", ref+"^{commit}")
			if err != nil {
				return r, fmt.Errorf("local branch %q is unavailable: %w", p.Branch, err)
			}
			expectedRemote = strings.TrimSpace(string(backupTip))
			if strings.TrimSpace(string(localTip)) != expectedRemote {
				return r, fmt.Errorf("local branch %q does not match the backed-up remote tip; refusing rewrite", p.Branch)
			}
		}
	}
	if err := writeState(p.Backup, map[string]any{
		"phase":           "backup-ready",
		"work_dir":        work,
		"branch":          p.Branch,
		"remote_url":      p.Remote,
		"before_tree":     r.Before,
		"expected_remote": expectedRemote,
	}); err != nil {
		return r, err
	}
	r.Preview, err = Preview(work)
	if err != nil {
		return r, err
	}
	allBranchTrees, err := branchTrees(work)
	if err != nil {
		return r, err
	}
	beforeRefs, err := refFingerprint(work)
	if err != nil {
		return r, err
	}
	if backedUpRefs != nil && !sameRefFingerprint(backedUpRefs, beforeRefs) {
		return r, fmt.Errorf("local refs changed after backup; refusing rewrite")
	}
	refs := make([]string, 0, len(beforeRefs))
	for ref := range beforeRefs {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	for _, ref := range refs {
		if strings.HasPrefix(ref, "refs/replace/") {
			return r, fmt.Errorf("replacement refs are present; refusing rewrite")
		}
	}
	if len(refs) == 0 {
		return r, fmt.Errorf("no refs to rewrite")
	}
	allowed := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		allowed[ref] = struct{}{}
	}
	args := []string{"--force", "--replace-refs", "update-no-add", "--message-callback=" + callback, "--refs"}
	args = append(args, refs...)
	filterRepo, err := findFilterRepo()
	if err != nil {
		return r, err
	}
	cmd := exec.Command(filterRepo, args...)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "GIT_NO_REPLACE_OBJECTS=1")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return r, fmt.Errorf("git filter-repo failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if err := writeState(p.Backup, map[string]any{
		"phase":           "rewritten-unverified",
		"work_dir":        work,
		"branch":          p.Branch,
		"remote_url":      p.Remote,
		"before_tree":     r.Before,
		"expected_remote": expectedRemote,
	}); err != nil {
		return r, err
	}
	afterRefs, err := refFingerprint(work)
	if err != nil {
		return r, err
	}
	if changes := unexpectedRefChanges(beforeRefs, afterRefs, allowed); len(changes) > 0 {
		return r, fmt.Errorf("unexpected ref changes detected during rewrite: %s", strings.Join(changes, "; "))
	}
	r.After, err = tree(work, p.Branch)
	if err != nil || r.Before != r.After {
		return r, fmt.Errorf("tree changed during rewrite (%s -> %s); refusing to continue", r.Before, r.After)
	}
	if err := verifyBranchTrees(work, allBranchTrees); err != nil {
		return r, err
	}
	ref := "refs/heads/" + p.Branch
	tipOutput, err := git(work, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return r, fmt.Errorf("read rewritten branch tip: %w", err)
	}
	verifiedTip := strings.TrimSpace(string(tipOutput))
	tipTree, err := git(work, "--no-replace-objects", "rev-parse", "--verify", verifiedTip+"^{tree}")
	if err != nil || strings.TrimSpace(string(tipTree)) != r.Before {
		return r, fmt.Errorf("rewritten branch tip tree changed; refusing to continue")
	}
	_, residual, err := check(work, verifiedTip)
	if err != nil {
		return r, err
	}
	if len(residual) != 0 {
		return r, fmt.Errorf("attribution still present in %d commit(s); refusing to continue", len(residual))
	}
	if err := writeState(p.Backup, map[string]any{
		"phase":           "verified",
		"work_dir":        work,
		"branch":          p.Branch,
		"remote_url":      p.Remote,
		"before_tree":     r.Before,
		"after_tree":      r.After,
		"verified_tip":    verifiedTip,
		"expected_remote": expectedRemote,
	}); err != nil {
		return r, err
	}
	if p.Push {
		if _, err := git(work, "remote", "get-url", "origin"); err != nil {
			if _, err := git(work, "remote", "add", "origin", p.Remote); err != nil {
				return r, err
			}
		}
		if err := verifyOrigin(work, backupSource); err != nil {
			return r, err
		}
		if _, err := git(work, "fetch", "origin", p.Branch); err != nil {
			return r, err
		}
		current, err := git(work, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}")
		if err != nil || strings.TrimSpace(string(current)) != verifiedTip {
			return r, fmt.Errorf("local branch changed after verification; refusing to push")
		}
		if err := writeState(p.Backup, map[string]any{
			"phase":           "publish-started",
			"work_dir":        work,
			"branch":          p.Branch,
			"remote_url":      p.Remote,
			"before_tree":     r.Before,
			"after_tree":      r.After,
			"verified_tip":    verifiedTip,
			"expected_remote": expectedRemote,
		}); err != nil {
			return r, err
		}
		if _, err := git(work, "push", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease="+ref+":"+expectedRemote, "origin", verifiedTip+":"+ref); err != nil {
			return r, fmt.Errorf("git push failed; outcome may be unknown; inspect the remote before retrying: %w", err)
		}
		r.Pushed = true
		if err := writeState(p.Backup, map[string]any{
			"phase":           "pushed",
			"work_dir":        work,
			"branch":          p.Branch,
			"remote_url":      p.Remote,
			"before_tree":     r.Before,
			"after_tree":      r.After,
			"verified_tip":    verifiedTip,
			"expected_remote": expectedRemote,
		}); err != nil {
			return r, err
		}
	}
	owner, repo, ok := splitRemote(p.Remote)
	if ok {
		if names, err := fetchContributors(owner, repo); err == nil {
			r.Contributors = names
			r.HaveContributors = true
		} else {
			fmt.Fprintf(os.Stderr, "warning: contributors check skipped (%v)\n", err)
		}
	}
	if p.Nudge {
		owner, repo, _ := githubTarget(p.Remote)
		if _, err := git(work, "remote", "get-url", "origin"); err != nil {
			if _, err := git(work, "remote", "add", "origin", p.Remote); err != nil {
				return r, err
			}
		}
		if err := verifyOrigin(work, backupSource); err != nil {
			return r, err
		}
		if err := writeState(p.Backup, map[string]any{
			"phase":           "nudge-started",
			"work_dir":        work,
			"branch":          p.Branch,
			"remote_url":      p.Remote,
			"before_tree":     r.Before,
			"after_tree":      r.After,
			"verified_tip":    verifiedTip,
			"expected_remote": expectedRemote,
			"pushed":          r.Pushed,
		}); err != nil {
			return r, err
		}
		if err := rewriteNudge(work, owner, repo, p.Branch, verifiedTip); err != nil {
			return r, err
		}
	}
	if err := writeState(p.Backup, map[string]any{
		"phase":           "completed",
		"work_dir":        work,
		"branch":          p.Branch,
		"remote_url":      p.Remote,
		"before_tree":     r.Before,
		"after_tree":      r.After,
		"verified_tip":    verifiedTip,
		"expected_remote": expectedRemote,
		"pushed":          r.Pushed,
	}); err != nil {
		return r, err
	}
	return r, nil
}

type refInfo struct{ oid, symref string }

func parseRefFingerprintOutput(out []byte) (map[string]refInfo, error) {
	refs := map[string]refInfo{}
	trimmed := strings.TrimRight(string(out), "\n")
	if trimmed == "" {
		return refs, nil
	}
	for _, line := range strings.Split(trimmed, "\n") {
		parts := strings.SplitN(line, "\x00", 3)
		if len(parts) != 3 || parts[0] == "" {
			return nil, fmt.Errorf("malformed ref fingerprint line: %q", line)
		}
		refs[parts[0]] = refInfo{oid: parts[1], symref: parts[2]}
	}
	return refs, nil
}

func refFingerprint(dir string) (map[string]refInfo, error) {
	out, err := git(dir, "--no-replace-objects", "for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)")
	if err != nil {
		return nil, err
	}
	return parseRefFingerprintOutput(out)
}

func unexpectedRefChanges(before, after map[string]refInfo, allowed map[string]struct{}) []string {
	changes := []string{}
	for name, b := range before {
		a, ok := after[name]
		if !ok {
			changes = append(changes, "deleted "+name)
			continue
		}
		_, planned := allowed[name]
		if a.symref != b.symref || (a.oid != b.oid && !planned) {
			changes = append(changes, "changed "+name)
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			changes = append(changes, "added "+name)
		}
	}
	seen := map[string]struct{}{}
	for _, c := range changes {
		seen[c] = struct{}{}
	}
	for name := range after {
		if strings.HasPrefix(name, "refs/replace/") {
			msg := "replacement ref present: " + name
			if _, ok := seen[msg]; ok {
				continue
			}
			if _, ok := seen["added "+name]; ok {
				continue
			}
			if _, ok := seen["changed "+name]; ok {
				continue
			}
			changes = append(changes, msg)
		}
	}
	sort.Strings(changes)
	return changes
}

var githubName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func githubTarget(raw string) (string, string, bool) {
	var path string
	if strings.HasPrefix(raw, "git@github.com:") {
		path = strings.TrimPrefix(raw, "git@github.com:")
	} else {
		parsed, err := url.Parse(raw)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "ssh") || !strings.EqualFold(parsed.Hostname(), "github.com") || parsed.Port() != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawPath != "" {
			return "", "", false
		}
		if parsed.Scheme == "https" && parsed.User != nil {
			return "", "", false
		}
		if parsed.Scheme == "ssh" && (parsed.User == nil || parsed.User.Username() != "git") {
			return "", "", false
		}
		if parsed.User != nil {
			if _, ok := parsed.User.Password(); ok {
				return "", "", false
			}
		}
		path = strings.TrimPrefix(parsed.Path, "/")
	}
	path = strings.TrimSuffix(path, ".git")
	owner, repo, ok := strings.Cut(path, "/")
	if !ok || owner == "." || owner == ".." || repo == "." || repo == ".." || !githubName.MatchString(owner) || !githubName.MatchString(repo) {
		return "", "", false
	}
	return owner, repo, true
}

func remoteURL(dir string, push bool) (string, error) {
	args := []string{"remote", "get-url", "--all"}
	if push {
		args = append(args, "--push")
	}
	out, err := git(dir, append(args, "origin")...)
	if err != nil {
		return "", err
	}
	urls := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(urls) != 1 || urls[0] == "" {
		return "", fmt.Errorf("origin must have exactly one URL")
	}
	return urls[0], nil
}

func verifyOrigin(work, source string) error {
	fetchURL, err := remoteURL(work, false)
	if err != nil {
		return fmt.Errorf("verify origin fetch URL: %w", err)
	}
	pushURL, err := remoteURL(work, true)
	if err != nil {
		return fmt.Errorf("verify origin push URL: %w", err)
	}
	if fetchURL != source || pushURL != source {
		return fmt.Errorf("origin fetch and push URLs must match the backup source")
	}
	return nil
}

func splitRemote(url string) (string, string, bool) {
	s := strings.TrimSuffix(url, ".git")
	if _, rest, ok := strings.Cut(s, "://"); ok {
		_, s, ok = strings.Cut(rest, "/")
		if !ok {
			return "", "", false
		}
	} else if strings.HasPrefix(s, "git@") {
		_, s, _ = strings.Cut(s, ":")
	} else {
		return "", "", false
	}
	owner, repo, ok := strings.Cut(s, "/")
	return owner, repo, ok && owner != "" && repo != "" && !strings.Contains(repo, "/")
}

func contributors(owner, repo string) ([]string, error) {
	return contributorsFrom(&http.Client{Timeout: 30 * time.Second}, "https://api.github.com/repos/"+owner+"/"+repo+"/contributors", contributorToken())
}

func contributorToken() string {
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	return token
}

func contributorsFrom(client *http.Client, url, token string) ([]string, error) {
	request, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "ai-repo-sanitize")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	const maxResponse = 4 << 20
	var body []byte
	for attempt := 0; attempt < 2; attempt++ {
		response, requestErr := client.Do(request)
		if requestErr != nil {
			if attempt == 0 {
				continue
			}
			return nil, requestErr
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			response.Body.Close()
			return nil, fmt.Errorf("GitHub HTTP %d", response.StatusCode)
		}
		body, err = io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
		response.Body.Close()
		if err != nil {
			if attempt == 0 {
				continue
			}
			return nil, err
		}
		break
	}
	if len(body) > maxResponse {
		return nil, fmt.Errorf("contributors response exceeds %d bytes", maxResponse)
	}
	var users []struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(body, &users); err != nil {
		return nil, err
	}
	names := []string{}
	for _, user := range users {
		if user.Login != "" {
			names = append(names, user.Login)
		}
	}
	return names, nil
}

func nudge(work, owner, repo, branch, verifiedTip string) error {
	if _, err := exec.LookPath("gh"); err != nil {
		return fmt.Errorf("--nudge-cache requires the gh CLI")
	}
	cmd := exec.Command("gh", "api", "--hostname", "github.com", "/repos/"+owner+"/"+repo, "--jq", ".default_branch")
	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("read current default branch: %w", err)
	}
	if current := strings.TrimSpace(string(output)); current != branch {
		return fmt.Errorf("default branch is %q, not %q; refusing cache nudge", current, branch)
	}
	const scratch = "refresh/sidebar-flush"
	tip, err := git(work, "--no-replace-objects", "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
	if err != nil {
		return fmt.Errorf("read scratch source commit: %w", err)
	}
	if strings.TrimSpace(string(tip)) != verifiedTip {
		return fmt.Errorf("local branch changed after verification; refusing cache nudge")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	push := func() error { return createScratchContext(ctx, work, scratch, verifiedTip) }
	remove := func() error { return deleteScratch(work, scratch, verifiedTip) }
	patch := func(value string) error {
		cmd := exec.Command("gh", "api", "--hostname", "github.com", "-X", "PATCH", "/repos/"+owner+"/"+repo, "-f", "default_branch="+value)
		var errout bytes.Buffer
		cmd.Stderr = &errout
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("gh api: %w: %s", err, strings.TrimSpace(errout.String()))
		}
		return nil
	}
	return runNudge(ctx, branch, scratch, push, patch, remove, 90*time.Second)
}

func createScratch(work, scratch, expected string) error {
	return createScratchContext(context.Background(), work, scratch, expected)
}

func createScratchContext(ctx context.Context, work, scratch, expected string) error {
	ref := "refs/heads/" + scratch
	cmd := exec.CommandContext(ctx, "git", "-C", work, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease="+ref+":", "origin", expected+":"+ref)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		failure := fmt.Errorf("scratch push failed; outcome may be unknown; inspect %s: %w: %s", ref, err, strings.TrimSpace(stderr.String()))
		if ctx.Err() != nil {
			return errors.Join(failure, ctx.Err())
		}
		return failure
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "*\t") {
			return nil
		}
	}
	return fmt.Errorf("scratch branch was not created; refusing to alter an existing branch")
}

func deleteScratch(work, scratch, expected string) error {
	ref := "refs/heads/" + scratch
	_, err := git(work, "push", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease="+ref+":"+expected, "origin", ":"+ref)
	if err != nil {
		return fmt.Errorf("scratch deletion failed; outcome may be unknown; inspect %s: %w", ref, err)
	}
	return nil
}

func runNudge(ctx context.Context, branch, scratch string, push func() error, patch func(string) error, remove func() error, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := push(); err != nil {
		return fmt.Errorf("push scratch branch: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, remove())
	}
	if err := patch(scratch); err != nil {
		// A failed request can have applied remotely: restore before deleting.
		if restore := patch(branch); restore != nil {
			return errors.Join(fmt.Errorf("switch default branch: %w", err), fmt.Errorf("restore default branch: %w; scratch branch retained", restore))
		}
		return errors.Join(fmt.Errorf("switch default branch: %w", err), remove())
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	var interrupted error
	select {
	case <-timer.C:
	case <-ctx.Done():
		interrupted = ctx.Err()
	}
	if err := patch(branch); err != nil {
		return errors.Join(interrupted, fmt.Errorf("restore default branch: %w; scratch branch retained", err))
	}
	if err := remove(); err != nil {
		return errors.Join(interrupted, fmt.Errorf("delete scratch branch: %w", err))
	}
	return interrupted
}
