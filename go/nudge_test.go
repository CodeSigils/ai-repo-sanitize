package sanitize

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGitHubNudgeTarget(t *testing.T) {
	cases := []struct {
		remote string
		ok     bool
	}{
		{"https://github.com/owner/repo.git", true},
		{"ssh://git@github.com/owner/repo.git", true},
		{"git@github.com:owner/repo.git", true},
		{"https://github.com.evil.example/owner/repo", false},
		{"https://other.example/owner/repo", false},
		{"https://github.com/owner/repo?other=1", false},
		{"https://github.com/owner/repo/extra", false},
		{"https://github.com/owner/%2e%2e", false},
		{"https://user:password@github.com/owner/repo", false},
		{"git@other.example:owner/repo", false},
		{"/tmp/owner/repo", false},
	}
	for _, c := range cases {
		t.Run(c.remote, func(t *testing.T) {
			owner, repo, ok := githubTarget(c.remote)
			if ok != c.ok {
				t.Fatalf("got %q/%q valid=%v", owner, repo, ok)
			}
			if ok && (owner != "owner" || repo != "repo") {
				t.Fatalf("wrong target %q/%q", owner, repo)
			}
		})
	}
}

func TestNudgeRecovery(t *testing.T) {
	cases := []struct {
		name              string
		cancelAfterPush   bool
		cancelAfterSwitch bool
		failPush          bool
		failSwitch        bool
		failRestore       bool
		failDelete        bool
		want              []string
		wantErr           string
	}{
		{name: "success", want: []string{"push", "patch:scratch", "patch:main", "delete"}},
		{name: "push fails", failPush: true, want: []string{"push"}, wantErr: "push scratch"},
		{name: "cancel after push", cancelAfterPush: true, want: []string{"push", "delete"}, wantErr: "context canceled"},
		{name: "cancel after switch", cancelAfterSwitch: true, want: []string{"push", "patch:scratch", "patch:main", "delete"}, wantErr: "context canceled"},
		{name: "uncertain switch", failSwitch: true, want: []string{"push", "patch:scratch", "patch:main", "delete"}, wantErr: "switch default"},
		{name: "restore fails", failRestore: true, want: []string{"push", "patch:scratch", "patch:main"}, wantErr: "scratch branch retained"},
		{name: "delete fails", failDelete: true, want: []string{"push", "patch:scratch", "patch:main", "delete"}, wantErr: "delete scratch branch"},
		{name: "switch and restore fail", failSwitch: true, failRestore: true, want: []string{"push", "patch:scratch", "patch:main"}, wantErr: "scratch branch retained"},
		{name: "switch and delete fail", failSwitch: true, failDelete: true, want: []string{"push", "patch:scratch", "patch:main", "delete"}, wantErr: "switch default"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls []string
			push := func() error {
				calls = append(calls, "push")
				if c.cancelAfterPush {
					cancel()
				}
				if c.failPush {
					return errors.New("push failed")
				}
				return nil
			}
			patch := func(value string) error {
				calls = append(calls, "patch:"+value)
				if value == "scratch" {
					if c.cancelAfterSwitch {
						cancel()
					}
					if c.failSwitch {
						return errors.New("switch failed")
					}
				}
				if value == "main" && c.failRestore {
					return errors.New("restore failed")
				}
				return nil
			}
			remove := func() error {
				calls = append(calls, "delete")
				if c.failDelete {
					return errors.New("delete failed")
				}
				return nil
			}
			delay := time.Duration(0)
			if c.cancelAfterSwitch {
				delay = time.Hour
			}
			err := runNudge(ctx, "main", "scratch", push, patch, remove, delay)
			if !reflect.DeepEqual(calls, c.want) {
				t.Fatalf("calls %v want %v", calls, c.want)
			}
			if c.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("error %v want %s", err, c.wantErr)
			}
			if c.name == "switch and delete fail" && !strings.Contains(err.Error(), "delete failed") {
				t.Fatalf("cleanup failure missing: %v", err)
			}
		})
	}
}
