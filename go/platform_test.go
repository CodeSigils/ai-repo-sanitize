package sanitize

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestContributorsRetriesTransportError(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("authorization header missing")
		}
		if calls == 1 {
			return nil, errors.New("temporary network failure")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`[{"login":"alice"},{"login":""}]`))}, nil
	})}
	users, err := contributorsFrom(client, "https://example.invalid/contributors", "fixture-token")
	if err != nil || calls != 2 || len(users) != 1 || users[0] != "alice" {
		t.Fatalf("users=%v calls=%d err=%v", users, calls, err)
	}
}

func TestContributorsDoesNotRetryHTTPError(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 403, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("denied"))}, nil
	})}
	_, err := contributorsFrom(client, "https://example.invalid/contributors", "")
	if err == nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

type failedReader struct{}

func (failedReader) Read([]byte) (int, error) { return 0, errors.New("response interrupted") }

func TestContributorsRetriesResponseReadFailure(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		var body io.Reader = failedReader{}
		if calls == 2 {
			body = strings.NewReader(`[{"login":"alice"}]`)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(body)}, nil
	})}
	users, err := contributorsFrom(client, "https://example.invalid/contributors", "")
	if err != nil || calls != 2 || len(users) != 1 || users[0] != "alice" {
		t.Fatalf("users=%v calls=%d err=%v", users, calls, err)
	}
}

func TestContributorsRejectsInvalidOrOversizedResponse(t *testing.T) {
	for _, body := range []string{`invalid`, `[]` + strings.Repeat(" ", 4<<20)} {
		calls := 0
		client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		if _, err := contributorsFrom(client, "https://example.invalid/contributors", ""); err == nil || calls != 1 {
			t.Fatalf("response length=%d calls=%d err=%v", len(body), calls, err)
		}
	}
}

func TestContributorTokenPrecedence(t *testing.T) {
	t.Setenv("GH_TOKEN", "preferred")
	t.Setenv("GITHUB_TOKEN", "fallback")
	if got := contributorToken(); got != "preferred" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("GH_TOKEN", "")
	if got := contributorToken(); got != "fallback" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("GITHUB_TOKEN", "")
	if got := contributorToken(); got != "" {
		t.Fatalf("got %q", got)
	}
}
