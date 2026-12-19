package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type pull struct {
	URL, Author, Review, Base string
	Created, Updated          time.Time
}

func parsePulls(data []byte) ([]pull, error) {
	var rows []struct {
		Number *int    `json:"number"`
		URL    *string `json:"url"`
		Author *struct {
			Login *string `json:"login"`
		} `json:"author"`
		Created *string `json:"createdAt"`
		Updated *string `json:"updatedAt"`
		Review  *string `json:"reviewDecision"`
		Base    *string `json:"baseRefName"`
		Head    *string `json:"headRefName"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, fmt.Errorf("GitHub CLI did not return a pull-request list")
	}
	var result []pull
	for _, r := range rows {
		if r.Author == nil || r.Author.Login == nil {
			return nil, fmt.Errorf("pull request author is missing")
		}
		if r.Number == nil || r.URL == nil || r.Created == nil || r.Updated == nil || r.Review == nil || r.Base == nil || r.Head == nil {
			return nil, fmt.Errorf("pull request metadata is incomplete")
		}
		created, err := time.Parse(time.RFC3339Nano, *r.Created)
		if err != nil {
			return nil, err
		}
		updated, err := time.Parse(time.RFC3339Nano, *r.Updated)
		if err != nil {
			return nil, err
		}
		result = append(result, pull{*r.URL, *r.Author.Login, *r.Review, *r.Base, created, updated})
	}
	return result, nil
}

func days(old, now time.Time) int {
	n := int(now.Sub(old).Hours() / 24)
	if n < 0 {
		return 0
	}
	return n
}

func findings(pulls []pull, branch string, now time.Time) []string {
	var result []string
	for _, p := range pulls {
		created, updated := days(p.Created, now), days(p.Updated, now)
		if strings.Contains(strings.ToLower(p.Author), "dependabot") && created >= 7 {
			result = append(result, fmt.Sprintf("%s: Dependabot PR open for %d day(s)", p.URL, created))
		}
		if p.Base != branch {
			result = append(result, fmt.Sprintf("%s: targets '%s', not '%s'", p.URL, p.Base, branch))
		}
		if created >= 14 && p.Review == "" {
			result = append(result, fmt.Sprintf("%s: no review after %d day(s)", p.URL, created))
		}
		if updated >= 14 {
			result = append(result, fmt.Sprintf("%s: no update for %d day(s)", p.URL, updated))
		}
	}
	return result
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

func summary(lines []string) error {
	path, ok := os.LookupEnv("GITHUB_STEP_SUMMARY")
	if !ok {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0666)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprint(f, "## Pull-request hygiene\n\n"); err == nil {
		for _, line := range lines {
			if _, err = fmt.Fprintf(f, "- %s\n", line); err != nil {
				break
			}
		}
	}
	returnErr := f.Close()
	if err != nil {
		return err
	}
	return returnErr
}

func run() int {
	data, err := gh("repo", "view", "--json", "nameWithOwner,defaultBranchRef")
	var repo struct {
		Name    *string `json:"nameWithOwner"`
		Default *struct {
			Name *string `json:"name"`
		} `json:"defaultBranchRef"`
	}
	if err == nil {
		err = json.Unmarshal(data, &repo)
	}
	if err == nil && (repo.Name == nil || repo.Default == nil || repo.Default.Name == nil) {
		err = fmt.Errorf("repository metadata is incomplete")
	}
	if err == nil {
		data, err = gh("pr", "list", "--repo", *repo.Name, "--state", "open", "--limit", "1000", "--json", "number,url,author,createdAt,updatedAt,reviewDecision,baseRefName,headRefName")
	}
	var pulls []pull
	if err == nil {
		pulls, err = parsePulls(data)
	}
	if err == nil && len(pulls) >= 1000 {
		err = fmt.Errorf("reached the open pull-request limit; refusing to report a partial hygiene audit")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "check-pr-hygiene: could not query pull requests: %v\n", err)
		return 2
	}
	problems := findings(pulls, *repo.Default.Name, time.Now())
	var lines []string
	for _, problem := range problems {
		line := "FAIL: " + problem
		fmt.Fprintln(os.Stderr, line)
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		lines = []string{"PASS: no pull-request hygiene findings"}
		fmt.Println("check-pr-hygiene:", lines[0])
	}
	if err := summary(lines); err != nil {
		fmt.Fprintf(os.Stderr, "check-pr-hygiene: could not write summary: %v\n", err)
		return 2
	}
	if len(problems) > 0 {
		return 1
	}
	return 0
}

func main() { os.Exit(run()) }
