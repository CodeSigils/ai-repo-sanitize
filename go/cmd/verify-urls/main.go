package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

var urlPattern = regexp.MustCompile(`https?://[^\s\p{Z}\x{000b}\x{0085}\x{001c}-\x{001f})\]}>]+`)
var fencePattern = regexp.MustCompile("^[ \\t]*(`{3,}|~{3,})")

func withoutCode(line string) string {
	var result strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			result.WriteByte(line[i])
			i++
			continue
		}
		start := i
		for i < len(line) && line[i] == '`' {
			i++
		}
		delimiter := line[start:i]
		end := strings.Index(line[i:], delimiter)
		if end < 0 {
			result.WriteString(delimiter)
			continue
		}
		i += end + len(delimiter)
	}
	return result.String()
}

func collect(root string) (map[string][]string, []string, error) {
	urls := make(map[string][]string)
	var unreadable []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			unreadable = append(unreadable, relative+" (OSError)")
			return nil
		}
		if !utf8.Valid(data) {
			unreadable = append(unreadable, relative+" (UnicodeDecodeError)")
			return nil
		}
		var fence byte
		length := 0
		for _, line := range strings.FieldsFunc(string(data), func(r rune) bool {
			switch r {
			case '\n', '\r', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
				return true
			default:
				return false
			}
		}) {
			match := fencePattern.FindStringSubmatch(line)
			if len(match) > 0 {
				delim := match[1]
				if fence == 0 {
					fence, length = delim[0], len(delim)
					continue
				}
				if delim[0] == fence && len(delim) >= length {
					fence, length = 0, 0
					continue
				}
			}
			if fence != 0 {
				continue
			}
			for _, found := range urlPattern.FindAllString(withoutCode(line), -1) {
				url := strings.TrimRight(found, ".,;:!?`")
				urls[url] = append(urls[url], filepath.ToSlash(relative))
			}
		}
		return nil
	})
	for _, docs := range urls {
		sort.Strings(docs)
	}
	return urls, unreadable, err
}

func check(client *http.Client, url string) (bool, string) {
	requestError := func(err error) string {
		if errors.Is(err, syscall.ECONNREFUSED) {
			return "URLError"
		}
		return err.Error()
	}
	request := func(method string) (*http.Response, error) {
		req, err := http.NewRequest(method, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "ai-repo-sanitize-url-check")
		return client.Do(req)
	}
	for attempt := 0; attempt < 2; attempt++ {
		response, err := request("HEAD")
		if err != nil {
			if attempt == 0 {
				continue
			}
			return false, requestError(err)
		}
		response.Body.Close()
		if response.StatusCode == http.StatusMethodNotAllowed || response.StatusCode == http.StatusNotImplemented {
			break
		}
		if response.StatusCode >= 200 && response.StatusCode < 400 {
			return true, ""
		}
		return false, fmt.Sprintf("HTTP %d", response.StatusCode)
	}
	response, err := request("GET")
	if err != nil {
		return false, requestError(err)
	}
	response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 400 {
		return true, ""
	}
	return false, fmt.Sprintf("HTTP %d", response.StatusCode)
}

func run(root string) int {
	perURL, unreadable, err := collect(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify-urls:", err)
		return 1
	}
	urls := make([]string, 0, len(perURL))
	for url := range perURL {
		urls = append(urls, url)
	}
	sort.Strings(urls)
	type result struct {
		ok     bool
		detail string
	}
	results := make([]result, len(urls))
	client := &http.Client{Timeout: 15 * time.Second}
	jobs := make(chan int)
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for n := range jobs {
				results[n].ok, results[n].detail = check(client, urls[n])
			}
		}()
	}
	for i := range urls {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	failures, lines := 0, 0
	for i, url := range urls {
		if !results[i].ok {
			fmt.Printf("  - unreachable: %s (%s)\n", url, results[i].detail)
		}
		for _, doc := range perURL[url] {
			lines++
			status := "ok"
			if !results[i].ok {
				status = "FAIL"
				failures++
			}
			fmt.Printf("  [%s] %s: %s\n", status, doc, url)
		}
	}
	for _, entry := range unreadable {
		lines++
		failures++
		fmt.Printf("  [FAIL] unreadable doc: %s\n", entry)
	}
	if failures > 0 {
		fmt.Printf("verify-urls: FAIL (%d of %d references unreachable)\n", failures, lines)
		return 1
	}
	fmt.Printf("verify-urls: PASS (%d unique URLs reachable)\n", len(urls))
	return 0
}

func parseRoot(args []string) (string, error) {
	root := "."
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--root":
			if i+1 >= len(args) {
				return "", fmt.Errorf("--root requires a path")
			}
			i++
			root = args[i]
		case strings.HasPrefix(arg, "--root="):
			root = strings.TrimPrefix(arg, "--root=")
		default:
			return "", fmt.Errorf("unknown argument: %s", arg)
		}
	}
	return root, nil
}

func main() {
	root, err := parseRoot(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify-urls:", err)
		os.Exit(2)
	}
	os.Exit(run(root))
}
