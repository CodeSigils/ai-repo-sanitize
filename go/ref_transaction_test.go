package sanitize

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func transactionFixture(t *testing.T) (string, string, string, string) {
	t.Helper()
	root := t.TempDir()
	runGit(t, root, "init", "-q", "--initial-branch=main", "work")
	work := filepath.Join(root, "work")
	runGit(t, work, "config", "user.name", "Fixture")
	runGit(t, work, "config", "user.email", "fixture@example.invalid")
	runGit(t, work, "commit", "--allow-empty", "-qm", "base")
	base := runGit(t, work, "rev-parse", "HEAD")
	tree := runGit(t, work, "rev-parse", "HEAD^{tree}")
	next := runGit(t, work, "commit-tree", tree, "-p", base, "-m", "next")
	other := runGit(t, work, "commit-tree", tree, "-p", base, "-m", "other")
	runGit(t, work, "branch", "side", base)
	return work, base, next, other
}

func TestRefTransactionRejectsStaleExpectedValueAsAUnit(t *testing.T) {
	work, base, next, other := transactionFixture(t)
	runGit(t, work, "update-ref", "refs/heads/side", other, base)
	commands := fmt.Sprintf("start\nupdate refs/heads/main %s %s\nupdate refs/heads/side %s %s\nprepare\ncommit\n", next, base, next, base)
	cmd := exec.Command("git", "-C", work, "update-ref", "--stdin")
	cmd.Stdin = strings.NewReader(commands)
	if output, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected transaction refusal: %s", output)
	}
	if got := runGit(t, work, "rev-parse", "refs/heads/main"); got != base {
		t.Fatal("main changed despite failed transaction")
	}
	if got := runGit(t, work, "rev-parse", "refs/heads/side"); got != other {
		t.Fatal("concurrent side ref was overwritten")
	}
}

func TestPreparedRefTransactionDoesNotLockNewNames(t *testing.T) {
	work, base, next, other := transactionFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", work, "update-ref", "--stdin")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if _, err := fmt.Fprintf(in, "start\nupdate refs/heads/main %s %s\nprepare\n", next, base); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(out)
	for _, want := range []string{"start: ok\n", "prepare: ok\n"} {
		line, err := reader.ReadString('\n')
		if err != nil || line != want {
			t.Fatalf("got %q, want %q; err=%v stderr=%s", line, want, err, stderr.String())
		}
	}
	runGit(t, work, "update-ref", "refs/heads/new-while-prepared", other)
	if _, err := fmt.Fprint(in, "commit\n"); err != nil {
		t.Fatal(err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	line, err := reader.ReadString('\n')
	if err != nil || line != "commit: ok\n" {
		t.Fatalf("commit response=%q err=%v", line, err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("transaction: %v: %s", err, stderr.String())
	}
	if got := runGit(t, work, "rev-parse", "refs/heads/main"); got != next {
		t.Fatal("transaction did not update main")
	}
	if got := runGit(t, work, "rev-parse", "refs/heads/new-while-prepared"); got != other {
		t.Fatal("new ref was not preserved")
	}
}
