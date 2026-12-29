# Security Policy

> Last reviewed: 2026-12-29

## Scope

ai-repo-sanitize manipulates commit history — a high-trust operation. Treat
any defect as a security defect if it could cause a repository owner to
believe attribution was removed when it was not, or to lose data.

In particular, the matching trade-off in `src/ai_repo_sanitize/patterns.py`
matters here:

- A `Co-authored-by` line is only removed when one of the known agent names
  appears on it (so human co-authors are preserved by design).
- A branded line (`Ultraworked with`, `Generated with`, `Assisted with`) is
  always treated as AI attribution.

A finding that a name on the agent list matches an innocent human trailer, or
that a variant phrasing bypasses the brand-line rule, is a legitimate security
report against the pattern set — and a test change is the fix.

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

- Fixes land with a regression test in `tests/test_patterns.py` and an update
  to `docs/` in the same commit, per `CONTRIBUTING.md`.
- Security fixes are released promptly and announced in the release notes.

## Commit and release integrity

- Releases require a `v*.*.*` tag whose commit is reachable from `master`; the
  release workflow reruns the canonical gate before it receives write
  permission to publish.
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
