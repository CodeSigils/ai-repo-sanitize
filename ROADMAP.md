# Roadmap

> Living document. Keep completed evidence and queued decisions current when
> relevant behavior or validation contracts change. CI's documentation-coverage
> check is advisory: it warns when code changes have no accompanying Markdown
> change, but maintainers decide which documentation needs revision.
>
> Last reviewed: 2026-12-30 (owner: @CodeSigils)

## How to read this roadmap

Each item states its **goal**, relevant evidence, and a rough **landing**
point. Completed work identifies the verification that supports it; queued
items remain decisions until their implementation and evidence land.

Use the [release checklist](#next-audit-and-release-checks) to verify each
delivery and its downstream use. Keep routine use read-only.

## v0.1 — core flow

Shipped: `check` / `preview` / `rewrite` modes, canonical validation gate,
`.githooks` + CI, and the guarded documentation set.

Completed for v0.1 (2026-10-09):

- **End-to-end rewrite test in CI** — `tests/test_integration.py` drives the full guarded arc:
  seeded trailer commits → `check` → `preview` → `rewrite` with mirror backup → push to a local
  bare remote → clone back and assert both safety invariants (same tree, no attribution) plus
  human co-author survival. Skips where git-filter-repo is absent (the stdlib matrix job).
- **Platform/publish unit tests** — `tests/test_platform.py` locks `split_remote`
  (https/ssh/scp forms; local paths → `None`, the bug class the audit caught), `resolve_token`,
  `get_json` retry-vs-HTTP-error semantics (mocked `urlopen`), and `publish` against a local
  bare remote (offline).
- **Python floor honored** — the python-compat matrix now tests 3.10 through 3.14, matching
  `requires-python`.
- **Docs validator tested (check-the-checker)** — `tests/test_validate_docs.py` drives
  `validate-docs.py` `findings()` over temporary fixtures (missing docs, command drift, broken
  links, freshness states) via `--root`/`--today`/`--review-window`. Org convention borrowed
  from python-project-workflow-skill (`validate-ci.py` + `test-validate-ci.py`).
- **Release machinery** — `.github/workflows/release.yml` accepts a `v*.*.*`
  tag only when its commit is reachable from `master`, reruns the canonical
  gate, then builds distributions (`uv build`) and creates the GitHub Release
  (`gh release create --generate-notes`). First annotated tag: `v0.1.0`
  (2026-10-09). SemVer: minor bump on the next behavior change; bugfix-only
  hardening stays a patch.
- **Citation metadata** — `CITATION.cff` (org convention: present in 3 of 4 inspected
  CodeSigils repos), mirroring the org shape (cff-version 1.2.0, family-names CodeSigils,
  license MIT, type software, repository-code https://github.com/CodeSigils/ai-repo-sanitize).

Verification for these: the canonical four-command gate runs the applicable
tests and scripts on every push.

## v0.2 — freshness and coverage gates

Completed for v0.2 (2026-10-09):

- **Freshness gate** — every required doc now carries `Last reviewed: YYYY-MM-DD`
  (headers added to README/CONTRIBUTING/MAINTENANCE/SECURITY/AGENTS.md; RESEARCH and ROADMAP
  already had them). `scripts/validate-docs.py` hard-fails on missing,
  unparseable, future, or >90-day-old reviews; `--review-window`/`--today`/`--root` flags
  make it testable.
- **Link extraction hardened** — `validate-docs.py` uses a destination-first
  pattern (titled and angle-bracket destinations parse cleanly) and skips
  fenced code blocks, so docs carrying such link forms or code samples cannot
  false-fail the internal-link check. `url-audit.yml` separately runs the
  external-link audit weekly and on manual dispatch, so its third-party I/O
  cannot be canceled by ordinary push validation. Balanced-parens destinations
  remain a documented limitation (RESEARCH.md §2).
- **Doc-coverage WARN** — `scripts/check-doc-coverage.py` warns (never fails)
  when a code-path change ships without a matching docs change, using the
  triggering push/PR's exact before-and-after range (datadef warn-not-fail:
  "start as warnings; hard fail invites token edits").
- **Dependency freshness** — Dependabot enabled 2026-10-09: weekly grouped uv
  + GitHub Actions updates per the org research note; PRs run the canonical
  gate; merged by maintainers; no auto-merge.

| Item | Goal | Verification approach |
| --- | --- | --- |
| Optional: `evals/` + `schemas/` dirs | Org skill repos carry evals; only if we add behavior-parity evals for rewrite | Kept optional; if added, mirror the org's `validate-evals.py`-style gate |

## v0.3 — agent-side drift checks

**Completed for v0.3 (2026-10-09):**

- **Agent-side claims check (codocia-class)** — `scripts/check-doc-claims.py`
  fails when a doc references a backticked repo path (src/, scripts/, tests/,
  .githooks/, .github/, pyproject.toml, uv.lock) that does not exist; tested
  in `tests/test_check_doc_claims.py`; wired into pre-commit, CI, and an
  AGENTS.md guardrail.
- **Standing instruction shipped (Staleguard-class)** — the "run the gate
  and fix any drift before claiming completion" rule is concrete: the
  deterministic checks work inside the editing loop. They catch the defined
  command, link, path, freshness, and workflow-map contracts; human review
  remains responsible for semantic documentation accuracy. Heavy `covers`
  coverage + snapshot hashing remain non-goals (see Non-goals).

| Item | Goal | Verification approach |
| --- | --- | --- |
| Codocia-class `covers` coverage | Markdown docs declare which code symbols they cover; snapshot hashes of covered files; `check --base main` reports changed-code-without-docs-coverage | If adopted, run the checker in CI and keep its policy file agent-readable (codocia.md pattern) |
| Staleguard-class standing instruction | AGENTS.md gains: "after editing code or docs, run the canonical gate and fix any drift" | The canonical validation gate and agent guidance already cover this; documentation coverage remains advisory |

## v0.4 — PR hygiene

Completed for v0.4 (2026-10-09 – 2026-10-11):

- **Read-only PR-hygiene gate** — `scripts/check-pr-hygiene.py` and
  `.github/workflows/pr-hygiene.yml` query only open PR metadata on a daily,
  off-hour schedule and on manual dispatch. The workflow has only
  `contents: read` and `pull-requests: read`, writes a job summary, and fails
  when a Dependabot PR reaches seven days or a PR has 14-day review debt (no
  review, no update, or a stacked base). It never comments, labels, closes,
  approves, or merges. Unit tests cover the findings; CI validates the script
  with the rest of the suite.
- **Commit-message policy gate** — `scripts/check-commit-messages.py` is run
  by the local `commit-msg` hook and across each introduced push/PR commit
  range in the `quality` CI job. It rejects AI-attribution trailers and
  requires a non-empty `what:` / `why:` rationale for implementation,
  configuration, and workflow prefixes. Dependabot may omit labels but is
  never exempt from attribution detection. As of 2026-12-29 the author
  exemption applies per commit. Missing push bases trigger a reachable
  attribution scan. Downstream hooks can use `check --message-file`.
- **Signed history and unmatched messages** — the
  [Doom report](reports/doom-config-sanitizer-check.md) motivated explicit
  consent for signature loss, clean no-ops and per-commit tree, ancestry
  and message verification. Automatic re-signing remains outside scope.
- **Live pre-merge readiness gate** — `scripts/check-pr-readiness.py` and the
  manual `pr readiness` workflow inspect one PR immediately before a requested
  merge. They are read-only and fail for stale merge conditions; approval is
  optional until the maintainer branch-policy decision is made.
- **Structured read-only evidence** — `check` and `preview` accept
  `--format json`, retaining their exit codes and all-ref scope. Versioned
  (`schema_version: 1`) payloads expose the data's shape: `check` reports the
  scanned count (`scanned_commit_count`) beside the offending commits, and
  `preview` lists the matching commits. The CLI emits raw evidence only;
  maintainers and agents turn it into reviewed `reports/` entries using the
  MAINTENANCE.md procedure.
- **Real-history verification** — three read-only scans of external
  repositories ([awesome-agent-trust](reports/awesome-agent-trust-sanitizer-check.md),
  [repo-health-scan](reports/repo-health-scan-sanitizer-check.md),
  [python-project-workflow-skill](reports/python-project-workflow-skill-sanitizer-check.md))
  found zero AI attributions, produced the contributor-preservation regression
  test, and surfaced the scan-scope defect that the all-ref change resolved.
  Recorded in `RESEARCH.md` §7.

Verification: the checker lives under `scripts/`, its behavior is locked in
`tests/test_check_pr_hygiene.py`, and the workflow's read-only permissions and
schedule are defined in `.github/workflows/pr-hygiene.yml`.

## v0.5 — downstream consumption

Completed for v0.5 (2026-10-11):

- **One-step downstream check** — documented and exercised for consumers: a
  downstream workflow runs the entire read-only scan as a single
  `uvx --from git+https://github.com/CodeSigils/ai-repo-sanitize@<version|sha> ai-repo-sanitize check --path .`
  step under `astral-sh/setup-uv`, with the bare exit code as the gate
  (0 clean, 1 found) and `--format json` for machine-readable evidence.
  `.github/workflows/downstream-check.yml` proves the shape on fresh runners
  against disposable clean and attributed repositories on every push. A custom
  composite action remains deferred unless repeated downstream use shows that
  the plain source-pinned step is inadequate. Recorded in `RESEARCH.md` §7.

Verification: the downstream-check workflow runs the
documented one-step command on every push and fails if the exit-code contract
breaks.

## Completed governance work

- **Workflow-script navigation contract** — completed 2026-11-07:
  `docs/reference/ci-workflow-map.md` records each checked-in Python script
  invoked by CI, while `scripts/validate-docs.py` verifies map/workflow/script
  parity. Workflow YAML remains authoritative for orchestration; the map is a
  discoverability layer for maintainers and graph-navigation tools.

- **Branch ruleset baseline** — completed 2026-11-06: `protect-master`
  requires a pull request, an up-to-date branch, `actionlint`, `quality`, all
  five `python-compat` checks, and `Exercise one-step downstream check`;
  deletion, force-pushes, and bypasses remain blocked. Default CodeQL scans
  Python and GitHub Actions independently as an alerting control, so stale
  advanced-setup check names are not required status checks. Approval remains
  optional for the sole-maintainer policy; revisit it only if a second
  maintainer becomes available.

## v0.3.0 audit follow-up

- The shared rewrite preflight covers worktrees, index flags and literal
  target names. Raw object scanning and per-line review protect message and
  contributor identity. The publication report separates local ref changes
  from the branch pushed. See [design decisions](RESEARCH.md#5-design-decisions).
- The [recovery guide](MAINTENANCE.md#logging-and-state) owns the phase table.
  The claims checker includes operational documentation and report paths.
- The [credit matrix](tests/test_release_matrix.py) checks raw messages
  across the hook, proposed-message check, history scan, preview and rewrite.
  The [recovery drill](tests/test_integration.py) simulates an accepted push
  with a lost response and restores both original tips from the mirror.
- [Release checks](MAINTENANCE.md#releasing) compare archive contents and
  versions and exercise both scenarios against the installed wheel. The
  2026-12-29 audit found 68 local Graphify files in a source build. The
  published v0.2.0 source archive and the clean checkout were unaffected.
- The published v0.3.0 artifacts passed the installed-wheel checks. The
  pinned `uvx` example ran successfully. Doom adopted the verified commit
  in [PR #3](https://github.com/CodeSigils/doom-config/pull/3) for its
  read-only hook and CI checks.

## v0.3.1 safety patch

### Release notes

Use a fresh disposable clone and a clean Git environment. v0.3.0 can
silently clear a pending merge, duplicate a stash entry or operate on a
different repository when Git paths are inherited. A mirror of refs can
miss earlier stash entries. Preserve the original repository. If a run
stopped or its outcome is uncertain, [inspect the backup, marker and remote](MAINTENANCE.md#logging-and-state)
before retrying. This update cannot restore previously lost work.

The patch refuses [redirected repository paths](RESEARCH.md#inherited-git-paths),
unfinished operations, stashes, ignored files and hidden submodule changes.
A separate index blocks rewriting. The file-only commit hook still works
inside Git. Signature loss and publication continue to require explicit
approval.

### Unfinished merges and stashes

The [v0.3.0 trial](RESEARCH.md#unfinished-merges-and-stashes) showed that
an empty status can hide an unfinished merge and that the mirror may lack
older stashes. Both `rewrite` and `rewrite_messages()` now use the
[shared guard](src/ai_repo_sanitize/safety.py) to refuse either condition
at entry and again before filtering. Neither operation should be cleared
automatically.

- [Integration tests](tests/test_integration.py) verify the merge parents
  and message, stash order, object IDs and contents, index bytes, tracked
  file, local refs and bare remote tips. Initial refusal leaves no backup
  or marker. Late refusal preserves the newly introduced work.
- The [installed-wheel checks](scripts/check-release.py) cover both CLI
  refusals with publication requested against a throwaway remote and a
  successful local rewrite with exact expected message bytes.

### Paused operations, submodules and recovery

- [Pending-work trials](RESEARCH.md#paused-operations-and-hidden-work)
  cover clean-looking cherry-picks, reverts, rebases and bisects, ignored
  files and hidden submodule edits. The preflight also rejects submodule
  `ignore=all` before export can omit a gitlink. A visible clean submodule
  remains supported.
- [Shared-history and interruption drills](RESEARCH.md#interrupted-recovery-and-shared-history)
  verify signed merge and tag handling, a single leased publication target,
  abrupt termination during filtering and a failed marker write. Both
  interrupted cases restored original branch and tag IDs in a separate
  repository. The installed-wheel gate repeats these cases on POSIX.

### Publication and downstream adoption

[Release v0.3.1](https://github.com/CodeSigils/ai-repo-sanitize/releases/tag/v0.3.1)
shipped on 2026-12-30 from `4bf21f0cdaa27b9b3f2d49f9ecd168fb320480d7`
after [PR #43](https://github.com/CodeSigils/ai-repo-sanitize/pull/43).
Both downloaded archives matched GitHub's published checksums. The local
build had different archive bytes, but all 64 source files and 16 wheel
entries matched after extraction. The downloaded wheel passed 19 tests
and 13 subtests. The tagged `uvx` example returned 0 for clean history
and 1 for the seeded credit, with the expected JSON evidence.

[Doom PR #4](https://github.com/CodeSigils/doom-config/pull/4) pinned the
same commit for the message hook and CI. Installed metadata confirmed
the revision. The hook accepted human credit and rejected both branding
and the earlier incident fixture. [Post-merge CI](https://github.com/CodeSigils/doom-config/actions/runs/52717496283)
passed. Both integrations are read-only. No history was rewritten.

### Prevention before history repair

[User instructions and the hook trial](RESEARCH.md#agent-instructions-and-message-prevention)
now cover generation guidance and a disposable SSH-signed commit.
The agent's actual instruction context, proposed message, recorded commit
and enforced range remain separate observations. Keep history repair
outside routine prevention. No client-specific integration is planned.

### Contributor display follow-up

The [Doom recheck](reports/doom-config-sanitizer-check.md#contributor-display-follow-up-2026-12-30)
found no matching attribution on fetched refs, including the CI recovery
commit. GitHub still resolves the two original commits with the old
credit by ID. The cause of the recurring sidebar entry is unknown. Keep
display checks separate from rewrite success criteria. Follow the
[sidebar procedure](MAINTENANCE.md#when-the-contributors-sidebar-disagrees)
and escalate if the discrepancy persists after about 24 hours. Reopen repair only
with an affected ref and commit, followed by a separate owner decision.

The [read-only regression](RESEARCH.md#which-refs-did-the-agent-actually-check)
now covers both JSON commands with an old object, a pull head pointing
at it and the same object after removing the fixture ref. The hosted
display remains an observation for the owner.

## Next audit and release checks

For each patch, run the [release checks](MAINTENANCE.md#releasing) from a
clean checkout of the intended release commit. Confirm that the tag is
unused and obtain publication approval. Include safety limits and recovery
steps in the release notes. Recheck published artifacts before considering
downstream pin changes.

For future preservation tests, use generated histories, isolated Git
configuration, temporary identities, file-only transport and throwaway
bare remotes. Mock hosted APIs. Record versions, expectations, actual
changes, recovery and limits in [RESEARCH.md](RESEARCH.md). Reproduce
failures in tests before marking them fixed. Never use live projects,
production credentials or a real default-branch switch.

### Performance after safety checks

Measure elapsed time, peak memory and Git process counts for a long clean
history and one with scattered matches. Compare full scans with the CI
missing-base fallback using the same commits and verify identical findings.

## Other queued work

- **Behavior-completeness contract** — replace the aspirational claim that every
  code path has a test with a reviewed, machine-checked inventory of public
  command scenarios and rewrite safety invariants. First define stable scenario
  IDs for `check`, `preview`, and `rewrite`, map each to an observable test,
  and add a CI checker that fails when a required scenario loses its mapping.
  Do not adopt a blanket line-coverage target: a percentage cannot prove the
  backup, unchanged-tree, residual-scan, or explicit-push guarantees.
- **PR-hygiene expansion review** — after 30 days of scheduled evidence,
  decide whether stale remote branches add actionable signal. Do not add a
  write scope, comments, or auto-merge unless the recorded failures show that
  the current read-only report is insufficient. The initial pattern combines
  `repo-health-scan`'s seven-day failure signal, `python-project-workflow`'s
  14-day PR debt criteria, and `zensical-skill`'s stale-state/roadmap gates.
- **Low-value fillers (back-burner)** — optional `evals/` + `schemas/` dirs
  (org convention) and issue templates.

## Distribution policy

- **GitHub source is the supported distribution channel** — downstream users
  run `uvx --from git+https://github.com/CodeSigils/ai-repo-sanitize@<version|sha>`
  and pin a released tag or full commit SHA. GitHub Releases remain the
  versioned release record; this project does not publish to PyPI.
- **Reconsider PyPI only with evidence of friction** — add it back to the
  roadmap only if recurring downstream use demonstrates that source-pinned
  `uvx` is materially inadequate. A registry release would create a broader
  public support and compatibility commitment, which is not justified for this
  focused maintainer tool today.

## Non-goals

No Vale prose linting, static site generator, MCP servers, or
semantic/ML drift layers, no external link-checker binaries (stdlib
`verify-urls.py` suffices).

## How to update this file

1. When a behavior or validation-contract change makes a roadmap claim stale,
   update this file and any relevant evidence in `RESEARCH.md` in the same
   change. The CI documentation-coverage warning is advisory and does not
   determine which documents require revision.
2. Bump `Last reviewed:` on substantive edits. The freshness gate checks
   the date, while review establishes accuracy.
3. Run `uv run python scripts/validate-docs.py` before finishing any docs
   change; it is part of the canonical gate in
   [CONTRIBUTING.md](CONTRIBUTING.md).
