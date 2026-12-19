package sanitize

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryDisablesLazyFetchAndOptionalLocks(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "base")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(root, "fakebin")
	if err := os.Mkdir(fake, 0755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "environment")
	script := "#!/bin/sh\nprintf '%s|%s|%s\\n' \"$GIT_NO_LAZY_FETCH\" \"$GIT_OPTIONAL_LOCKS\" \"$GIT_ALLOW_PROTOCOL\" >> \"$TEST_LOG\"\nexec \"$TEST_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_GIT", realGit)
	t.Setenv("TEST_LOG", log)
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_NO_LAZY_FETCH", "0")
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")
	t.Setenv("GIT_ALLOW_PROTOCOL", "https")
	if _, err := inspectRepository(work); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(data))
	if len(lines) == 0 {
		t.Fatal("no git calls recorded")
	}
	for _, line := range lines {
		if line != "1|0|" {
			t.Fatalf("unexpected git environment: %q", line)
		}
	}
}

func TestInventoryCapturesRefsWithoutChangingRepository(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base")
	commit := runGit(t, work, "rev-parse", "HEAD")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	runGit(t, work, "branch", "side")
	runGit(t, work, "tag", "lightweight")
	runGit(t, work, "tag", "-a", "tree-tag", tree, "-m", "tree tag")
	runGit(t, work, "update-ref", "refs/custom/tree", tree)
	runGit(t, work, "symbolic-ref", "refs/remotes/upstream/HEAD", "refs/heads/main")
	before := runGit(t, work, "for-each-ref", "--format=%(refname) %(objectname) %(symref)")
	status := runGit(t, work, "status", "--porcelain=v1")
	inventory, err := inspectRepository(work)
	if err != nil {
		t.Fatal(err)
	}
	if inventory.ObjectFormat != "sha1" || inventory.HeadRef != "refs/heads/main" || inventory.HeadObject != commit || inventory.Detached || inventory.Unborn || inventory.Shallow {
		t.Fatalf("inventory=%+v", inventory)
	}
	refs := map[string]inventoryRef{}
	for _, ref := range inventory.Refs {
		refs[ref.Name] = ref
	}
	if len(refs) != 6 {
		t.Fatalf("refs=%v", refs)
	}
	if refs["refs/tags/lightweight"].ObjectID != commit || refs["refs/tags/lightweight"].ObjectType != "commit" {
		t.Fatalf("lightweight=%+v", refs["refs/tags/lightweight"])
	}
	if refs["refs/tags/tree-tag"].ObjectType != "tag" || refs["refs/custom/tree"].ObjectID != tree || refs["refs/custom/tree"].ObjectType != "tree" {
		t.Fatalf("refs=%v", refs)
	}
	if refs["refs/remotes/upstream/HEAD"].SymbolicTarget != "refs/heads/main" {
		t.Fatalf("symbolic ref=%+v", refs["refs/remotes/upstream/HEAD"])
	}
	if after := runGit(t, work, "for-each-ref", "--format=%(refname) %(objectname) %(symref)"); after != before {
		t.Fatal("refs changed during inventory")
	}
	if after := runGit(t, work, "status", "--porcelain=v1"); after != status {
		t.Fatal("worktree status changed during inventory")
	}
	runGit(t, work, "checkout", "-q", "--detach")
	inventory, err = inspectRepository(work)
	if err != nil || !inventory.Detached || inventory.HeadObject != commit || inventory.HeadRef != "" {
		t.Fatalf("detached=%+v err=%v", inventory, err)
	}
}

func TestInventoryUnbornAndSHA256(t *testing.T) {
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "empty")
	empty := filepath.Join(root, "empty")
	inventory, err := inspectRepository(empty)
	if err != nil || !inventory.Unborn || inventory.Detached || inventory.HeadRef != "refs/heads/main" {
		t.Fatalf("unborn=%+v err=%v", inventory, err)
	}
	sha := filepath.Join(root, "sha256")
	if out, err := exec.Command("git", "init", "-q", "--initial-branch=main", "--object-format=sha256", sha).CombinedOutput(); err != nil {
		t.Skipf("SHA-256 repository unavailable: %v: %s", err, out)
	}
	runGit(t, sha, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "base")
	inventory, err = inspectRepository(sha)
	if err != nil || inventory.ObjectFormat != "sha256" || len(inventory.HeadObject) != 64 || len(inventory.Refs) != 1 {
		t.Fatalf("sha256=%+v err=%v", inventory, err)
	}
	if strings.Trim(inventory.HeadObject, "0123456789abcdef") != "" {
		t.Fatalf("invalid SHA-256 ID: %q", inventory.HeadObject)
	}
}
