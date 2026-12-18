package sanitize

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func engineFixture(t *testing.T) (string, map[string]refInfo, string) {
	t.Helper()
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "tag", "root-tag")
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "v1")
	runGit(t, src, "branch", "side")
	refs, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	head, err := engineHeadRef(src)
	if err != nil {
		t.Fatal(err)
	}
	return src, refs, head
}

func TestApplyBranchAndLightweightTagRewriteToSourceRejectsDetachedHead(t *testing.T) {
	src, _, _ := engineFixture(t)
	runGit(t, src, "checkout", "-q", "--detach")
	staging := filepath.Join(t.TempDir(), "staging")
	_, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil || !strings.Contains(err.Error(), "cannot determine attached HEAD") {
		t.Fatalf("expected detached HEAD refusal, got %v", err)
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceRejectsUnbornHead(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	staging := filepath.Join(t.TempDir(), "staging")
	_, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil {
		t.Fatal("expected unborn HEAD/refusal")
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceRejectsHeadSwitch(t *testing.T) {
	src, before, _ := engineFixture(t)
	staging := filepath.Join(t.TempDir(), "staging")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "switched")
	// Switch HEAD during planning (rev-list) so ref fingerprint stays same but HEAD changes.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nfor a in \"$@\"; do if [ \"$a\" = \"rev-list\" ] && [ ! -f %s ]; then : > %s; %s \"$@\"; %s -C %s symbolic-ref HEAD refs/heads/side; exit 0; fi; done\nexec %s \"$@\"\n", strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit), strconv.Quote(realGit), strconv.Quote(src), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil || !strings.Contains(err.Error(), "HEAD changed") {
		t.Fatalf("expected HEAD drift refusal, got %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil || !sameRefFingerprint(before, after) {
		t.Fatalf("refs changed: %v", err)
	}
	headOut, err := exec.Command(realGit, "-C", src, "symbolic-ref", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(headOut)) != "refs/heads/side" {
		t.Fatalf("HEAD=%q", string(headOut))
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceRejectsDirtyDuringTransfer(t *testing.T) {
	src, before, _ := engineFixture(t)
	staging := filepath.Join(t.TempDir(), "staging")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "dirtied")
	// Trigger only when writing objects into SOURCE (transfer phase), not staging.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nhash=0; target=\nprev=\nfor a in \"$@\"; do if [ \"$a\" = \"hash-object\" ]; then hash=1; fi; if [ \"$prev\" = \"-C\" ]; then target=\"$a\"; fi; prev=\"$a\"; done\nif [ \"$hash\" = 1 ] && [ \"$target\" = %s ] && [ ! -f %s ]; then : > %s; echo dirty > %s/dirty-from-transfer.txt; fi\nexec %s \"$@\"\n", strconv.Quote(src), strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(src), strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil || !strings.Contains(err.Error(), "worktree changed before ref transaction") {
		t.Fatalf("expected worktree-during-transfer refusal, got %v", err)
	}
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	if !sameRefFingerprint(before, after) {
		t.Fatalf("refs changed: before=%v after=%v", before, after)
	}
	if _, err := os.Stat(filepath.Join(src, "dirty-from-transfer.txt")); err != nil {
		t.Fatalf("expected injected dirty file: %v", err)
	}
	got := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/heads/master"))
	if got != before["refs/heads/master"].oid {
		t.Fatalf("master moved: got %s want %s", got, before["refs/heads/master"].oid)
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceRewritesTagOnlyAncestry(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "temp")
	runGit(t, src, "commit", "--allow-empty", "-m", "tag-only-1\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	tagOnly1 := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "commit", "--allow-empty", "-m", "tag-only-2\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	tagOnly2 := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "v-tag-only")
	runGit(t, src, "checkout", "-q", "master")
	runGit(t, src, "branch", "-D", "temp")
	// Two commits are reachable only from the tag, not from master.
	staging := filepath.Join(t.TempDir(), "staging")
	res, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tags) != 1 || res.Tags[0].Tag != "refs/tags/v-tag-only" {
		t.Fatalf("tags=%v", res.Tags)
	}
	if res.Tags[0].OldOID != tagOnly2 {
		t.Fatalf("old oid=%s want %s", res.Tags[0].OldOID, tagOnly2)
	}
	if res.Tags[0].NewOID == res.Tags[0].OldOID {
		t.Fatalf("expected rewritten tag target")
	}
	// rewritten tag target and its tag-only ancestor must have attribution stripped
	msg := runGit(t, src, "log", "-1", "--format=%B", "refs/tags/v-tag-only")
	if strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("attribution remained in tag-only tip: %q", msg)
	}
	parentMsg := runGit(t, src, "log", "-1", "--format=%B", "refs/tags/v-tag-only^")
	if strings.Contains(parentMsg, "Co-authored-by:") {
		t.Fatalf("attribution remained in tag-only ancestor: %q", parentMsg)
	}
	// ensure both commits were actually rewritten (not the original SHAs)
	tip := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/tags/v-tag-only^{commit}"))
	parent := strings.TrimSpace(runGit(t, src, "rev-parse", "refs/tags/v-tag-only^{commit}^"))
	if tip == tagOnly2 || parent == tagOnly1 {
		t.Fatalf("expected rewritten tag-only commits, got tip=%s oldTip=%s parent=%s oldParent=%s", tip, tagOnly2, parent, tagOnly1)
	}
}

func TestVerifyBranchAndTagRewriteGraphRejectsTamperedTagOnlyHeader(t *testing.T) {
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "test@example.invalid")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	runGit(t, src, "checkout", "-b", "temp")
	runGit(t, src, "commit", "--allow-empty", "-m", "tag-only-1\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	tagOnly1Old := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "commit", "--allow-empty", "-m", "tag-only-2\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	tagOnly2Old := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "v-tag-only")
	runGit(t, src, "checkout", "-q", "master")
	runGit(t, src, "branch", "-D", "temp")

	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	sourceMaster := before["refs/heads/master"].oid
	scope := classifyRefScope(before)
	staging := filepath.Join(t.TempDir(), "staging")
	branches, tags, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Locate rewritten tag-only commits (older ancestor and tip).
	var tagOnly1New, tagOnly2New string
	for _, br := range branches {
		for _, e := range br.Entries {
			if e.OldSHA == tagOnly1Old {
				tagOnly1New = e.NewSHA
			}
			if e.OldSHA == tagOnly2Old {
				tagOnly2New = e.NewSHA
			}
		}
	}
	if tagOnly1New == "" || tagOnly2New == "" || tagOnly1New == tagOnly1Old || tagOnly2New == tagOnly2Old {
		t.Fatalf("expected rewritten tag-only commits: old1=%s new1=%s old2=%s new2=%s", tagOnly1Old, tagOnly1New, tagOnly2Old, tagOnly2New)
	}
	// Tamper the OLDER tag-only commit's header in staging, then rebuild descendant to keep map consistent.
	obj1, err := readCommitObject(staging, tagOnly1New)
	if err != nil {
		t.Fatal(err)
	}
	tamperedHeaders := bytes.Replace(obj1.Headers, []byte("committer Test <"), []byte("committer Test Tampered <"), 1)
	if bytes.Equal(tamperedHeaders, obj1.Headers) {
		t.Fatal("did not tamper header")
	}
	tampered1 := append(append([]byte{}, tamperedHeaders...), []byte("\n\n")...)
	tampered1 = append(tampered1, obj1.Message...)
	cmd := exec.Command("git", "--no-replace-objects", "-C", staging, "hash-object", "-w", "-t", "commit", "--stdin")
	cmd.Stdin = bytes.NewReader(tampered1)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("hash-object tampered ancestor: %v", err)
	}
	tampered1SHA := strings.TrimSpace(string(out))

	obj2, err := readCommitObject(staging, tagOnly2New)
	if err != nil {
		t.Fatal(err)
	}
	rewritten2Headers := bytes.Replace(obj2.Headers, []byte("parent "+tagOnly1New), []byte("parent "+tampered1SHA), 1)
	if bytes.Equal(rewritten2Headers, obj2.Headers) {
		t.Fatalf("did not reparent descendant")
	}
	rewritten2 := append(append([]byte{}, rewritten2Headers...), []byte("\n\n")...)
	rewritten2 = append(rewritten2, obj2.Message...)
	cmd = exec.Command("git", "--no-replace-objects", "-C", staging, "hash-object", "-w", "-t", "commit", "--stdin")
	cmd.Stdin = bytes.NewReader(rewritten2)
	out, err = cmd.Output()
	if err != nil {
		t.Fatalf("hash-object rewritten descendant: %v", err)
	}
	tampered2SHA := strings.TrimSpace(string(out))

	if err := updateStagingRef(staging, "refs/tags/v-tag-only", tampered2SHA, tagOnly2New); err != nil {
		t.Fatal(err)
	}
	// Keep mapping consistent: old tag-only commits -> tampered rewritten commits.
	for i := range tags {
		if tags[i].Tag == "refs/tags/v-tag-only" {
			tags[i].NewOID = tampered2SHA
		}
	}
	for bi := range branches {
		for ei := range branches[bi].Entries {
			e := &branches[bi].Entries[ei]
			if e.OldSHA == tagOnly1Old {
				e.NewSHA = tampered1SHA
				e.Changed = true
			}
			if e.OldSHA == tagOnly2Old {
				e.NewSHA = tampered2SHA
				e.Changed = true
			}
		}
	}
	_, err = verifyBranchAndTagRewriteGraph(src, staging, before, scope, branches, tags)
	if err == nil || !strings.Contains(err.Error(), "headers mismatch") {
		t.Fatalf("expected header mismatch rejection for tampered older tag-only ancestor, got %v", err)
	}
	// Source refs must remain unchanged (verifier only; no apply).
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	if after["refs/heads/master"].oid != sourceMaster || after["refs/tags/v-tag-only"].oid != tagOnly2Old {
		t.Fatalf("source refs changed: before=%v after=%v", before, after)
	}
}

