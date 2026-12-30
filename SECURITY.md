# Security Policy

> Last reviewed: 2026-12-30

## Scope

ai-repo-sanitize manipulates commit history — a high-trust operation. Treat
any defect as a security defect if it could cause a repository owner to
believe attribution was removed when it was not, or to lose data.

## Matching and publication boundaries

The [matching policy](README.md#matching-and-review) recognizes complete
candidate lines. Name and account matches are heuristics. A candidate can
refer to a human or quote an example. Protect unverified identities, subjects
and body text until an owner explicitly approves the exact commit and line.
Report accidental deletion or missed machine credit privately with a
minimal synthetic example. Never use an approval to suppress human credit.

Use a full, disposable single-worktree clone from a clean Git environment.
Inherited Git paths can redirect a scan or rewrite to another checkout.
Refuse hidden index entries
and keep other processes from editing the checkout. Leave pending Git
operations, stashes, ignored files and submodule edits in the original
repository. A ref backup cannot reliably recover them. Review the
[rewrite preconditions](README.md#rewrite-a-disposable-clone). A successful
push updates one branch. Verify the destination separately before claiming
repository-wide cleanup.

Use credential-free remote URLs and a Git credential helper. The mirror
configuration and [recovery marker](MAINTENANCE.md#logging-and-state)
record the source. Keep them private. GitHub contributor lookup is opt-in
after publication. A cache nudge is a separate remote write with its own
approval, verification and recovery requirements.

The signature guard detects signed-object markers without authenticating
the signer. Treat unexpected signature loss without explicit approval,
changes to unmatched message bytes or publication after a failed history
comparison as data-loss defects. Preserve the mirror backup privately.

## Reporting

- Do **not** open a public issue for suspected vulnerabilities.
- Report privately via GitHub's private vulnerability reporting on this
  repository (Security -> Report a vulnerability).
- Include the ai-repo-sanitize version, the git version, the exact trailers
  involved, and a minimal reproduction (prefer a `git log` excerpt over
  actual history).
- You will get an acknowledgment within five working days and a timeline for
  a fix and release.

## Handling

- Fixes include a regression test in the affected suite and updated guidance.
  Matcher changes also require `tests/test_patterns.py`.
- Security fixes are released promptly and announced in the release notes.

## Commit and release integrity

- Releases require a `v*.*.*` tag whose commit is reachable from `master`; the
  release workflow reruns the canonical gate before it receives write
  permission to publish. Before upload, the release job checks the tag,
  package metadata, source manifest, wheel modules and installed CLI using
  the [release checks](MAINTENANCE.md#releasing).
- The `validate` workflow (`ci.yml`) runs the canonical gate on every push to
  `master`, tag push, and pull request. External URLs documented in the
  repository are re-checked separately by `url-audit.yml` on a weekly schedule
  and on manual dispatch, so a routine push cannot cancel that audit.
- No maintainer commit carries an AI-attribution trailer; the
  `.githooks/commit-msg` hook rejects them on every clone that installed the
  hooks.

## Dependency policy

- Runtime dependencies are intentionally minimal (the stdlib). History scans use `git`.
  Rewrites require `git-filter-repo`, and the optional cache nudge uses `gh`.
- Dev dependencies are pinned via `uv.lock`; keep them current with
  dependency updates through the standard review process.
