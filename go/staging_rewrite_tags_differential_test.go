package sanitize

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteBranchesAndLightweightCommitTagsMatchesPythonRewrite(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "root-tag", root)
	runGit(t, src, "commit", "--allow-empty", "-m", "feat\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	tip := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "v1", tip)
	beforeRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")

	staging := filepath.Join(t.TempDir(), "staging-go")
	branches, tags, err := rewriteBranchesAndLightweightCommitTagsInStagingClone(src, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(branches) != 1 || len(tags) != 2 {
		t.Fatalf("unexpected results branches=%d tags=%d", len(branches), len(tags))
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

	// Source unchanged.
	afterRefs := runGit(t, src, "for-each-ref", "--format=%(refname) %(objectname)")
	if afterRefs != beforeRefs {
		t.Fatalf("source refs changed\nbefore: %q\nafter: %q", beforeRefs, afterRefs)
	}

	// Compare branch reachable messages by stable key.
	protoMsgs := reachableMessages(t, staging, "refs/heads/master")
	pyMsgs := reachableMessages(t, pyClone, "refs/heads/master")
	protoByKey := map[string][]byte{}
	for sha, msg := range protoMsgs {
		protoByKey[commitKey(t, staging, sha)] = msg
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
			t.Fatalf("python rewrite missing key %s", k)
		}
		if !bytes.Equal(pmsg, ymsg) {
			t.Fatalf("message mismatch for key %s\nproto: %q\npython: %q", k, pmsg, ymsg)
		}
		lower := strings.ToLower(string(pmsg))
		if strings.Contains(lower, "co-authored-by: claude") || strings.Contains(lower, "noreply@anthropic.com") {
			t.Fatalf("attribution remained: %q", pmsg)
		}
	}

	// Compare tag targets: both should point to commits with identical message/metadata.
	for _, tag := range []string{"root-tag", "v1"} {
		goTag := strings.TrimSpace(runGit(t, staging, "rev-parse", "refs/tags/"+tag+"^{commit}"))
		pyTag := strings.TrimSpace(runGit(t, pyClone, "rev-parse", "refs/tags/"+tag+"^{commit}"))
		goObj, err := readCommitObject(staging, goTag)
		if err != nil {
			t.Fatal(err)
		}
		pyObj, err := readCommitObject(pyClone, pyTag)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(goObj.Message, pyObj.Message) {
			t.Fatalf("tag %s message mismatch\nproto: %q\npython: %q", tag, goObj.Message, pyObj.Message)
		}
		if !bytes.Equal(goObj.Headers, pyObj.Headers) {
			t.Fatalf("tag %s header mismatch\nproto: %q\npython: %q", tag, goObj.Headers, pyObj.Headers)
		}
	}
}
