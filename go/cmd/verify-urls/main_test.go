package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCollectionMatchesPythonUnicodeBoundaries(t *testing.T) {
	root := t.TempDir()
	text := "Links: https://example.invalid/a\u00a0https://example.invalid/b\n~~~text\u2028https://example.invalid/hidden\u2028~~~\u2028https://example.invalid/visible\n"
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../../scripts/verify-urls.py")
	if err != nil {
		t.Fatal(err)
	}
	harness := `import json, pathlib, runpy, sys
module = runpy.run_path(sys.argv[1])
module['collect_urls'].__globals__['ROOT'] = pathlib.Path(sys.argv[2])
json.dump(module['collect_urls']()[0], sys.stdout, sort_keys=True)`
	output, err := exec.Command("python3", "-c", harness, script, root).Output()
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string][]string
	if err := json.Unmarshal(output, &expected); err != nil {
		t.Fatal(err)
	}
	actual, unreadable, err := collect(root)
	if err != nil || len(unreadable) != 0 || !reflect.DeepEqual(actual, expected) {
		t.Fatalf("Go=%v Python=%v unreadable=%v err=%v", actual, expected, unreadable, err)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCheckRetriesTransportFailure(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("temporary error")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	if ok, detail := check(client, "https://example.invalid"); !ok || calls != 2 {
		t.Fatalf("ok=%v detail=%q calls=%d", ok, detail, calls)
	}
	if ok, _ := check(client, ":invalid"); ok {
		t.Fatal("invalid URL accepted")
	}
}

func TestCollectIgnoresCodeAndHiddenFiles(t *testing.T) {
	root := t.TempDir()
	text := "See <https://example.com/docs>. `https://example.invalid/inline`\n``https://example.invalid/double``\n```text\nhttps://example.invalid/fenced\n```\n~~~text\nhttps://example.invalid/tilde\n~~~\n"
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".hidden"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hidden", "README.md"), []byte("https://example.invalid/hidden"), 0644); err != nil {
		t.Fatal(err)
	}
	urls, unreadable, err := collect(root)
	if err != nil || len(unreadable) != 0 || !reflect.DeepEqual(urls, map[string][]string{"https://example.com/docs": {"README.md"}}) {
		t.Fatalf("urls=%v unreadable=%v err=%v", urls, unreadable, err)
	}
}

func TestCheckHeadFallbackAndHTTPFailures(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/fallback":
			if r.Method == "HEAD" {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/failure":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	if ok, _ := check(server.Client(), server.URL+"/fallback"); !ok {
		t.Fatal("GET fallback failed")
	}
	if ok, _ := check(server.Client(), server.URL+"/failure"); ok {
		t.Fatal("HTTP failure accepted")
	}
	if ok, _ := check(server.Client(), server.URL+"/success"); !ok {
		t.Fatal("success rejected")
	}
	want := []string{"HEAD /fallback", "GET /fallback", "HEAD /failure", "HEAD /success"}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("requests=%v want=%v", requests, want)
	}
}
