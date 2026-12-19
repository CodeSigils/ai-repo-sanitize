package sanitize

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func sourceObjectFiles(t *testing.T, src string) []string {
	t.Helper()
	root := filepath.Join(src, ".git", "objects")
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !strings.HasSuffix(entry.Name(), ".lock") {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	return files
}

func TestPlanRewriteMapRejectsSharedObjectDirectory(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	staging := t.TempDir()
	runGit(t, staging, "init", "-q")
	objects := filepath.Join(staging, ".git", "objects")
	if err := os.RemoveAll(objects); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(src, ".git", "objects"), objects); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	before := sourceObjectFiles(t, src)
	if _, _, err := planRewriteMap(src, staging); err == nil || !strings.Contains(err.Error(), "share object store") {
		t.Fatalf("expected shared object store refusal, got %v", err)
	}
	if after := sourceObjectFiles(t, src); !reflect.DeepEqual(after, before) {
		t.Fatalf("source object files changed: before %v after %v", before, after)
	}
}

func TestPreflightRejectsGitObjectDirectoryBeforeMutation(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	beforeObjects := sourceObjectFiles(t, src)
	beforeRef := runGit(t, src, "rev-parse", "HEAD")
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(src, ".git", "objects"))
	if _, err := PreflightLocalBranchRewrite(src); err == nil || !strings.Contains(err.Error(), "GIT_OBJECT_DIRECTORY") {
		t.Fatalf("expected object directory refusal, got %v", err)
	}
	if after := sourceObjectFiles(t, src); !reflect.DeepEqual(after, beforeObjects) {
		t.Fatalf("source object files changed: before %v after %v", beforeObjects, after)
	}
	if after := runGit(t, src, "rev-parse", "HEAD"); after != beforeRef {
		t.Fatalf("source ref changed: before %s after %s", beforeRef, after)
	}
}

func TestPreflightWithNewlineInTempDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses pathname characters unsupported on Windows")
	}
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	before := runGit(t, src, "rev-parse", "HEAD")
	tmp := filepath.Join(t.TempDir(), "line\nbreak")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	result, err := PreflightLocalBranchRewrite(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.ChangedBranches) != 1 || result.ChangedBranches[0] != "master" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if after := runGit(t, src, "rev-parse", "HEAD"); after != before {
		t.Fatalf("source ref changed: before %s after %s", before, after)
	}
}

func TestPreflightRejectsGitRepositoryRoutingOverrides(t *testing.T) {
	for _, name := range []string{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_COMMON_DIR",
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_CONFIG_PARAMETERS",
		"GIT_CONFIG_COUNT",
		"GIT_CONFIG_KEY_0",
		"GIT_CONFIG_VALUE_0",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, filepath.Join(t.TempDir(), "override"))
			if _, err := PreflightLocalBranchRewrite(t.TempDir()); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("expected %s refusal, got %v", name, err)
			}
		})
	}
}

func TestPreflightDoesNotRunInheritedHooksOrFilters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses POSIX shell hooks")
	}
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	for name, contents := range map[string]string{".gitattributes": "*.txt filter=review\n", "file.txt": "content\n"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit(t, src, "add", ".")
	runGit(t, src, "commit", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	beforeObjects := sourceObjectFiles(t, src)
	beforeRef := runGit(t, src, "rev-parse", "HEAD")
	root := t.TempDir()
	hooks := filepath.Join(root, "template", "hooks")
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"post-checkout", "reference-transaction"} {
		if err := os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\nprintf hook >> \"$SANITIZE_TEST_MARKER\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(root, "config")
	runGit(t, src, "config", "--file", config, "init.templateDir", filepath.Join(root, "template"))
	runGit(t, src, "config", "--file", config, "core.hooksPath", hooks)
	runGit(t, src, "config", "--file", config, "filter.review.smudge", "sh -c 'printf filter >> \"$SANITIZE_TEST_MARKER\"; cat'")
	marker := filepath.Join(src, "marker")
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("SANITIZE_TEST_MARKER", marker)
	result, err := PreflightLocalBranchRewrite(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.ChangedBranches) != 1 {
		t.Fatalf("expected rewritten branch: %+v", result)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("hook or filter marker exists or cannot be inspected: %v", err)
	}
	if after := sourceObjectFiles(t, src); !reflect.DeepEqual(after, beforeObjects) {
		t.Fatalf("source object files changed: before %v after %v", beforeObjects, after)
	}
	if after := runGit(t, src, "rev-parse", "HEAD"); after != beforeRef {
		t.Fatalf("source ref changed: before %s after %s", beforeRef, after)
	}
}
