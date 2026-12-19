package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

type check struct{ Name, State string }
type pullRequest struct {
	URL                 string
	Draft               bool
	Base, Merge, Review string
	Checks              []check
}

func parsePull(data []byte) (pullRequest, error) {
	var raw struct {
		URL    *string            `json:"url"`
		Draft  *bool              `json:"isDraft"`
		Base   *string            `json:"baseRefName"`
		Merge  *string            `json:"mergeStateStatus"`
		Review *string            `json:"reviewDecision"`
		Checks *[]json.RawMessage `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return pullRequest{}, err
	}
	if raw.URL == nil || raw.Draft == nil || raw.Base == nil || raw.Merge == nil || raw.Checks == nil {
		return pullRequest{}, fmt.Errorf("pull-request metadata is incomplete")
	}
	p := pullRequest{URL: *raw.URL, Draft: *raw.Draft, Base: *raw.Base, Merge: *raw.Merge}
	if raw.Review != nil {
		p.Review = *raw.Review
	}
	for _, item := range *raw.Checks {
		var c struct {
			Kind       string  `json:"__typename"`
			Name       *string `json:"name"`
			Status     *string `json:"status"`
			Conclusion *string `json:"conclusion"`
			Context    *string `json:"context"`
			State      *string `json:"state"`
		}
		if err := json.Unmarshal(item, &c); err != nil {
			return p, err
		}
		switch c.Kind {
		case "CheckRun":
			if c.Name == nil || c.Status == nil {
				return p, fmt.Errorf("check run metadata is incomplete")
			}
			state := *c.Status
			if c.Conclusion != nil {
				state = *c.Conclusion
			}
			p.Checks = append(p.Checks, check{*c.Name, state})
		case "StatusContext":
			if c.Context == nil || c.State == nil {
				return p, fmt.Errorf("status context metadata is incomplete")
			}
			p.Checks = append(p.Checks, check{*c.Context, *c.State})
		default:
			return p, fmt.Errorf("unknown pull-request status-check type")
		}
	}
	return p, nil
}

func findings(p pullRequest, branch string, approval bool) []string {
	var problems []string
	if p.Draft {
		problems = append(problems, "is still a draft")
	}
	if p.Base != branch {
		problems = append(problems, fmt.Sprintf("targets '%s', not '%s'", p.Base, branch))
	}
	if p.Merge != "CLEAN" {
		problems = append(problems, fmt.Sprintf("merge state is '%s', not 'CLEAN'", p.Merge))
	}
	if len(p.Checks) == 0 {
		problems = append(problems, "has no reported status checks")
	}
	for _, c := range p.Checks {
		if c.State != "SUCCESS" && c.State != "NEUTRAL" && c.State != "SKIPPED" {
			problems = append(problems, fmt.Sprintf("check '%s' is '%s'", c.Name, c.State))
		}
	}
	if approval && p.Review != "APPROVED" {
		problems = append(problems, "does not have an approved review")
	}
	return problems
}

func gh(args ...string) ([]byte, error) {
	cmd := exec.Command("gh", args...)
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok && len(e.Stderr) > 0 {
			return nil, fmt.Errorf("%s", strings.TrimSpace(string(e.Stderr)))
		}
		return nil, err
	}
	return out, nil
}

func run(args []string) int {
	number := ""
	approval := false
	for _, arg := range args {
		if arg == "--require-approval" {
			approval = true
			continue
		}
		if number != "" {
			fmt.Fprintln(os.Stderr, "check-pr-readiness: invalid arguments")
			return 2
		}
		if _, err := strconv.Atoi(arg); err != nil {
			fmt.Fprintln(os.Stderr, "check-pr-readiness: invalid pull-request number")
			return 2
		}
		number = arg
	}
	if number == "" {
		fmt.Fprintln(os.Stderr, "check-pr-readiness: pull-request number required")
		return 2
	}
	data, err := gh("pr", "view", number, "--json", "url,isDraft,baseRefName,mergeStateStatus,reviewDecision,statusCheckRollup")
	var p pullRequest
	if err == nil {
		p, err = parsePull(data)
	}
	var repository struct {
		Default *struct {
			Name *string `json:"name"`
		} `json:"defaultBranchRef"`
	}
	if err == nil {
		data, err = gh("repo", "view", "--json", "defaultBranchRef")
	}
	if err == nil {
		err = json.Unmarshal(data, &repository)
	}
	if err == nil && (repository.Default == nil || repository.Default.Name == nil) {
		err = fmt.Errorf("repository default branch is missing")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "check-pr-readiness: could not query pull request: %v\n", err)
		return 2
	}
	problems := findings(p, *repository.Default.Name, approval)
	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Fprintf(os.Stderr, "FAIL: %s: %s\n", p.URL, problem)
		}
		return 1
	}
	fmt.Printf("check-pr-readiness: PASS: %s is ready for a maintainer merge\n", p.URL)
	return 0
}

func main() { os.Exit(run(os.Args[1:])) }
