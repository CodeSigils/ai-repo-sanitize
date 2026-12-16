package sanitize

import "fmt"

type RewriteScopeReport struct {
	RefScope          RefScopeReport
	ReachableCommits  int
	CandidateMessages int
}

func analyzeRewriteScope(dir string) (RewriteScopeReport, error) {
	if err := requireRepo(dir); err != nil {
		return RewriteScopeReport{}, err
	}
	scope, err := reportRefScope(dir)
	if err != nil {
		return RewriteScopeReport{}, err
	}
	_, shaList, err := revListCommitIDs(dir, "--all")
	if err != nil {
		return RewriteScopeReport{}, err
	}
	candidates, err := planMessageRewrites(dir)
	if err != nil {
		return RewriteScopeReport{}, err
	}
	return RewriteScopeReport{
		RefScope:          scope,
		ReachableCommits:  len(shaList),
		CandidateMessages: len(candidates),
	}, nil
}

func (r RewriteScopeReport) String() string {
	return fmt.Sprintf("refs(branches=%d,tags=%d,remotes=%d,notes=%d,replace=%d,symbolic=%d,other=%d) commits=%d candidates=%d unsupported=%v", len(r.RefScope.Branches), len(r.RefScope.Tags), len(r.RefScope.Remotes), len(r.RefScope.Notes), len(r.RefScope.Replace), len(r.RefScope.Symbolic), len(r.RefScope.Other), r.ReachableCommits, r.CandidateMessages, r.RefScope.HasUnsupported)
}
