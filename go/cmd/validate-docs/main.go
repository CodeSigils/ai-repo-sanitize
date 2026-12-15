package main

import (
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var docs = []string{"README.md", "CONTRIBUTING.md", "SECURITY.md", "MAINTENANCE.md", "RESEARCH.md", "ROADMAP.md", "AGENTS.md", "docs/README.md", "docs/reference/ci-workflow-map.md", "docs/tutorial-first-scan.md"}
var commands = []string{"uv run ty check", "uv run ruff check .", "uv run pytest", "uv run python scripts/validate-docs.py"}
var hookCommands = []string{"uv run ruff check .", "uv run ty check", "uv run python scripts/validate-docs.py", "uv run python scripts/check-doc-claims.py"}
var workflowScripts = [][2]string{{"ci.yml", "check-commit-messages.py"}, {"ci.yml", "check-doc-claims.py"}, {"ci.yml", "check-doc-coverage.py"}, {"ci.yml", "validate-docs.py"}, {"pr-hygiene.yml", "check-pr-hygiene.py"}, {"pr-readiness.yml", "check-pr-readiness.py"}, {"release.yml", "check-doc-claims.py"}, {"release.yml", "validate-docs.py"}, {"url-audit.yml", "verify-urls.py"}}
var headingRE = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*?)[ \t]*$`)
var trailingHashes = regexp.MustCompile(`[ \t]+#+$`)
var linkRE = regexp.MustCompile(`\]\(<?([^) >\t\r\n]+)>?(?:\s+[^)]*)?\)`)
var reviewRE = regexp.MustCompile(`Last reviewed:\s*(\d{4}-\d{2}-\d{2})`)
var scriptRE = regexp.MustCompile(`scripts/[A-Za-z0-9_.-]+\.py`)
var renderedPatterns = []*regexp.Regexp{regexp.MustCompile(`<!--.*?-->`), regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`), regexp.MustCompile(`!?\[([^\]]*)\]\[[^\]]*\]`), regexp.MustCompile(`!?\[([^\]]*)\]`), regexp.MustCompile(`<[^>]+>`)}
var emphasisRE = regexp.MustCompile(`(^|[^\pL\pN_])_{1,2}([^_]+)_{1,2}($|[^\pL\pN_])`)

func unfenced(text string) []string {
	var result []string
	var fence byte
	length := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		n := 0
		if len(trimmed) > 0 && (trimmed[0] == '`' || trimmed[0] == '~') {
			for n < len(trimmed) && trimmed[n] == trimmed[0] {
				n++
			}
		}
		if fence == 0 {
			if n >= 3 {
				fence, length = trimmed[0], n
				continue
			}
			result = append(result, line)
		} else if n >= length && len(trimmed) > 0 && trimmed[0] == fence && strings.TrimSpace(trimmed[n:]) == "" {
			fence, length = 0, 0
		}
	}
	return result
}

