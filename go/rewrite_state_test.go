package sanitize

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
}
