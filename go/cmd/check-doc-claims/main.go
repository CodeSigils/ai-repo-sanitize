package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

var requiredDocs = []string{"README.md", "CONTRIBUTING.md", "SECURITY.md", "MAINTENANCE.md", "RESEARCH.md", "ROADMAP.md", "AGENTS.md", "docs/README.md", "docs/reference/ci-workflow-map.md", "docs/tutorial-first-scan.md"}
var tokenPattern = regexp.MustCompile("`([^`]+)`")
var prefixes = []string{"src/", "scripts/", "tests/", ".githooks/", ".github/"}
var bareFiles = map[string]bool{"pyproject.toml": true, "uv.lock": true, ".python-version": true, ".gitignore": true}

func claimedPaths(content string) []string {
	var result []string
	for _, match := range tokenPattern.FindAllStringSubmatch(content, -1) {
		token := strings.TrimSpace(match[1])
		if token == "" || strings.HasSuffix(token, "/") || strings.ContainsAny(token, " ${") || strings.Contains(token, "http") {
			continue
		}
		valid := bareFiles[token]
		for _, prefix := range prefixes {
			if strings.HasPrefix(token, prefix) {
				valid = true
				break
			}
		}
		if valid {
			result = append(result, strings.TrimRight(token, ".,;:!?"))
		}
	}
	return result
}

func findings(root string) ([]string, error) {
	var problems []string
	for _, doc := range requiredDocs {
		path := filepath.Join(root, filepath.FromSlash(doc))
		info, err := os.Stat(path)
		if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) {
			return nil, fmt.Errorf("invalid UTF-8 in %s", doc)
		}
		for _, token := range claimedPaths(string(data)) {
			_, err := os.Stat(filepath.Join(root, filepath.FromSlash(token)))
			if os.IsNotExist(err) {
				problems = append(problems, fmt.Sprintf("%s: documented path does not exist: %s", doc, token))
			} else if err != nil {
				return nil, err
			}
		}
	}
	return problems, nil
}

func run(args []string) int {
	root := "."
	for i := 0; i < len(args); i++ {
		if args[i] != "--root" {
			fmt.Printf("check-doc-claims: usage error: unexpected argument: %s\n", args[i])
			return 1
		}
		if i+1 == len(args) {
			fmt.Println("check-doc-claims: usage error: --root requires a directory argument")
			return 1
		}
		i++
		root = args[i]
	}
	problems, err := findings(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "check-doc-claims: %v\n", err)
		return 1
	}
	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Println("FAIL:", problem)
		}
		fmt.Printf("check-doc-claims: FAIL (%d documented path(s) missing)\n", len(problems))
		return 1
	}
	fmt.Println("check-doc-claims: PASS — every documented path exists")
	return 0
}

func main() { os.Exit(run(os.Args[1:])) }
