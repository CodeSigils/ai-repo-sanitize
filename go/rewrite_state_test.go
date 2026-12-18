package sanitize

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteWritesPhaseMarkerForBackupRun(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base", "-m", "Co-authored-by: Claude")
	backup := filepath.Join(root, "backup.git")
	remote := filepath.Join(root, "remote.git")
	runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", remote)
	runGit(t, work, "remote", "add", "origin", remote)
	runGit(t, work, "push", "-q", "-u", "origin", "master")

	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup})
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if report.Pushed {
		t.Fatal("unexpected push")
	}
	b, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var state map[string]any
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatalf("parse marker: %v", err)
	}
	if state["phase"] != "completed" {
		t.Fatalf("phase=%v", state["phase"])
	}
	if state["pushed"] != false {
		t.Fatalf("pushed=%v", state["pushed"])
	}
	if state["version"] != float64(1) {
		t.Fatalf("version=%v", state["version"])
	}
	if state["backup_dir"] != backup {
		if abs, _ := filepath.Abs(backup); state["backup_dir"] != abs {
			t.Fatalf("backup_dir=%v", state["backup_dir"])
		}
	}
	if state["work_dir"] != work {
		t.Fatalf("work_dir=%v", state["work_dir"])
	}
	if state["branch"] != "master" {
		t.Fatalf("branch=%v", state["branch"])
	}
	if state["remote_url"] != remote {
		t.Fatalf("remote_url=%v", state["remote_url"])
	}
	if state["before_tree"] == "" || state["after_tree"] == "" {
		t.Fatalf("missing trees: before=%v after=%v", state["before_tree"], state["after_tree"])
	}
	if state["expected_remote"] != "" {
		t.Fatalf("expected_remote should be empty for no-push: %v", state["expected_remote"])
	}
	rewritten := runGit(t, work, "rev-parse", "refs/heads/master")
	if state["verified_tip"] != rewritten {
		t.Fatalf("verified_tip=%v want %s", state["verified_tip"], rewritten)
	}
}

func TestRewriteWithoutBackupDoesNotWritePhaseMarker(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base", "-m", "Co-authored-by: Claude")

	_, err := Rewrite(Plan{Work: work, Branch: "master"})
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(root, "*.rewrite-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("unexpected marker files: %v", matches)
	}
}

func TestRewritePushRecordsCompletedMarker(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	before := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master")
	backup := filepath.Join(root, "backup.git")
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if !report.Pushed {
		t.Fatal("expected pushed")
	}
	if report.Before == "" || report.Before != report.After {
		t.Fatalf("trees before=%q after=%q", report.Before, report.After)
	}
	rewritten := runGit(t, work, "rev-parse", "refs/heads/master")
	if rewritten == before {
		t.Fatal("local tip did not change")
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != rewritten {
		t.Fatalf("remote tip=%q want rewritten=%q", got, rewritten)
	}
	b, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var state map[string]any
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatalf("parse marker: %v", err)
	}
	if state["phase"] != "completed" {
		t.Fatalf("phase=%v", state["phase"])
	}
	if state["pushed"] != true {
		t.Fatalf("pushed=%v", state["pushed"])
	}
	if state["version"] != float64(1) {
		t.Fatalf("version=%v", state["version"])
	}
	if state["verified_tip"] != rewritten {
		t.Fatalf("verified_tip=%v want %s", state["verified_tip"], rewritten)
	}
	if state["expected_remote"] != before {
		t.Fatalf("expected_remote=%v want %s", state["expected_remote"], before)
	}
	if state["before_tree"] != report.Before || state["after_tree"] != report.After {
		t.Fatalf("trees marker=%v report before=%s after=%s", state, report.Before, report.After)
	}
	if state["branch"] != "master" {
		t.Fatalf("branch=%v", state["branch"])
	}
	if state["remote_url"] != remote {
		t.Fatalf("remote_url=%v want %s", state["remote_url"], remote)
	}
	if state["work_dir"] != work {
		t.Fatalf("work_dir=%v want %s", state["work_dir"], work)
	}
	if state["backup_dir"] != backup {
		if abs, _ := filepath.Abs(backup); state["backup_dir"] != abs {
			t.Fatalf("backup_dir=%v", state["backup_dir"])
		}
	}
}

