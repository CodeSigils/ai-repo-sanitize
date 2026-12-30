# Maintenance

> Last reviewed: 2026-12-30

Operational guide for maintainers of `ai-repo-sanitize`. For contribution
workflow see [CONTRIBUTING.md](CONTRIBUTING.md); for security matters see
[SECURITY.md](SECURITY.md).

## Operational sources of truth

- **Agent routing and guardrails:** [AGENTS.md](AGENTS.md)
- **CI/workflows:** [.github/workflows/](.github/workflows/)
- **Hooks:** [.githooks/](.githooks/)
- **Release and automation scripts:** [scripts/](scripts/)
- **Document ownership:** [README maintainer ownership](README.md#maintainer-ownership)

## Daily operations

### The canonical validation gate

Every change ships only when the [canonical validation gate](CONTRIBUTING.md#canonical-validation-gate)
passes. `CONTRIBUTING.md` owns the command list; this guide owns the operational
meaning of the gate.

`scripts/validate-docs.py` is the drift guard: it fails when the required
documentation set is incomplete, when README.md or CONTRIBUTING.md no longer
mirror the canonical gate, when ci.yml stops running it in the same spelling,
or when an internal link or heading fragment points nowhere. It also verifies
the hook's defined fast suite, rather than claiming that the hook runs pytest.
A passing run prints one line:

```
validate-docs: PASS - docs and gates agree
```

That one line means all of the checks above passed. Failures list each finding,
so treat the first failing check as the place to start.

### Installing hooks

The `.githooks/` directory is repository-local and must be wired up in every
clone you commit from:

```bash
git config core.hooksPath .githooks
```

- `.githooks/pre-commit` runs `ruff check .`, `ty check`, the docs validator,
  and the doc-claims check.
- `.githooks/commit-msg` runs `scripts/check-commit-messages.py`, which
  rejects AI-attribution trailers using the canonical pattern and requires
  non-empty `what:` and `why:` paragraphs for implementation/configuration
  commit types. CI checks the same policy across each push or PR range; do not
  use `--no-verify` as a workaround.

### Dependency refresh

Runtime dependencies are stdlib-only; the dev toolchain is pinned in
`pyproject.toml` (`dependency-groups.dev`) and locked in `uv.lock`. To bump:

```bash
uv sync --all-groups --upgrade
uv run ty check && uv run ruff check . && uv run pytest
```

Commit `pyproject.toml` and `uv.lock` together.

`git-filter-repo` belongs in that development group because the end-to-end
rewrite test and CI quality environment need it. It remains outside normal
package installation: `check` (including `--message-file`) and `preview` are stdlib-only, while
`rewrite` requires the separately installed external executable. This keeps
read-only users from receiving a history-rewrite tool they do not need.

Dependabot proposes grouped weekly updates for the uv toolchain and GitHub
Actions per `.github/dependabot.yml`; merge its PRs only after the canonical
gate passes. The two-PR cap bounds review load, but it is not a freshness
signal: an open PR can prevent newer updates without failing CI.

First merge cycle (2026-10-20): `setup-uv` 10.3.0, `ruff` 0.17.1, and
`ty` 0.0.89 landed as squash merges; Dependabot auto-closed the stale
single-`ty` PR and reopened the bump as one grouped PR, which is expected
regrouping after a mid-cycle merge, not an error. Squash-merging a bot PR
pushes a `dependabot[bot]`-authored commit. For pushes and PRs, CI applies
the body exemption per commit by author name. Attribution checks apply to
every author. With
Dependabot security updates enabled the same day,
watch whether security-update PRs actually appear — the sibling repository
went months with the feature on and zero security PRs.

### Code security posture

All platform security features were enabled on 2026-10-20 and should stay on:
Dependabot alerts and security updates, malware alerts, secret scanning with
push protection, CodeQL default setup (Python, GitHub Actions runner,
alerts-only), and private vulnerability reporting. [SECURITY.md](SECURITY.md)
directs reporters to the private form, so disabling private reporting would
break that promise. Scanning is platform-side (CodeQL default setup, secret
scanning, push protection, malware alerts); the repo-side layer is the
canonical gate itself. Non-provider secret patterns and validity checks stay
off. Grouped security updates stay off — the dev-tooling surface is small
enough that per-PR review is fine.

### Pull-request hygiene

[.github/workflows/pr-hygiene.yml](.github/workflows/pr-hygiene.yml) runs
daily at 09:29 UTC and on manual dispatch. It has only `contents: read` and
`pull-requests: read` permission. The workflow queries open PR metadata,
writes a job summary, and fails when a Dependabot PR has been open for seven
days or when a PR has 14-day review debt (no review, no update, or a non-default
base branch).

The workflow never comments, labels, closes, approves, or merges a PR. Treat a
failure as a maintainer decision: merge, rebase, or close the listed PR. Native
auto-merge remains disabled; a green bot PR is evidence, not approval.

### Pre-merge readiness

Before merging a requested PR, run the live, read-only readiness check:

```bash
uv run python scripts/check-pr-readiness.py 123
```

It fails for a draft, wrong base, non-clean merge state, missing or non-passing
checks, and—only when `--require-approval` is supplied—a missing approved
review. The same check is available through the manual `pr readiness` Actions
workflow. Neither path merges or modifies the PR; a maintainer still makes the
final merge decision.

### Post-merge cleanup

After a requested merge, apply the steps covered by the delivery request.
For inspection alone, compare advertised tips with local refs without fetching,
pruning or deleting anything. Report any limits on freshness.

1. Synchronize local `master` with `origin/master` and confirm the merged commit is present.
2. Check the current topic tip against the updated default and all worktrees.
   Use `git branch -d <branch>` only for fully merged, inactive branches.
   Preserve newer commits and any ambiguous, recovery or backup branches.
3. Delete the remote feature branch when repository policy allows and the branch is no longer needed.
4. Inspect the remote's fetch refspecs and effective tag pruning settings.
   Preview with `git remote prune --dry-run origin`. Prune only approved
   stale remote-tracking refs. If tags, local branches or unexpected refs
   could be removed, preserve them and report the discrepancy.
5. Report the final `git branch -vv --all` and `git status --short --branch` state.

### Weekly URL re-check

url-audit.yml runs `scripts/verify-urls.py` on the weekly schedule and on
manual dispatch. It checks every external URL found in non-hidden Markdown
documentation: HEAD by default, a GET fallback for servers that reject HEAD
(405/501), a single retry for transient network errors, and a small thread pool. Duplicate URLs
are checked once and reported per document. On failure, update the dead
links and commit.

### Read-only external repository verification

Use this procedure when a maintainer or agent needs to observe the sanitizer
against another repository. It creates only a disposable local clone; never
run `rewrite`, `--push`, or `--nudge-cache` during this evidence-gathering
workflow.

1. Start from a clean checkout of this repository and create a dedicated
   temporary directory. Keep the path printed by `mktemp` so cleanup cannot
   target a project directory:

   ```bash
   audit_dir=$(mktemp -d "${TMPDIR:-/tmp}/ai-repo-sanitize-audit.XXXXXX")
   git clone https://github.com/OWNER/REPOSITORY.git "$audit_dir/repository"
   ```

   Use a full clone. Both history scans reject shallow and partial clones and promisor
   remotes before scanning.

2. Capture the source state and the checked-ref versus all-ref counts before
   scanning, so the report can state the exact scope that was scanned:

   ```bash
   git -C "$audit_dir/repository" rev-parse HEAD
   git -C "$audit_dir/repository" rev-list --count HEAD
   git -C "$audit_dir/repository" rev-list --all --count
   uv run ai-repo-sanitize check --path "$audit_dir/repository" --format json > "$audit_dir/check.json"
   uv run ai-repo-sanitize preview --path "$audit_dir/repository" --format json > "$audit_dir/preview.json"
   ```

3. For GitHub repositories, optionally record the public contributor snapshot
   without changing the target repository:

   ```bash
   gh api --paginate "repos/OWNER/REPOSITORY/contributors?per_page=100" --jq '.[] | [.login, .contributions] | @tsv'
   ```

4. Treat the JSON files as raw evidence, then add a dated Markdown report
   under `reports/` with the repository, source SHA, the scanned ref scope and
   commit count (also the checked-ref count when it differs), observations, and
   a `Recommendation` section. Link it from `RESEARCH.md`. A finding must state
   the concrete remediation and the tests/docs that must change; a clean run
   should say that no remediation is recommended. The CLI never writes the
   Markdown report.

5. Run the canonical validation gate, then run `uv run python
   scripts/check-doc-claims.py`. After the evidence is safely recorded, remove only the
   exact `audit_dir` created in step 1; do not reuse or recursively delete a
   workspace path.

### When the Contributors sidebar disagrees

1. Record the repository URL, default tip, time of the history change and
   a timestamped screenshot of the rendered entry. Check its profile link
   separately from its display name. Redact private details.
2. In the disposable full clone above, list advertised refs and fetch pull
   heads before the counts and scans in step 2. Record failures or omissions
   as limits on coverage. Never fetch these into the user's working copy.

   ```bash
   git -C "$audit_dir/repository" ls-remote origin
   git -C "$audit_dir/repository" fetch origin '+refs/pull/*/head:refs/pull/*/head'
   ```

3. Compare reachable authors, committers and message trailers with GitHub's
   per-commit authors and paginated contributor list. Identify the exact
   affected refs and IDs for owner review. An old ID resolving directly
   does not establish reachability. Keep local recovery copies intact.
4. If only the display disagrees, [allow about 24 hours](https://docs.github.com/en/repositories/viewing-activity-and-data-for-your-repository/viewing-a-projects-contributors)
   after the history change, then recheck the sidebar and refs. If it
   persists, provide the evidence to the owner for a support request.
   Do not rewrite, push or switch defaults to test a display hypothesis.
   See the [research and examples](RESEARCH.md#github-contributor-sidebar-and-reachable-attribution).

## CI layout

The executable picture of this repository is
[.github/workflows/ci.yml](.github/workflows/ci.yml) — read it before changing
behavior. The workflow validates on every push to `master` and on every pull
request. [url-audit.yml](.github/workflows/url-audit.yml) separately re-checks
external URLs weekly and on manual dispatch, so a normal push cannot cancel
the scheduled audit: ubuntu-latest migrates to Ubuntu 26 on 2026-10-19; the
`${{ vars.RUNNER_X86_64 || 'ubuntu-latest' }}` pin is the escape hatch if that
breaks anything.

- **actionlint** — downloads the SHA-256-verified upstream binary and checks
  GitHub Actions workflow syntax, expressions, action inputs, shell snippets,
  and security-sensitive workflow patterns during CI. GitHub must first parse
  and start this workflow; actionlint then validates the checked-in workflow
  files before their later use.
- **quality** — `uv sync --locked`, shellcheck the hooks, then the
  canonical gate: `ruff check .`, `ty check`, `pytest`, `validate-docs.py`;
  it checks each newly introduced commit for attribution trailers and required
  rationale labels (except for Dependabot-authored messages). For a new
  branch or an unavailable previous push tip, scan the new tip's entire
  history for attribution only and skip the advisory doc comparison.
  Pull request ranges require both endpoints. For available ranges,
  a datadef-style doc-coverage step warns (never fails) when a code change
  ships without a matching docs change; a codocia-class claims check fails
  when a doc references a backticked repo path that does not exist;
  `verify-urls.py` runs only on the dedicated URL-audit schedule or manual dispatch.
- **Action pins** — the checkout/setup-python/setup-uv SHAs are pinned
  explicitly in each job. GitHub's docs now describe basic YAML anchor/alias
  support, but anchors are empirically unreliable here (an anchor-based
  workflow was rejected with "workflow file issue" on 2026-10-09; see
  RESEARCH.md §2), so a pin update means updating every occurrence and
  keeping the `# vX.Y.Z` comments in lock-step.
- **python-compat** — the same tests run with the stdlib runner across Python
  3.10 through 3.14, matching `requires-python`. The end-to-end rewrite test
  skips here (no uv/venv, so no git-filter-repo); everything else runs.
- **pr hygiene** — a five-minute scheduled/manual, read-only job that checks
  open PR review debt without re-running the full validation matrix or adding
  write-capable bot automation.
- **pr readiness** — a manually dispatched, read-only pre-merge check for one
  PR's current base, mergeability, checks, and optional approval requirement.

The docs mirror the workflow, and `scripts/validate-docs.py` enforces the
agreement: if ci.yml stops running a canonical command verbatim, the gate
fails. [The CI workflow-to-script map](docs/reference/ci-workflow-map.md)
adds discoverable script-level wiring and is checked for parity with every
workflow `run:` script path. Agents and maintainers should treat the workflow
file as the source of truth for what is validated and when.

## Releasing

Use a minor version for new behavior before 1.0 and a patch for bugfix-only
hardening. Update `pyproject.toml`, `src/ai_repo_sanitize/__init__.py`,
`uv.lock`, README examples and the roadmap together. Review the lockfile
diff to preserve unrelated dependency versions.

From a fresh checkout of the intended `master` commit, run the
[canonical gate](CONTRIBUTING.md#canonical-validation-gate), then test the
prospective tag in a new output directory. Set `tag` to the intended version.

```sh
tag=v0.3.1
artifacts=$(mktemp -d)
uv build --out-dir "$artifacts"
uv run --locked python scripts/check-release.py --dist "$artifacts" --tag "$tag"
```

The [release checker](scripts/check-release.py) compares both archives to
tracked files, checks versions, installs the wheel in a temporary environment
and exercises credit decisions, pending-work refusals, clean controls,
signed shared history and [recovery drills](RESEARCH.md#interrupted-recovery-and-shared-history).
Run it on POSIX with `git-filter-repo` and `ssh-keygen` on `PATH`.
The signing key exists only in a temporary fixture. Git's local excludes
alone cannot keep files out of a source archive. Keep generated `graphify-out/`
data outside distributions. Investigate unexpected files before tagging.

1. With publication approval, confirm the checked commit still matches
   `origin/master` and the tag is unused. Create an annotated tag with
   `git tag -a "$tag" -m "Release $tag"` and push `git push origin "$tag"`.
2. `.github/workflows/release.yml` verifies ancestry and repeats the canonical
   gate. The release job builds fresh archives, checks them against the actual
   tag and exercises the installed wheel before creating the GitHub Release.
   The separate validation workflow also runs on version tags.
3. Confirm both workflows pass. Download the published pair into a fresh
   directory and repeat the checker at the tagged checkout. Verify the pinned
   README example, then review consumer updates separately. Publication is
   to GitHub Releases only. Use `gh release edit` for release notes.

Transport is SSH (`git@github.com:CodeSigils/ai-repo-sanitize.git`) — no token
machinery is needed locally. Tokens only appear inside workflows (`gh release
create` sets `GH_TOKEN` explicitly; auto-provisioned tokens are not picked up
otherwise) or as a one-off HTTPS fallback (see Troubleshooting).

## The rewrite flow, in summary

Keep routine use read-only. Rehearse `rewrite` in a fresh disposable clone.
Use a shell outside any Git hook with no repository or index overrides.
Leave the original checkout and its unfinished work intact. A mirror cannot
reconstruct a pending merge or guarantee recovery of the stash reflog.
See the [v0.3.0 trials](RESEARCH.md#unfinished-merges-and-stashes).

1. Inspect `preview` first. Review each ambiguous line in its original commit
   and obtain the owner's decision. Approve only confirmed machine credit,
   using the exact `--approve-removal FULL_SHA:LINE` from the preview. Never
   treat name collisions as proof of authorship. Start from a clean full
   clone with a single worktree and an ordinary index. Use an exact branch
   name. Check [rewrite preconditions](README.md#rewrite-a-disposable-clone)
   even with empty porcelain status. Inspect submodule ignore settings in
   both Git configuration and `.gitmodules`. If preflight fails after
   backup, keep the mirror and inspect the
   [state marker](#logging-and-state) before retrying in another clone.
   With no matches, the tool skips the entire mutation path. Otherwise
   it checks for signatures across all planned refs before creating a
   backup. Record the owner's explicit decision before using
   `--allow-signature-loss`. If signatures must survive, stop. The tool
   cannot re-sign. See the [signed-history findings](reports/doom-config-sanitizer-check.md).
2. Keep a **mirror backup**. The CLI requires it for publication and accepts
   it for a local trial. Backup runs write `<backup>.rewrite-state.json` for
   manual recovery. After filtering, the tool verifies trees, ordered
   ancestry, author and committer headers and expected message digests.
   On failure, inspect the backup and discard the trial as a publication
   candidate. There is no automatic restoration.
3. A residual scan re-checks every rewritten message for the pattern; a
   non-empty result aborts before any push.
4. Publishing is **explicit** (`--push`) and uses an explicit
   `--force-with-lease` expectation from the mirror backup. The local tip must
   match the backup before rewrite, and origin fetch/push URLs must match its
   source. This can reject equivalent URL spellings. Only the selected branch
   is published. If matches exist only elsewhere, publication is refused.
   Review the other changed refs and scan a fresh full clone. Do not infer
   remote cleanup from the local residual check.
5. Contributor lookup requires `--check-contributors` and a successful GitHub
   push. The separate `--nudge-cache` operation requires a successful push
   and a matching live remote tip. It creates a scratch branch, switches
   the default temporarily and attempts restoration and cleanup. Read
   [logging and state](#logging-and-state) before considering it.

The rewrite supplies an explicit ref list to filter-repo, enabling its partial
mode. Old messages can remain in reflogs and unreachable objects; automatic
garbage collection is skipped. The residual scan covers reachable refs, not
all retained objects. Do not equate a clean scan with erasure from every copy.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `validate-docs.py` fails on "missing" a doc | Docs set drifted | Recreate/rename the file; the validator lists what is missing |
| `validate-docs.py` fails on a canonical command | README/CONTRIBUTING/ci.yml spelling drifted | Restore the verbatim `uv run ...` spelling (no `--no-sync` in ci.yml) |
| `ty check` fails | Annotation drift in `src/` | Fix the annotations; ty is strict by design |
| A run fails with "workflow file issue", zero jobs, and no logs | Workflow-file-level validation failure (e.g. YAML anchors/aliases) — jobs never instantiate | `gh run view <id>` and `gh api /repos/{owner}/{repo}/actions/workflows`; fix the YAML; see RESEARCH.md §2 |
| Hook not running | `core.hooksPath` not set in the clone | `git config core.hooksPath .githooks` |
| commit-msg rejects a legit message | Message matches the AI-trailer pattern | Preserve human identity. Review the detection rule and add a regression test for false positives. Do not bypass the hook. |
| `git filter-repo` not found at runtime | Tool installed outside the active env | Install it: `uv tool install git-filter-repo` (or `pip install git-filter-repo`) |
| Push fails with SSH | SSH key not configured or rotated | Fall back to HTTPS + token once: `gh auth setup-git`, `git remote set-url origin https://github.com/CodeSigils/ai-repo-sanitize`, push, then restore the SSH URL |

## Automation

Each surface is described above; this index points to the authoritative section
rather than repeating it.

- **CI jobs and triggers:** [CI layout](#ci-layout)
- **URL audit:** [Weekly URL re-check](#weekly-url-re-check)
- **Release:** [Releasing](#releasing)
- **Dependency updates:** [Dependency refresh](#dependency-refresh) and [.github/dependabot.yml](.github/dependabot.yml)
- **Git hooks:** [Installing hooks](#installing-hooks)
- **Pull-request hygiene:** [Pull-request hygiene](#pull-request-hygiene)
- **Pre-merge readiness:** [Pre-merge readiness](#pre-merge-readiness)
- **Branch protection:** `master` is PR-only with required status checks; direct pushes blocked.

## Volatility

**High** — enforce strict commit policy (no AI-attribution), gate drift, Dependabot grouping, PR hygiene/readiness, weekly URL audit, and tag-driven releases. Inspect CI and PRs daily; preflight high-volatility writes.

## Escalation

- **Policy/gates:** Changes to AI-attribution regex/policy, commit-message rules, canonical gate, or `scripts/validate-docs.py`/`check-doc-claims.py`
- **CI/workflows:** Workflow YAML issues (anchors/aliases), Action pin updates (must update all occurrences), runner changes, required check changes
- **Security/compliance:** Dependabot/security updates, secret scanning/push protection, CodeQL, private vulnerability reporting changes
- **Rewrite/safety:** `rewrite` flow changes, filter-repo behavior, backup/push safety, or contributor cache nudging
- **Dependencies:** `git-filter-repo` placement/grouping, `uv.lock`/`pyproject.toml` toolchain bumps affecting hooks/CI
- **Docs drift:** README/CONTRIBUTING/ci.yml desync detected by `validate-docs.py`

## Logging and state

A backup run records the last successfully written phase in
`<backup>.rewrite-state.json` beside the mirror. Set `backup` to the
actual mirror path before inspecting its marker locally.

```sh
python3 -m json.tool -- "${backup:?Set backup to the mirror path}.rewrite-state.json"
```

Preserve the mirror and marker privately. Compare the selected remote branch
against `expected_remote` (the backed-up tip) and `verified_tip` (the proposed
tip). Check `branch` and the destination before interpreting those values.
A phase records progress, never a lock or a guarantee about current refs.

| Last recorded phase | Operator action |
| --- | --- |
| `backup-ready` | Filtering may already have changed local refs. Verify the mirror and use a new disposable clone for another trial. |
| `rewritten-unverified` | Do not publish this clone. Inspect the failure and compare with the mirror. |
| `verified` | Review the verified tip and intended branch. Confirm the remote state before making a new publication decision. |
| `publish-started` | The push outcome is unknown. Read the remote tip. If it equals the verified tip, check a fresh clone. If it equals the old tip, investigate the failure. For any third value, stop and coordinate. Never retry blindly. |
| `pushed` | Confirm the remote tip and rescan a fresh clone. A subsequent optional operation may still be pending. |
| `nudge-started` | Inspect the live default and `refresh/sidebar-flush`. Coordinate restoration with the owner. Never delete a current default or a branch with an unexpected tip. Confirm the original default before any cleanup. |
| `completed` | Read `pushed` and `target_changed`. Review `outside_target` and check the remote independently if published. Keep the mirror until the owner accepts the result. |

For a restoration drill, keep the mirror intact. In a separate empty
bare repository, fetch `refs/sanitize-backup/heads/*` into `refs/heads/*`
and `refs/sanitize-backup/tags/*` into `refs/tags/*` with `--no-tags`.
These are the saved local refs. The mirror's ordinary branches and tags
reflect the remote at backup time. Compare all restored branch and tag IDs
with an independent pre-run inventory and run `git fsck --full --no-reflogs`
on both repositories. A successful drill covers those refs and their
reachable objects. It does not reconstruct the worktree or reflogs.

A missing, unreadable or stale marker leaves the operation uncertain.
Inspect the mirror, worktree and remote before retrying. Do not infer a
rollback from an error. The tool has no automated restore command.
