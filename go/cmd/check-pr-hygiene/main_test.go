package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestFindingsThresholds(t *testing.T) {
	now := time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)
	p := pull{URL: "example", Author: "dependabot[bot]", Review: "", Base: "feature", Created: now.Add(-14 * 24 * time.Hour), Updated: now.Add(-14 * 24 * time.Hour)}
	if got := findings([]pull{p}, "master", now); len(got) != 4 {
		t.Fatalf("got %v", got)
	}
}

func TestDifferentialWithFakeGH(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "hygiene")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	gh := "#!/bin/sh\nif [ \"$1\" = repo ]; then printf '%s' '{\"nameWithOwner\":\"owner/repo\",\"defaultBranchRef\":{\"name\":\"master\"}}'; else cat \"$TEST_PULLS\"; fi\n"
	if err := os.WriteFile(filepath.Join(root, "gh"), []byte(gh), 0755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../../scripts/check-pr-hygiene.py")
	if err != nil {
		t.Fatal(err)
	}
	row := `{"number":1,"url":"https://example.invalid/1","author":{"login":"dependabot[bot]"},"createdAt":"2000-01-01T00:00:00Z","updatedAt":"2000-01-01T00:00:00Z","reviewDecision":"","baseRefName":"other","headRefName":"topic"}`
	var many []json.RawMessage
	for i := 0; i < 1000; i++ {
		many = append(many, json.RawMessage(row))
	}
	limit, err := json.Marshal(many)
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{"[]", "[" + row + "]", `[{"number":1}]`, string(limit)} {
		payloadPath := filepath.Join(root, "payload.json")
		if err := os.WriteFile(payloadPath, []byte(payload), 0644); err != nil {
			t.Fatal(err)
		}
		invoke := func(name string, args ...string) ([]byte, []byte, int, []byte) {
			t.Helper()
			summary := filepath.Join(root, filepath.Base(name)+".summary")
			cmd := exec.Command(name, args...)
			cmd.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"), "TEST_PULLS="+payloadPath, "GITHUB_STEP_SUMMARY="+summary)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			code := 0
			if err != nil {
				if e, ok := err.(*exec.ExitError); ok {
					code = e.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			content, readErr := os.ReadFile(summary)
			if readErr == nil {
				if err := os.Remove(summary); err != nil {
					t.Fatal(err)
				}
			} else if !os.IsNotExist(readErr) {
				t.Fatal(readErr)
			}
			return stdout.Bytes(), stderr.Bytes(), code, content
		}
		a, b, c, d := invoke("python3", script)
		x, y, z, w := invoke(bin)
		if c != z || !bytes.Equal(a, x) || !bytes.Equal(b, y) || !bytes.Equal(d, w) {
			t.Error(fmt.Sprintf("Python=(%d,%q,%q,%q) Go=(%d,%q,%q,%q)", c, a, b, d, z, x, y, w))
		}
	}
}
