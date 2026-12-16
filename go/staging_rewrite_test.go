package sanitize

import (
	"bytes"
	"encoding/hex"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteBranchInStagingCloneRewritesHistoryIsolated(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	side := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main clean")
	mainTip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "merge", "--no-ff", "-m", "merge clean", "side")
	merge := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	staging := filepath.Join(t.TempDir(), "staging")

	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	if res.OldTip != merge {
		t.Fatalf("old tip=%s want %s", res.OldTip, merge)
	}
	if res.NewTip == res.OldTip {
		t.Fatalf("expected rewritten tip")
	}
	if len(res.Entries) != 4 {
		t.Fatalf("entries=%d want 4", len(res.Entries))
	}

	// Source unchanged.
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
	sourceHead := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if sourceHead != merge {
		t.Fatalf("source master moved: %s", sourceHead)
	}

	// Staging ref updated only in staging.
	stagingHead := strings.TrimSpace(runGit(t, staging, "rev-parse", "refs/heads/master"))
	if stagingHead != res.NewTip {
		t.Fatalf("staging master=%s want %s", stagingHead, res.NewTip)
	}
	// Origin remote-tracking ref in clone should still point at original source tip (untouched local remote ref).
	originMaster := strings.TrimSpace(runGit(t, staging, "rev-parse", "refs/remotes/origin/master"))
	if originMaster != merge {
		t.Fatalf("staging origin/master changed: %s want %s", originMaster, merge)
	}

	oldToNew := map[string]string{}
	newToOld := map[string]string{}
	for _, e := range res.Entries {
		oldToNew[e.OldSHA] = e.NewSHA
		if e.Changed {
			newToOld[e.NewSHA] = e.OldSHA
		}
	}
	if oldToNew[root] != root || oldToNew[mainTip] != mainTip {
		t.Fatalf("unchanged commits remapped: %#v", oldToNew)
	}
	if oldToNew[side] == side || oldToNew[merge] == merge {
		t.Fatalf("expected side/merge remap: %#v", oldToNew)
	}

	// Reachable messages from rewritten staging tip have no attribution and match Python oracle.
	revList := strings.Fields(runGit(t, staging, "rev-list", "--reverse", "refs/heads/master"))
	if len(revList) != 4 {
		t.Fatalf("reachable commits=%d want 4: %v", len(revList), revList)
	}
	seen := map[string]bool{}
	for _, sha := range revList {
		seen[sha] = true
		obj, err := readCommitObject(staging, sha)
		if err != nil {
			t.Fatalf("read staging commit %s: %v", sha, err)
		}
		// No attribution remains.
		lower := strings.ToLower(string(obj.Message))
		if strings.Contains(lower, "co-authored-by: claude") || strings.Contains(lower, "noreply@anthropic.com") {
			t.Fatalf("attribution remained in staging commit %s: %q", sha, obj.Message)
		}
		origSHA := sha
		if old, ok := newToOld[sha]; ok {
			origSHA = old
		}
		srcObj, err := readCommitObject(src, origSHA)
		if err != nil {
			t.Fatalf("read source commit %s: %v", origSHA, err)
		}
		// Message matches Python oracle.
		py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(srcObj.Message))
		wantMsg, err := py.Output()
		if err != nil {
			t.Fatalf("python oracle: %v", err)
		}
		if !bytes.Equal(obj.Message, wantMsg) {
			t.Fatalf("message mismatch for %s (orig %s)\n got: %q\nwant: %q", sha, origSHA, obj.Message, wantMsg)
		}
		// Metadata preserved except remapped parent lines.
		srcParents, _ := commitParents(srcObj.Headers)
		gotParents, _ := commitParents(obj.Headers)
		if len(gotParents) != len(srcParents) {
			t.Fatalf("parent count mismatch %s: got %v want %v", sha, gotParents, srcParents)
		}
		for i := range srcParents {
			wantParent := oldToNew[srcParents[i]]
			if wantParent == "" {
				wantParent = srcParents[i]
			}
			if gotParents[i] != wantParent {
				t.Fatalf("parent mismatch %s idx %d: got %s want %s", sha, i, gotParents[i], wantParent)
			}
		}
		wantHeaders := srcObj.Headers
		for i := range srcParents {
			wantParent := oldToNew[srcParents[i]]
			if wantParent == "" {
				wantParent = srcParents[i]
			}
			if wantParent != srcParents[i] {
				wantHeaders = replaceCommitParent(wantHeaders, srcParents[i], wantParent)
			}
		}
		if !bytes.Equal(obj.Headers, wantHeaders) {
			t.Fatalf("headers mismatch for %s (orig %s)\n got: %q\nwant: %q", sha, origSHA, obj.Headers, wantHeaders)
		}
		// Tree preserved.
		srcTree := headerLine(srcObj.Headers, "tree ")
		gotTree := headerLine(obj.Headers, "tree ")
		if srcTree == "" || gotTree != srcTree {
			t.Fatalf("tree mismatch for %s: got %q want %q", sha, gotTree, srcTree)
		}
	}
	for _, want := range []string{root, oldToNew[side], mainTip, oldToNew[merge]} {
		if !seen[want] {
			t.Fatalf("reachable staging commits missing %s: %v", want, revList)
		}
	}
}

func TestRewriteBranchInStagingCloneFailsClosedOnMissingBranch(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	staging := filepath.Join(t.TempDir(), "staging")

	_, err := rewriteBranchInStagingClone(src, staging, "nope")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "source branch") {
		t.Fatalf("unexpected error: %v", err)
	}
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
}

func TestRewriteBranchInStagingCloneFailsClosedOnEmptyBranch(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	staging := filepath.Join(t.TempDir(), "staging")
	_, err := rewriteBranchInStagingClone(src, staging, "")
	if err == nil || !strings.Contains(err.Error(), "branch name is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func headerLine(headers []byte, prefix string) string {
	for _, line := range strings.Split(string(headers), "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}