func TestRewriteNudgeFailureRecordsNudgeStartedMarker(t *testing.T) {
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root := t.TempDir()
	// Fake gh on PATH (Rewrite checks LookPath when nudge requested).
	bindir := filepath.Join(root, "bin")
	if err := os.MkdirAll(bindir, 0o755); err != nil {
		t.Fatal(err)
	}
	gh := filepath.Join(bindir, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Local bare "remote" holds the real commits; githubRemote is the identity
	// string used for safety checks (no network).
	githubRemote := "https://github.com/owner/repo.git"
	runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", "remote.git")
	bare := filepath.Join(root, "remote.git")
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base", "-m", "Co-authored-by: Claude")
	runGit(t, work, "remote", "add", "origin", githubRemote)
	runGit(t, work, "push", "-q", bare, "master")
	// Work origin stays github-shaped for verifyOrigin(backupSource) checks.
	// Backup clone seam clones from local bare and rewrites backup origin to
	// githubRemote so existing safety checks still execute.
	backup := filepath.Join(root, "backup.git")

	origClone := cloneMirror
	origContrib := fetchContributors
	origNudge := rewriteNudge
	cloneMirror = func(remote, backupPath string) error {
		if remote != githubRemote {
			return fmt.Errorf("unexpected clone remote: %s", remote)
		}
		if _, err := git(filepath.Dir(backupPath), "clone", "--mirror", "--", bare, backupPath); err != nil {
			return err
		}
		_, err := git(backupPath, "remote", "set-url", "origin", githubRemote)
		return err
	}
	fetchContributors = func(owner, repo string) ([]string, error) {
		return nil, fmt.Errorf("contributors disabled in test")
	}
	rewriteNudge = func(workDir, owner, repo, branch, verifiedTip string) error {
		return fmt.Errorf("scratch push failed; outcome may be unknown")
	}
	t.Cleanup(func() {
		cloneMirror = origClone
		fetchContributors = origContrib
		rewriteNudge = origNudge
	})

	before := runGit(t, root, "--git-dir", bare, "rev-parse", "refs/heads/master")

	_, err := Rewrite(Plan{Work: work, Branch: "master", Remote: githubRemote, Backup: backup, Nudge: true})
	if err == nil || !strings.Contains(err.Error(), "outcome may be unknown") {
		t.Fatalf("expected nudge failure, got %v", err)
	}
	rewritten := runGit(t, work, "rev-parse", "refs/heads/master")
	if rewritten == before {
		t.Fatal("local tip did not change")
	}
	b, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var state map[string]any
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatalf("parse marker: %v", err)
	}
	if state["phase"] != "nudge-started" {
		t.Fatalf("phase=%v", state["phase"])
	}
	if state["version"] != float64(1) {
		t.Fatalf("version=%v", state["version"])
	}
	if state["pushed"] != false {
		t.Fatalf("pushed=%v", state["pushed"])
	}
	if state["branch"] != "master" {
		t.Fatalf("branch=%v", state["branch"])
	}
	if state["remote_url"] != githubRemote {
		t.Fatalf("remote_url=%v", state["remote_url"])
	}
	if state["work_dir"] != work {
		t.Fatalf("work_dir=%v", state["work_dir"])
	}
	if state["backup_dir"] != backup {
		if abs, _ := filepath.Abs(backup); state["backup_dir"] != abs {
			t.Fatalf("backup_dir=%v", state["backup_dir"])
		}
	}
	if state["verified_tip"] != rewritten {
		t.Fatalf("verified_tip=%v want %s", state["verified_tip"], rewritten)
	}
	if state["expected_remote"] != before {
		t.Fatalf("expected_remote=%v want %s", state["expected_remote"], before)
	}
	if state["before_tree"] == "" || state["after_tree"] == "" {
		t.Fatalf("missing trees: before=%v after=%v", state["before_tree"], state["after_tree"])
	}
}

