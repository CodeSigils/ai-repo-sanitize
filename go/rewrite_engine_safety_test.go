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
	runGit(t, src, "commit", "--allow-empty", "-m", "tag-only\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	tagOnly := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "v-tag-only")
	runGit(t, src, "checkout", "-q", "master")
	runGit(t, src, "branch", "-D", "temp")
	// tag-only commit is reachable only from tag, not from master.
	staging := filepath.Join(t.TempDir(), "staging")
	res, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tags) != 1 || res.Tags[0].Tag != "refs/tags/v-tag-only" {
		t.Fatalf("tags=%v", res.Tags)
	}
	if res.Tags[0].OldOID != tagOnly {
		t.Fatalf("old oid=%s want %s", res.Tags[0].OldOID, tagOnly)
	}
	if res.Tags[0].NewOID == res.Tags[0].OldOID {
		t.Fatalf("expected rewritten tag target")
	}
	// rewritten tag target must have attribution stripped
	msg := runGit(t, src, "log", "-1", "--format=%B", "refs/tags/v-tag-only")
	if strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("attribution remained in tag-only commit: %q", msg)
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
	runGit(t, src, "commit", "--allow-empty", "-m", "tag-only\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "v-tag-only")
	runGit(t, src, "checkout", "-q", "master")
	runGit(t, src, "branch", "-D", "temp")

	before, err := refFingerprint(src)
	if err != nil {
		t.Fatal(err)
	}
	scope := classifyRefScope(before)
	staging := filepath.Join(t.TempDir(), "staging")
	branches, tags, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	// Tamper the rewritten tag-only commit's header in staging (keep message/parents same).
	tagIdx := -1
	for i, tr := range tags {
		if tr.Tag == "refs/tags/v-tag-only" {
			tagIdx = i
			break
		}
	}
	if tagIdx < 0 {
		t.Fatalf("missing tag result: %+v", tags)
	}
	tagRes := tags[tagIdx]
	if tagRes.NewOID == "" || tagRes.NewOID == tagRes.OldOID {
		t.Fatalf("expected rewritten tag target: %+v", tagRes)
	}
	obj, err := readCommitObject(staging, tagRes.NewOID)
	if err != nil {
		t.Fatal(err)
	}
	tamperedHeaders := bytes.Replace(obj.Headers, []byte("committer Test <"), []byte("committer Test Tampered <"), 1)
	if bytes.Equal(tamperedHeaders, obj.Headers) {
		t.Fatal("did not tamper header")
	}
	content := append(append([]byte{}, tamperedHeaders...), []byte("\n\n")...)
	content = append(content, obj.Message...)
	cmd := exec.Command("git", "--no-replace-objects", "-C", staging, "hash-object", "-w", "-t", "commit", "--stdin")
	cmd.Stdin = bytes.NewReader(content)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("hash-object tampered: %v", err)
	}
	tamperedSHA := strings.TrimSpace(string(out))
	if err := updateStagingRef(staging, "refs/tags/v-tag-only", tamperedSHA, tagRes.NewOID); err != nil {
		t.Fatal(err)
	}
	// Keep mapping consistent so verifier reaches full-header comparison.
	tags[tagIdx].NewOID = tamperedSHA
	for bi := range branches {
		for ei := range branches[bi].Entries {
			e := &branches[bi].Entries[ei]
			if e.OldSHA == tagRes.OldOID {
				e.NewSHA = tamperedSHA
				e.Changed = true
			}
		}
	}
	_, err = verifyBranchAndTagRewriteGraph(src, staging, before, scope, branches, tags)
	if err == nil || !strings.Contains(err.Error(), "headers mismatch") {
		t.Fatalf("expected header mismatch rejection, got %v", err)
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
