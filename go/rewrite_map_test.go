package sanitize

import (
	"bytes"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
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

func TestPlanRewriteMapRemapsMergeParentsAndPreservesMetadata(t *testing.T) {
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
	staging := initStagingRepo(t)

	entries, oldToNew, err := planRewriteMap(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("entries=%d want 4: %+v", len(entries), entries)
	}
	byOld := map[string]RewriteMapEntry{}
	for _, e := range entries {
		byOld[e.OldSHA] = e
	}
	if byOld[root].Changed || byOld[root].NewSHA != root {
		t.Fatalf("root should be unchanged: %+v", byOld[root])
	}
	if byOld[mainTip].Changed || byOld[mainTip].NewSHA != mainTip {
		t.Fatalf("main tip should be unchanged: %+v", byOld[mainTip])
	}
	if !byOld[side].Changed || !byOld[side].MessageChanged || byOld[side].ParentsChanged {
		t.Fatalf("side should be message-changed only: %+v", byOld[side])
	}
	sideObj, err := readCommitObject(staging, byOld[side].NewSHA)
	if err != nil {
		t.Fatal(err)
	}
	sideSource, err := readCommitObject(src, side)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sideObj.Headers, sideSource.Headers) {
		t.Fatalf("side headers changed\n got: %q\nwant: %q", sideObj.Headers, sideSource.Headers)
	}
	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(sideSource.Message))
	wantSide, err := py.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sideObj.Message, wantSide) {
		t.Fatalf("side message mismatch vs python\n got: %q\nwant: %q", sideObj.Message, wantSide)
	}

	mergeEntry := byOld[merge]
	if !mergeEntry.Changed || mergeEntry.MessageChanged || !mergeEntry.ParentsChanged {
		t.Fatalf("merge should be parent-changed only: %+v", mergeEntry)
	}
	mergeObj, err := readCommitObject(staging, mergeEntry.NewSHA)
	if err != nil {
		t.Fatal(err)
	}
	mergeSource, err := readCommitObject(src, merge)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mergeObj.Message, mergeSource.Message) {
		t.Fatalf("merge message should be preserved\n got: %q\nwant: %q", mergeObj.Message, mergeSource.Message)
	}
	parents, err := commitParents(mergeObj.Headers)
	if err != nil {
		t.Fatal(err)
	}
	wantParents := []string{mainTip, byOld[side].NewSHA}
	if len(parents) != 2 || parents[0] != wantParents[0] || parents[1] != wantParents[1] {
		t.Fatalf("merge parents not remapped/preserved order: got %#v want %#v", parents, wantParents)
	}
	// Only the remapped parent line differs.
	wantMergeHeaders := replaceCommitParent(mergeSource.Headers, side, byOld[side].NewSHA)
	if !bytes.Equal(mergeObj.Headers, wantMergeHeaders) {
		t.Fatalf("merge headers mismatch\n got: %q\nwant: %q", mergeObj.Headers, wantMergeHeaders)
	}
	if oldToNew[merge] != mergeEntry.NewSHA {
		t.Fatalf("oldToNew missing merge mapping: %#v", oldToNew)
	}

	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
	stagingRefs := strings.TrimSpace(runGit(t, staging, "for-each-ref", "--format=%(refname) %(objectname)"))
	if stagingRefs != "" {
		t.Fatalf("staging refs changed: %q", stagingRefs)
	}
	if err := exec.Command("git", "-C", src, "cat-file", "-e", mergeEntry.NewSHA+"^{commit}").Run(); err == nil {
		t.Fatalf("source unexpectedly contains rewritten merge object")
	}
}

func TestPlanRewriteMapRejectsSameSourceAndStaging(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	_, _, err := planRewriteMap(src, src)
	if err == nil || !strings.Contains(err.Error(), "must not share object store") {
		t.Fatalf("expected shared-object-store rejection, got: %v", err)
	}
}

func TestPlanRewriteMapRejectsSymlinkAliasedStaging(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(src, alias); err != nil {
		t.Fatal(err)
	}
	_, _, err := planRewriteMap(src, alias)
	if err == nil || !strings.Contains(err.Error(), "must not share object store") {
		t.Fatalf("expected shared-object-store rejection, got: %v", err)
	}
}

