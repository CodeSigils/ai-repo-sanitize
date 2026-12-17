package sanitize

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func pythonStripAttributionOracle(t *testing.T, message []byte) []byte {
	t.Helper()
	srcPath := mustAbs(t, filepath.Join("..", "src"))
	python := "python3"
	venvBin, err := filepath.Abs(filepath.Join("..", ".venv", "bin"))
	if err == nil {
		if _, statErr := os.Stat(filepath.Join(venvBin, "python")); statErr == nil {
			python = filepath.Join(venvBin, "python")
		}
	}
	cmd := exec.Command(python, "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(message))
	cmd.Env = append(os.Environ(), "PYTHONPATH="+srcPath)
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			t.Fatalf("python oracle failed (%s): %v: %s", python, err, exitErr.Stderr)
		}
		t.Fatalf("python oracle unavailable (%s): %v", python, err)
	}
	return out
}

func TestPythonOracleFailureIsNotSkipped(t *testing.T) {
	if os.Getenv("SANITIZE_TEST_FAILING_ORACLE") == "1" {
		pythonStripAttributionOracle(t, []byte("message"))
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPythonOracleFailureIsNotSkipped$")
	cmd.Env = append(os.Environ(), "SANITIZE_TEST_FAILING_ORACLE=1", "PYTHONHOME="+filepath.Join(t.TempDir(), "missing"))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("broken oracle unexpectedly passed or skipped: %s", out)
	}
	if !bytes.Contains(out, []byte("python oracle failed")) {
		t.Fatalf("missing oracle failure diagnostic: %s", out)
	}
}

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
		wantMsg := pythonStripAttributionOracle(t, srcObj.Message)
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

func TestRewriteAllBranchesInStagingCloneRewritesSharedMap(t *testing.T) {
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

	runGit(t, src, "checkout", "-b", "clean", root)

	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/")
	staging := filepath.Join(t.TempDir(), "staging")
	results, err := rewriteAllBranchesInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 3 {
		t.Fatalf("results=%d want 3", len(results))
	}
	byBranch := map[string]StagingRewriteResult{}
	for _, r := range results {
		byBranch[r.Branch] = r
	}
	for _, name := range []string{"clean", "master", "side"} {
		if _, ok := byBranch[name]; !ok {
			t.Fatalf("missing branch result %s: %#v", name, byBranch)
		}
	}
	if byBranch["clean"].OldTip != root || byBranch["clean"].NewTip != root {
		t.Fatalf("clean branch changed: %#v", byBranch["clean"])
	}
	if byBranch["side"].OldTip != side || byBranch["side"].NewTip == side {
		t.Fatalf("side branch not rewritten as expected: %#v", byBranch["side"])
	}
	if byBranch["master"].OldTip != merge || byBranch["master"].NewTip == merge {
		t.Fatalf("master branch not rewritten as expected: %#v", byBranch["master"])
	}

	// Shared map: master's rewritten side parent must equal side branch new tip.
	masterObj, err := readCommitObject(staging, byBranch["master"].NewTip)
	if err != nil {
		t.Fatal(err)
	}
	parents, _ := commitParents(masterObj.Headers)
	if len(parents) != 2 {
		t.Fatalf("master parents=%v", parents)
	}
	if parents[1] != byBranch["side"].NewTip {
		t.Fatalf("master merge side parent=%s want %s", parents[1], byBranch["side"].NewTip)
	}
	if parents[0] != mainTip {
		t.Fatalf("master main parent=%s want %s", parents[0], mainTip)
	}

	// Source unchanged.
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
	// Staging branches updated.
	if got := strings.TrimSpace(runGit(t, staging, "rev-parse", "refs/heads/clean")); got != root {
		t.Fatalf("staging clean=%s want %s", got, root)
	}
	if got := strings.TrimSpace(runGit(t, staging, "rev-parse", "refs/heads/side")); got != byBranch["side"].NewTip {
		t.Fatalf("staging side=%s want %s", got, byBranch["side"].NewTip)
	}
	if got := strings.TrimSpace(runGit(t, staging, "rev-parse", "refs/heads/master")); got != byBranch["master"].NewTip {
		t.Fatalf("staging master=%s want %s", got, byBranch["master"].NewTip)
	}

	// No attribution remains in rewritten reachable histories.
	for _, ref := range []string{"refs/heads/master", "refs/heads/side"} {
		for _, sha := range strings.Fields(runGit(t, staging, "rev-list", ref)) {
			obj, err := readCommitObject(staging, sha)
			if err != nil {
				t.Fatal(err)
			}
			lower := strings.ToLower(string(obj.Message))
			if strings.Contains(lower, "co-authored-by: claude") || strings.Contains(lower, "noreply@anthropic.com") {
				t.Fatalf("attribution remained in %s %s: %q", ref, sha, obj.Message)
			}
		}
	}
}

func TestRewriteAllBranchesInStagingCloneFailsClosedOnTagRef(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "tag", "v1")
	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	staging := filepath.Join(t.TempDir(), "staging")
	_, err := rewriteAllBranchesInStagingClone(src, staging)
	if err == nil || !strings.Contains(err.Error(), "unsupported ref scope") {
		t.Fatalf("unexpected error: %v", err)
	}
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}
}