func TestRewriteFailureAfterBackupLeavesBackupReadyMarker(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base", "-m", "Co-authored-by: Claude")
	backup := filepath.Join(root, "backup.git")
	remote := filepath.Join(root, "remote.git")
	runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", remote)
	runGit(t, work, "remote", "add", "origin", remote)
	runGit(t, work, "push", "-q", "-u", "origin", "master")
	before := runGit(t, work, "rev-parse", "HEAD")

	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho 'simulated filter-repo failure' >&2\nexit 17\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup})
	if err == nil {
		t.Fatal("expected rewrite failure")
	}
	if !strings.Contains(err.Error(), "simulated filter-repo failure") && !strings.Contains(err.Error(), "git filter-repo failed") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}

	b, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var state map[string]any
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatalf("parse marker: %v", err)
	}
	if state["phase"] != "backup-ready" {
		t.Fatalf("phase=%v", state["phase"])
	}
	if state["version"] != float64(1) {
		t.Fatalf("version=%v", state["version"])
	}
	if state["branch"] != "master" {
		t.Fatalf("branch=%v", state["branch"])
	}
	if state["remote_url"] != remote {
		t.Fatalf("remote_url=%v", state["remote_url"])
	}
	if state["work_dir"] != work {
		t.Fatalf("work_dir=%v", state["work_dir"])
	}
	if state["backup_dir"] != backup {
		if abs, _ := filepath.Abs(backup); state["backup_dir"] != abs {
			t.Fatalf("backup_dir=%v", state["backup_dir"])
		}
	}
	if state["before_tree"] == "" {
		t.Fatalf("before_tree missing: %v", state["before_tree"])
	}
	if state["expected_remote"] != "" {
		t.Fatalf("expected_remote=%v", state["expected_remote"])
	}
}

func TestInitialMarkerWriteFailureRefusesBeforeRewrite(t *testing.T) {
	root, work, remote := leaseFixture(t)
	original := runGit(t, work, "rev-parse", "HEAD")
	backup := filepath.Join(root, "backup.git")
	temporaryMarker := backup + ".rewrite-state.json.tmp"
	if err := os.Mkdir(temporaryMarker, 0755); err != nil {
		t.Fatal(err)
	}
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || report.Pushed || (!strings.Contains(err.Error(), "phase backup-ready") && !strings.Contains(err.Error(), "rewrite recovery temporary file already exists")) {
		t.Fatalf("expected marker failure: report=%+v err=%v", report, err)
	}
	for _, repository := range []string{filepath.Join(work, ".git"), remote} {
		if tip := runGit(t, root, "--git-dir", repository, "rev-parse", "refs/heads/master"); tip != original {
			t.Fatalf("repository %s changed: %s", repository, tip)
		}
	}
	if _, err := os.Lstat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should not exist after preflight refusal: %v", err)
	}
	if info, err := os.Stat(temporaryMarker); err != nil || !info.IsDir() {
		t.Fatalf("marker obstruction not preserved: %v", err)
	}
	if _, err := os.Stat(backup + ".rewrite-state.json"); !os.IsNotExist(err) {
		t.Fatalf("unexpected marker: %v", err)
	}
}

func TestPostRewriteMarkerWriteFailurePreservesPreviousMarker(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	original := runGit(t, work, "rev-parse", "HEAD")
	backup := filepath.Join(root, "backup.git")
	temporaryMarker := backup + ".rewrite-state.json.tmp"
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$TEST_FILTER\" \"$@\" || exit $?\nmkdir \"$TEST_MARKER_TMP\" || exit $?\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FILTER", filter)
	t.Setenv("TEST_MARKER_TMP", temporaryMarker)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || report.Pushed || !strings.Contains(err.Error(), temporaryMarker) ||
		!strings.Contains(err.Error(), "phase rewritten-unverified") {
		t.Fatalf("expected marker failure: report=%+v err=%v", report, err)
	}
	if local := runGit(t, work, "rev-parse", "refs/heads/master"); local == original {
		t.Fatal("local rewrite did not change branch")
	}
	for _, repository := range []string{remote, backup} {
		if tip := runGit(t, root, "--git-dir", repository, "rev-parse", "refs/heads/master"); tip != original {
			t.Fatalf("repository %s changed: %s", repository, tip)
		}
	}
	data, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state["phase"] != "backup-ready" || state["expected_remote"] != original {
		t.Fatalf("unexpected marker: %v", state)
	}
	if info, err := os.Stat(temporaryMarker); err != nil || !info.IsDir() {
		t.Fatalf("marker obstruction not preserved: %v", err)
	}
}

