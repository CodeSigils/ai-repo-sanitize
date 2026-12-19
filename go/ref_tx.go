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
//
// On command failure the transaction outcome is uncertain: git may have
// committed the transaction before reporting an error. Callers must treat
// failure as "refs may have changed" and verify state before any retry.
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
		desc := strings.TrimSpace(stderr.String())
		return fmt.Errorf("git update-ref transaction outcome uncertain (refs may have changed; verify before retry): %w: %s; updates=%s", err, desc, formatRefUpdates(updates))
	}
	return nil
}

func formatRefUpdates(updates []refUpdate) string {
	parts := make([]string, 0, len(updates))
	for _, u := range updates {
		parts = append(parts, fmt.Sprintf("%s:%s->%s", u.Ref, u.Old, u.New))
	}
	return strings.Join(parts, ",")
}
