package sanitize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteStateFileRefusesPreexistingTempAndSymlink(t *testing.T) {
	backup := filepath.Join(t.TempDir(), "backup.git")
	marker, err := statePath(backup)
	if err != nil {
		t.Fatal(err)
	}
	tmp := marker + ".tmp"
	if err := os.WriteFile(tmp, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = writeStateFile(backup, map[string]any{"phase": "x"})
	if err == nil {
		t.Fatal("expected existing tmp refusal")
	}
	got, readErr := os.ReadFile(tmp)
	if readErr != nil || string(got) != "keep" {
		t.Fatalf("tmp changed: %q err=%v", got, readErr)
	}

	real := filepath.Join(t.TempDir(), "real")
	if err := os.WriteFile(real, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, marker); err != nil {
		t.Fatal(err)
	}
	err = writeStateFile(backup, map[string]any{"phase": "x"})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal, got %v", err)
	}
	got, readErr = os.ReadFile(real)
	if readErr != nil || string(got) != "secret" {
		t.Fatalf("symlink target changed: %q err=%v", got, readErr)
	}
}

func TestLocalRewriteWithBackupRejectsExistingRecoveryTempOrSymlink(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	for name, makePath := range map[string]func(backup string) string{
		"tmp":            func(backup string) string { return backup + ".rewrite-state.json.tmp" },
		"marker-symlink": func(backup string) string { return backup + ".rewrite-state.json" },
	} {
		t.Run(name, func(t *testing.T) {
			backup := filepath.Join(t.TempDir(), "backup.git")
			p := makePath(backup)
			if name == "marker-symlink" {
				real := filepath.Join(t.TempDir(), "real")
				if err := os.WriteFile(real, []byte("secret"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, p); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(p, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := rewriteLocalBranchesWithBackup(src, backup)
			if err == nil || !strings.Contains(err.Error(), "already exists") {
				t.Fatalf("expected refusal, got %v", err)
			}
			if _, err := os.Lstat(backup); !os.IsNotExist(err) {
				t.Fatalf("backup unexpectedly created: %v", err)
			}
			after, err := refFingerprint(src)
			if err != nil || !sameRefFingerprint(before, after) {
				t.Fatalf("source refs changed: %v", err)
			}
		})
	}
}