func TestPlanRewriteMapFailsClosedOnSignedCommit(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	tree := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD^{tree}"))
	parent := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	raw := "tree " + tree + "\n" +
		"parent " + parent + "\n" +
		"author Test <t@example.com> 1 +0000\n" +
		"committer Test <t@example.com> 1 +0000\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n" +
		" fake-signature\n" +
		" -----END PGP SIGNATURE-----\n" +
		"\n" +
		"subject\n\nCo-authored-by: Claude <noreply@anthropic.com>\n"
	cmd := exec.Command("git", "-C", src, "hash-object", "-w", "-t", "commit", "--stdin")
	cmd.Stdin = strings.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.TrimSpace(string(out))
	runGit(t, src, "update-ref", "refs/heads/master", sha)

	staging := t.TempDir()
	runGit(t, staging, "init", "-q", "--initial-branch", "master")
	_, _, err = planRewriteMap(src, staging)
	if err == nil || !strings.Contains(err.Error(), "unsupported signature header") {
		t.Fatalf("expected signature refusal, got: %v", err)
	}
}

func TestPlanRewriteMapAllowsManyToOneWhenRewrittenObjectsIdentical(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD^{tree}"))

	make := func(msg string) string {
		raw := "tree " + tree + "\n" +
			"parent " + root + "\n" +
			"author Test <t@example.com> 1 +0000\n" +
			"committer Test <t@example.com> 1 +0000\n" +
			"\n" + msg
		cmd := exec.Command("git", "-C", src, "hash-object", "-w", "-t", "commit", "--stdin")
		cmd.Stdin = strings.NewReader(raw)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	side1 := make("same\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	side2 := make("same\n\nCo-authored-by: Codex <codex@users.noreply.github.com>\n")
	if side1 == side2 {
		t.Fatal("fixture must produce distinct original commits")
	}
	runGit(t, src, "update-ref", "refs/heads/side1", side1)
	runGit(t, src, "update-ref", "refs/heads/side2", side2)

	mergeMsg := "merge clean\n"
	rawMerge := "tree " + tree + "\n" +
		"parent " + root + "\n" +
		"parent " + side1 + "\n" +
		"parent " + side2 + "\n" +
		"author Test <t@example.com> 1 +0000\n" +
		"committer Test <t@example.com> 1 +0000\n" +
		"\n" + mergeMsg
	cmd := exec.Command("git", "-C", src, "hash-object", "-w", "-t", "commit", "--stdin")
	cmd.Stdin = strings.NewReader(rawMerge)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	merge := strings.TrimSpace(string(out))
	runGit(t, src, "update-ref", "refs/heads/master", merge)

	staging := t.TempDir()
	runGit(t, staging, "init", "-q", "--initial-branch", "master")
	entries, oldToNew, err := planRewriteMap(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if oldToNew[side1] == side1 || oldToNew[side2] == side2 {
		t.Fatalf("expected side commits rewritten: %#v", oldToNew)
	}
	if oldToNew[side1] != oldToNew[side2] {
		t.Fatalf("expected many-to-one rewrite to identical object: side1=%s side2=%s", oldToNew[side1], oldToNew[side2])
	}
	res := StagingRewriteResult{Branch: "master", OldTip: merge, NewTip: oldToNew[merge], Entries: entries}
	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t, filepath.Dir(clone), "clone", "--quiet", "--no-hardlinks", "--", src, clone)
	for _, b := range []string{"side1", "side2"} {
		runGit(t, clone, "update-ref", "refs/heads/"+b, strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/"+b)))
	}
	for _, e := range entries {
		if e.Changed {
			obj, err := readCommitObject(staging, e.NewSHA)
			if err != nil {
				t.Fatal(err)
			}
			writeCommitObjectToStaging(clone, obj.Raw)
		}
	}
	runGit(t, clone, "update-ref", "refs/heads/master", res.NewTip)
	runGit(t, clone, "update-ref", "refs/heads/side1", oldToNew[side1])
	runGit(t, clone, "update-ref", "refs/heads/side2", oldToNew[side2])
	if err := verifyStagingRewriteResult(src, clone, res); err != nil {
		t.Fatalf("verify should accept many-to-one map: %v", err)
	}
}

func TestPlanRewriteMapStripsMergeMessageAndRemapsParents(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")

	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	side := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main")
	mainTip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "merge", "--no-ff", "-m", "merge\n\nCo-authored-by: Codex <noreply@openai.com>", "side")
	merge := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	staging := initStagingRepo(t)
	entries, _, err := planRewriteMap(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	byOld := map[string]RewriteMapEntry{}
	for _, e := range entries {
		byOld[e.OldSHA] = e
	}
	mergeEntry := byOld[merge]
	if !mergeEntry.Changed || !mergeEntry.MessageChanged || !mergeEntry.ParentsChanged {
		t.Fatalf("merge should be message+parent changed: %+v", mergeEntry)
	}
	mergeObj, err := readCommitObject(staging, mergeEntry.NewSHA)
	if err != nil {
		t.Fatal(err)
	}
	mergeSource, err := readCommitObject(src, merge)
	if err != nil {
		t.Fatal(err)
	}
	parents, _ := commitParents(mergeObj.Headers)
	wantParents := []string{mainTip, byOld[side].NewSHA}
	if len(parents) != 2 || parents[0] != wantParents[0] || parents[1] != wantParents[1] {
		t.Fatalf("merge parents wrong: got %#v want %#v", parents, wantParents)
	}
	if bytes.Contains(bytes.ToLower(mergeObj.Message), []byte("co-authored-by: codex")) {
		t.Fatalf("merge attribution not stripped: %q", mergeObj.Message)
	}
	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(mergeSource.Message))
	want, err := py.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mergeObj.Message, want) {
		t.Fatalf("merge message mismatch vs python\n got: %q\nwant: %q", mergeObj.Message, want)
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

func TestPlanRewriteMapRemapsOctopusMergeParentsAndPreservesMetadata(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "checkout", "-b", "side1")
	runGit(t, src, "commit", "--allow-empty", "-m", "side1\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	side1 := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "checkout", "master")
	runGit(t, src, "checkout", "-b", "side2")
	runGit(t, src, "commit", "--allow-empty", "-m", "side2 clean")
	side2 := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main clean")
	mainTip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	runGit(t, src, "merge", "-m", "octopus clean", "side1", "side2")
	merge := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	staging := initStagingRepo(t)

	entries, oldToNew, err := planRewriteMap(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	byOld := map[string]RewriteMapEntry{}
	for _, e := range entries {
		byOld[e.OldSHA] = e
	}
	for _, sha := range []string{root, side2, mainTip} {
		if byOld[sha].Changed || byOld[sha].NewSHA != sha {
			t.Fatalf("commit %s should be unchanged: %+v", sha, byOld[sha])
		}
	}
	if !byOld[side1].Changed || !byOld[side1].MessageChanged || byOld[side1].ParentsChanged {
		t.Fatalf("side1 should be message-changed only: %+v", byOld[side1])
	}
	side1Obj, err := readCommitObject(staging, byOld[side1].NewSHA)
	if err != nil {
		t.Fatal(err)
	}
	side1Source, err := readCommitObject(src, side1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(side1Obj.Headers, side1Source.Headers) {
		t.Fatalf("side1 headers changed\n got: %q\nwant: %q", side1Obj.Headers, side1Source.Headers)
	}
	py := exec.Command("python3", "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(side1Source.Message))
	wantSide1, err := py.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(side1Obj.Message, wantSide1) {
		t.Fatalf("side1 message mismatch vs python\n got: %q\nwant: %q", side1Obj.Message, wantSide1)
	}

	mergeEntry := byOld[merge]
	if !mergeEntry.Changed || mergeEntry.MessageChanged || !mergeEntry.ParentsChanged {
		t.Fatalf("octopus merge should be parent-changed only: %+v", mergeEntry)
	}
	mergeObj, err := readCommitObject(staging, mergeEntry.NewSHA)
	if err != nil {
		t.Fatal(err)
	}
	mergeSource, err := readCommitObject(src, merge)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mergeObj.Message, mergeSource.Message) {
		t.Fatalf("merge message should be preserved\n got: %q\nwant: %q", mergeObj.Message, mergeSource.Message)
	}
	parents, err := commitParents(mergeObj.Headers)
	if err != nil {
		t.Fatal(err)
	}
	wantParents := []string{mainTip, byOld[side1].NewSHA, side2}
	if len(parents) != 3 || parents[0] != wantParents[0] || parents[1] != wantParents[1] || parents[2] != wantParents[2] {
		t.Fatalf("octopus parents not remapped/preserved order: got %#v want %#v", parents, wantParents)
	}
	wantMergeHeaders := replaceCommitParent(mergeSource.Headers, side1, byOld[side1].NewSHA)
	if !bytes.Equal(mergeObj.Headers, wantMergeHeaders) {
		t.Fatalf("merge headers mismatch\n got: %q\nwant: %q", mergeObj.Headers, wantMergeHeaders)
	}
	if oldToNew[merge] != mergeEntry.NewSHA {
		t.Fatalf("oldToNew missing merge mapping: %#v", oldToNew)
	}

	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
	stagingRefs := strings.TrimSpace(runGit(t, staging, "for-each-ref", "--format=%(refname) %(objectname)"))
	if stagingRefs != "" {
		t.Fatalf("staging refs changed: %q", stagingRefs)
	}
	if err := exec.Command("git", "-C", src, "cat-file", "-e", mergeEntry.NewSHA+"^{commit}").Run(); err == nil {
		t.Fatalf("source unexpectedly contains rewritten merge object")
	}
}
