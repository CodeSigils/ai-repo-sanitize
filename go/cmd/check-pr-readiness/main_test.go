package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferentialWithFakeGH(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "readiness")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	gh := "#!/bin/sh\nif [ \"$1\" = pr ]; then printf '%s' \"$TEST_PULL\"; else printf '%s' '{\"defaultBranchRef\":{\"name\":\"master\"}}'; fi\n"
	if err := os.WriteFile(filepath.Join(root, "gh"), []byte(gh), 0755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../../scripts/check-pr-readiness.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range []string{
		`{"url":"https://example.invalid/1","isDraft":false,"baseRefName":"master","mergeStateStatus":"CLEAN","reviewDecision":"APPROVED","statusCheckRollup":[{"__typename":"CheckRun","name":"quality","status":"COMPLETED","conclusion":"SUCCESS"}]}`,
		`{"url":"https://example.invalid/1","isDraft":true,"baseRefName":"other","mergeStateStatus":"DIRTY","reviewDecision":null,"statusCheckRollup":[{"__typename":"StatusContext","context":"build","state":"PENDING"}]}`,
		`{"url":"https://example.invalid/1","isDraft":false,"baseRefName":"master","mergeStateStatus":"CLEAN","reviewDecision":null,"statusCheckRollup":[]}`,
		`{"url":"https://example.invalid/1","isDraft":false,"baseRefName":"master","mergeStateStatus":"CLEAN","reviewDecision":null,"statusCheckRollup":[{"__typename":"Unknown"}]}`,
		`{"url":"https://example.invalid/1","isDraft":false}`,
	} {
		invoke := func(name string, args ...string) ([]byte, []byte, int) {
			t.Helper()
			cmd := exec.Command(name, args...)
			cmd.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"), "TEST_PULL="+payload)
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
			return stdout.Bytes(), stderr.Bytes(), code
		}
		for _, args := range [][]string{{"1"}, {"1", "--require-approval"}} {
			a, b, c := invoke("python3", append([]string{script}, args...)...)
			x, y, z := invoke(bin, args...)
			if c != z || !bytes.Equal(a, x) || !bytes.Equal(b, y) {
				t.Errorf("payload=%s args=%v Python=(%d,%q,%q) Go=(%d,%q,%q)", payload, args, c, a, b, z, x, y)
			}
		}
	}
}
