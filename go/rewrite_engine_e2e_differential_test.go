package sanitize

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestApplyBranchAndTagRewriteDifferentialWithPythonOracle_E2E(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")

	// Root commit (attribution stripped by rewrite).
	if err := os.WriteFile(filepath.Join(src, "root.txt"), []byte("root\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "root.txt")
	runGit(t, src, "commit", "-q", "-m", "root\n\nCo-authored-by: Codex <codex@example.com>")
	root := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))
	runGit(t, src, "tag", "root-tag")

	// Main-line commit.
	if err := os.WriteFile(filepath.Join(src, "main.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "main.txt")
	runGit(t, src, "commit", "-q", "-m", "main work")
	_ = strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	// Feature branch from root (multiple branches).
	runGit(t, src, "checkout", "-q", "-b", "feature", root)
	if err := os.WriteFile(filepath.Join(src, "feat.txt"), []byte("feat\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "add", "feat.txt")
	runGit(t, src, "commit", "-q", "-m", "feature work\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "tag", "feature-tag")

	// Merge feature into master (merge commit with two parents).
	runGit(t, src, "checkout", "-q", "master")
	runGit(t, src, "merge", "--no-ff", "-q", "-m", "merge feature\n\nCo-authored-by: Codex <codex@example.com>", "feature")

	// Tag-only ancestry: commits reachable only from a lightweight tag.
	runGit(t, src, "checkout", "-q", "-b", "temp", root)
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "tag-only-1\n\nCo-authored-by: Claude <noreply@anthropic.com>")
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "tag-only-2")
	runGit(t, src, "tag", "v-tag-only")
	runGit(t, src, "checkout", "-q", "master")
	runGit(t, src, "branch", "-D", "temp")

	beforeRefs := mustRefFingerprint(t, src)

	// Python oracle runs on an equivalent clone (before engine mutates source).
	pyClone := filepath.Join(t.TempDir(), "py-clone")
	runGit(t, filepath.Dir(pyClone), "clone", "--quiet", "--no-hardlinks", "--", src, pyClone)
	// Make clone branch scope match source (clone creates only default branch locally).
	// keep local feature branch
	runGit(t, pyClone, "branch", "feature", "origin/feature")
	runGit(t, pyClone, "remote", "remove", "origin")
	runGit(t, pyClone, "checkout", "-q", "master")
	python, pythonEnv, ok := pythonOracleEnv(t)
	if !ok {
		t.Skip("python oracle prerequisite unavailable")
	}
	py := exec.Command(python, "-c", "from pathlib import Path; from ai_repo_sanitize.rewrite import rewrite_messages; rewrite_messages(Path(r'"+pyClone+"'))")
	py.Env = pythonEnv
	out, err := py.CombinedOutput()
	if err != nil {
		t.Fatalf("python rewrite failed: %v\n%s", err, out)
	}

	// Full engine apply (composed path) on source.
	staging := filepath.Join(t.TempDir(), "staging")
	res, err := applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err != nil {
		t.Fatalf("engine apply: %v", err)
	}
	if len(res.Branches) != 2 {
		t.Fatalf("expected 2 branch results, got %d: %+v", len(res.Branches), res.Branches)
	}
	if len(res.Tags) != 3 {
		t.Fatalf("expected 3 tag results, got %d: %+v", len(res.Tags), res.Tags)
	}

	// Source must now match oracle on reachable graphs, ordered parents,
	// trees, messages, headers, and tag targets.
	assertSameTagTargets(t, src, pyClone, []string{"refs/tags/root-tag", "refs/tags/feature-tag", "refs/tags/v-tag-only"})
	assertSameReachableGraph(t, src, pyClone, []string{"refs/heads/master", "refs/heads/feature", "refs/tags/root-tag", "refs/tags/feature-tag", "refs/tags/v-tag-only"})

	// Sanity: engine actually rewrote attribution-bearing commits.
	for _, ref := range []string{"refs/heads/master", "refs/heads/feature", "refs/tags/v-tag-only"} {
		for sha, obj := range reachableCommitObjects(t, src, ref) {
			lower := strings.ToLower(string(obj.Message))
			if strings.Contains(lower, "co-authored-by: codex") || strings.Contains(lower, "co-authored-by: claude") || strings.Contains(lower, "noreply@anthropic.com") {
				t.Fatalf("attribution remained in %s (%s): %q", ref, sha, obj.Message)
			}
		}
	}

	// Source refs were only the expected ones (no extras).
	afterRefs := mustRefFingerprint(t, src)
	if len(afterRefs) != len(beforeRefs) {
		t.Fatalf("ref count changed: before=%d after=%d", len(beforeRefs), len(afterRefs))
	}
	for name := range beforeRefs {
		if _, ok := afterRefs[name]; !ok {
			t.Fatalf("missing ref %s after apply", name)
		}
	}
}

func TestApplyBranchAndTagRewriteObjectTransferFailureLeavesRefsUnchanged(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "root\n\nCo-authored-by: Codex <codex@example.com>")
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "tip")
	runGit(t, src, "tag", "v1")

	before := mustRefFingerprint(t, src)
	staging := filepath.Join(t.TempDir(), "staging")

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// Fail when hash-object is used to write transferred objects into source.
	// This is object-transfer mutation, not ref mutation; refs must remain unchanged.
	script := "#!/bin/sh\nset -eu\ncdir=\"\"; prev=\"\"\nfor a in \"$@\"; do\n  if [ \"$prev\" = \"-C\" ]; then cdir=\"$a\"; fi\n  if [ \"$a\" = \"hash-object\" ] && [ \"$cdir\" = " + strconv.Quote(src) + " ]; then\n    echo 'injected object transfer failure' >&2\n    exit 1\n  fi\n  prev=\"$a\"\ndone\nexec " + strconv.Quote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil {
		t.Fatal("expected object transfer failure")
	}
	msg := err.Error()
	if !strings.Contains(msg, "transfer objects to source") {
		t.Fatalf("expected transfer recovery context, got: %v", err)
	}
	// Mutation boundary: object transfer failed before ref transaction; refs unchanged.

	after := mustRefFingerprint(t, src)
	if !sameRefFingerprint(before, after) {
		t.Fatalf("refs changed despite object-transfer failure (mutation should not have begun)\nbefore=%v\nafter=%v", before, after)
	}
}

func TestApplyBranchAndTagRewriteRefTransactionFailureReportsRecovery(t *testing.T) {
	if err := requireIsolatedStagingEnvironment(); err != nil {
		t.Fatalf("isolated staging environment required: %v", err)
	}

	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "config", "tag.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "root\n\nCo-authored-by: Codex <codex@example.com>")
	runGit(t, src, "commit", "--allow-empty", "-q", "-m", "tip")
	runGit(t, src, "tag", "v1")

	before := mustRefFingerprint(t, src)
	staging := filepath.Join(t.TempDir(), "staging")

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// Fail the atomic update-ref transaction. Outcome is uncertain by contract.
	script := "#!/bin/sh\nset -eu\nupdate=0; stdin=0\nfor a in \"$@\"; do [ \"$a\" != update-ref ] || update=1; [ \"$a\" != --stdin ] || stdin=1; done\nif [ \"$update\" = 1 ] && [ \"$stdin\" = 1 ]; then echo 'injected ref transaction failure' >&2; exit 1; fi\nexec " + strconv.Quote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	_, err = applyBranchAndLightweightTagRewriteToSource(src, staging)
	if err == nil {
		t.Fatal("expected ref transaction failure")
	}
	msg := err.Error()
	for _, want := range []string{"refs may have changed", "verify before retry", "refs/heads/master", "injected ref transaction failure"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("expected recovery info %q in error, got: %v", want, err)
		}
	}

	// This injection fails before git update-ref runs, so refs remain unchanged.
	// The error still reports uncertainty (the engine's contract) which is safe.
	after := mustRefFingerprint(t, src)
	if !sameRefFingerprint(before, after) {
		t.Fatalf("refs changed under pre-transaction failure injection\nbefore=%v\nafter=%v", before, after)
	}
}

