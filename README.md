# ai-repo-sanitize

> Last reviewed: 2026-12-30

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![CI](https://github.com/CodeSigils/ai-repo-sanitize/actions/workflows/ci.yml/badge.svg)](https://github.com/CodeSigils/ai-repo-sanitize/actions/workflows/ci.yml)
[![CodeQL](https://github.com/CodeSigils/ai-repo-sanitize/actions/workflows/github-code-scanning/codeql/badge.svg)](https://github.com/CodeSigils/ai-repo-sanitize/actions/workflows/github-code-scanning/codeql)

Find AI credits in Git commit messages, review uncertain matches, and remove
approved lines from a disposable clone. `check` and `preview` are read-only.
**`rewrite` changes local history in place**, even without `--push`.

This tool grew out of [an unexpected co-author credit on GitHub](https://codesigils.github.io/AI/Agent-Work/when-an-ai-signs-your-commits/#a-safer-recovery-process).
It works on message text such as `Co-authored-by: Claude <noreply@anthropic.com>`.
It does not change author identities or guarantee a GitHub sidebar refresh.
To prevent new credit, start with [agent instructions](#agent-instructions),
[hooks](#hooks) and [CI](#use-in-downstream-ci).

> **v0.3.1 safety update** — Use a fresh disposable clone and a clean Git
> environment. v0.3.0 can lose a pending merge or change the stash stack.
> Before retrying an interrupted run, [inspect the mirror, marker and remote](MAINTENANCE.md#logging-and-state).
> See the [rewrite preconditions](#rewrite-a-disposable-clone).
>
> **Upgrading from v0.2.0** — v0.3.0 narrows automatic removal and requires
> exact line approvals for ambiguous credits. Use a full clone for history
> checks. GitHub contributor lookup now requires `--check-contributors` and
> a successful push. Read the [matching rules](#matching-and-review)
> before running an existing rewrite command.

## How a rewrite works

```mermaid
flowchart TD
    Start["Check pending work, branch and options"] --> Scan{"Any matching commits?"}
    Scan -->|No| Skip["Leave history and remote unchanged"]
    Scan -->|Yes| Consent{"Required approvals present?"}
    Consent -->|No| Stop["Stop before filtering"]
    Consent -->|Yes| Backup["Validate scope and backup if requested"]
    Backup --> Filter["Rewrite captured local and fetched refs"]
    Filter --> Verify{"History verified and residual scan clean?"}
    Verify -->|No| Recover["Stop before push and inspect the clone"]
    Verify -->|Yes| Push{"Push requested?"}
    Push -->|No| Local["Report local changes"]
    Push -->|Yes| Publish["Push one changed branch with an explicit lease"]
    Publish --> Inspect["Check a fresh clone for remaining matches"]
```

Run `preview` first to see which lines need review. The diagram shows the
normal flow. A failed safety check stops the run. Publishing requires a
verified mirror backup and a match on the selected branch. The final fresh
clone check is an operator step. See [recovery by phase](MAINTENANCE.md#logging-and-state)
if a run stops after filtering or during publication.

## Modes

| Command | What it does | Safe by default |
| --- | --- | --- |
| `check` | Scans reachable history or one proposed message with `--message-file` | Read-only |
| `preview` | Lists matching commits reachable from all local and fetched refs | Read-only |
| `rewrite` | Filters matching commit messages and verifies history before optional publication | Blocks signature loss by default. Requires `--push` to publish |

### Matching and review

The [shared policy](src/ai_repo_sanitize/patterns.py) checks complete
lines. It recognizes standalone branding for Sisyphus, Claude, OpenCode,
Codex, Copilot, Cursor and Devin, plus co-author lines with matching
display names or account handles. Ordinary prose such as “Fix reports
generated with Python” and a name such as “Devin Smith” do not match just
because they contain those words.

Detection and deletion have different thresholds. The hook and `check`
flag candidates. Automatic removal is limited to recognized branding and
specific reviewed name/address pairs in a trailing block separated from the
subject or body by a blank line. A candidate in the subject, body or an
unverified co-author line stops the entire rewrite for review. For each
ambiguous line, `preview` shows the full commit ID, one-based line number
and reason. Inspect that exact message before deciding. If it credits a
human, leave the line intact and stop the automatic rewrite. For confirmed
agent credit, pass `--approve-removal FULL_SHA:LINE` once for each reviewed
line. Stale or extra approvals fail. This option is separate from consent
to signature loss.

## Run without installing

Requirements: `git`, Python 3.10 or newer, and
[uv](https://docs.astral.sh/uv/). The examples on this page require the
`v0.3.1` tag to be published. To test a candidate before publication,
[run from source](#run-from-source).

```bash
uvx --from git+https://github.com/CodeSigils/ai-repo-sanitize@v0.3.1 \
  ai-repo-sanitize check --path .
```

`uvx` downloads the named GitHub revision (a release tag in this example),
runs `ai-repo-sanitize` in a temporary isolated environment, then leaves no
persistent tool installation. Replace `@v0.3.1` with a later released tag or a
full 40-character commit SHA; do not track `master` in automation.

## Run from source

From a checkout of this project, run `uv run --locked ai-repo-sanitize --help`
or install the checkout with `uv tool install .` to use the commands below
in another repository. Git and Python 3.10+ are required.

`check` and `preview` use Git and the Python standard library. `rewrite` also
requires [git-filter-repo](https://github.com/newren/git-filter-repo) on
`PATH`. The development group includes it for `uv run` and integration tests.
For a standalone installation, run `uv tool install git-filter-repo` separately.

## Quickstart

### Inspect a full clone

```bash
ai-repo-sanitize check --path .          # exits 1 on a match or failure
ai-repo-sanitize preview --path .        # lists matches and review decisions
ai-repo-sanitize preview --path . --format json
```

### Rewrite a disposable clone

**Use a fresh disposable clone.** Leave pending operations, stashes,
ignored files and submodule edits in the original repository. A clean
status can hide them. A mirror of refs can miss older stash entries.
[Published v0.3.0 lacks these safeguards](RESEARCH.md#unfinished-merges-and-stashes).
Keep other writers out of the clone throughout the run.

Run this example from the root of a fresh clone after reviewing the matches.
Verify the origin URL contains no credentials. Choose an unused backup path
outside the worktree and replace `main` with your local branch name.
The CLI defaults to `master` when `--branch` is omitted.

```bash
ai-repo-sanitize rewrite --path . --branch main \
  --remote-url "$(git remote get-url origin)" \
  --backup-dir "$HOME/project-before-rewrite.git"
```

If matches are approved, this creates a mirror and leaves the remote unchanged. For an
owner-approved publication, start again in a fresh clone with a new backup
path and add `--push` to the same command. Repeating the command on an
already cleaned clone will find no matches and skip publication.

`rewrite` changes the local clone in place. Keep an independent backup.
Start each trial in a separate full clone and use a direct local branch
name. The updated source checks these conditions before backup and again
before filtering. It refuses to proceed with any of the following.

- A pending merge, rebase, patch application, cherry-pick, revert or bisect,
  or an existing stash.
- Additional registered worktrees, staged or unstaged edits, untracked
  or ignored files, or `assume-unchanged` or `skip-worktree` index entries.
- Dirty submodules visible to Git with `--ignore-submodules=none`, or
  `submodule.<name>.ignore=all` in Git configuration or `.gitmodules`.
  [The latter can omit a submodule from exported history](RESEARCH.md#paused-operations-and-hidden-work).

Keep build outputs and environments outside the trial clone. Do not clear
stashes or delete ignored files to pass the check.

A clean scan skips filtering, backup, push and cache changes. Preview lists
attribution matches only. Rewriting can change descendant IDs and affect
signed objects elsewhere in the clone, including on other refs.

**Signature policy.** When there is a match, the tool checks for signed
commits, embedded merge tags and signed annotated tags across local and
fetched refs. It stops before backup or filtering unless the owner explicitly
accepts signature loss with `--allow-signature-loss`. This option permits
signature removal. It never re-signs objects or authorizes a push. If signatures
must remain valid, stop and arrange a separate owner-controlled repair.
See the [Doom incident and regression evidence](reports/doom-config-sanitizer-check.md).

**Message policy.** Unmatched messages retain their original bytes, including
line endings, missing final newlines, encoding and embedded hashes. The tool
checks every reachable commit's tree, ordered ancestry, author and committer
headers including timestamps, and expected message digest before publication.
A discrepancy stops publication and can leave the disposable clone changed.
Other extended commit headers can still be lost.

`--backup-dir` names a mirror clone the tool creates for you, so its path must
not already exist. It also stores the local ref snapshot under
`refs/sanitize-backup/` (for example, `refs/heads/topic` is saved as
`refs/sanitize-backup/heads/topic`) and verifies backup object integrity before
rewrite. Symbolic refs are saved as their resolved object IDs. Ref changes after
the snapshot cause a refusal when detected; this does not lock concurrent writers.
Use a credential helper. Embedded HTTPS credentials, URL queries and
fragments are refused. For `--push`, supply a full remote URL or an absolute local
path. The local branch tip must match the backup, and the origin fetch and push
URLs must match the backup source. The push uses that backed-up tip as its
explicit lease; automatic tag following and submodule pushes are disabled.
Equivalent URL spellings may be rejected. The tool does not
currently provide an automated restore command; recovery from the mirror backup
is a [manual operator action](MAINTENANCE.md#logging-and-state).

**Publication scope.** Filtering spans local and fetched refs. A push updates
only the selected branch. A match confined to another branch or tag stops
a requested push before filtering. The report lists other changed local refs
outside the target. Other remote branches and tags may still contain the
original attribution. Check a fresh full clone after publication and review
any remaining refs separately with the owner.

Rewrite uses filter-repo's partial mode with a captured list of refs. Reflogs
and old objects can retain original messages, and the tool does not run
automatic garbage collection. The verification scan covers reachable refs,
not every retained object or every copy of the repository.

Run `ai-repo-sanitize rewrite --help` for rewrite options.
Contributor lookup requires `--check-contributors` and a successful GitHub
push. It is informational. If the [sidebar disagrees](MAINTENANCE.md#when-the-contributors-sidebar-disagrees),
check published refs and allow time for GitHub to refresh.
`--nudge-cache` also requires `--push`, a verified
GitHub destination and published tip, the current default branch and the
`gh` CLI. It pushes a temporary branch, switches the GitHub default, then
attempts restoration and deletion. This unsupported last resort can leave
remote state changed if interrupted. See [recovery](MAINTENANCE.md#logging-and-state).
When using the Python API directly, run the cache nudge on the main thread so
it can install its temporary SIGTERM handler.

Only the read-only `check` and `preview` commands accept `--format json` for
agent and automation use; `rewrite` intentionally remains text-only. The
schema is versioned (`schema_version: 1`), names the command and `all_refs`
scope, and exposes the commits: `check` reports the scanned commit count and
the offending commits, while `preview` lists matching commits and a
`review_required` array of `id` and `reason` fields. The proposed-message
check accepts text output only. JSON changes only stdout and preserves
the exit-code contract. It does not create report files or alter any repository. Use the human-readable default for
interactive work.

Run history commands from a shell where Git selects the repository by
`--path`. To avoid inspecting or modifying another clone, the tool refuses
`GIT_DIR`, `GIT_WORK_TREE`, `GIT_COMMON_DIR`, `GIT_OBJECT_DIRECTORY`,
`GIT_NAMESPACE`, `GIT_SHALLOW_FILE` and `GIT_GRAFT_FILE`. Rewriting also
refuses `GIT_INDEX_FILE` because it can hide staged work. The proposed-message
hook reads a single file and needs no repository.

Use full clones for both history commands. Shallow and partial clones
are refused. The history scanner reads raw reachable commit objects and refuses
NUL bytes. Each scan uses the commit IDs captured at its start. Changes
to refs during a scan may be missed. The tool refuses repositories with Git
replacement refs and disables replacement lookup during scanning. Avoid changing local refs during a scan or
rewrite.

## Agent instructions

If you use coding agents, put your personal default in the agent's user
instructions. Put shared policy in the repository. See the [Codex](https://learn.chatgpt.com/docs/agent-configuration/agents-md)
and [OpenCode](https://opencode.ai/docs/rules/) guides for discovery and
overrides. For example, a maintainer who prohibits automated credit can say

> Do not add agent co-authors, tool branding or automated authorship claims.
> Keep the configured Git identity and signing method. Preserve approved
> human credit and follow the project's bot policy. Run the normal hooks.

Confirm the active session received the rule. Inspect the proposed message
and the resulting commit. SSH signing can coexist with a co-author trailer.
Instructions guide generation. A [commit-msg hook](#hooks) checks the
proposal and [CI](#use-in-downstream-ci) checks the committed range.
These message checks do not enforce author identity or verify signatures.

## Use in downstream CI

Run the history check after checkout with `fetch-depth: 0`. This example
uses the scanner from the specified tag and needs no persistent installation.

```yaml
steps:
  - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
    with:
      fetch-depth: 0
  - uses: astral-sh/setup-uv@36300bab3f61b84e19f32b6bd26b7897f3c7e951 # v10.4.2
    with:
      version: "0.11.7"
  - name: Fail on AI attribution trailers
    run: uvx --from git+https://github.com/CodeSigils/ai-repo-sanitize@v0.3.1 ai-repo-sanitize check --path .
```

Review action pins alongside [ci.yml](.github/workflows/ci.yml). Pin the tool
to a release tag or a reviewed full commit SHA. A nonzero exit fails the job.
For structured evidence, use `--format json` on that same step and retain its
exit status. The following commands install the release persistently.

```bash
uv tool install git+https://github.com/CodeSigils/ai-repo-sanitize@v0.3.1
export PATH="$PATH:$(uv tool dir --bin)"
ai-repo-sanitize check --path .
```

[downstream-check.yml](.github/workflows/downstream-check.yml) exercises this
`uvx` command with the **commit under test** on pull requests, pushes to
`master` and manual runs. Its disposable repositories cover clean and
attributed histories.

## Hooks

### Prevent attribution in another repository

With a reviewed build containing `check --message-file` on your PATH, add
the following to the repository's executable `commit-msg` hook. For an
existing hook, put the check before its final exit and keep its other rules.

```sh
#!/bin/sh
ai-repo-sanitize check --message-file "$1" || exit 1
```

This text-only check reads the proposed message directly and applies no
project-specific subject or body requirements. Pair it with the full-history
[downstream CI check](#use-in-downstream-ci) on pull requests and protected
branch pushes, without path filters. Require the check before merging to
block a failing PR. A push check alone reports a violation after it lands.

### Contributing to this repository

This repository keeps its git hooks in `.githooks/`. They are opt-in,
per-clone, and belong to this repo's contributor tooling: `pip install` does
not install them, and they never travel to the repositories you sanitize.
Enable them once per clone:

```bash
git config core.hooksPath .githooks
```

- `pre-commit` runs before each commit and blocks it if any fast gate fails:
  `ruff` (lint), `ty` (types),
  [`scripts/validate-docs.py`](scripts/validate-docs.py) (the docs contract),
  and [`scripts/check-doc-claims.py`](scripts/check-doc-claims.py) (documented
  paths exist). It also runs ShellCheck when available.
- `commit-msg` inspects the message you just wrote and rejects the commit when
  it carries an AI-attribution trailer, or when an implementation,
  configuration, or workflow subject (`feat:`, `fix:`, `ci:`, ...) lacks a
  non-empty `what:` or `why:` paragraph. CI rechecks attribution in the
  introduced range. Dependabot commits are exempt from the CI body rule.
  If a branch push has no available previous tip, CI scans the new tip's full ancestry for attribution and skips historical body rules.

Both hooks call `uv run`, so [uv](https://docs.astral.sh/uv/) must be on your
`PATH`; if it is missing, the hook fails and the commit is blocked. Because
`core.hooksPath` is a local git setting, every new clone must repeat the
`git config` command above.

## Validation command index

The [canonical validation gate](CONTRIBUTING.md#canonical-validation-gate) is
owned by the contributor guide. This section is the required user-facing
mirror, not a second policy: when the gate changes, treat `CONTRIBUTING.md` as
authoritative and update this index, `ci.yml`, and the validator in the same
change.

```bash
uv run ty check
uv run ruff check .
uv run pytest
uv run python scripts/validate-docs.py
```

[`scripts/validate-docs.py`](scripts/validate-docs.py) is the drift guard: it
fails when README or CONTRIBUTING stop mirroring the canonical gate, when CI
does not run it verbatim, when required docs disappear, or when an internal
link or heading fragment breaks. The pre-commit hook is deliberately a faster
local suite of Ruff, ty, docs validation, doc claims and optional ShellCheck.
Run pytest separately.

Additional hook and CI checks have different triggers and inputs; they are not
all part of the local gate above:

```bash
uv run python scripts/check-commit-messages.py --base "$BASE" --head "$HEAD"  # CI commit range
uv run python scripts/check-doc-claims.py  # pre-commit and CI
uv run python scripts/check-doc-coverage.py --base "$BASE" --head "$HEAD"  # CI advisory
python3 scripts/verify-urls.py  # scheduled/manual external URL audit
python3 scripts/check-pr-hygiene.py  # scheduled/manual PR report
python3 scripts/check-pr-readiness.py "$PR_NUMBER"  # manual check before a requested merge
```

Set `BASE` and `HEAD` to the commit range and `PR_NUMBER` to the pull request
number. PR checks require GitHub access; the readiness check supports
`--require-approval` when maintainer policy requires it.

### Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Clean: no attribution found (`check`), or successful preview, rewrite or no-op |
| `1` | `check` detected attribution, a safety gate stopped the run, or an operation failed |
| `2` | Usage error (unknown subcommand or bad flags — argparse's default) |

[`scripts/validate-docs.py`](scripts/validate-docs.py) and [`scripts/verify-urls.py`](scripts/verify-urls.py) also exit 0/1.

## CI topology

```mermaid
flowchart TD
    Changes["Pull request or push to master"] --> Validate["ci.yml"]
    Changes --> Downstream["downstream-check.yml"]
    Tag["Version tag push"] --> Validate
    Tag --> Gate["release.yml verification and master ancestry check"]
    Validate --> Lint["actionlint"]
    Validate --> Quality["Quality, tests and packaging on Python 3.14"]
    Validate --> Compat["unittest on Python 3.10 through 3.14"]
    Downstream --> Smoke["Run uvx against clean and attributed fixtures"]
    Gate --> Build["Build and verify archives and installed CLI"]
    Build --> Upload["Create GitHub release"]
```

See the [workflow-to-script map](docs/reference/ci-workflow-map.md) for
the guard scripts, scheduled audits and manual PR checks. The
[workflow files](.github/workflows/) define triggers and dependencies.
GitHub manages CodeQL separately.

## Architecture

```text
src/ai_repo_sanitize/
  patterns.py    the one attribution pattern set — the contract of this tool
  git_utils.py   Git subprocesses and raw commit batch reader
  safety.py      repository, worktree and index checks
  history.py     signed-object preflight and per-commit verification
  verify.py      history scans and residual attribution checks
  rewrite.py     git-filter-repo wrapper; callback generated from patterns.py
  publish.py     re-add origin, fetch, --force-with-lease push
  platform.py    token-aware GitHub contributors snapshot + opt-in cache nudge
  pipeline.py    scan and rewrite orchestration, phase markers and reports
  cli.py         argparse front end; exit codes 0/1/2
```

The history commands share the raw object reader and matching policy.
`check --message-file` applies that policy directly to one file. Only
`rewrite` runs the per-commit verifier and publication checks.

## Documentation

The [documentation index](docs/README.md) is the navigation owner: it maps each document to the user need it serves.

## Maintainer ownership

| Doc | Owns |
| --- | --- |
| README.md | Positioning, getting started, and the CLI exit-code contract |
| [docs/README.md](docs/README.md) | Diátaxis navigation: when to read each document |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Contribution workflow and the [canonical validation gate](CONTRIBUTING.md#canonical-validation-gate) |
| [MAINTENANCE.md](MAINTENANCE.md) | Daily operations and the rewrite-flow summary |
| SECURITY.md | Vulnerability reporting and the matching trade-off |
| RESEARCH.md | Sources and design decisions; update when behavior changes |
| ROADMAP.md | Milestones, completed evidence, and queued decisions |
| AGENTS.md | First-stop instructions for agents (and humans) in this repo |

## See also

- [py-review-skill](https://github.com/CodeSigils/py-review-skill) — the
  Python review checklist this project's quality gates are modelled on.
- [repo-architecture-skill](https://github.com/CodeSigils/repo-architecture-skill)
  — the documentation conventions this README follows.

## License

MIT — see [LICENSE](LICENSE).
