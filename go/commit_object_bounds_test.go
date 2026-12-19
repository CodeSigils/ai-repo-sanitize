package sanitize

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestReadCommitObjectStopsReadingOversizedOutput(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "completed")
	script := "#!/bin/sh\nset -e\n# write well over pipe buffer so producer blocks and cannot finish before reader closes\ndd if=/dev/zero bs=65536 count=256 2>/dev/null\n: > " + strconv.Quote(marker) + "\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := maxCommitObjectBytes
	maxCommitObjectBytes = 1024
	t.Cleanup(func() { maxCommitObjectBytes = old })
	if _, err := readCommitObject(t.TempDir(), "deadbeef"); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected size-limit error, got %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("producer completed writing oversized output: %v", err)
	}
}

func TestReadCommitObjectsRejectsOversizedDeclaredBatchSize(t *testing.T) {
	// Proves fail-closed guard triggers on declared size before body allocation/read.
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	runGit(t, src, "commit", "--allow-empty", "-m", "root")
	sha := strings.TrimSpace(runGit(t, src, "rev-parse", "HEAD"))

	old := maxCommitObjectBytes
	maxCommitObjectBytes = 10
	defer func() { maxCommitObjectBytes = old }()

	_, err := readCommitObjectsBatch(src, []string{sha})
	if err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected size-limit error, got %v", err)
	}
}

func TestReadCommitObjectsBatchRejectsMalformedSizeHeader(t *testing.T) {
	// Fake git cat-file --batch emits malformed size; parser must fail closed.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = \"--no-replace-objects\" ] && [ \"$2\" = \"-C\" ] && [ \"$4\" = \"cat-file\" ] && [ \"$5\" = \"--batch\" ]; then printf '%s\\n' 'deadbeef commit nope'; exit 0; fi\nexec " + strconv.Quote(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = readCommitObjectsBatch(t.TempDir(), []string{"deadbeef"})
	if err == nil || !strings.Contains(err.Error(), "invalid size") {
		t.Fatalf("expected invalid-size error, got %v", err)
	}
}

func TestReadCommitObjectsBatchMemoryEvidence(t *testing.T) {
	// Measurement-first evidence (go-quality-standard): representative batch read
	// sizes/allocs for typical commits and a large-message commit below the guard.
	src := t.TempDir()
	runGit(t, src, "init", "-q", "--initial-branch", "master")
	runGit(t, src, "config", "user.name", "Test")
	runGit(t, src, "config", "user.email", "t@example.com")
	runGit(t, src, "config", "commit.gpgsign", "false")
	for i := 0; i < 50; i++ {
		msg := fmt.Sprintf("commit %d\n\nsmall body", i)
		runGit(t, src, "commit", "--allow-empty", "-m", msg)
	}
	// One large-message commit (but under default 16MiB guard).
	largeMsg := "large\n\n" + strings.Repeat("a", 512*1024)
	cmd := exec.Command("git", "-C", src, "commit", "--allow-empty", "-F", "-")
	cmd.Stdin = strings.NewReader(largeMsg)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create large-message commit: %v: %s", err, out)
	}

	out := strings.TrimSpace(runGit(t, src, "--no-replace-objects", "rev-list", "--reverse", "HEAD"))
	var shas []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			shas = append(shas, line)
		}
	}
	if len(shas) != 51 {
		t.Fatalf("expected 51 commits, got %d", len(shas))
	}

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	objs, err := readCommitObjectsBatch(src, shas)
	if err != nil {
		t.Fatal(err)
	}
	var after runtime.MemStats
	runtime.ReadMemStats(&after)

	var maxSize int
	var totalSize int
	for _, obj := range objs {
		if len(obj.Raw) > maxSize {
			maxSize = len(obj.Raw)
		}
		totalSize += len(obj.Raw)
	}
	// Guard should remain comfortably above measured representative objects.
	if maxSize >= maxCommitObjectBytes {
		t.Fatalf("representative object size %d >= guard %d", maxSize, maxCommitObjectBytes)
	}
	t.Logf("commit_objects=%d total_raw_bytes=%d max_raw_bytes=%d guard_bytes=%d", len(objs), totalSize, maxSize, maxCommitObjectBytes)
	t.Logf("mem_alloc_delta_bytes=%d heap_inuse_delta_bytes=%d total_alloc_delta_bytes=%d", int64(after.Alloc)-int64(before.Alloc), int64(after.HeapInuse)-int64(before.HeapInuse), int64(after.TotalAlloc)-int64(before.TotalAlloc))
}
