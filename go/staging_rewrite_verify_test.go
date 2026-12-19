package sanitize

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyStagingRewriteResultPasses(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "side")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "checkout", "master")
	runGit(t, src, "commit", "--allow-empty", "-m", "main clean")
	runGit(t, src, "merge", "--no-ff", "-m", "merge clean", "side")

	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyStagingRewriteResult(src, staging, res); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnTamperedTip(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	// Tamper staging ref back to old tip.
	runGit(t, staging, "update-ref", "refs/heads/master", res.OldTip)
	err = verifyStagingRewriteResult(src, staging, res)
	if err == nil || !strings.Contains(err.Error(), "tip mismatch") {
		t.Fatalf("expected tip mismatch error, got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnRemainingAttribution(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	oldTip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	staging := filepath.Join(t.TempDir(), "staging")
	runGit(t, filepath.Dir(staging), "clone", "--quiet", "--no-hardlinks", "--", src, staging)

	// Tampered result claims no change but staging tip still has attribution.
	tampered := StagingRewriteResult{
		Branch:  "master",
		OldTip:  oldTip,
		NewTip:  oldTip,
		Entries: []RewriteMapEntry{{OldSHA: oldTip, NewSHA: oldTip, Changed: false}},
	}
	err := verifyStagingRewriteResult(src, staging, tampered)
	if err == nil || !strings.Contains(err.Error(), "attribution remains") {
		t.Fatalf("expected attribution remains error, got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnSourceTipMismatch(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")

	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	// Move source tip after staging rewrite result was produced.
	runGit(t, src, "commit", "--allow-empty", "-m", "later")
	err = verifyStagingRewriteResult(src, staging, res)
	if err == nil || !strings.Contains(err.Error(), "source branch \"master\" tip mismatch") {
		t.Fatalf("expected source tip mismatch error, got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnManyToOneMetadataMismatch(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	tree := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD^{tree}"))

	make := func(author, msg string) string {
		raw := "tree " + tree + "\n" +
			"parent " + root + "\n" +
			"author " + author + " 1 +0000\n" +
			"committer " + author + " 1 +0000\n" +
			"\n" + msg
		cmd := exec.Command("git", "-C", src, "hash-object", "-w", "-t", "commit", "--stdin")
		cmd.Stdin = strings.NewReader(raw)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	// Two commits with different authors but same message that strips identically.
	a := make("Alice <a@example.com>", "same\n\nCo-authored-by: Claude <noreply@anthropic.com>\n")
	b := make("Bob <b@example.com>", "same\n\nCo-authored-by: Codex <codex@users.noreply.github.com>\n")
	if a == b {
		t.Fatal("fixture must produce distinct original commits")
	}
	runGit(t, src, "update-ref", "refs/heads/a", a)
	runGit(t, src, "update-ref", "refs/heads/b", b)
	// Merge commit (clean) so both are reachable from one tip.
	rawMerge := "tree " + tree + "\n" +
		"parent " + root + "\n" +
		"parent " + a + "\n" +
		"parent " + b + "\n" +
		"author Test <t@example.com> 1 +0000\n" +
		"committer Test <t@example.com> 1 +0000\n" +
		"\nmerge\n"
	cmd := exec.Command("git", "-C", src, "hash-object", "-w", "-t", "commit", "--stdin")
	cmd.Stdin = strings.NewReader(rawMerge)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	merge := strings.TrimSpace(string(out))
	runGit(t, src, "update-ref", "refs/heads/master", merge)

	staging := t.TempDir()
	runGit(t, filepath.Dir(staging), "clone", "--quiet", "--no-hardlinks", "--", src, staging)
	runGit(t, staging, "update-ref", "refs/heads/a", a)
	runGit(t, staging, "update-ref", "refs/heads/b", b)
	runGit(t, staging, "update-ref", "refs/heads/master", merge)

	// Build a tampered result that maps both a and b to a's rewritten object.
	// (Real plan would produce different rewritten SHAs because authors differ.)
	srcA, err := readCommitObject(src, a)
	if err != nil {
		t.Fatal(err)
	}
	rewrittenA, err := buildRewrittenCommitObject(srcA, stripAttribution(srcA.Message))
	if err != nil {
		t.Fatal(err)
	}
	newA, err := writeCommitObjectToStaging(staging, rewrittenA)
	if err != nil {
		t.Fatal(err)
	}
	// Update staging refs to use newA for both a and b and rebuild merge parent.
	srcMerge, err := readCommitObject(src, merge)
	if err != nil {
		t.Fatal(err)
	}
	mergeHeaders := replaceCommitParent(srcMerge.Headers, a, newA)
	mergeHeaders = replaceCommitParent(mergeHeaders, b, newA)
	rewrittenMerge, err := buildRewrittenCommitObject(CommitObject{Headers: mergeHeaders}, srcMerge.Message)
	if err != nil {
		t.Fatal(err)
	}
	newMerge, err := writeCommitObjectToStaging(staging, rewrittenMerge)
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, staging, "update-ref", "refs/heads/a", newA)
	runGit(t, staging, "update-ref", "refs/heads/b", newA)
	runGit(t, staging, "update-ref", "refs/heads/master", newMerge)

	res := StagingRewriteResult{
		Branch: "master",
		OldTip: merge,
		NewTip: newMerge,
		Entries: []RewriteMapEntry{
			{OldSHA: root, NewSHA: root, Changed: false, MessageChanged: false, ParentsChanged: false},
			{OldSHA: a, NewSHA: newA, Changed: true, MessageChanged: true, ParentsChanged: false},
			{OldSHA: b, NewSHA: newA, Changed: true, MessageChanged: true, ParentsChanged: false}, // malicious many-to-one
			{OldSHA: merge, NewSHA: newMerge, Changed: true, MessageChanged: false, ParentsChanged: true},
		},
	}
	err = verifyStagingRewriteResult(src, staging, res)
	if err == nil || !strings.Contains(err.Error(), "headers mismatch") {
		t.Fatalf("expected headers mismatch (lost metadata), got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnMissingSourceMapEntry(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	// Drop one entry so a source commit is unmapped.
	tampered := res
	tampered.Entries = tampered.Entries[:len(res.Entries)-1]
	err = verifyStagingRewriteResult(src, staging, tampered)
	if err == nil || !strings.Contains(err.Error(), "missing from rewrite map") {
		t.Fatalf("expected missing-map error, got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnConflictingMapEntry(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	tampered := res
	tampered.Entries = append([]RewriteMapEntry{}, res.Entries...)
	tampered.Entries = append(tampered.Entries, RewriteMapEntry{OldSHA: res.OldTip, NewSHA: "deadbeef", Changed: true})
	err = verifyStagingRewriteResult(src, staging, tampered)
	if err == nil || !strings.Contains(err.Error(), "conflicting rewrite map entry") {
		t.Fatalf("expected conflict error, got: %v", err)
	}
}

func TestVerifyStagingRewriteResultFailsOnUnreachableMappedCommit(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "commit", "--allow-empty", "-m", "side\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	staging := filepath.Join(t.TempDir(), "staging")
	res, err := rewriteBranchInStagingClone(src, staging, "master")
	if err != nil {
		t.Fatal(err)
	}
	// Tamper staging tip to old tip while keeping new mapping result.
	runGit(t, staging, "update-ref", "refs/heads/master", res.OldTip)
	tampered := res
	tampered.NewTip = res.OldTip
	err = verifyStagingRewriteResult(src, staging, tampered)
	if err == nil || !strings.Contains(err.Error(), "tip mismatch") && !strings.Contains(err.Error(), "not reachable") && !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected fail-closed mismatch, got: %v", err)
	}
}
