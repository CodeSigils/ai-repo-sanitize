# Go quality standard

This reference guides changes to the experimental Go implementation and its
maintainer tools. Python remains the supported implementation and comparison
oracle during migration. The [migration contract](go-migration-contract.md)
owns the active direction, behavior and evidence gaps; the historical
[Python-free rewrite design](python-free-rewrite-design.md) records its own
candidate design and evidence. This document does not approve the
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
- Treat output writers, callbacks, and subprocesses as boundaries where observed
  state can change. When a side effect depends on a snapshot, repeat applicable
  checks after those calls and before mutation. For example,
  `TestPublishLocalLeasePlanRejectsChangesDuringReport` injects ref and state
  changes while the publish report is written. Rechecks narrow race windows;
  they do not lock the observed state.
- When a rewrite promises a backup, identify the refs and objects in its rewrite
  scope, verify that the backup retains them, and bind the rewrite to that
  snapshot. Test a local-only branch or tag and snapshot drift before rewrite.
- Define ownership of recovery markers and temporary paths. Before initial
  creation, refuse existing marker and temporary paths; create temporary files
  exclusively and specify symlink handling. Distinguish initial creation from
  authorized phase updates, and test that pre-existing files survive refusal.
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
  or an unresolved resource limit rather than silently truncating data. Batch
  readers must validate sizes before allocation; use evidence to choose limits
  or a bounded streaming design rather than selecting arbitrary thresholds.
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
- For configuration-sensitive Git fetch or push changes, exercise relevant
  settings that can widen effects, such as automatic tag following. Compare
  the complete remote ref set before and after the operation, not only the
  requested branch.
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
  Include large objects and many-ref histories where relevant, and record peak
  memory. Profile the observed bottleneck; retain the same safety and failure
  behavior and remeasure after the change.

### Example: investigate a ref-transaction failure

1. Record the exact commit and any uncommitted changes under review. Use an
   isolated review checkout for that snapshot, preserving the active worktree.
   Identify which changes the checkout contains before interpreting results.
   Report whether checks ran against the committed tree, the worktree, or both,
   and report failures even when the affected path is experimental.
2. Create synthetic source and staging repositories with `t.TempDir()`. Use
   only disposable refs and local remotes; never inject failures into a real
   repository or remote.
3. Capture the original refs, then inject one failure at a named boundary. For
   example, a test-only Git wrapper can let a local `update-ref` transaction
   succeed and then return an error to simulate a lost command result. Keep the
   wrapper and its environment inside the test fixture.
4. Inspect the returned error **and** the actual refs and objects. Compare them
   with the expected recovery contract, including which changes must be absent.
   Record the observed result and what the fixture does not establish; a local
   wrapper does not prove real-host, process-kill, or power-loss behavior.
5. A probe that reproduces a defect is evidence of the defect, not a passing
   product test. When fixing it, add a permanent regression test asserting the
   intended behavior and rerun the applicable gates.

Illustrative test shape (the fixture and assertions belong in executable tests):

```go
func TestApplyAfterLostTransactionResult(t *testing.T) {
    // Create disposable repositories and capture their original refs.
    // Run the real local transaction, then inject a failed client result.
    // Call the apply helper and inspect its error and the actual refs.
    // Assert the documented recovery behavior and any forbidden side effects.
}
```

For a checked-in executable example of expected-old-value refusal, see
`go/ref_tx_test.go::TestAtomicUpdateRefsFailsClosedOnStaleOld`.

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
