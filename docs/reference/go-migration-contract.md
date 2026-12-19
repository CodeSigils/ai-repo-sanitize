# Go migration decision record

> Status: retired (2026-12-19). Historical record only.

## Decision

- **2026-12-18/19, maintainer decision:** do not pursue a Go migration.
- Keep **Python + `git-filter-repo`** as the only supported implementation.
- Do not attempt a full Go reimplementation of `git-filter-repo`.
- A Go wrapper around `git-filter-repo` was also deprioritized: it would not
  remove the Python/git-filter-repo rewrite dependency, while adding a parallel
  codebase, CI/release, and parity-maintenance cost.
- The rewrite path remains Git/I/O bound; the expected CPU/distribution benefit
  did not justify the maintenance cost for this tool.

## Evidence summary

- A small, non-wired Go experiment (removed from the tree) was used as a
  verification lens. It surfaced real safety/contract gaps and was valuable as
  evidence, but the method cost was high (days of intense work).
- Reusable lesson: prefer small evidence-based slices on the canonical Python
  path - disposable fixtures, differential/oracle checks, and failure injection
  at mutation boundaries - instead of building a parallel port.
- Python safety fixes discovered during that work were kept in the canonical
  implementation.

## Current direction

- No active Go port.
- No Go CI job.
- Canonical implementation: `src/ai_repo_sanitize/` (Python) with
  `git-filter-repo` for rewrites.