func TestFilterFailureAfterLocalRewriteLeavesBackupReadyMarker(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root, work, remote := leaseFixture(t)
	original := runGit(t, work, "rev-parse", "HEAD")
	backup := filepath.Join(root, "backup.git")
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$TEST_FILTER\" \"$@\" || exit $?\necho 'simulated failure after filter' >&2\nexit 17\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FILTER", filter)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	report, err := Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup, Push: true})
	if err == nil || report.Pushed || !strings.Contains(err.Error(), "simulated failure after filter") {
		t.Fatalf("expected filter failure: report=%+v err=%v", report, err)
	}
	if local := runGit(t, work, "rev-parse", "refs/heads/master"); local == original {
		t.Fatal("local rewrite did not change branch")
	}
	for _, repository := range []string{remote, backup} {
		if tip := runGit(t, root, "--git-dir", repository, "rev-parse", "refs/heads/master"); tip != original {
			t.Fatalf("repository %s changed: %s", repository, tip)
		}
	}
	data, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state["phase"] != "backup-ready" || state["expected_remote"] != original {
		t.Fatalf("unexpected marker: %v", state)
	}
}

func TestRewriteVerificationFailureLeavesRewrittenUnverifiedMarker(t *testing.T) {
	filter, err := exec.LookPath("git-filter-repo")
	if err != nil {
		t.Skip("git-filter-repo unavailable")
	}
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=master", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base", "-m", "Co-authored-by: Claude")
	backup := filepath.Join(root, "backup.git")
	remote := filepath.Join(root, "remote.git")
	runGit(t, root, "init", "-q", "--bare", "--initial-branch=master", remote)
	runGit(t, work, "remote", "add", "origin", remote)
	runGit(t, work, "push", "-q", "-u", "origin", "master")
	before := runGit(t, work, "rev-parse", "HEAD")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	benign := runGit(t, work, "commit-tree", tree, "-m", "late benign")

	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n\"$TEST_FILTER\" \"$@\" || exit $?\ngit update-ref refs/heads/benign-injected \"$TEST_BENIGN\" || exit $?\n"
	if err := os.WriteFile(filepath.Join(fake, "git-filter-repo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FILTER", filter)
	t.Setenv("TEST_BENIGN", benign)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = Rewrite(Plan{Work: work, Branch: "master", Remote: remote, Backup: backup})
	if err == nil {
		t.Fatal("expected rewrite failure")
	}
	if !strings.Contains(err.Error(), "unexpected ref changes detected during rewrite") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if got := runGit(t, root, "--git-dir", remote, "rev-parse", "refs/heads/master"); got != before {
		t.Fatal("remote history changed")
	}

	b, err := os.ReadFile(backup + ".rewrite-state.json")
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var state map[string]any
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatalf("parse marker: %v", err)
	}
	if state["phase"] != "rewritten-unverified" {
		t.Fatalf("phase=%v", state["phase"])
	}
	if state["version"] != float64(1) {
		t.Fatalf("version=%v", state["version"])
	}
	if state["branch"] != "master" {
		t.Fatalf("branch=%v", state["branch"])
	}
	if state["remote_url"] != remote {
		t.Fatalf("remote_url=%v", state["remote_url"])
	}
	if state["work_dir"] != work {
		t.Fatalf("work_dir=%v", state["work_dir"])
	}
	if state["backup_dir"] != backup {
		if abs, _ := filepath.Abs(backup); state["backup_dir"] != abs {
			t.Fatalf("backup_dir=%v", state["backup_dir"])
		}
	}
	if state["before_tree"] == "" {
		t.Fatalf("before_tree missing: %v", state["before_tree"])
	}
	if state["expected_remote"] != "" {
		t.Fatalf("expected_remote should be empty for no-push: %v", state["expected_remote"])
	}
}
