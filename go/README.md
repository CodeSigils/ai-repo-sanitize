# Go implementation under evaluation

This directory contains a parallel implementation for evaluating a potential
Go migration. The existing Python package and release workflow remain the
supported implementation while parity and distribution are assessed. The Go
binary supports `check`, `preview`, `scope` (read-only ref/candidate report),
`preflight` (experimental local-branch rewrite preflight), and `rewrite`; rewriting still invokes
`git-filter-repo`, whose message callback requires Python.

The preferred migration target retains that dependency for rewrites. The
[active migration plan](../docs/reference/go-migration-contract.md#active-migration-plan-go-with-filter-repo)
sets out parity, safety, dependency, distribution and cutover gates. Python
sanitize remains authoritative until those gates are met and cutover is approved.

The experimental preflight uses a disposable clone and refuses shallow histories,
staged, unstaged or untracked changes, and certain Git environment overrides.
See its isolation evidence and remaining limits in the
[rewrite design](../docs/reference/python-free-rewrite-design.md#source-ref-transaction--publish-lease-plan-partially-prototyped-not-wired)
before using it.

Contributors should follow the [Go quality standard](../docs/reference/go-quality-standard.md)
alongside the migration contract and the existing validation gates.

For `rewrite --push`, both local implementations require the selected local
branch to match the backup's branch tip, and the origin fetch and push URLs
must each match the backup source.
It rejects relative local remote paths, and its push uses the backed-up commit
as an explicit lease. These checks can reject equivalent URL spellings and do
not establish complete remote identity or race safety.

The Go rewrite checks tree equality for every local branch present before the
rewrite. It does not yet verify every historical commit or tag tree at runtime.
It passes a captured list of refs to filter-repo with replacement lookup
disabled. This uses filter-repo's partial mode: old history can remain in
reflogs or objects, origin is retained, and automatic garbage collection is
skipped. A replacement ref introduced immediately before filtering is retained
in one tested scenario, and the post-rewrite scan then refuses publication.
Other concurrent ref changes and partial-mode effects require further review.
It also refuses to rewrite a shallow repository, where the available history
is incomplete. Read-only scans still operate on the locally available history.
Rewrite also refuses staged, unstaged, and untracked changes reported by Git;
ignored files are not included in this check.
Check and preview refuse commit objects containing NUL bytes, which formatted
Git logs can truncate. Each scan uses the IDs captured before this check;
later ref changes are not necessarily included. Scans refuse existing Git
replacement refs and disable replacement lookup during the scan.

For `--nudge-cache`, both local implementations restrict API operations
to github.com, check the backup and origin target and the current default
branch, and refuses to reuse an existing scratch ref. Scratch deletion is
lease-protected. A subprocess test exercises SIGTERM with a fake `gh` and a
local bare remote. Concurrent default-branch changes, other signal timings,
and actual GitHub integration have not yet been verified.

From this directory, run `gofmt -l .`, `go test ./...`, and `go vet ./...`. The
end-to-end rewrite test requires `git-filter-repo` on `PATH` and otherwise
skips. From the repository root, `PATH="$PWD/.venv/bin:$PATH" go -C go test ./...`
uses the development environment's installed tool when available. Run the
existing repository validation gate as well.

The experimental Go tests and vet run in CI; the Go implementation is not
wired into release artifacts. Before
replacing the supported CLI, validate the full CLI, error and output contract,
cross-platform behavior, repository formats, recovery paths, platform API and
signal handling, dependencies, and distribution. Test history rewrites only
against disposable local repositories and remotes.