func slug(text string) string {
	for i, re := range renderedPatterns {
		replacement := "$1"
		if i == 0 || i == len(renderedPatterns)-1 {
			replacement = ""
		}
		text = re.ReplaceAllString(text, replacement)
	}
	text = strings.ToLower(strings.TrimSpace(html.UnescapeString(text)))
	var emphasis strings.Builder
	for len(text) > 0 {
		match := emphasisRE.FindStringSubmatchIndex(text)
		if match == nil {
			emphasis.WriteString(text)
			break
		}
		emphasis.WriteString(text[:match[2]])
		emphasis.WriteString(text[match[2]:match[3]])
		emphasis.WriteString(text[match[4]:match[5]])
		if match[6] == len(text) {
			break
		}
		text = text[match[6]:]
	}
	text = emphasis.String()
	var b strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if unicode.IsSpace(r) {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func anchors(text string) map[string]bool {
	result := map[string]bool{}
	seen := map[string]int{}
	for _, line := range unfenced(text) {
		match := headingRE.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		base := slug(trailingHashes.ReplaceAllString(strings.TrimSpace(match[1]), ""))
		count := seen[base]
		anchor := base
		if count > 0 {
			anchor = fmt.Sprintf("%s-%d", base, count)
		}
		for result[anchor] {
			count++
			anchor = fmt.Sprintf("%s-%d", base, count)
		}
		result[anchor] = true
		seen[base] = count + 1
	}
	return result
}

func read(path string) (string, bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	data, err := os.ReadFile(path)
	return string(data), true, err
}

func findings(root string, today time.Time, window int) ([]string, error) {
	var problems, missing []string
	for _, doc := range docs {
		_, exists, err := read(filepath.Join(root, doc))
		if err != nil {
			return nil, err
		}
		if !exists {
			missing = append(missing, doc)
		}
	}
	if len(missing) > 0 {
		problems = append(problems, "missing required docs: "+strings.Join(missing, ", "))
	}
	readme, _, err := read(filepath.Join(root, "README.md"))
	if err != nil {
		return nil, err
	}
	contributing, _, err := read(filepath.Join(root, "CONTRIBUTING.md"))
	if err != nil {
		return nil, err
	}
	for _, c := range commands {
		if !strings.Contains(readme, c) {
			problems = append(problems, "README.md must list the command: "+c)
		}
		if !strings.Contains(contributing, c) {
			problems = append(problems, "CONTRIBUTING.md must list the command: "+c)
		}
	}
	ci, ok, err := read(filepath.Join(root, ".github/workflows/ci.yml"))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("ci.yml missing")
	}
	for _, c := range commands {
		if !strings.Contains(ci, c) {
			problems = append(problems, "ci.yml must run the canonical command: "+c)
		}
	}
	hook, ok, err := read(filepath.Join(root, ".githooks/pre-commit"))
	if err != nil {
		return nil, err
	}
	if ok {
		for _, c := range hookCommands {
			if !strings.Contains(hook, c) {
				problems = append(problems, ".githooks/pre-commit must run: "+c)
			}
		}
	}
	mapText, _, err := read(filepath.Join(root, "docs/reference/ci-workflow-map.md"))
	if err != nil {
		return nil, err
	}
	expected, observed := map[string]bool{}, map[string]bool{}
	for _, pair := range workflowScripts {
		expected[".github/workflows/"+pair[0]+" -> scripts/"+pair[1]] = true
	}
	for _, pattern := range []string{"*.yml", "*.yaml"} {
		paths, err := filepath.Glob(filepath.Join(root, ".github/workflows", pattern))
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			content, _, err := read(path)
			if err != nil {
				return nil, err
			}
			for _, script := range scriptRE.FindAllString(content, -1) {
				observed[".github/workflows/"+filepath.Base(path)+" -> "+script] = true
			}
		}
	}
	var keys []string
	for key := range observed {
		if !expected[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		problems = append(problems, "workflow script is not mapped: "+k)
	}
	keys = nil
	for key := range expected {
		if !observed[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		problems = append(problems, "mapped script is not invoked by workflow: "+k)
	}
	for _, pair := range workflowScripts {
		workflow, script := ".github/workflows/"+pair[0], "scripts/"+pair[1]
		_, exists, err := read(filepath.Join(root, script))
		if err != nil {
			return nil, err
		}
		if !exists {
			problems = append(problems, "mapped script does not exist: "+script)
		}
		if !strings.Contains(mapText, "<!-- ci-script-map: workflow="+workflow+" script="+script+" -->") {
			problems = append(problems, "CI workflow map is missing entry: "+workflow+" -> "+script)
		}
	}
	for _, doc := range docs {
		path := filepath.Join(root, doc)
		text, exists, err := read(path)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		for _, line := range unfenced(text) {
			for _, m := range linkRE.FindAllStringSubmatch(line, -1) {
				target := m[1]
				if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "mailto:") {
					continue
				}
				if strings.HasPrefix(target, "#") {
					if target != "#" && !anchors(text)[target[1:]] {
						problems = append(problems, doc+": anchor does not exist: "+target)
					}
					continue
				}
				relative, fragment, hasFragment := strings.Cut(target, "#")
				resolved := filepath.Join(filepath.Dir(path), filepath.FromSlash(relative))
				_, err := os.Stat(resolved)
				if os.IsNotExist(err) {
					problems = append(problems, doc+": internal link target does not exist: "+target)
					continue
				}
				if err != nil {
					return nil, err
				}
				if hasFragment && filepath.Ext(resolved) == ".md" {
					content, _, err := read(resolved)
					if err != nil {
						return nil, err
					}
					decoded, err := url.PathUnescape(fragment)
					if err != nil {
						decoded = fragment
					}
					if !anchors(content)[strings.ToLower(decoded)] {
						problems = append(problems, doc+": anchor does not exist in "+relative+": #"+fragment)
					}
				}
			}
		}
		match := reviewRE.FindStringSubmatch(text)
		if match == nil {
			problems = append(problems, doc+": missing 'Last reviewed: YYYY-MM-DD' header")
			continue
		}
		reviewed, err := time.Parse("2006-01-02", match[1])
		if err != nil {
			problems = append(problems, doc+": unparseable 'Last reviewed' date: "+match[1])
			continue
		}
		age := int(today.Sub(reviewed).Hours() / 24)
		if age < 0 {
			problems = append(problems, doc+": 'Last reviewed' date is in the future: "+match[1])
		} else if age > window {
			problems = append(problems, fmt.Sprintf("%s: last reviewed %d days ago (%s); window is %d days", doc, age, match[1], window))
		}
	}
	return problems, nil
}

func run(args []string) int {
	root, window := ".", 90
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i < len(args); i++ {
		name := args[i]
		if name != "--root" && name != "--today" && name != "--review-window" {
			fmt.Println("validate-docs: usage error: unknown option:", name)
			return 1
		}
		if i+1 == len(args) {
			fmt.Printf("validate-docs: usage error: %s requires a value\n", name)
			return 1
		}
		i++
		var err error
		switch name {
		case "--root":
			root = args[i]
		case "--today":
			today, err = time.Parse("2006-01-02", args[i])
		case "--review-window":
			window, err = strconv.Atoi(args[i])
		}
		if err != nil {
			fmt.Println("validate-docs: usage error:", err)
			return 1
		}
	}
	problems, err := findings(root, today, window)
	if err != nil {
		fmt.Fprintln(os.Stderr, "validate-docs:", err)
		return 1
	}
	if len(problems) == 0 {
		fmt.Println("validate-docs: PASS - docs and gates agree")
		return 0
	}
	fmt.Println("validate-docs: FAIL")
	for _, p := range problems {
		fmt.Println("  -", p)
	}
	return 1
}

func main() { os.Exit(run(os.Args[1:])) }
