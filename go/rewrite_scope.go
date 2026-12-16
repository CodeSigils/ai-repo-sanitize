package sanitize

import (
	"bytes"
	"fmt"
)

type RewriteScopeReport struct {
	RefScope          RefScopeReport
	ReachableCommits  int
	CandidateMessages int
}

func AnalyzeRewriteScope(dir string) (RewriteScopeReport, error) {
	if err := requireRepo(dir); err != nil {
		return RewriteScopeReport{}, err
	}
	beforeRefs, err := refFingerprint(dir)
	if err != nil {
		return RewriteScopeReport{}, err
	}
	scope := classifyRefScope(beforeRefs)
	_, shaList, err := revListCommitIDs(dir, "--all")
	if err != nil {
		return RewriteScopeReport{}, err
	}
	if len(shaList) == 0 {
		return RewriteScopeReport{}, fmt.Errorf("no reachable commits to scan")
	}
	objs, err := readCommitObjectsBatch(dir, shaList)
	if err != nil {
		return RewriteScopeReport{}, err
	}
	candidates := 0
	for i := range shaList {
		if !bytes.Equal(objs[i].Message, stripAttribution(objs[i].Message)) {
			candidates++
		}
	}
	afterRefs, err := refFingerprint(dir)
	if err != nil {
		return RewriteScopeReport{}, err
	}
	if !sameRefFingerprint(beforeRefs, afterRefs) {
		return RewriteScopeReport{}, fmt.Errorf("ref snapshot changed during scope analysis")
	}
	return RewriteScopeReport{
		RefScope:          scope,
		ReachableCommits:  len(shaList),
		CandidateMessages: candidates,
	}, nil
}

func sameRefFingerprint(a, b map[string]refInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for name, av := range a {
		bv, ok := b[name]
		if !ok || av != bv {
			return false
		}
	}
	return true
}

func (r RewriteScopeReport) String() string {
	return fmt.Sprintf("refs(branches=%d,tags=%d,remotes=%d,notes=%d,replace=%d,symbolic=%d,other=%d) commits=%d candidates=%d unsupported=%v", len(r.RefScope.Branches), len(r.RefScope.Tags), len(r.RefScope.Remotes), len(r.RefScope.Notes), len(r.RefScope.Replace), len(r.RefScope.Symbolic), len(r.RefScope.Other), r.ReachableCommits, r.CandidateMessages, r.RefScope.HasUnsupported)
}
