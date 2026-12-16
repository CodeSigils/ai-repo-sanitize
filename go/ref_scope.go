package sanitize

import (
	"fmt"
	"sort"
	"strings"
)

type RefScopeReport struct {
	Branches       []string
	Tags           []string
	Remotes        []string
	Notes          []string
	Replace        []string
	Symbolic       []string
	Other          []string
	HasUnsupported bool
}

func classifyRefScope(refs map[string]refInfo) RefScopeReport {
	r := RefScopeReport{}
	for name, info := range refs {
		if info.symref != "" {
			r.Symbolic = append(r.Symbolic, name)
			continue
		}
		switch {
		case strings.HasPrefix(name, "refs/heads/"):
			r.Branches = append(r.Branches, name)
		case strings.HasPrefix(name, "refs/tags/"):
			r.Tags = append(r.Tags, name)
		case strings.HasPrefix(name, "refs/remotes/"):
			r.Remotes = append(r.Remotes, name)
		case strings.HasPrefix(name, "refs/notes/"):
			r.Notes = append(r.Notes, name)
		case strings.HasPrefix(name, "refs/replace/"):
			r.Replace = append(r.Replace, name)
		default:
			r.Other = append(r.Other, name)
		}
	}
	sort.Strings(r.Branches)
	sort.Strings(r.Tags)
	sort.Strings(r.Remotes)
	sort.Strings(r.Notes)
	sort.Strings(r.Replace)
	sort.Strings(r.Symbolic)
	sort.Strings(r.Other)
	r.HasUnsupported = len(r.Tags) > 0 || len(r.Remotes) > 0 || len(r.Notes) > 0 || len(r.Replace) > 0 || len(r.Symbolic) > 0 || len(r.Other) > 0
	return r
}

func reportRefScope(dir string) (RefScopeReport, error) {
	if err := requireRepo(dir); err != nil {
		return RefScopeReport{}, err
	}
	refs, err := refFingerprint(dir)
	if err != nil {
		return RefScopeReport{}, err
	}
	return classifyRefScope(refs), nil
}

func (r RefScopeReport) UnsupportedSummary() string {
	parts := []string{}
	if len(r.Tags) > 0 {
		parts = append(parts, fmt.Sprintf("tags=%d", len(r.Tags)))
	}
	if len(r.Remotes) > 0 {
		parts = append(parts, fmt.Sprintf("remotes=%d", len(r.Remotes)))
	}
	if len(r.Notes) > 0 {
		parts = append(parts, fmt.Sprintf("notes=%d", len(r.Notes)))
	}
	if len(r.Replace) > 0 {
		parts = append(parts, fmt.Sprintf("replace=%d", len(r.Replace)))
	}
	if len(r.Symbolic) > 0 {
		parts = append(parts, fmt.Sprintf("symbolic=%d", len(r.Symbolic)))
	}
	if len(r.Other) > 0 {
		parts = append(parts, fmt.Sprintf("other=%d", len(r.Other)))
	}
	return strings.Join(parts, ",")
}
