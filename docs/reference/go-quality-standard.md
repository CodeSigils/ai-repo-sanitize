# Go quality standard

This reference guides changes to the experimental Go implementation and its
maintainer tools. Python remains the supported implementation and comparison
oracle during migration. The [migration contract](go-migration-contract.md)
owns behavior and evidence gaps; the [Python-free rewrite design](python-free-rewrite-design.md)
owns its design and cutover decisions. This document does not approve the
design, a production cutover, or a release.

## Safety and correctness

- State the affected invariant and failure boundary before changing a rewrite,
  scan, backup, publish, or recovery path. Refuse when a safety precondition
  cannot be established; a failed check is not evidence that a condition is
  absent. Distinguish an absent value, an unsupported state, and a failed
  query; test each outcome. Preserve the underlying error and give actionable
  context.
- Bind checks to the exact objects and refs they cover. Separate planning,
  verification, local mutation, and publication; do not describe an observed
  snapshot as an atomic namespace freeze. Follow the design's explicit lease,
  recovery, unsupported-repository, and signature policies.
- Keep source and disposable staging object stores isolated and verify the
  boundary before writing. Do not silently drop unsupported object or ref
  shapes, metadata, or bytes. Record intentional oracle differences and limits
  in the migration contract with executable evidence.
- Treat a failed or interrupted remote operation as potentially ambiguous
  where the remote may already have changed. Report what to inspect; do not
  retry a side effect automatically without a defined, verified recovery rule.

## Go implementation

- Use `gofmt` and idiomatic, small interfaces at real effect boundaries. Pass
  subprocess arguments separately, avoid shell interpolation, and preserve
  error causes when callers need to inspect them. Do not log credentials.
- Define error classes and recovery information at observable boundaries. Use
  wrapped errors where callers must distinguish causes; include the affected
  operation or ref when useful. Test error classes and recovery information
  without relying on complete error-string equality unless it is contractual.
- Check meaningful errors and short writes. Bound external input, memory,
  retries, and execution time where the operation requires it; document a bound
  or an unresolved resource limit rather than silently truncating data.
- Propagate cancellation through long-running operations where appropriate and
  define its behavior at each side-effect boundary. A canceled subprocess may
  already have changed local or remote state; preserve recovery information and
  treat an uncertain outcome as such rather than automatically retrying.
- Give each started subprocess, pipe, file, timer, and response body an owner
  responsible for completion or cleanup. Exercise early exits, failed reads,
  and cancellation where relevant so a child cannot be left waiting indefinitely.
- Keep production behavior explicit and testable. Avoid new dependencies or
  abstractions without a demonstrated need and an ownership and update plan.

## Evidence and validation

- For pure parsing and matching, exercise malformed input, boundary cases,
  byte preservation, and differential fixtures against Python where the
  contracts overlap. Use fuzzing for suitable deterministic parsers and retain
  minimized regressions as fixtures.
- For repository mutations and recovery, use disposable repositories and
  local remotes, fake service interfaces, and failure injection. Assert both
  the intended effect and the absence of forbidden effects; test leases,
  interrupted operations, and uncertain outcomes where relevant.
- Make test prerequisites explicit and detectable rather than assuming a
  machine-specific path. Use deterministic failure injection and independent
  expected results where practical. Distinguish an unavailable prerequisite
  from a passing scenario and report skipped coverage.
- Keep verification independent of the transformation where feasible. Passing
  the Go race detector does not establish safety for Git ref transactions,
  subprocess interruption, remote behavior, or unexecuted paths.
- Run the existing [canonical Python gate](../../CONTRIBUTING.md#canonical-validation-gate)
  and the applicable [experimental Go checks](../../go/README.md). The
  [CI workflow](../../.github/workflows/ci.yml) defines its actual Go job and
  toolchain. Record what ran, platform, failures, and remaining gaps; do not
  weaken tests or gates to claim parity.
- Before cutover, run the safety and differential matrix on declared supported
  platforms as specified in the [rewrite design](python-free-rewrite-design.md#evidence-required-before-cutover).
  Cross-compilation alone does not establish runtime behavior.
- Before optimizing, measure representative synthetic histories and preserve
  baseline commands, input shapes, output equivalence, time, and memory.
  Profile the observed bottleneck; retain the same safety and failure behavior
  and remeasure after the change.

For Go changes, run these checks from the repository root after setting up the
locked Python development environment required by the differential tests:

```sh
gofmt -l go
PATH="$PWD/.venv/bin:$PATH" go -C go test -race ./...
go -C go vet ./...
```

`gofmt -l go` must print no paths. The `go test` command compiles and
type-checks the Go packages and test code selected for the current platform,
then runs the tests with the race detector. `go vet` adds its static checks; it
is not a separate type checker. These commands do not establish coverage for
other platforms or unexecuted paths. The linked CI workflow remains the source
of truth for its configured job.

Evaluate `govulncheck` for periodic or release use with an owner, pinned tool
version, update process, and response plan before making it a required gate.
Review new module and tool dependencies for need, provenance, and maintenance.

Primary Go guidance and this repository's interpretation are recorded in
[RESEARCH.md](../../RESEARCH.md).
