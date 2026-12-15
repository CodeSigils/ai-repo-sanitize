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
