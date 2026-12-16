package sanitize

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

type refUpdate struct {
	Ref string
	Old string
	New string
}

// atomicUpdateRefs applies ref updates as a single git update-ref transaction.
// Each update is compare-and-swap: it fails if the current value is not Old.
// This is an experimental non-wired helper.
func atomicUpdateRefs(dir string, updates []refUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	args := []string{"-C", dir, "update-ref", "--stdin", "-z"}
	cmd := exec.Command("git", args...)
	var stdin bytes.Buffer
	for _, u := range updates {
		if strings.TrimSpace(u.Ref) == "" || strings.TrimSpace(u.Old) == "" || strings.TrimSpace(u.New) == "" {
			return fmt.Errorf("ref update requires ref/old/new")
		}
	}
	stdin.WriteString("start\x00")
	for _, u := range updates {
		stdin.WriteString(fmt.Sprintf("update %s\x00%s\x00%s\x00", u.Ref, u.New, u.Old))
	}
	stdin.WriteString("commit\x00")
	cmd.Stdin = &stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git update-ref transaction: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