func TestApplyBranchAndLightweightTagRewriteToSourceReportsPostVerifyUncertainty(t *testing.T) {
	src, before, _ := engineFixture(t)
	staging := filepath.Join(t.TempDir(), "staging")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "did-update")
	marker2 := filepath.Join(bin, "did-inject")
	// After successful ref transaction, inject a new ref before post-verify reads refs.
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nupdate=0; stdin=0; fe=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; [ \"$a\" != for-each-ref ] || fe=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ] && [ ! -f %s ]; then : > %s; %s \"$@\"; rc=$?; exit $rc; fi\nif [ \"$fe\" = 1 ] && [ -f %s ] && [ ! -f %s ]; then : > %s; %s -C %s update-ref refs/heads/injected-race HEAD; fi\nexec %s \"$@\"\n",
		strconv.Quote(marker), strconv.Quote(marker), strconv.Quote(realGit),
		strconv.Quote(marker), strconv.Quote(marker2), strconv.Quote(marker2), strconv.Quote(realGit), strconv.Quote(src),
		strconv.Quote(realGit))
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil || !strings.Contains(err.Error(), "refs may have changed") {
		t.Fatalf("expected post-verify uncertainty, got %v", err)
	}
	// Original refs should have been rewritten by the transaction (engine applied).
	// The injected ref means state is uncertain/new ref exists.
	after, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	// injected ref exists
	if _, ok := after["refs/heads/injected-race"]; !ok {
		t.Fatalf("expected injected ref to exist")
	}
	// master was rewritten (transaction committed) - verify it differs from before
	if after["refs/heads/master"].oid == before["refs/heads/master"].oid {
		t.Fatalf("expected master to be rewritten before uncertainty")
	}
}