func pythonOracleEnv(t *testing.T) (string, []string, bool) {
	t.Helper()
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
		t.Logf("python oracle prerequisite unavailable (%s): %v\n%s", python, err, out)
		return "", nil, false
	}
	if _, err := exec.LookPath("git-filter-repo"); err != nil {
		filterRepo := filepath.Join(venvBin, "git-filter-repo")
		if _, statErr := os.Stat(filterRepo); statErr == nil {
			extraPath = venvBin + string(os.PathListSeparator) + os.Getenv("PATH")
		} else {
			t.Logf("git-filter-repo not found on PATH: %v", err)
			return "", nil, false
		}
	}
	env := append(os.Environ(), "PATH="+extraPath, "PYTHONPATH="+srcPath)
	return python, env, true
}

func mustRefFingerprint(t *testing.T, dir string) map[string]refInfo {
	t.Helper()
	refs, err := refFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	return refs
}

func assertSameRefNames(t *testing.T, goDir, pyDir string) {
	t.Helper()
	goRefs := mustRefFingerprint(t, goDir)
	pyRefs := mustRefFingerprint(t, pyDir)
	goNames := sortedRefNames(goRefs)
	pyNames := sortedRefNames(pyRefs)
	if strings.Join(goNames, "\n") != strings.Join(pyNames, "\n") {
		t.Fatalf("ref name mismatch\nengine:\n%s\npython:\n%s", strings.Join(goNames, "\n"), strings.Join(pyNames, "\n"))
	}
}

