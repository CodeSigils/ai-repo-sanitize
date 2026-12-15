package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

var codePaths = []string{"src/", "tests/", "scripts/", ".githooks/", ".github/", "pyproject.toml", "uv.lock"}

func run(args []string) int {
	base, head := "", ""
	for i := 0; i < len(args); i++ {
		if (args[i] != "--base" && args[i] != "--head") || i+1 == len(args) {
			fmt.Fprintf(os.Stderr, "check-doc-coverage: usage error: unexpected argument: %s\n", args[i])
			return 1
		}
		if args[i] == "--base" {
			base = args[i+1]
		} else {
			head = args[i+1]
		}
		i++
	}
	if base == "" {
		base = "HEAD^"
		if exec.Command("git", "rev-parse", "--verify", "origin/master").Run() == nil {
			base = "origin/master"
		}
	}
	if head == "" {
		head = "HEAD"
	}
	cmd := exec.Command("git", "diff", "--name-only", base+"..."+head)
	out, err := cmd.Output()
	if err != nil {
		detail := err.Error()
		if failure, ok := err.(*exec.ExitError); ok && len(failure.Stderr) > 0 {
			detail = strings.TrimSpace(string(failure.Stderr))
		}
		fmt.Fprintf(os.Stderr, "check-doc-coverage: git diff failed: %s\n", detail)
		return 1
	}
	var files, code []string
	docs := false
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		files = append(files, line)
		if strings.HasSuffix(line, ".md") {
			docs = true
		}
		for _, prefix := range codePaths {
			if strings.HasPrefix(line, prefix) {
				code = append(code, line)
				break
			}
		}
	}
	if len(code) > 0 && !docs {
		fmt.Printf("::warning::code changed without a matching docs change: %s — review the documentation affected by this change\n", strings.Join(code, ", "))
	}
	fmt.Printf("check-doc-coverage: %d changed file(s), 0 blocking findings\n", len(files))
	return 0
}

func main() { os.Exit(run(os.Args[1:])) }
