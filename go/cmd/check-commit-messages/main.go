package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"

	sanitize "github.com/CodeSigils/ai-repo-sanitize/go"
)

type entry struct{ revision, author, message string }

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); {
		switch s[i] {
		case '\n':
			lines = append(lines, s[start:i])
			i++
			start = i
		case '\r':
			lines = append(lines, s[start:i])
			i++
			if i < len(s) && s[i] == '\n' {
				i++
			}
			start = i
		case '\v', '\f', 0x1c, 0x1d, 0x1e:
			lines = append(lines, s[start:i])
			i++
			start = i
		case 0xc2:
			if i+1 < len(s) && s[i+1] == 0x85 {
				lines = append(lines, s[start:i])
				i += 2
				start = i
				continue
			}
			i++
		case 0xe2:
			if i+2 < len(s) && s[i+1] == 0x80 && (s[i+2] == 0xa8 || s[i+2] == 0xa9) {
				lines = append(lines, s[start:i])
				i += 3
				start = i
				continue
			}
			i++
		default:
			i++
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

func findings(message string, allowBodyless bool) []string {
	var problems []string
	if sanitize.HasAttribution([]byte(message)) {
		problems = append(problems, "contains an AI-attribution trailer")
	}
	lines := splitLines(message)
	if len(lines) == 0 {
		lines = []string{""}
	}
	subject, _, _ := strings.Cut(lines[0], ":")
	subject = strings.TrimSuffix(subject, "!")
	kind, _, _ := strings.Cut(subject, "(")
	required := map[string]bool{"feat": true, "fix": true, "perf": true, "refactor": true, "build": true, "ci": true, "chore": true}
	if required[kind] && !allowBodyless {
		for _, label := range []string{"what", "why"} {
			found := false
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(strings.ToLower(line), label+":") && strings.TrimSpace(line[len(label)+1:]) != "" {
					found = true
					break
				}
			}
			if !found {
				problems = append(problems, "requires a non-empty "+label+": paragraph")
			}
		}
	}
	return problems
}

func git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok && len(e.Stderr) > 0 {
			return "", fmt.Errorf("%s", strings.TrimSpace(string(e.Stderr)))
		}
		return "", err
	}
	if !utf8.Valid(out) {
		return "", fmt.Errorf("git output contains invalid UTF-8")
	}
	return string(out), nil
}

func run(args []string) int {
	flags := flag.NewFlagSet("check-commit-messages", flag.ContinueOnError)
	file := flags.String("message-file", "", "message file")
	base := flags.String("base", "", "base revision")
	head := flags.String("head", "", "head revision")
	allow := flags.Bool("allow-bodyless", false, "allow bodyless messages")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || (*file == "") == (*base == "") || (*base == "") != (*head == "") {
		fmt.Fprintln(os.Stderr, "check-commit-messages: invalid arguments")
		return 2
	}
	var entries []entry
	var err error
	if *file != "" {
		var data []byte
		data, err = os.ReadFile(*file)
		if err == nil && !utf8.Valid(data) {
			err = fmt.Errorf("message file contains invalid UTF-8")
		}
		if err == nil {
			entries = append(entries, entry{revision: *file, message: string(data)})
		}
	} else {
		var output string
		output, err = git("rev-list", "--reverse", *base+".."+*head)
		if err == nil {
			for _, revision := range strings.Fields(output) {
				var author, message string
				author, err = git("show", "-s", "--format=%an", revision)
				if err != nil {
					break
				}
				message, err = git("show", "-s", "--format=%B", revision)
				if err != nil {
					break
				}
				entries = append(entries, entry{revision, strings.TrimSpace(author), message})
			}
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "check-commit-messages: could not read messages: %v\n", err)
		return 2
	}
	failed := false
	for _, e := range entries {
		for _, problem := range findings(e.message, *allow || e.author == "dependabot[bot]") {
			fmt.Fprintf(os.Stderr, "FAIL: %s: %s\n", e.revision, problem)
			failed = true
		}
	}
	if failed {
		return 1
	}
	fmt.Printf("check-commit-messages: PASS: checked %d commit(s)\n", len(entries))
	return 0
}

func main() { os.Exit(run(os.Args[1:])) }
