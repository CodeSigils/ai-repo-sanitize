package sanitize

import (
	"bytes"
	"encoding/hex"
	"os/exec"
	"strings"
	"testing"
)

func TestPlanLinearRewriteMapRemapsParentAndPreservesMetadata(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")

	runGit(t, src, "commit", "--allow-empty", "-m", "root clean")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "commit", "--allow-empty", "-m", "middle\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	middle := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "commit", "--allow-empty", "-m", "child clean")
	child := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	staging := initStagingRepo(t)

	entries, oldToNew, err := planLinearRewriteMap(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries=%d want 3", len(entries))
	}
	if entries[0].OldSHA != root || entries[1].OldSHA != middle || entries[2].OldSHA != child {
		t.Fatalf("unexpected order: %+v", entries)
	}
	if entries[0].Changed || entries[0].NewSHA != root {
		t.Fatalf("root should be unchanged: %+v", entries[0])
	}
	if !entries[1].Changed || !entries[1].MessageChanged || entries[1].ParentsChanged {
		t.Fatalf("middle should be message-changed only: %+v", entries[1])
	}
	if entries[1].NewSHA == middle {
		t.Fatalf("middle SHA should change")
	}
	if !entries[2].Changed || entries[2].MessageChanged || !entries[2].ParentsChanged {
		t.Fatalf("child should be parent-changed only: %+v", entries[2])
	}
	if entries[2].NewSHA == child {
		t.Fatalf("child SHA should change")
	}
	if oldToNew[root] != root || oldToNew[middle] != entries[1].NewSHA || oldToNew[child] != entries[2].NewSHA {
		t.Fatalf("oldToNew mismatch: %#v", oldToNew)
	}

	middleObj, err := readCommitObject(staging, entries[1].NewSHA)
	if err != nil {
		t.Fatal(err)
	}
	middleSource, err := readCommitObject(src, middle)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(middleObj.Headers, middleSource.Headers) {
		t.Fatalf("middle headers changed\n got: %q\nwant: %q", middleObj.Headers, middleSource.Headers)
	}
	if bytes.Contains(middleObj.Message, []byte("Co-authored-by:")) {
		t.Fatalf("middle attribution not stripped: %q", middleObj.Message)
	}
	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(middleSource.Message))
	wantMiddle, err := py.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(middleObj.Message, wantMiddle) {
		t.Fatalf("middle message mismatch vs python\n got: %q\nwant: %q", middleObj.Message, wantMiddle)
	}

	childObj, err := readCommitObject(staging, entries[2].NewSHA)
	if err != nil {
		t.Fatal(err)
	}
	childSource, err := readCommitObject(src, child)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(childObj.Message, childSource.Message) {
		t.Fatalf("child message should be preserved\n got: %q\nwant: %q", childObj.Message, childSource.Message)
	}
	childParents, err := commitParents(childObj.Headers)
	if err != nil {
		t.Fatal(err)
	}
	if len(childParents) != 1 || childParents[0] != entries[1].NewSHA {
		t.Fatalf("child parent not remapped: %#v want %s", childParents, entries[1].NewSHA)
	}
	wantChildHeaders := replaceCommitParent(childSource.Headers, middle, entries[1].NewSHA)
	if !bytes.Equal(childObj.Headers, wantChildHeaders) {
		t.Fatalf("child headers mismatch\n got: %q\nwant: %q", childObj.Headers, wantChildHeaders)
	}
	childSourceNoParent := bytes.ReplaceAll(childSource.Headers, []byte("parent "+middle), []byte("parent "+entries[1].NewSHA))
	if !bytes.Equal(childObj.Headers, childSourceNoParent) {
		t.Fatalf("unexpected child header drift")
	}

	// Source refs unchanged; staging has no refs.
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
	stagingRefs := strings.TrimSpace(runGit(t, staging, "for-each-ref", "--format=%(refname) %(objectname)"))
	if stagingRefs != "" {
		t.Fatalf("staging refs changed: %q", stagingRefs)
	}
	// Rewritten middle object not written to source.
	if err := exec.Command("git", "-C", src, "cat-file", "-e", entries[1].NewSHA+"^{commit}").Run(); err == nil {
		t.Fatalf("source unexpectedly contains rewritten middle object")
	}
}

func TestPlanLinearRewriteMapFailsClosedOnMergeCommit(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main")
	runGit(t, src, "merge", "--no-ff", "-m", "merge", "side")

	staging := initStagingRepo(t)
	_, _, err := planLinearRewriteMap(src, staging)
	if err == nil || !strings.Contains(err.Error(), "merge commits are unsupported") {
		t.Fatalf("expected merge fail-closed error, got %v", err)
	}
}

func TestPlanLinearRewriteMapCleanHistoryUnchanged(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "one")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "commit", "--allow-empty", "-m", "two\n\nCo-authored-by: Human <h@example.com>")
	head := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	staging := initStagingRepo(t)
	entries, _, err := planLinearRewriteMap(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries=%d", len(entries))
	}
	if entries[0].OldSHA != root || entries[0].NewSHA != root || entries[0].Changed {
		t.Fatalf("root entry: %+v", entries[0])
	}
	if entries[1].OldSHA != head || entries[1].NewSHA != head || entries[1].Changed {
		t.Fatalf("head entry: %+v", entries[1])
	}
}