func sortedRefNames(refs map[string]refInfo) []string {
	out := make([]string, 0, len(refs))
	for name := range refs {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func assertSameTagTargets(t *testing.T, goDir, pyDir string, tags []string) {
	t.Helper()
	for _, tag := range tags {
		goObj, goSHA := commitObjectForRef(t, goDir, tag)
		pyObj, pySHA := commitObjectForRef(t, pyDir, tag)
		if !bytes.Equal(goObj.Message, pyObj.Message) {
			t.Fatalf("tag %s message mismatch\nengine (%s): %q\npython (%s): %q", tag, goSHA, goObj.Message, pySHA, pyObj.Message)
		}
		if !bytes.Equal(goObj.Headers, pyObj.Headers) {
			t.Fatalf("tag %s headers mismatch\nengine (%s): %q\npython (%s): %q", tag, goSHA, goObj.Headers, pySHA, pyObj.Headers)
		}
		goTree := headerLine(goObj.Headers, "tree ")
		pyTree := headerLine(pyObj.Headers, "tree ")
		if goTree != pyTree {
			t.Fatalf("tag %s tree mismatch: engine=%s python=%s", tag, goTree, pyTree)
		}
	}
}

func commitObjectForRef(t *testing.T, dir, ref string) (CommitObject, string) {
	t.Helper()
	sha := strings.TrimSpace(runGit(t, dir, "--no-replace-objects", "rev-parse", "--verify", ref+"^{commit}"))
	obj, err := readCommitObject(dir, sha)
	if err != nil {
		t.Fatalf("read %s %s: %v", dir, ref, err)
	}
	return obj, sha
}

func assertSameReachableGraph(t *testing.T, goDir, pyDir string, refs []string) {
	t.Helper()
	goGraph := mustReachableGraph(t, goDir, refs)
	pyGraph := mustReachableGraph(t, pyDir, refs)

	goKeys := make([]string, 0, len(goGraph))
	for k := range goGraph {
		goKeys = append(goKeys, k)
	}
	sort.Strings(goKeys)
	pyKeys := make([]string, 0, len(pyGraph))
	for k := range pyGraph {
		pyKeys = append(pyKeys, k)
	}
	sort.Strings(pyKeys)

	if len(goKeys) != len(pyKeys) {
		t.Fatalf("reachable commit count mismatch: engine=%d python=%d\nengine=%v\npython=%v", len(goKeys), len(pyKeys), goKeys, pyKeys)
	}
	for _, k := range pyKeys {
		g, ok := goGraph[k]
		if !ok {
			t.Fatalf("engine missing reachable commit key %s", k)
		}
		p := pyGraph[k]
		if g.Tree != p.Tree {
			t.Fatalf("tree mismatch for %s: engine=%s python=%s", k, g.Tree, p.Tree)
		}
		if !bytes.Equal(g.Message, p.Message) {
			t.Fatalf("message mismatch for %s\nengine: %q\npython: %q", k, g.Message, p.Message)
		}
		if !bytes.Equal(g.Headers, p.Headers) {
			t.Fatalf("headers mismatch for %s\nengine: %q\npython: %q", k, g.Headers, p.Headers)
		}
		if strings.Join(g.Parents, ",") != strings.Join(p.Parents, ",") {
			t.Fatalf("ordered parents mismatch for %s: engine=%v python=%v", k, g.Parents, p.Parents)
		}
	}
	for _, k := range goKeys {
		if _, ok := pyGraph[k]; !ok {
			t.Fatalf("python missing reachable commit key %s", k)
		}
	}

	// Strong equivalence: identical commit object SHAs mean identical content.
	goSHAs := mustReachableSHAs(t, goDir, refs)
	pySHAs := mustReachableSHAs(t, pyDir, refs)
	if strings.Join(goSHAs, ",") != strings.Join(pySHAs, ",") {
		t.Fatalf("reachable SHA set mismatch\nengine: %v\npython: %v", goSHAs, pySHAs)
	}
}

type graphCommit struct {
	Tree    string
	Parents []string
	Headers []byte
	Message []byte
}

func mustReachableGraph(t *testing.T, dir string, refs []string) map[string]graphCommit {
	t.Helper()
	shas := mustReachableSHAs(t, dir, refs)
	out := map[string]graphCommit{}
	for _, sha := range shas {
		obj, err := readCommitObject(dir, sha)
		if err != nil {
			t.Fatal(err)
		}
		parents, err := commitParents(obj.Headers)
		if err != nil {
			t.Fatal(err)
		}
		out[sha] = graphCommit{
			Tree:    headerLine(obj.Headers, "tree "),
			Parents: append([]string{}, parents...),
			Headers: append([]byte{}, obj.Headers...),
			Message: append([]byte{}, obj.Message...),
		}
	}
	return out
}

func mustReachableSHAs(t *testing.T, dir string, refs []string) []string {
	t.Helper()
	args := append([]string{"--no-replace-objects", "rev-list", "--topo-order", "--reverse"}, refs...)
	out := strings.TrimSpace(runGit(t, dir, args...))
	if out == "" {
		return nil
	}
	lines := strings.Split(out, "\n")
	shas := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			shas = append(shas, line)
		}
	}
	sort.Strings(shas)
	return shas
}

func reachableCommitObjects(t *testing.T, dir, ref string) map[string]CommitObject {
	t.Helper()
	args := []string{"--no-replace-objects", "rev-list", ref}
	out := strings.TrimSpace(runGit(t, dir, args...))
	res := map[string]CommitObject{}
	if out == "" {
		return res
	}
	for _, line := range strings.Split(out, "\n") {
		sha := strings.TrimSpace(line)
		if sha == "" {
			continue
		}
		obj, err := readCommitObject(dir, sha)
		if err != nil {
			t.Fatal(err)
		}
		res[sha] = obj
	}
	return res
}
