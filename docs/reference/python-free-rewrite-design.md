# Python-free rewrite engine: design for review

Status: **proposed, not approved for implementation or production**.
Checked: 2026-12-14. This design does not replace the supported Python CLI or
the experimental Go wrapper. Its purpose is to make the architecture and
the proof required for a Python-free rewrite reviewable. The runtime contract
and outstanding migration gates are in [the migration inventory](go-migration-contract.md).

## Decision under review

Investigate a Go-controlled rewrite staged in an isolated repository, using
Git's own object and reference commands. Keep `git-filter-repo` as the
supported engine until a design review and the evidence below are complete.
No custom history writer is approved by this document.

| Approach | Benefits | Reasons it is not selected for cutover |
| --- | --- | --- |
| Retain `git-filter-repo` | Mature behavior and an existing test oracle. | Requires Python, including for the callback; cannot meet the Python-free endpoint. |
| Go filter over `git fast-export` / `fast-import` | Uses Git's supported stream transport and avoids writing a Git object database. | The stream is binary-framed, not line-oriented. Export/import can strip extended headers, invalidate signatures and canonicalize objects; tree tags and unusual tag locations have documented limits. An importer can update refs before the entire operation is verified. |
| Go orchestration of Git object plumbing in an isolated staging repository | Allows an explicit old-to-new map, byte-level inspection, and a separate reference-update boundary. Git handles object storage and repository hash format. | The transformation and graph traversal would be a new history writer. Preserving commits, tags, signatures, unusual headers and all refs requires a reviewed specification and extensive proof. Ref transactions do not lock an entire namespace against newly created refs. |
| `go-git` based writer | Go-native library with documented Git compatibility work. | Adds a substantial dependency and does not by itself prove message-only transformation, all object/ref formats, safe concurrent updates, or parity with native Git. Its compatibility matrix is capability evidence, not proof of this workflow. |
| `git filter-branch` | Available with Git on many systems. | Git recommends an alternative such as filter-repo; it is not a justified replacement for the existing safety-sensitive engine. |

Sources and pinned revisions are recorded in [RESEARCH.md](../../RESEARCH.md).
The staging/object-plumbing approach is a **candidate for review**, not an
adopted engine or a claim that custom code is safer than filter-repo.

## Preliminary inventory experiment

An internal, read-only Go inventory experiment records the repository object
format, shallow state, HEAD state and observed ref names, object IDs, object
types and symbolic targets. Disposable fixtures exercise SHA-1 and SHA-256,
unborn and detached HEAD, branches, a symbolic ref, lightweight and annotated
tags, and a tree ref. They compare ref and worktree state before and after the
inventory and check that subprocesses disable optional locks, replacement
lookup, lazy fetch and transport protocols. This code is not wired into the
CLI or rewrite path. It does not prove complete object availability, an atomic
snapshot, safe concurrent ref changes, or any of the rewrite invariants below.

Two disposable SHA-1 fixtures exercise Git's ref transaction boundary on
Linux with Git 2.53.0: a stale expected value aborts both requested updates,
and a new branch can be created while an unrelated ref update is prepared.
These observations reinforce the namespace-concurrency gap; they do not prove
crash consistency, reader isolation, behavior on other Git versions or a
complete rewrite protocol.

## Proposed boundaries and invariants

1. Refuse unsupported repository shapes before changing the source: shallow or
   incomplete history, replacement refs, dirty worktrees, malformed objects,
   and any object/ref form for which the implementation lacks proof. Decide
   separately how to support worktrees, alternates, promisor objects, SHA-256,
   symbolic refs and detached HEAD. Refusal must not be mistaken for a scan
   that found no attribution.
2. Capture exact source refs and the objects reachable from them. Build a
   durable mirror backup and verify its source and relevant tips. Capture the
   original object format and tree IDs. New or moved refs after capture must
   never silently be overwritten or published as if verified.
3. Generate candidate objects only in an isolated staging repository. Keep
   original and candidate commit/tag IDs in an explicit mapping. Transform
   commit messages using the byte-level contract; do not use line filters on
   a binary export stream. Preserve parent order, every tree and all retained
   author/committer metadata. Reject unsupported encodings and headers rather
   than silently normalizing them until their behavior is specified.