func TestRewriteAllBranchesInStagingCloneFailsClosedOnRemoteTrackingRef(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	head := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "update-ref", "refs/remotes/origin/master", head)
	staging := filepath.Join(t.TempDir(), "staging")
	_, err := rewriteAllBranchesInStagingClone(src, staging)
	if err == nil || !strings.Contains(err.Error(), "unsupported ref scope") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRewriteBranchInStagingCloneMatchesPythonRewrite(t *testing.T) {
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

	stagingProto := filepath.Join(t.TempDir(), "staging-proto")
	proto, err := rewriteBranchInStagingClone(src, stagingProto, "master")
	if err != nil {
		t.Fatal(err)
	}
	if proto.NewTip == proto.OldTip {
		t.Fatalf("expected rewritten proto tip")
	}

	pyClone := filepath.Join(t.TempDir(), "py-clone")
	runGit(t, filepath.Dir(pyClone), "clone", "--quiet", "--no-hardlinks", "--", src, pyClone)
	python := "python3"
	extraPath := os.Getenv("PATH")
	venvBin, err := filepath.Abs(filepath.Join("..", ".venv", "bin"))
	if err == nil {
		if _, statErr := os.Stat(filepath.Join(venvBin, "python")); statErr == nil {
			python = filepath.Join(venvBin, "python")
			extraPath = venvBin + string(os.PathListSeparator) + extraPath
		}
	}
	srcPath := mustAbs(t, filepath.Join("..", "src"))
	probe := exec.Command(python, "-c", "import ai_repo_sanitize.patterns, ai_repo_sanitize.rewrite")
	probe.Env = append(os.Environ(), "PYTHONPATH="+srcPath)
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("python oracle prerequisite unavailable (%s): %v\n%s", python, err, out)
	}
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		filterRepo := filepath.Join(venvBin, "git-filter-repo")
		if _, statErr := os.Stat(filterRepo); statErr == nil {
			extraPath = venvBin + string(os.PathListSeparator) + os.Getenv("PATH")
		} else {
			t.Skipf("git-filter-repo not found on PATH: %v", err)
		}
	}
	py := exec.Command(python, "-c", "from pathlib import Path; from ai_repo_sanitize.rewrite import rewrite_messages; rewrite_messages(Path(r'"+pyClone+"'))")
	py.Env = append(os.Environ(), "PATH="+extraPath, "PYTHONPATH="+srcPath)
	out, err := py.CombinedOutput()
	if err != nil {
		t.Fatalf("python rewrite failed: %v\n%s", err, out)
	}

	// Source unchanged by either path.
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}

	protoMsgs := reachableMessages(t, stagingProto, "refs/heads/master")
	pyMsgs := reachableMessages(t, pyClone, "refs/heads/master")
	if len(protoMsgs) != 4 || len(pyMsgs) != 4 {
		t.Fatalf("message counts proto=%d py=%d", len(protoMsgs), len(pyMsgs))
	}

	// Expected stripped messages by original commit SHA (Python oracle).
	expected := map[string][]byte{}
	for _, sha := range []string{root, side, mainTip, merge} {
		obj, err := readCommitObject(src, sha)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(python, "-c", "import sys; sys.path.insert(0,'../src'); from ai_repo_sanitize.patterns import strip_attribution; sys.stdout.buffer.write(strip_attribution(bytes.fromhex(sys.argv[1])))", hex.EncodeToString(obj.Message))
		cmd.Env = append(os.Environ(), "PYTHONPATH="+mustAbs(t, filepath.Join("..", "src")))
		want, err := cmd.Output()
		if err != nil {
			t.Fatalf("python oracle: %v", err)
		}
		expected[sha] = want
	}

	// Compare proto against python using stable metadata+message key (parent SHAs differ by design).
	protoByKey := map[string][]byte{}
	for sha, msg := range protoMsgs {
		protoByKey[commitKey(t, stagingProto, sha)] = msg
	}
	pyByKey := map[string][]byte{}
	for sha, msg := range pyMsgs {
		pyByKey[commitKey(t, pyClone, sha)] = msg
	}
	if len(protoByKey) != len(pyByKey) {
		t.Fatalf("key counts proto=%d py=%d\nproto=%v\npy=%v", len(protoByKey), len(pyByKey), keys(protoByKey), keys(pyByKey))
	}
	for k, pmsg := range protoByKey {
		ymsg, ok := pyByKey[k]
		if !ok {
			t.Fatalf("python rewrite missing key %s\nproto=%v\npy=%v", k, keys(protoByKey), keys(pyByKey))
		}
		if !bytes.Equal(pmsg, ymsg) {
			t.Fatalf("message mismatch for key %s\nproto: %q\npython: %q", k, pmsg, ymsg)
		}
		lower := strings.ToLower(string(pmsg))
		if strings.Contains(lower, "co-authored-by: claude") || strings.Contains(lower, "noreply@anthropic.com") {
			t.Fatalf("attribution remained: %q", pmsg)
		}
	}
	_ = expected
	_ = proto
}

func reachableMessages(t *testing.T, dir, ref string) map[string][]byte {
	t.Helper()
	out := strings.Fields(runGit(t, dir, "rev-list", "--reverse", ref))
	msgs := map[string][]byte{}
	for _, sha := range out {
		obj, err := readCommitObject(dir, sha)
		if err != nil {
			t.Fatal(err)
		}
		msgs[sha] = append([]byte(nil), obj.Message...)
	}
	return msgs
}

func commitKey(t *testing.T, dir, sha string) string {
	t.Helper()
	obj, err := readCommitObject(dir, sha)
	if err != nil {
		t.Fatal(err)
	}
	tree := headerLine(obj.Headers, "tree ")
	author := headerLine(obj.Headers, "author ")
	committer := headerLine(obj.Headers, "committer ")
	parents, _ := commitParents(obj.Headers)
	return strings.Join([]string{tree, author, committer, fmt.Sprintf("parents=%d", len(parents)), string(obj.Message)}, "|")
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
