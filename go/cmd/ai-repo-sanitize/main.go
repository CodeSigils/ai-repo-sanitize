package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	sanitize "github.com/CodeSigils/ai-repo-sanitize/go"
)

func main() { os.Exit(run(os.Args[1:])) }

type outputWriter struct {
	writer io.Writer
	err    error
}

func (w *outputWriter) Write(data []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.writer.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, err
}

func run(args []string) int { return runWithOutput(args, os.Stdout) }

func runWithOutput(args []string, writer io.Writer) (result int) {
	out := &outputWriter{writer: writer}
	defer func() {
		if out.err != nil {
			fmt.Fprintln(os.Stderr, "error: write output:", out.err)
			result = 1
		}
	}()
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(out, "ai-repo-sanitize 0.1.0")
		return 0
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, "usage: ai-repo-sanitize [--version] [--help] {check|preview|scope|preflight|rewrite} [options]")
		fmt.Fprintln(out, "commands: check, preview, scope, preflight, rewrite")
		return 0
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: ai-repo-sanitize {check|preview|scope|preflight|rewrite} [options]")
		return 2
	}
	mode := args[0]
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	path := flags.String("path", ".", "work tree")
	format := "text"
	branch, remote, backup := "master", "", ""
	push, nudge := false, false
	switch mode {
	case "check", "preview", "scope", "preflight":
		flags.StringVar(&format, "format", "text", "text or json")
	case "rewrite":
		flags.StringVar(&branch, "branch", "master", "branch to rewrite")
		flags.StringVar(&remote, "remote-url", "", "backup and push remote")
		flags.StringVar(&backup, "backup-dir", "", "backup directory")
		flags.BoolVar(&push, "push", false, "publish rewritten history")
		flags.BoolVar(&nudge, "nudge-cache", false, "request cache nudge")
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", mode)
		return 2
	}
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || (format != "text" && format != "json") {
		fmt.Fprintln(os.Stderr, "invalid arguments")
		return 2
	}
	switch mode {
	case "check":
		count, commits, err := sanitize.Check(*path)
		if err != nil {
			return failed(err)
		}
		if format == "json" {
			if err := json.NewEncoder(out).Encode(map[string]any{"command": "check", "offending_commits": commits, "scanned_commit_count": count, "schema_version": 1, "scope": "all_refs"}); err != nil {
				if out.err == nil {
					out.err = err
				}
				return 1
			}
		} else {
			fmt.Fprintf(out, "%d commit(s) scanned across all refs, %d with AI attribution\n", count, len(commits))
			printCommits(out, commits)
		}
		if len(commits) != 0 {
			return 1
		}
		return 0
	case "scope":
		r, err := sanitize.AnalyzeRewriteScope(*path)
		if err != nil {
			return failed(err)
		}
		if format == "json" {
			if err := json.NewEncoder(out).Encode(map[string]any{
				"command":            "scope",
				"schema_version":     1,
				"reachable_commits":  r.ReachableCommits,
				"candidate_messages": r.CandidateMessages,
				"ref_scope": map[string]any{
					"branches":        r.RefScope.Branches,
					"tags":            r.RefScope.Tags,
					"remotes":         r.RefScope.Remotes,
					"notes":           r.RefScope.Notes,
					"replace":         r.RefScope.Replace,
					"symbolic":        r.RefScope.Symbolic,
					"other":           r.RefScope.Other,
					"has_unsupported": r.RefScope.HasUnsupported,
				},
			}); err != nil {
				if out.err == nil {
					out.err = err
				}
				return 1
			}
		} else {
			fmt.Fprintf(out, "reachable commits: %d\n", r.ReachableCommits)
			fmt.Fprintf(out, "candidate messages: %d\n", r.CandidateMessages)
			fmt.Fprintf(out, "ref scope: %s\n", r.String())
		}
		if r.RefScope.HasUnsupported {
			return 1
		}
		return 0
	case "preview":
		commits, err := sanitize.Preview(*path)
		if err != nil {
			return failed(err)
		}
		if format == "json" {
			if err := json.NewEncoder(out).Encode(map[string]any{"command": "preview", "matching_commits": commits, "schema_version": 1, "scope": "all_refs"}); err != nil {
				if out.err == nil {
					out.err = err
				}
				return 1
			}
		} else {
			fmt.Fprintf(out, "%d commit(s) would change across all refs:\n", len(commits))
			printCommits(out, commits)
		}
		return 0
	case "preflight":
		r, err := sanitize.PreflightLocalBranchRewrite(*path)
		if err != nil {
			return failed(err)
		}
		if format == "json" {
			if err := json.NewEncoder(out).Encode(map[string]any{
				"command":            "preflight",
				"schema_version":     1,
				"scope":              "local_branch_refs",
				"planned_branches":   r.PlannedBranches,
				"changed_branches":   r.ChangedBranches,
				"unchanged_branches": r.UnchangedBranches,
				"total_updates":      r.TotalUpdates,
				"ref_scope": map[string]any{
					"branches":        r.Scope.Branches,
					"tags":            r.Scope.Tags,
					"remotes":         r.Scope.Remotes,
					"notes":           r.Scope.Notes,
					"replace":         r.Scope.Replace,
					"symbolic":        r.Scope.Symbolic,
					"other":           r.Scope.Other,
					"has_unsupported": r.Scope.HasUnsupported,
				},
			}); err != nil {
				if out.err == nil {
					out.err = err
				}
				return 1
			}
		} else {
			fmt.Fprintf(out, "planned branches: %d\n", len(r.PlannedBranches))
			fmt.Fprintf(out, "changed branches: %d\n", len(r.ChangedBranches))
			fmt.Fprintf(out, "unchanged branches: %d\n", len(r.UnchangedBranches))
			fmt.Fprintf(out, "total updates: %d\n", r.TotalUpdates)
			fmt.Fprintf(out, "ref scope: branches=%d tags=%d remotes=%d notes=%d replace=%d symbolic=%d other=%d unsupported=%v\n", len(r.Scope.Branches), len(r.Scope.Tags), len(r.Scope.Remotes), len(r.Scope.Notes), len(r.Scope.Replace), len(r.Scope.Symbolic), len(r.Scope.Other), r.Scope.HasUnsupported)
		}
		return 0
	default:
		report, err := sanitize.Rewrite(sanitize.Plan{Work: *path, Branch: branch, Remote: remote, Backup: backup, Push: push, Nudge: nudge})
		if err != nil {
			return failed(err)
		}
		fmt.Fprintf(out, "preview: %d commit(s) flagged\n", len(report.Preview))
		fmt.Fprintf(out, "verify: tree unchanged (%s...), messages only\n", short(report.Before))
		fmt.Fprintln(out, "verify: clean - no attribution found")
		if report.Pushed {
			fmt.Fprintf(out, "pushed: %s via --force-with-lease\n", branch)
		}
		if report.HaveContributors {
			names := report.Contributors
			if len(names) > 10 {
				names = names[:10]
			}
			result := strings.Join(names, ", ")
			if result == "" {
				result = "(empty)"
			}
			fmt.Fprintln(out, "contributors snapshot:", result)
		}
		return 0
	}
}
func failed(err error) int { fmt.Fprintln(os.Stderr, "error:", err); return 1 }
func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
func printCommits(out io.Writer, commits []sanitize.Commit) {
	for _, c := range commits {
		fmt.Fprintf(out, "  %s %s\n", short(c.SHA), c.Subject)
	}
}