4. Verify the complete candidate graph independently: all mapped commit
   trees and parents; annotated and lightweight tags and their targets;
   ref coverage; message transformation and human trailers; malformed-byte
   handling; and residual attribution across the intended snapshot. Decide
   how messages containing old commit IDs and empty/degenerate commits should
   behave; filter-repo may alter these and it is not automatically normative.
5. Transfer candidate objects without updating the source's user refs. Apply
   only approved ref updates with expected-old-ID checks in a single Git ref
   transaction. Git documents all-or-none updates when locks and expected
   values match, but concurrent readers may see a subset, and a transaction
   over known refs does not prevent another process creating a new ref. The
   design must specify how to detect or safely refuse namespace changes and
   how source worktree/index consistency is maintained. Do not equate an atomic
   ref transaction with an atomic whole-repository operation.
6. Publish only the validated selected commit, with an explicit lease bound to
   the verified backup tip and a verified endpoint. Preserve the existing
   independent opt-in for cache nudge. A push, API change or local ref update
   must not occur on verification failure. Define behavior if interruption
   occurs after a local transaction but before or during a push.
7. Leave original objects, reflogs, backup and recovery information intact
   unless a separately reviewed cleanup policy says otherwise. A clean
   reachable-ref scan is not proof of deletion from reflogs, unreachable
   objects, remote caches or other clones.

## Decisions that must be resolved

- **Signatures:** changing a commit or tag invalidates its signature. Decide
  whether to refuse signed history, deliberately remove signatures with clear
  reporting, or provide an explicit re-signing workflow. Never retain an
  invalid signature as though valid.
- **Metadata and encodings:** define behavior for `encoding`, multiline and
  unknown headers, non-UTF-8 messages, malformed objects and NUL bytes. Decide
  which differences from the existing filter-repo output are intentional.
- **Ref scope:** specify branch, tag, remote-tracking, custom and symbolic refs,
  detached HEAD, non-commit tags, nested tags, concurrent creation/deletion and
  namespace changes. Do not silently drop unsupported objects.
- **Runtime boundary:** decide supported Git versions and platforms, whether
  the endpoint excludes Python only from owned code or also from all runtime,
  build, test and third-party dependencies, and what installation artifacts
  replace the existing `uvx` path.
- **Recovery and privacy:** specify crash-consistent staging ownership,
  temporary repository retention, backup verification and recovery commands,
  sensitive metadata in logs, and what cleanup may safely remove.

## Evidence required before cutover

All tests must use disposable repositories and local remotes or mocked APIs.
Record Git and platform versions, fixture construction, commands and results.

- Differential tests against the current supported implementation on clean,
  attributed, human-coauthor, CRLF, non-UTF-8, merge, empty-commit and
  multi-ref histories; record intentional differences instead of hiding them.
- Per-object checks for every old/new commit tree and parent list, author and
  committer fields, signed and unsigned commits, annotated/lightweight/nested
  tags and tags of non-commit objects, custom and symbolic refs, detached HEAD,
  unusual encodings/headers, SHA-1 and SHA-256 repositories.
- Ref transaction failure injection: changed, deleted and newly created refs;
  stale backup; multiple endpoints; concurrent local and remote updates;
  replacement-ref changes; hook failures; missing objects; disk-full and
  permission failures. Assert preserved backups, no unintended ref changes,
  no unverified push and explicit error/recovery output.
- Process interruption at every boundary, including staging, object transfer,
  ref transaction prepare/commit, verification, push and optional cache nudge.
  Test repeated signals and ambiguous remote outcomes without contacting real
  repositories or changing a real default branch.
- Actual supported Linux and macOS runners and architectures, large-history
  resource bounds, repeatability, toolchain/dependency provenance, binary
  distribution and downstream installation. CI must demonstrate the new
  gates before the old gate or runtime is removed.

Review must explicitly resolve the decisions above and assess the fixture
results, ref-transaction boundary and failure recovery before the project
implements or adopts a replacement history writer. The current evidence does
not satisfy that review.
