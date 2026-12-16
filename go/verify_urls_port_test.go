package sanitize

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runVerifyURLs(t *testing.T, root, goDir, pythonScript string) (string, string, int) {
	t.Helper()

	python := exec.Command("python3", pythonScript, "--root", root)
	python.Env = os.Environ()
	pyOut, pyErr := python.CombinedOutput()
	pyExit := 0
	if pyErr != nil {
		if exitErr, ok := pyErr.(*exec.ExitError); ok {
			pyExit = exitErr.ExitCode()
		} else {
			t.Fatalf("run python verify-urls: %v", pyErr)
		}
	}

	bin := filepath.Join(t.TempDir(), "verify-urls")
	build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/verify-urls")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go verify-urls: %v\n%s", err, out)
	}
	goCmd := exec.Command(bin, "--root", root)
	goOut, goErr := goCmd.CombinedOutput()
	goExit := 0
	if goErr != nil {
		if exitErr, ok := goErr.(*exec.ExitError); ok {
			goExit = exitErr.ExitCode()
		} else {
			t.Fatalf("run go verify-urls: %v", goErr)
		}
	}

	return string(pyOut), string(goOut), pyExit*100 + goExit
}

func TestVerifyURLsPortMatchesPython(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	goDir := wd
	pythonScript := filepath.Join(filepath.Dir(wd), "scripts", "verify-urls.py")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case "/redirect":
			w.Header().Set("Location", "/ok")
			w.WriteHeader(http.StatusFound)
		case "/moved-301":
			w.Header().Set("Location", "/ok")
			w.WriteHeader(http.StatusMovedPermanently)
		case "/moved-307":
			w.Header().Set("Location", "/ok")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/moved-308":
			w.Header().Set("Location", "/ok")
			w.WriteHeader(http.StatusPermanentRedirect)
		case "/moved-303":
			w.Header().Set("Location", "/ok")
			w.WriteHeader(http.StatusSeeOther)
		case "/error-500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		case "/forbidden-403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("no"))
		case "/unavailable-503":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("no"))
		case "/bad-request-400":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("no"))
		case "/unauthorized-401":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("no"))
		case "/gone-410":
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte("no"))
		case "/too-many-429":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("no"))
		case "/bad-gateway-502":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("no"))
		case "/gateway-timeout-504":
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte("no"))
		case "/fallback":
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
			} else {
				w.WriteHeader(http.StatusOK)
			}
		case "/head501":
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotImplemented)
			} else {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("missing"))
		}
	}))
	defer server.Close()

	t.Run("reachable-url-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+server.URL+"/ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 0 {
			t.Fatalf("expected both exits 0, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		want := "  [ok] README.md: " + server.URL + "/ok\nverify-urls: PASS (1 unique URLs reachable)\n"
		if pyOut != want {
			t.Fatalf("unexpected python output:\n%s", pyOut)
		}
		if goOut != want {
			t.Fatalf("unexpected go output:\n%s", goOut)
		}
	})

	t.Run("unreachable-url-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/missing"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 404)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-500-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/error-500"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 500)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-403-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/forbidden-403"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 403)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-503-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/unavailable-503"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 503)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-400-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/bad-request-400"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 400)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-401-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/unauthorized-401"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 401)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-410-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/gone-410"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 410)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-429-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/too-many-429"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 429)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-502-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/bad-gateway-502"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 502)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("http-504-fails", func(t *testing.T) {
		root := t.TempDir()
		bad := server.URL + "/gateway-timeout-504"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+bad+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 101 {
			t.Fatalf("expected both exits 1, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": pyOut, "go": goOut} {
			for _, want := range []string{"  - unreachable: " + bad + " (HTTP 504)", "  [FAIL] README.md: " + bad, "verify-urls: FAIL (1 of 1 references unreachable)"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%s output missing %q:\n%s", name, want, out)
				}
			}
		}
	})

	t.Run("redirect-url-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+server.URL+"/redirect\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 0 {
			t.Fatalf("expected both exits 0, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		want := "  [ok] README.md: " + server.URL + "/redirect\nverify-urls: PASS (1 unique URLs reachable)\n"
		if pyOut != want {
			t.Fatalf("unexpected python output:\n%s", pyOut)
		}
		if goOut != want {
			t.Fatalf("unexpected go output:\n%s", goOut)
		}
	})

	t.Run("redirect-301-url-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+server.URL+"/moved-301\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 0 {
			t.Fatalf("expected both exits 0, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		want := "  [ok] README.md: " + server.URL + "/moved-301\nverify-urls: PASS (1 unique URLs reachable)\n"
		if pyOut != want {
			t.Fatalf("unexpected python output:\n%s", pyOut)
		}
		if goOut != want {
			t.Fatalf("unexpected go output:\n%s", goOut)
		}
	})

	t.Run("redirect-307-url-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+server.URL+"/moved-307\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 0 {
			t.Fatalf("expected both exits 0, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		want := "  [ok] README.md: " + server.URL + "/moved-307\nverify-urls: PASS (1 unique URLs reachable)\n"
		if pyOut != want {
			t.Fatalf("unexpected python output:\n%s", pyOut)
		}
		if goOut != want {
			t.Fatalf("unexpected go output:\n%s", goOut)
		}
	})

	t.Run("redirect-308-url-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+server.URL+"/moved-308\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 0 {
			t.Fatalf("expected both exits 0, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		want := "  [ok] README.md: " + server.URL + "/moved-308\nverify-urls: PASS (1 unique URLs reachable)\n"
		if pyOut != want {
			t.Fatalf("unexpected python output:\n%s", pyOut)
		}
		if goOut != want {
			t.Fatalf("unexpected go output:\n%s", goOut)
		}
	})

	t.Run("redirect-303-url-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("See "+server.URL+"/moved-303\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 0 {
			t.Fatalf("expected both exits 0, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		want := "  [ok] README.md: " + server.URL + "/moved-303\nverify-urls: PASS (1 unique URLs reachable)\n"
		if pyOut != want {
			t.Fatalf("unexpected python output:\n%s", pyOut)
		}
		if goOut != want {
			t.Fatalf("unexpected go output:\n%s", goOut)
		}
	})

	t.Run("mixed-markdown-and-bare-urls", func(t *testing.T) {
		root := t.TempDir()
		content := "[linked](" + server.URL + "/ok) and bare " + server.URL + "/redirect\n" +
			"Duplicate [link](" + server.URL + "/ok). Inline `" + server.URL + "/missing`\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		if exits != 0 {
			t.Fatalf("expected both exits 0, got py=%d go=%d\npython:\n%s\ngo:\n%s", exits/100, exits%100, pyOut, goOut)
		}
		want := "  [ok] README.md: " + server.URL + "/ok\n" +
			"  [ok] README.md: " + server.URL + "/ok\n" +
			"  [ok] README.md: " + server.URL + "/redirect\n" +
			"verify-urls: PASS (2 unique URLs reachable)\n"
		if pyOut != want || goOut != want {
			t.Fatalf("unexpected output\nwant:\n%s\npython:\n%s\ngo:\n%s", want, pyOut, goOut)
		}
	})

	t.Run("head-405-falls-back-to-get", func(t *testing.T) {
		root := t.TempDir()
		url := server.URL + "/fallback"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(url+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + url + "\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("head-501-falls-back-to-get", func(t *testing.T) {
		root := t.TempDir()
		url := server.URL + "/head501"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(url+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + url + "\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("connection-refused", func(t *testing.T) {
		t.Setenv("NO_PROXY", "127.0.0.1")
		t.Setenv("no_proxy", "127.0.0.1")
		helper := exec.Command("python3", "-u", "-c", "import socket,sys; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1],flush=True); sys.stdin.read()")
		input, err := helper.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		output, err := helper.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := helper.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = input.Close()
			_ = helper.Wait()
		})
		port, err := bufio.NewReader(output).ReadString('\n')
		if err != nil {
			t.Fatalf("read reserved port: %v", err)
		}
		url := "http://127.0.0.1:" + strings.TrimSpace(port) + "/refused"
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(url+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  - unreachable: " + url + " (URLError)\n" +
			"  [FAIL] README.md: " + url + "\nverify-urls: FAIL (1 of 1 references unreachable)\n"
		if exits != 101 || pyOut != want || goOut != want {
			t.Fatalf("expected matching failure; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("unreadable-doc-fails", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "docs", "bad.md"), []byte("http://example.com/\xff\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [FAIL] unreadable doc: docs/bad.md (UnicodeDecodeError)\nverify-urls: FAIL (1 of 1 references unreachable)\n"
		if exits != 101 || pyOut != want || goOut != want {
			t.Fatalf("expected matching failure; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("fenced-code-block-url-ignored", func(t *testing.T) {
		root := t.TempDir()
		content := "```\n" + server.URL + "/missing\n```\nSee " + server.URL + "/ok\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + server.URL + "/ok\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("tilde-fenced-code-block-url-ignored", func(t *testing.T) {
		root := t.TempDir()
		content := "~~~\n" + server.URL + "/missing\n~~~\nSee " + server.URL + "/ok\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + server.URL + "/ok\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("indented-code-block-url-extracted", func(t *testing.T) {
		root := t.TempDir()
		content := "    " + server.URL + "/ok\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + server.URL + "/ok\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("unclosed-fence-url-ignored", func(t *testing.T) {
		root := t.TempDir()
		content := "```\n" + server.URL + "/missing\n\nThis URL is inside an unclosed fence.\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "verify-urls: PASS (0 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("inline-markdown-link-url-extracted", func(t *testing.T) {
		root := t.TempDir()
		content := "See [link](" + server.URL + "/ok) for details.\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + server.URL + "/ok\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("angle-bracket-url-extracted", func(t *testing.T) {
		root := t.TempDir()
		content := "See <" + server.URL + "/ok> for details.\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + server.URL + "/ok\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("reference-definition-url-extracted", func(t *testing.T) {
		root := t.TempDir()
		content := "[ref]: " + server.URL + "/ok\n\nSee [ref].\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + server.URL + "/ok\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("query-string-url-extracted", func(t *testing.T) {
		root := t.TempDir()
		content := "See " + server.URL + "/ok?q=1&x=y for details.\n"
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "  [ok] README.md: " + server.URL + "/ok?q=1&x=y\nverify-urls: PASS (1 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})

	t.Run("invalid-arg-exit-code", func(t *testing.T) {
		python := exec.Command("python3", pythonScript, "--bogus")
		pyOut, pyErr := python.CombinedOutput()
		pyExit := 0
		if pyErr != nil {
			if exitErr, ok := pyErr.(*exec.ExitError); ok {
				pyExit = exitErr.ExitCode()
			} else {
				t.Fatalf("run python verify-urls: %v", pyErr)
			}
		}

		bin := filepath.Join(t.TempDir(), "verify-urls")
		build := exec.Command("go", "-C", goDir, "build", "-o", bin, "./cmd/verify-urls")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build go verify-urls: %v\n%s", err, out)
		}
		goCmd := exec.Command(bin, "--bogus")
		goOut, goErr := goCmd.CombinedOutput()
		goExit := 0
		if goErr != nil {
			if exitErr, ok := goErr.(*exec.ExitError); ok {
				goExit = exitErr.ExitCode()
			} else {
				t.Fatalf("run go verify-urls: %v", goErr)
			}
		}

		if pyExit != goExit {
			t.Fatalf("exit mismatch py=%d go=%d\npython:\n%s\ngo:\n%s", pyExit, goExit, pyOut, goOut)
		}
		if pyExit != 2 {
			t.Fatalf("expected exit 2, got %d\npython:\n%s\ngo:\n%s", pyExit, pyOut, goOut)
		}
		for name, out := range map[string]string{"python": string(pyOut), "go": string(goOut)} {
			if !strings.Contains(out, "usage error") && !strings.Contains(out, "unknown argument") {
				t.Fatalf("%s output missing usage/unknown-argument signal:\n%s", name, out)
			}
		}
	})

	t.Run("no-urls-pass", func(t *testing.T) {
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Title\n\nNo links here.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "docs", "README.md"), []byte("# Docs\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyOut, goOut, exits := runVerifyURLs(t, root, goDir, pythonScript)
		want := "verify-urls: PASS (0 unique URLs reachable)\n"
		if exits != 0 || pyOut != want || goOut != want {
			t.Fatalf("expected matching pass; py=%d go=%d\nwant:\n%s\npython:\n%s\ngo:\n%s", exits/100, exits%100, want, pyOut, goOut)
		}
	})
}
