# Python-free rewrite engine: design for review

> **Historical research:** The active migration target is the Go application
> calling Python-based `git-filter-repo`, as specified in the
> [migration contract](go-migration-contract.md#active-migration-plan-go-with-filter-repo).
> The Python-free endpoint and proposed writer in this document are not the
> active plan. The experimental writer was removed from the working tree; its
> evidence remains in history. Statements below describe the earlier proposal,
> not current implementation or cutover requirements for the retained engine.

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

An internal, non-wired Go message-mapping prototype (`stripAttribution` in
`go/patterns.go`, package `sanitize`, tests only) computes rewritten commit
messages with the same line-split/trim semantics as Python
`strip_attribution`/filter-repo callback. Differential evidence (2026-12-16):
`go/sanitize_test.go::TestSharedAttributionFixtures` asserts Go
`stripAttribution` output equals fixture clean for every shared attribution
case, and `TestStripAttributionMatchesPythonOracle` compares Go output to
Python `strip_attribution` on selected cases (empty/clean/CRLF/human-coauthor/
trailing-blank/invalid-bytes/real-world agent forms). This proves
message-mapping parity only; it does **not** prove object-graph rewrite, ref
selection/update safety, tag/signature/encoding/header preservation, publish
binding, crash consistency, or a Python-free rewrite path.

An internal, non-wired Go read-only rewrite-candidate planner
(`planMessageRewrites` in `go/rewrite_plan.go`, package `sanitize`, tests
only) computes which commits in a verified snapshot would change by applying
`stripAttribution` over the same safe scan boundary used by Go check/preview
(`requireRepo` + replacement-ref refusal + `rev-list --all --no-replace-objects`
+ raw commit-object NUL/malformed checks + `log --no-walk=unsorted --stdin`
message read). It performs no object writes, no ref updates, and does not invoke
git-filter-repo. Differential/disposable evidence (2026-12-16):
`go/rewrite_plan_test.go::TestPlanMessageRewritesMatchesPythonOracle` compares
candidate SHA/original/stripped bytes to Python `strip_attribution` over real
Git commit objects (clean/human-coauthor/AI/mixed/generated cases);
`TestPlanMessageRewritesByteSafeInvalidUTF8` proves invalid-UTF-8 message bytes
are preserved/stripped by bytes with Python-oracle parity;
`TestPlanMessageRewritesFailsClosedOnNULCommitObject` proves NUL commit-object
refusal; `TestPlanMessageRewritesCleanRepo` proves no-op clean repos yield no
candidates. This proves read-only candidate-mapping parity over a disposable
snapshot only; it does **not** prove object-graph rewrite, tree/parent/author/
committer/header preservation, tag/signature handling, ref transaction/update
safety, publish binding, crash consistency, or a Python-free rewrite path.

An internal, non-wired Go read-only commit-object parser (`parseCommitObject` /
`readCommitObject` in `go/commit_object.go`, package `sanitize`, tests only)
splits raw commit objects into preserved header bytes and message bytes at the
first header/message separator (byte-level), fails closed on malformed objects
(missing separator, missing tree/author/committer, NUL), and reads commit
objects with `git --no-replace-objects cat-file commit`. It performs no object
writes, no ref updates, and does not invoke git-filter-repo. Differential/
disposable evidence (2026-12-16): `go/commit_object_test.go::
TestParseCommitObjectPreservesRawBytes` proves raw-byte round-trip/reconstruction;
`TestParseCommitObjectStripsOnlyMessagePreservingHeaders` proves message-only
replacement via `stripAttribution` keeps headers byte-identical and matches
Python `strip_attribution` oracle for the stripped message; `TestParseCommitObjectInvalidUTF8ByteSafe`
proves invalid-UTF-8 message bytes survive parse/rebuild and attribution strip;
`TestParseCommitObjectFailsClosed`/`TestReadCommitObjectFailsClosedMissingSHA`
prove fail-closed malformed/missing-object behavior. This proves read-only
parse/preserve-boundary behavior only; it does **not** prove object rewrite/
write, ref updates, tag/signature policy, encoding normalization policy, signed
commit handling, crash/publish safety, or Python-free cutover.

An internal, non-wired Go isolated-staging commit-object rewrite helper
(`buildRewrittenCommitObject` / `writeCommitObjectToStaging` /
`rewriteCommitMessageInStaging` in `go/commit_object_rewrite.go`, package
`sanitize`, tests only) constructs a candidate rewritten commit object by
replacing only the message bytes (headers preserved byte-for-byte), writes that
candidate object with `git hash-object -t commit -w --stdin` into an isolated
disposable staging git repository, and reads/parses it back for verification.
It writes no refs, does not mutate the source repository, and does not invoke
git-filter-repo. Differential/disposable evidence (2026-12-16):
`go/commit_object_rewrite_test.go::TestRewriteCommitMessageInStagingPreservesHeaders`
proves attributed commit headers remain byte-identical, stripped message matches
Python `strip_attribution` oracle, candidate SHA differs, source refs remain
unchanged, candidate object is absent from source, and staging refs remain
unchanged; `TestRewriteCommitMessageInStagingInvalidUTF8ByteSafe` proves
invalid-UTF-8 bytes survive and attribution is stripped with Python-oracle
parity while headers stay unchanged; `TestRewriteCommitMessageInStagingFailsClosedOnNUL`
proves NUL message rejection; `TestBuildRewrittenCommitObjectRejectsMalformedHeaderChange`
proves header-preservation guard. This proves isolated candidate commit-object
construction only; it does **not** prove parent-map rewriting across history,
tree preservation across a rewritten graph, ref transaction/update, tag/signature
handling, publish binding, crash consistency, or Python-free cutover.

An internal, non-wired Go isolated-staging rewrite-map prototype
(`planRewriteMap` in `go/rewrite_map.go`, package `sanitize`, tests only;
`planLinearRewriteMap` alias retained) walks a verified source snapshot in
topological oldest->newest order (`checkedCommitIDsTopoReverse`:
replacement-ref refusal + `rev-list --all --reverse --topo-order
--no-replace-objects` + raw commit-object NUL/malformed checks), parses each
commit read-only, fails closed on missing parent-map entries, remaps parent
headers (0..N parents, preserving parent order) when an ancestor changed, strips
attribution messages when needed, and writes only candidate commit objects to an
isolated disposable staging repo via the existing staging rewrite helper. It
performs no source ref updates and does not invoke git-filter-repo.
Differential/disposable evidence (2026-12-16):
`go/rewrite_map_test.go::TestPlanLinearRewriteMapRemapsParentAndPreservesMetadata`
proves a linear history (root clean, middle attributed, child clean) rewrites the
middle message with Python `strip_attribution` oracle parity, rewrites the child
only because its parent changed, remaps the child parent to the rewritten middle
SHA while preserving child tree/author/committer/message bytes, leaves source
refs unchanged, writes no staging refs, and keeps rewritten objects absent from
source; `TestPlanRewriteMapRemapsMergeParentsAndPreservesMetadata` proves a
2-parent merge remaps only the changed parent while preserving parent order and
merge metadata/message bytes; `TestPlanRewriteMapRemapsOctopusMergeParentsAndPreservesMetadata`
proves a 3-parent octopus merge remaps only the changed parent while preserving
parent order and merge metadata/message bytes; `TestPlanRewriteMapStripsMergeMessageAndRemapsParents`
proves merge-message attribution stripping with Python-oracle parity when parent
remap is also required; `TestPlanLinearRewriteMapCleanHistoryUnchanged` proves a
clean human-coauthor-only history yields an unchanged map. This proves isolated
linear/2-parent/3-parent-octopus-merge parent-remap candidate-object construction only; it does
**not** prove full graph rewrite equivalence beyond covered fixtures, tag/signature/encoding/extra-header policy, ref transaction/update,
source/staging ref safety under concurrent mutation, publish binding, crash
consistency, or Python-free cutover.

An internal, non-wired Go isolated staging-clone end-to-end rewrite prototype
(`rewriteBranchInStagingClone` in `go/staging_rewrite.go`, package `sanitize`,
tests only) clones a local source repo into a disposable staging repo (no
hardlinks), reads the source branch tip with `--no-replace-objects`, computes
the rewrite map from the source snapshot via `planRewriteMap` (writing changed
candidate objects into the staging clone), fails closed when the source tip is
missing from the map or the staging branch tip moved from the expected old tip,
and updates only the staging-local target branch ref (`refs/heads/<branch>`)
with an expected-old-value `git update-ref` when the tip changes. It never
updates source refs and never pushes. Differential/disposable evidence
(2026-12-16): `go/staging_rewrite_test.go::TestRewriteBranchInStagingCloneRewritesHistoryIsolated`
proves a linear+2-parent-merge history with one attributed side commit rewrites
only the staging clone's target branch tip; source refs remain unchanged; staging
`origin/master` remains at the original source tip; reachable staging commits
have no attribution and each message matches Python `strip_attribution` oracle
for the corresponding original commit; tree/author/committer/parent structure is
preserved (remapped parent SHAs only where required, including merge parent
order); unchanged commits keep their SHAs. `TestRewriteBranchInStagingCloneFailsClosedOnMissingBranch`
and `TestRewriteBranchInStagingCloneFailsClosedOnEmptyBranch` prove fail-closed
missing/empty branch handling without source-ref mutation.
`TestRewriteBranchInStagingCloneMatchesPythonRewrite` (2026-12-16) additionally
compares the staging-clone prototype result against the canonical Python
git-filter-repo rewrite path (`ai_repo_sanitize.rewrite.rewrite_messages`) on the
same disposable linear+2-parent-merge fixture (separate disposable clones; no
push/nudge): source refs remain unchanged, both rewritten histories contain no
attribution, and both produce matching commit metadata/message outcomes by stable
tree/author/committer/parent-count/message key. This proves isolated
staging-clone local-ref rewrite behavior and prototype-vs-canonical-Python
differential parity on that covered disposable fixture only; it does **not**
prove source ref-transaction/update safety, remote publish/lease binding,
concurrent mutation safety, tag/signature/encoding/extra-header policy, full
graph rewrite equivalence beyond covered fixtures, crash consistency,
real-remote behavior, or Python-free cutover.

An internal, non-wired read-only verification helper
(`verifyStagingRewriteResult` in `go/staging_rewrite_verify.go`, package
`sanitize`, tests only) checks an experimental staging-clone rewrite result
against source/staging disposable repos: result/entry map consistency, source and
staging target-branch tip equality, reachable rewritten commits have no
attribution, rewritten messages match Python `strip_attribution` oracle for the
original commit, and tree/author/committer/parent structure is preserved with
remapped parent SHAs. It accepts many-to-one old->new mappings when distinct
originals rewrite to identical output objects (valid after attribution-stripping
collisions) while still requiring every mapped original to be accounted for. It
performs no ref/object mutation. Disposable evidence
(2026-12-16): `go/staging_rewrite_verify_test.go::TestVerifyStagingRewriteResultPasses`
proves the covered linear+2-parent-merge fixture passes; `TestVerifyStagingRewriteResultFailsOnTamperedTip`,
`TestVerifyStagingRewriteResultFailsOnRemainingAttribution`, and
`TestVerifyStagingRewriteResultFailsOnSourceTipMismatch` prove fail-closed
tampered-tip, residual-attribution, and source-tip-mismatch detection;
`go/rewrite_map_test.go::TestPlanRewriteMapAllowsManyToOneWhenRewrittenObjectsIdentical`
proves many-to-one mapping is accepted when rewritten objects are identical.
`go/staging_rewrite_verify_test.go::TestVerifyStagingRewriteResultFailsOnManyToOneMetadataMismatch`
proves fail-closed rejection when a many-to-one map would hide metadata loss.
This proves read-only prototype-result verification on covered disposable fixtures
only; it does **not** prove source ref-transaction/update safety, remote
publish/lease binding, concurrent mutation safety, tag/signature/encoding/extra-header
policy, full-graph-beyond-covered-fixtures equivalence, crash consistency,
real-remote behavior, or Python-free cutover.

Prototype hardening (2026-12-16, non-wired): `parseCommitObject` now fails closed
on malformed tree/parent/author/committer header values and unsupported/unknown
headers (including `encoding`); `stripAttribution` trims ASCII whitespace only
(matching Python `bytes.strip`) so UTF-8 NBSP is preserved (`go/patterns_strip_test.go`);
`planMessageRewrites` reads raw commit-object bytes via `readCommitObject` instead
of `git log %B`; `rewriteAllBranchesInStagingClone` re-checks source ref namespace
after planning and after staging-ref updates and fails closed on drift (result is
snapshot-bound only; remaining TOCTOU window is not a namespace freeze).
`planRewriteMap` rejects same/aliased source-staging object stores before writing.
These are prototype safety/accuracy guards only; no rewrite cutover proof.

An internal, non-wired Go isolated staging-clone multi-branch rewrite prototype
(`rewriteAllBranchesInStagingClone` in `go/staging_rewrite.go`, package
`sanitize`, tests only) enumerates source refs and fails closed when any
non-branch ref is present (tags/notes/remotes/custom/replace) or a branch ref is
symbolic/unsupported; it requires at least one local branch ref. It clones the
source into a disposable staging repo (no hardlinks), ensures all source local
branch refs exist in staging at their source tips, computes one shared
`planRewriteMap` from the source snapshot, fails closed on missing/stale source
tip-to-map entries or moved staging tips, and updates only staging-local
`refs/heads/*` refs with expected-old-value `git update-ref` when changed. It
never updates source refs and never pushes. Disposable evidence (2026-12-16):
`go/staging_rewrite_test.go::TestRewriteAllBranchesInStagingCloneRewritesSharedMap`
proves two changed branches and one unchanged branch sharing history are rewritten
consistently from one map (merge branch parent remapped to rewritten side-branch
tip; unchanged clean branch SHA preserved); source refs unchanged; staging
branch refs updated; no attribution remains in rewritten reachable histories.
`TestRewriteAllBranchesInStagingCloneFailsClosedOnTagRef` and
`TestRewriteAllBranchesInStagingCloneFailsClosedOnRemoteTrackingRef` prove
fail-closed unsupported-ref handling without source-ref mutation. This proves
isolated multi-branch (`refs/heads/*` only) staging-clone rewrite with shared map
on covered disposable fixtures only; it does **not** prove tag/remote/custom ref
rewriting, symbolic-ref handling, source ref-transaction/update safety,
publish/lease binding, concurrent mutation safety, signature/encoding/extra-header
policy, full-graph-beyond-covered-fixtures equivalence, crash consistency,
real-remote behavior, or Python-free cutover.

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

- **Signature/header/encoding spec (recorded 2026-12-15, not cutover approval):** current rewrite is message-only (filter-repo `--message-callback` changes commit message bytes by attribution/branding-line rule; tree/parents/author/committer/timestamps/other headers are not intentionally rewritten). Scans refuse NUL/malformed commit objects and read raw message bytes from an explicit snapshot. Python-free rule: parse commit/tag objects as bytes; only the commit message field may change by the specified rule; all other fields/headers/bytes must remain identical unless explicitly specified and fixture-proven. Signed commits/tags are unsupported for rewriting (fail closed) until an explicit signature policy exists (refuse is default; never silently invalidate or present an invalid signature as valid). Unknown/multiline/extra headers, `encoding` semantics, non-UTF-8/invalid bytes beyond defined byte-safe matching, malformed objects/NUL bytes, and tag-object rewrites are unsupported unless separately specified and proven. Record any intentional filter-repo difference with differential fixtures.
- **Ref scope:** specify branch, tag, remote-tracking, custom and symbolic refs,
  detached HEAD, non-commit tags, nested tags, concurrent creation/deletion and
  namespace changes. Do not silently drop unsupported objects.
- **Runtime boundary:** endpoint definition recorded 2026-12-15 (see decision checklist): supported rewrite runtime path must be Git + shipped Go binary only; Python may remain temporarily as dev/test/oracle tooling until cutover proof. Still unresolved: supported Git versions/platforms, third-party dependency policy, and installation artifacts replacing the existing `uvx` path.
- **Publish binding (recorded 2026-12-15, not cutover approval):** publish only the validated selected commit to a verified endpoint. Preconditions: mirror backup exists; backup source URL is known; `origin` fetch and push URLs each resolve to exactly one URL and both match backup source; backed-up `refs/heads/<branch>` tip is available; local branch tip equals backed-up tip before rewrite. After rewrite: rewritten tip must exist, its tree must equal original tree, and the residual attribution scan snapshot must include that verified tip. Publish only when requested and only by bound refspec: refuse if local `refs/heads/<branch>` changed after verification; push exact `<verified_tip>:refs/heads/<branch>` (never bare/current-branch push) with explicit lease `--force-with-lease=refs/heads/<branch>:<expected_remote>` where `<expected_remote>` is the backed-up remote tip. Remote endpoint must remain the verified backup-source/origin target. Cache nudge remains a separate opt-in with its own verified target/tip binding. Unproven: mid-push/transport interruption ambiguity, concurrent remote mutation during transport beyond lease refusal, real-remote GitHub behavior, and crash consistency around local-ref update vs push ordering.
- **Snapshot boundary (recorded 2026-12-15, not cutover approval):** attribution scans use an explicit commit-ID snapshot, not formatted-log traversal alone. For each scan: refuse if replacement refs exist; capture reachable commit IDs with replacement lookup disabled over the full ref scope in effect (`rev-list --all --no-replace-objects` in current Python behavior); raw-check every captured commit object before formatted scan (type/size/complete bytes; reject NUL bytes/malformed object responses); then run formatted scan over exactly that ID set (`--no-walk=unsorted --stdin`, replacement lookup disabled). Pre-rewrite and post-rewrite scans are separate fresh snapshots. Post-rewrite residual scan must include the verified rewritten tip (absence = fail closed) and must scan currently reachable refs at verification time; any attribution found is fail closed. This does not claim an atomic all-namespace freeze (Git ref transactions do not freeze namespace creation); ref/object mutations after snapshot capture remain a risk unless detected. Required compensating controls: replacement-ref refusal + no-replace-objects on relevant commands, fresh post-rewrite all-ref residual scan, bound publish (exact tip + lease), and explicit refusal on detectable namespace/ref delta. Unproven: true concurrent ref-transaction races, object mutation/replacement-object visibility at internal timings, crash/interruption boundaries.
- **Replacement discipline (recorded 2026-12-15, not cutover approval):** replacement refs/objects are untrusted for safety decisions. Refuse when any `refs/replace/` exists before scan and before rewrite. Disable replacement lookup for every safety-relevant Git read (`--no-replace-objects` on rev-parse/rev-list/cat-file/log/ref/tree reads as applicable); set `GIT_NO_REPLACE_OBJECTS=1` for subprocesses that invoke Git internally (e.g. filter-repo). Rewrite enumerates explicit target refs and passes them explicitly (no implicit default ref discovery), excludes `refs/replace/*`, and uses no-add replacement handling (`--replace-refs update-no-add` in current Python path) so rewrite cannot create replacement refs. If a replacement ref/object appears during the rewrite window, treatment is fail closed when detected; no silent trust/fallback to replacement-aware reads. Detection is not atomic across all timings (namespace/object race remains), so Snapshot/Publish compensating controls apply. Unproven: replacement-object visibility at all internal timings, concurrent ref transactions, crash/interruption boundaries.
- **Ref namespace policy (recorded 2026-12-15, not cutover approval):** in scope for safety consideration are all refs visible to Git ref enumeration/reachability (`refs/heads/*`, `refs/tags/*`, `refs/notes/*`, `refs/remotes/*`, `refs/replace/*`, and other custom refs) because any reachable object can carry attribution. Current proven controls: pre-rewrite enumerate refs via `for-each-ref` (explicit ref list to filter-repo) and refuse `refs/replace/*`; scans use `rev-list --all --no-replace-objects` (all reachable refs) with fresh post-rewrite residual scan requiring verified rewritten tip; publish binds exact verified tip + remote lease and refuses local tip drift. Disposable evidence shows fail-closed when attribution-carrying refs are injected during rewrite window (branch/tag/note/remote-tracking/custom namespace) because fresh all-ref residual scan detects reachable attribution. Policy: never silently overwrite/publish on unknown ref namespace delta. Preferred rule for Python-free path: capture pre-rewrite ref fingerprint (name->OID/symbolic target) for in-scope namespaces, refuse on unexpected new/moved/deleted/symbolic-target change except explicitly planned rewritten refs; at minimum require fresh post-rewrite all-ref attribution scan and bound publish. Implementation (2026-12-15, Python oracle; Go parity 2026-12-15): Python `src/ai_repo_sanitize/rewrite.py` and Go `go/rewrite.go` capture pre/post ref fingerprints (name->OID+symref) around filter-repo and fail closed on unexpected added/deleted/changed refs outside the enumerated rewrite-ref set or replacement refs; disposable tests prove benign non-attributed ref addition fails closed (Python: `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_added_during_filter_is_refused`; Go: `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefAddedDuringFilter`; injected-ref-during-filter tests also fail closed at delta check). Unproven: OID changes to existing allowed refs during rewrite are permitted by design (filter-repo may rewrite them), concurrent ref transactions, post-fingerprint/pre-publish races, full namespace freeze, real-remote behavior.
- **Unsupported-repo matrix (recorded 2026-12-15, not cutover approval):** preflight repository shape before source mutation; fail closed as `refused unsupported` (never "clean/no attribution") when shape is unsupported or cannot be proven safe. Current grounding: Go and Python rewrite refuse bare repositories with explicit unsupported-repo errors (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_bare_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsBareRepository`), linked worktrees as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_linked_worktree_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsLinkedWorktree`), repositories with object alternates (configured file or `GIT_ALTERNATE_OBJECT_DIRECTORIES`) as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_alternates_repository_refused`, `test_env_alternates_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsObjectAlternates`, `TestRewriteRejectsEnvObjectAlternates`), partial clones / promisor remotes as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_partial_clone_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsPartialClone`), and non-SHA-1 object-format repositories as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_sha256_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsSHA256Repository`), shallow (`is-shallow-repository=true`) and dirty/staged/unstaged/untracked worktrees before backup/mutation (`go/rewrite.go`, `src/ai_repo_sanitize/pipeline.py`); Python also refuses detached HEAD, unborn HEAD, and missing/unresolvable target branch before backup/mutation (`tests/test_integration.py::RewritePreflightTest`). Go now refuses detached HEAD, unborn HEAD, and missing/unresolvable target branch before backup/mutation as well (`go/rewrite_failure_test.go::TestRewriteRejectsDetachedHeadBeforeBackup`, `TestRewriteRejectsUnbornHead`, `TestRewriteRejectsMissingTargetBranchBeforeBackup`). Both paths require a Git repository and fail on Git errors; scan refuses replacement refs and missing/malformed/NUL commit objects. Full explicit preflight matrix for other shapes is still incomplete in both implementations. Target matrix: shallow/partial clone/promisor/missing objects = unsupported until object-complete proof; dirty worktree = unsupported for rewrite; linked worktree/alternates = unsupported unless worktree-admin/ref/index consistency is specified and fixture-proven (linked worktree, configured/env object alternates, partial clone/promisor remotes, and non-SHA-1/SHA-256 object formats are now explicitly refused; other alternate-delivery mechanisms and unknown object-format shapes remain unproven); bare repo = unsupported/refused until explicit supported contract exists (no worktree-status check, explicit ref/HEAD semantics); unborn HEAD / detached HEAD / missing target branch = unsupported for rewrite unless explicitly scoped; malformed refs/objects/NUL bytes = unsupported; non-SHA-1/SHA-256 object format = explicitly refused as unsupported until explicit fixture-backed support exists; unknown/unreadable object format = unsupported (fail closed). Every allowed shape requires command-level preflight and differential fixture evidence.
- **Crash/interrupt state machine (recorded 2026-12-15, not cutover approval):** Python oracle now writes a minimal durable JSON phase marker next to backup for backup-using runs (`<backup>.rewrite-state.json`, atomic replace; phases `backup-ready`, `rewritten-unverified`, `verified`, `publish-started`, `pushed`, `nudge-started`, `completed` with key context) via `src/ai_repo_sanitize/pipeline.py`; tests cover `backup-ready` left on rewrite failure (`tests/test_integration.py::EndToEndRewriteTest::test_rewrite_failure_after_backup_leaves_backup_ready_marker`), `rewritten-unverified` left on post-rewrite verification failure (`tests/test_integration.py::EndToEndRewriteTest::test_verification_failure_after_rewrite_leaves_rewritten_unverified_marker`), `publish-started` on push failure, `nudge-started` on nudge failure/ambiguity (`tests/test_integration.py::EndToEndRewriteTest::test_nudge_failure_records_nudge_started_marker`), and `completed` on success. Fail-closed postconditions remain code-order based. Phases/postconditions: (1) preflight/backup — no source refs mutated before backup; interrupted/failed mirror clone may leave partial backup dir and rerun refuses overwrite (operator discards only after confirming unused). (2) rewrite — `git-filter-repo` rewrites local objects/refs; interruption before post-rewrite verification leaves ambiguous local state and must not be published (discard work clone or restore from backup). (3) verification — tree/tip/residual checks fail closed; no push on failure. (4) publish — verify origin/backup-source/lease inputs, refuse local tip drift, push exact verified tip with explicit lease; interruption during/after push is ambiguous (remote may/may not accept) so no automatic retry without re-verifying remote state, lease, and local verified tip. (5) optional nudge — separate from publish; marker `nudge-started` is written before cache nudge begins (nudge requires backup); ambiguous/interrupted nudge leaves `nudge-started` as last marker and requires manual GitHub default-branch/scratch-ref inspection. Inside nudge: SIGTERM guarded on main thread; ambiguous scratch push reports unknown outcome and names scratch ref; default-branch flip failure attempts restore then deletes scratch, retains scratch if restore fails. Operator-action recovery/discard table by phase marker is recorded below (no automated restore/recovery CLI). Still missing: automated recovery/restore commands, nudge-internal scratch-push/default-branch phase granularity. Marker writes fsync file then atomic-rename (directory fsync best-effort). Go parity: backup-using rewrite path writes same marker schema/path/phases (`go/rewrite.go`); Go evidence: completed marker and non-backup no-marker (`go/rewrite_state_test.go`); rewrite failure after backup leaves `backup-ready` marker (`go/rewrite_state_test.go::TestRewriteFailureAfterBackupLeavesBackupReadyMarker`); post-rewrite verification failure leaves `rewritten-unverified` marker (`go/rewrite_state_test.go::TestRewriteVerificationFailureLeavesRewrittenUnverifiedMarker`); push-failure leaves `publish-started` marker with verified tip/expected remote (`go/rewrite_failure_test.go::TestRewritePushFailureRecordsPublishStartedMarker`); successful push records `completed`+`pushed=true` marker (`go/rewrite_state_test.go::TestRewritePushRecordsCompletedMarker`); nudge failure leaves `nudge-started` marker with verified tip/expected remote (`go/rewrite_state_test.go::TestRewriteNudgeFailureRecordsNudgeStartedMarker`; minimal test seam, no real network). Unproven: mid-push transport ambiguity, crash between local ref transaction and publish decision, process kill/power-loss at every boundary, real-remote behavior.
- **Differential oracle (recorded 2026-12-15, not cutover approval):** transition oracle is the current supported Python implementation (`ai_repo_sanitize` + maintainer scripts) and its canonical gate/fixtures; experimental Go is candidate-under-test. Before cutover, prove parity with shared/differential fixtures on identical disposable inputs (CLI/exit/output/side effects/refusal classes) across attribution matching, scan/read safety, rewrite/ref-namespace safety, publish/nudge binding, and maintainer-port contracts/failure modes. Record every intentional difference explicitly (reason/surface/fixture); undocumented drift fails. Oracle does not bless safety defects: fixes are allowed only as explicit contract changes with fixture evidence in both implementations. Retire Python oracle only after Python-free endpoint is met, differential+failure-injection matrix is green on supported platforms, and cutover gate is approved.
- **Cutover gate (recorded 2026-12-15, not cutover approval):** no implementation replaces the supported `git-filter-repo`/Python path until the decisions above are resolved and the required differential + failure-injection matrix is green on supported platforms. While unresolved, Python remains canonical and Go/Python-free work remains experimental/non-canonical (no hook/workflow/release/canonical-gate cutover). Cutover to a canonical Go runtime path requires: Python-free endpoint satisfied for supported `check/preview/rewrite` (Git + shipped Go binary only; no Python/filter-repo/callback); unsupported-repo matrix enforced fail-closed; snapshot/replacement/ref-namespace/publish/signature-encoding/crash-interrupt decisions implemented as specified; differential oracle evidence green on declared supported Linux/macOS platforms/architectures; failure-injection evidence for rewrite/publish/ref-race/corruption/interrupt boundaries on disposable fixtures (real repos/remotes never used); maintainer-command parity/gates migrated; docs/hooks/CI/release/downstream install/rollback instructions updated together. Python oracle/packaging removal is a separate, later, explicitly reviewed step only after no remaining safety evidence gap. Delivery (commit/push/PR/merge/release) and any real-repo history rewrite require explicit authorization.
- **Recovery and privacy:** specify crash-consistent staging ownership,
  temporary repository retention, backup verification and recovery commands,
  sensitive metadata in logs, and what cleanup may safely remove.

### Recovery/discard actions by phase marker (Python oracle, recorded 2026-12-15)

Python and Go report that the scratch branch is retained when restoring the
default branch after the nudge wait fails. Disposable/mock evidence:
`tests/test_platform.py::PublishTests::test_nudge_reports_retained_scratch_when_restore_after_wait_fails`
and `go/nudge_test.go::TestNudgeRecovery`; real GitHub behavior is not established.
On scratch deletion failure, both paths report an unknown outcome and identify
the ref. Disposable fixtures confirm a newer scratch ref survives a failed
lease and a failed client result can follow successful deletion:
`tests/test_platform.py::PublishTests::test_nudge_does_not_delete_concurrently_advanced_scratch`,
`go/scratch_test.go::TestScratchDeletionRejectsConcurrentAdvance`, and
`go/scratch_test.go::TestScratchDeletionAcceptedThenErrorReportsUnknownOutcome`.
When a switch failure is followed by a restore or cleanup failure, Python
reports both errors; the disposable cleanup-failure case preserves the
concurrently advanced scratch ref:
`tests/test_platform.py::PublishTests::test_nudge_reports_switch_and_cleanup_failures`.

Marker file (backup-using rewrite runs only): `<backup>.rewrite-state.json` (atomic JSON, `version:1`). No automated restore/recovery CLI command exists; actions below are operator procedures. Never retry publish automatically after an ambiguous/interrupted push.

| Marker phase | Meaning | Required operator action |
| :--- | :--- | :--- |
| no marker / no backup | No durable marker (current non-backup runs) or run not started | Rely on command output and `git status`/ref inspection; do not assume publish state. Prefer rerun from clean disposable/backup-backed context. |
| `backup-ready` | Backup/preflight completed; rewrite not marked complete. Local refs may already have changed. | Treat local state as untrusted; discard work clone and keep backup. Do not push. Rerun from clean clone/work copy. |
| `rewritten-unverified` | Local rewrite may have changed refs/objects; verification not completed | Treat local state as untrusted. Discard work clone; do not publish. Restore from mirror backup manually (no automated restore command) or reclone; rerun checks before any publish. |
| `verified` | Verification passed; publish not started | No push performed. If publishing, re-verify remote tip/lease/endpoint freshness before any manual action; prefer rerunning tool. If not publishing, discard work clone / keep backup. |
| `publish-started` | **Ambiguous**: push was attempted (or about to be attempted) | Do **not** auto-retry. Compare remote `refs/heads/<branch>` tip to marker `expected_remote` and `verified_tip`; inspect local ref and command logs. If remote accepted verified tip, record outcome explicitly; if not, rerun from clean verified state only after confirming remote state. Preserve marker and backup. |
| `pushed` | Push command returned success | Verify remote tip matches `verified_tip`. If nudge was requested, next marker should become `nudge-started`; if interrupted before that, treat as post-push/pre-nudge and inspect state before nudge. |
| `nudge-started` | Cache nudge entered (ambiguous boundary) | Nudge may have pushed scratch ref, flipped default branch, or been interrupted. Do **not** auto-retry. Inspect GitHub default branch and `refs/heads/refresh/sidebar-flush` (or nudge error output) manually; restore default branch and delete/retain scratch ref per observed state. Preserve marker and backup. |
| `completed` | Normal process exit | Read `pushed` field: `false` = local rewrite only; `true` = push returned success (still verify remote when needed). If nudge was requested, `completed` means nudge returned without error; still verify remote/default-branch state when needed. |

Non-backup rewrite runs (local rewrite without `--backup-dir`; `--push`/`--nudge-cache` require backup) do not emit a phase marker. Decision (recorded 2026-12-15): no marker without a backup anchor/path; operators use normal git/worktree recovery for local-only runs. Evidence: `tests/test_integration.py::EndToEndRewriteTest::test_rewrite_without_backup_does_not_emit_phase_marker`.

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

## Design review (2026-12-15, not approval)

Focused review against proven/current safety invariants (Python path + disposable
fixture evidence). This records gaps/questions; it does not approve
implementation.

| Invariant / current control | Design coverage | Gap / question to resolve before implementation |
| --- | --- | --- |
| Snapshot scan boundary: refuse NUL bytes and existing replacement refs before formatted scan; disable replacement lookup; feed verified commit IDs to formatted log (`--no-walk=unsorted --stdin`); require verified tip present in residual scan snapshot. | Sections 1-2 mention replacement refs, malformed objects, exact source refs, and independent verification; section 4 mentions residual attribution across intended snapshot. | Design does not specify the equivalent of "scan exactly this verified snapshot" for both pre/post scans. How are commit IDs captured atomically enough for the check, and how is post-rewrite residual scan bounded to the same intended ref/object set? Define behavior when refs appear/disappear after capture (fail closed, not silent ignore). |
| Explicit ref selection / replacement handling: rewrite enumerates refs, refuses replacement refs, passes explicit refs to filter-repo, uses `--replace-refs update-no-add`, sets no-replace-objects. | Section 1 refuses replacement refs; section 5 mentions expected-old-ID checks and ref transaction. | Missing explicit rule for replacement refs/objects encountered *during* staging/verification (not just before). Candidate staging must not consult replacement objects; object transfer/verification commands need no-replace-objects discipline. "Update-no-add" equivalent policy must be stated for any ref namespace touched. |
| Fail-closed residual attribution scan across reachable refs (all refs), including refs injected during rewrite window. | Section 4 requires residual attribution across intended snapshot and ref coverage. | "Intended snapshot" is ambiguous. Current evidence shows injected branch/tag/note/remote-tracking/custom refs can be observed by all-ref scan; design must choose: scan all refs at verification time and fail on unattributed reachable content, or refuse any namespace delta from capture. It must also define which ref namespaces are in scope (branches/tags/notes/remotes/custom/replace) and prove no silent drop. |
| Exact-tip publish binding: backup/origin URL verification, backup tip == local tip before rewrite, push exact verified rewritten tip with explicit lease bound to backup tip, no local branch change on failed verification. | Sections 2,5,6 mention backup verification, expected-old-ID checks, verified endpoint, and "publish only the validated selected commit". | Design lacks the concrete lease/binding contract: which remote, which ref, expected old value source, and equality checks between backup/source/local/rewritten tip. It must forbid "push current branch" style publication and define local-ref update ordering relative to verified remote push. |
| Dirty/shallow/incomplete refusal before mutation. | Section 1 covers this. | Needs concrete command-level checks and failure messages for worktrees, alternates, promisor/partial clone, missing objects, unborn HEAD, detached HEAD, and bare repos. "Unsupported => refuse" must be distinguishable from "clean scan". |
| Crash/interrupt consistency and recovery. | Sections 6-7 mention interruption and recovery info. | No state machine. Design must define durable phases/markers (backup created, staging complete, verification passed, local refs updated, remote pushed, nudge attempted), recovery commands for each interrupted phase, and which phases are safe to resume or must be discarded. SIGTERM/kill -9/power loss during object transfer or ref transaction needs explicit expected postconditions. |
| Object/ref mutation race window (proven gap class). | Section 2 says "New or moved refs after capture must never silently be overwritten..." Section 5 notes namespace creation race. | Needs an enforceable detection strategy, not just intent. Options to evaluate: pre/post ref fingerprint comparison, transaction expected-old values for all known refs, and explicit refusal on namespace delta. Must cover replacement refs created after initial refusal check and objects becoming reachable through new refs. |
| Signature/header/encoding behavior. | Section 3/Decisions list these. | Must be a blocking spec before coding. "Reject unsupported..." needs an enumerated supported set (commit/tag/tree/blob forms, encoding header values, mergetag/extra headers, gpgsig variants) and tests proving no silent signature invalidation/misrepresentation. |
| Python-free endpoint definition. | Runtime boundary decision listed. | "Python-free" is not defined (no Python in owned code? no Python runtime required for rewrite path? no Python in test/build toolchain?). This affects acceptance tests and CI gates. |
| Evidence/gate sequencing. | Section "Evidence required before cutover" lists categories. | Missing minimum executable gate for "design reviewed": fixture matrix tied to each invariant above, explicit pass/fail criteria, and a rule that no implementation replaces filter-repo path until differential parity + failure-injection matrix is green on supported platforms. |

## Decision checklist (blocking; no implementation before resolved)

Each item needs an explicit decision recorded in this doc (or a linked ADR) before
any Python-free rewrite code is treated as a candidate replacement.

- [x] **Snapshot boundary:** recorded 2026-12-15 (not cutover approval). Use explicit commit-ID snapshots (`rev-list --all --no-replace-objects` scope), raw-check each object before formatted scan (no NUL/malformed), formatted scan consumes only that snapshot (`--no-walk=unsorted --stdin`, no-replace-objects). Pre/post scans are fresh snapshots; post-rewrite residual scan must include verified rewritten tip (missing = fail closed) and fails on any attribution in reachable refs. No claim of atomic namespace freeze; compensate with replacement-ref refusal/no-replace-objects, fresh post-rewrite all-ref scan, bound publish, and refusal on detectable ref/namespace delta. Unproven: concurrent ref transactions, object/replacement visibility at internal timings, crash/interruption boundaries.
- [x] **Replacement discipline:** recorded 2026-12-15 (not cutover approval). Refuse if `refs/replace/` exists before scan/rewrite; disable replacement lookup on all safety-relevant Git reads (`--no-replace-objects`) and set `GIT_NO_REPLACE_OBJECTS=1` for Git-invoking subprocesses. Enumerate/pass explicit target refs (exclude `refs/replace/*`), use no-add replacement handling (`--replace-refs update-no-add`). Any replacement ref/object appearing during rewrite window is fail closed when detected; no replacement-aware fallback. Unproven: all-timing visibility, concurrent ref transactions, crash/interruption boundaries.
- [x] **Ref namespace policy:** recorded 2026-12-15 (not cutover approval). In scope: all Git refs/namespaces reachable/enumerable (`heads`, `tags`, `notes`, `remotes`, `replace`, custom). Never silently overwrite/publish on unknown ref namespace delta. Current controls: explicit `for-each-ref` enumeration + `refs/replace/*` refusal; fresh all-ref (`rev-list --all`) pre/post scans; post-rewrite residual scan requires verified tip and fails on reachable attribution; bound publish refuses local tip drift and uses explicit lease. Evidence: injected attribution-carrying branch/tag/note/remote-tracking/custom refs during rewrite fail closed. Python and Go (2026-12-15) capture pre/post ref fingerprints (name->OID+symref) around filter-repo and fail closed on unexpected added/deleted/changed refs outside the enumerated rewrite-ref set or replacement refs (Python: `src/ai_repo_sanitize/rewrite.py`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_added_during_filter_is_refused`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_deleted_during_filter_is_refused`; Go: `go/rewrite.go`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefAddedDuringFilter`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefDeletedDuringFilter`). Unproven: OID changes to existing allowed refs during rewrite are permitted by design, concurrent ref transactions, post-fingerprint/pre-publish races, full namespace freeze, real-remote behavior.
- [x] **Publish binding:** recorded 2026-12-15 (not cutover approval). Remote/ref/lease binding: publish only to verified backup-source/origin endpoint; backup tip == local tip before rewrite; after rewrite verify tip/tree and residual-scan snapshot includes verified tip; refuse local branch change after verification; push exact `<verified_tip>:refs/heads/<branch>` with `--force-with-lease=refs/heads/<branch>:<backed_up_remote_tip>`; forbid bare/current-branch push. Unproven: transport/mid-push interruption ambiguity, concurrent remote mutation beyond lease refusal, real-remote behavior, local-ref-vs-push crash ordering.
- [x] **Unsupported-repo matrix:** recorded 2026-12-15 (not cutover approval). Python-free rewrite must preflight repo shape and fail closed (`refused unsupported`, not "clean/no attribution") for shapes without explicit fixture-backed support. Current grounding: Go and Python rewrite refuse bare repositories with explicit unsupported-repo errors (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_bare_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsBareRepository`), linked worktrees as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_linked_worktree_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsLinkedWorktree`), object alternates (configured file or `GIT_ALTERNATE_OBJECT_DIRECTORIES`) as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_alternates_repository_refused`, `test_env_alternates_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsObjectAlternates`, `TestRewriteRejectsEnvObjectAlternates`), partial clones / promisor remotes as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_partial_clone_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsPartialClone`), and non-SHA-1 object-format repositories as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_sha256_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsSHA256Repository`), shallow (`rev-parse --is-shallow-repository`) and dirty/staged/unstaged/untracked worktrees before backup/mutation; Python also refuses detached HEAD, unborn HEAD, and missing/unresolvable target branch before backup/mutation (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest`); Go now also refuses detached HEAD, unborn HEAD, and missing/unresolvable target branch before backup/mutation (`go/rewrite.go`, `go/rewrite_failure_test.go`). Both paths require a Git repo and fail on Git errors; scan refuses replacement refs and missing/malformed/NUL commit objects. Full explicit preflight matrix for other shapes is still incomplete in both implementations. Matrix (target): shallow/partial clone/promisor/missing objects -> unsupported until object-complete proof; dirty/staged/unstaged/untracked worktree -> unsupported for rewrite; linked worktree/alternates -> unsupported unless worktree-admin/ref/index consistency is specified and fixture-proven (linked worktree and configured/env object alternates now explicitly refused); bare repo -> unsupported/refused until explicit supported contract exists (no worktree-status check); unborn HEAD / detached HEAD / target branch missing -> unsupported for rewrite unless explicitly scoped; malformed refs/objects/NUL bytes -> unsupported (fail closed); non-SHA-1/SHA-256 object format -> explicitly refused as unsupported until explicit fixture-backed support exists; unknown/unreadable object format -> unsupported (fail closed). Each allowed shape needs command-level preflight and differential fixtures.
- [x] **Crash/interrupt state machine:** recorded 2026-12-15 (not cutover approval). Minimal Python oracle phase marker now exists for backup-using runs: `src/ai_repo_sanitize/pipeline.py` writes a durable JSON state file next to backup (`<backup>.rewrite-state.json`, atomic replace) with phases `backup-ready`, `rewritten-unverified`, `verified`, `publish-started`, `pushed`, `nudge-started`, `completed` and key context (work/branch/backup/remote/before_tree/after_tree/verified_tip/expected_remote/pushed). Evidence: `tests/test_integration.py::EndToEndRewriteTest::test_rewrite_failure_after_backup_leaves_backup_ready_marker` asserts `backup-ready` marker remains when filter-repo/rewrite fails after backup; `tests/test_integration.py::EndToEndRewriteTest::test_verification_failure_after_rewrite_leaves_rewritten_unverified_marker` asserts `rewritten-unverified` marker remains when post-rewrite verification fails; `tests/test_integration.py::EndToEndRewriteTest::test_push_failure_after_rewrite_leaves_remote_unchanged` asserts `publish-started` marker preserves verified tip/expected remote on push failure; `tests/test_integration.py::EndToEndRewriteTest::test_nudge_failure_records_nudge_started_marker` asserts `nudge-started` on ambiguous nudge failure; `test_full_sequence` asserts `completed`+pushed marker. Fail-closed postconditions remain code-order based. Preflight/backup: no source mutation before backup; interrupted mirror clone may leave partial backup dir and next run refuses overwrite (operator discards only after confirming unused). Rewrite interruption before post-rewrite verification means ambiguous local state (must not publish). Publish interruption during/around push is ambiguous (remote may/may not have accepted) — no automatic retry without re-verifying remote tip/lease and local verified tip. Nudge is separate/SIGTERM-guarded with ambiguous-outcome reporting; `nudge-started` is recorded before nudge begins and an interrupted/failed nudge leaves that marker for manual GitHub default-branch/scratch-ref inspection. Still missing/unproven: automated recovery/restore CLI commands, nudge-internal scratch-push/default-branch phase granularity. Marker writes fsync file then atomic-rename (directory fsync best-effort); power-loss durability remains unproven. Go parity: backup-using rewrite path writes same marker schema/path/phases (`go/rewrite.go`); Go evidence: completed marker and non-backup no-marker (`go/rewrite_state_test.go`); rewrite failure after backup leaves `backup-ready` marker (`go/rewrite_state_test.go::TestRewriteFailureAfterBackupLeavesBackupReadyMarker`); post-rewrite verification failure leaves `rewritten-unverified` marker (`go/rewrite_state_test.go::TestRewriteVerificationFailureLeavesRewrittenUnverifiedMarker`); push-failure leaves `publish-started` marker with verified tip/expected remote (`go/rewrite_failure_test.go::TestRewritePushFailureRecordsPublishStartedMarker`); successful push records `completed`+`pushed=true` marker (`go/rewrite_state_test.go::TestRewritePushRecordsCompletedMarker`); nudge failure leaves `nudge-started` marker with verified tip/expected remote (`go/rewrite_state_test.go::TestRewriteNudgeFailureRecordsNudgeStartedMarker`; minimal test seam, no real network). Mid-push transport ambiguity, crash between local ref transaction and publish decision, process kill/power-loss at every boundary, real-remote behavior remain unproven.
- [x] **Signature/header/encoding spec:** recorded 2026-12-15 (not cutover approval). Current behavior is message-only rewrite: filter-repo callback rewrites commit message bytes only (drops matching attribution/branding lines; trims trailing blanks) and does not intentionally touch tree/parents/author/committer/timestamps/encoding/extra headers. Scans raw-check commit objects and refuse NUL/malformed objects; formatted scan reads raw message bytes (`%H%x00%B%x00`) from an explicit snapshot. Python-free path rule: treat commit/tag objects as structured byte objects; only the commit message field may change by the defined rule; all other bytes/headers/metadata must remain identical unless a field is explicitly specified and fixture-proven. Unsupported/unsafe without explicit spec+proof: signed commits/tags (must refuse; never silently invalidate signatures), unknown/multiline/extra headers not preserved byte-identically, `encoding` header semantics beyond byte-preserving pass-through, non-UTF-8/invalid-byte message handling beyond defined byte-safe matching, malformed objects/NUL bytes, and tag message/target rewrites unless separately specified. Any intentional difference from filter-repo output must be recorded with differential fixtures.
- [x] **Python-free endpoint:** defined (2026-12-15, recorded decision; not cutover approval). Target: the supported `check/preview/rewrite` runtime path runs with Git + a shipped Go binary only; no Python interpreter, no `git-filter-repo`, and no Python callback in that path. Transition: Python may remain temporarily as dev/test/oracle tooling (pytest/scripts/differential fixtures) while Go is experimental, because it is the current safety oracle. Not acceptable as "Python-free": Go binary that still delegates rewrite to git-filter-repo/Python callback. Cutover requires differential parity + failure-injection matrix green on supported platforms before Python runtime packaging/path is deprecated.
- [x] **Differential oracle:** recorded 2026-12-15 (not cutover approval). Oracle during transition = current supported Python implementation (`ai_repo_sanitize` CLI/pipeline/patterns + maintainer scripts) and its green canonical gate/fixtures, because it is the only behavior with shipped safety evidence. Experimental Go is candidate-under-test, not oracle. Required parity evidence before cutover: language-neutral/shared fixtures where practical (attribution cases, CLI JSON/text contracts, exit codes, refusal/error classes) plus differential tests that run Python and Go on identical disposable inputs and compare selected outputs/exit status/side effects. Minimum matrix: attribution match/clean cases (including observed real-world forms) and no-false-positive human co-author cases; scan/read safety (NUL/malformed/invalid UTF-8 handling, replacement-ref refusal, snapshot boundary behavior); rewrite safety (explicit refs, no-replace discipline, all-ref residual scan, injected ref namespace cases, corrupted-object/push-failure boundaries as already evidenced); publish/nudge binding (backup/origin/lease/tip/exact-refspec, ambiguous failure reporting, no real remote mutation in tests); maintainer-port command contracts (args, exit codes, key outputs, offline/fake-CLI failure modes). Any intentional difference must be recorded (with reason, surface, and fixture) before cutover; undocumented drift is failure. "Oracle" does not bless bugs: a proven safety defect may be fixed, but the fix must be captured as an explicit contract change with fixture evidence in both implementations. Python oracle may be retired only after Go replacement path is Python-free per endpoint decision, differential+failure-injection matrix is green on supported platforms, and cutover gate is approved.
- [x] **Cutover gate:** recorded 2026-12-15 (not cutover approval). No implementation replaces the supported filter-repo/Python path until this checklist is resolved and the required differential + failure-injection matrix is green on supported platforms. Python stays canonical and Go/Python-free work stays experimental until cutover evidence is complete (Python-free endpoint satisfied, unsupported-shape fail-closed, safety decisions implemented, supported-platform parity/failure-injection green, maintainer gates/docs/hooks/CI/release/downstream migration ready). Python oracle/packaging removal is a separate later reviewed step after no remaining safety evidence gap; delivery and real-repo rewrite require explicit authorization.

## Decision evidence / gap matrix (2026-12-15, not approval)

Maps each recorded decision to existing executable evidence and remaining proof
gaps. "Evidence" means disposable-fixture tests/checks present in this repo (or
local gate commands) unless marked otherwise; it is not cutover proof.

| Decision | Existing executable evidence (current) | Remaining proof gaps / required before implementation or cutover |
| --- | --- | --- |
| Python-free endpoint | Grounding only: Python is supported path (`src/ai_repo_sanitize/*`, `scripts/*`, canonical gate). Go rewrite is experimental and still delegates to `git-filter-repo` + embedded Python callback (`go/rewrite.go`, `go/patterns.go`). Experimental non-wired Go message-mapping prototype (`go/patterns.go` `stripAttribution`, tests only) matches Python `strip_attribution` on shared fixtures/selected oracle cases (2026-12-16, `go/sanitize_test.go`). Read-only non-wired Go rewrite-candidate planner (`go/rewrite_plan.go` `planMessageRewrites`, tests only) computes snapshot candidates with the same safe scan boundary and Python-oracle byte parity on disposable repos (2026-12-16, `go/rewrite_plan_test.go`). Read-only non-wired Go commit-object parser (`go/commit_object.go` `parseCommitObject`/`readCommitObject`, tests only) preserves header/message byte boundaries and proves message-only replacement keeps headers byte-identical with Python-oracle strip parity (2026-12-16, `go/commit_object_test.go`). Experimental non-wired isolated-staging commit-object rewrite helper (`go/commit_object_rewrite.go`, tests only) builds message-only rewritten commit bytes and stores/verifies candidate objects in a disposable staging repo (no source/ref mutation) with Python-oracle strip parity (2026-12-16, `go/commit_object_rewrite_test.go`). Experimental non-wired isolated-staging rewrite-map prototype (`go/rewrite_map.go` `planRewriteMap`, `planLinearRewriteMap` alias, tests only) remaps parent chains (including 2-parent and 3-parent octopus merges; parent order preserved) in topo order with Python-oracle strip parity (2026-12-16, `go/rewrite_map_test.go`). Experimental non-wired isolated staging-clone end-to-end rewrite prototype (`go/staging_rewrite.go` `rewriteBranchInStagingClone`, tests only) clones source into disposable staging, applies rewrite map, and updates only the staging-local target branch ref with expected-old-value guard + Python-oracle/differential checks (2026-12-16, `go/staging_rewrite_test.go`, including `TestRewriteBranchInStagingCloneMatchesPythonRewrite` vs canonical Python git-filter-repo rewrite path on same disposable fixture; differential test skips when Python oracle/git-filter-repo prerequisite is unavailable). Read-only non-wired staging-rewrite verification helper (`go/staging_rewrite_verify.go` `verifyStagingRewriteResult`, tests only) checks map/tip consistency and no-attribution/metadata-preservation invariants on covered disposable fixtures (2026-12-16, `go/staging_rewrite_verify_test.go`). Experimental non-wired isolated multi-branch staging-clone rewrite prototype (`go/staging_rewrite.go` `rewriteAllBranchesInStagingClone`, tests only) rewrites all local branch refs (`refs/heads/*`) from one shared map and fails closed on non-branch/symbolic refs, with disposable evidence (2026-12-16, `go/staging_rewrite_test.go`). Prototype parser/planner/verifier fail closed on signed/mergetag commit headers (`gpgsig`/`gpgsig-*`/`mergetag`) and verifier accepts valid many-to-one rewritten-object mappings (2026-12-16, `go/commit_object_test.go`, `go/rewrite_map_test.go`). Experimental non-wired staging-clone extension (`go/staging_rewrite_tags.go` `rewriteBranchesAndLightweightCommitTagsInStagingClone`, tests only) rewrites local branch refs and remaps/preserves lightweight commit tags from the same shared rewrite map in disposable staging (source unchanged); fail-closed on annotated/non-commit tag objects and on remotes/notes/replace/symbolic/other refs (2026-12-17, `go/staging_rewrite_tags_test.go`). Disposable differential test compares Go staging result against Python `rewrite_messages` (git-filter-repo) for a branch+lightweight-tag fixture when oracle is available (`go/staging_rewrite_tags_differential_test.go`). Experimental non-wired local-source apply (`go/rewrite_engine.go` `applyBranchAndLightweightTagRewriteToSource`, 2026-12-18, tests only) composes staging rewrite+verification and applies one CAS update-ref transaction over all known branch+lightweight-tag refs (including unchanged refs) after object transfer; fail-closed on dirty worktree/unsupported scope/snapshot drift/verification/tx uncertainty. 2026-12-18 hardening: attached-HEAD capture/recheck (detached/unborn refused; observations do not lock HEAD), clean-worktree recheck before tx after transfer, full union branch+tag reachable-graph verification (tag-only ancestry, full headers/messages/ordered parents) before mutation. No CLI/publish/cutover. | No Python-free rewrite implementation exists (message-mapping/candidate-planning/commit-object-parse/isolated-candidate-object-construction/linear+2-parent+3-parent-octopus-merge parent-remap/isolated-staging-clone-local-ref-rewrite + prototype-vs-canonical-Python differential parity + read-only result verification + isolated-multi-branch-heads-only staging rewrite + lightweight-commit-tag remap/preserve in staging on covered fixtures only; no annotated-tag/remote/custom/symbolic/notes/replace-ref rewrite, no source-ref-transaction/publish/real-remote/full-graph-beyond-covered-fixtures proof/tag-signature-encoding policy/cutover). Need reviewed design + exhaustive fixtures, then Go runtime path with no Python/filter-repo/callback, plus supported-platform packaging/install proof. |
| Snapshot boundary | Python scan refuses replacement refs, disables replacement lookup, captures commit IDs via `rev-list --all --no-replace-objects`, raw-checks objects (NUL/malformed/invalid UTF-8 paths hardened), scans exact snapshot (`--no-walk=unsorted --stdin`), requires required tip present (`src/ai_repo_sanitize/git_utils.py`). Tests: malformed/NUL/invalid-UTF-8 scan/preview/git-output cases (`tests/test_integration.py` MalformedEncodingTest etc.), branch-moved-after-capture snapshot behavior, residual scan bound to verified tip (`tests/test_integration.py`). Go has parallel raw/NUL/refusal behavior and tests. | No atomic namespace-freeze proof. Object/replacement-object visibility at internal timings, concurrent ref transactions, crash/interruption between capture and verification/publish not proven. Go/Python differential parity for snapshot semantics still needed for cutover. |
| Replacement discipline | Python/Go refuse existing replacement refs and disable replacement lookup; Python rewrite passes explicit refs + `--replace-refs update-no-add` and `GIT_NO_REPLACE_OBJECTS=1` (`src/ai_repo_sanitize/rewrite.py`, `go/rewrite.go`). Evidence: replacement-ref-added-during-filter fail-closed (Python `tests/test_integration.py::EndToEndRewriteTest::test_replacement_added_before_filter_is_not_published_or_lost`, Go `go/rewrite_failure_test.go`). | Replacement-object races at all timings, ref transaction races, and every internal Git read path during rewrite not exhaustively proven. Need fixture matrix for replacement creation at other boundaries and implementation-level audit for Python-free path. |
| Ref namespace policy | All-ref residual scan and explicit ref handling exist. Python and Go now capture pre/post ref fingerprints (name->OID+symref) around filter-repo and fail closed on unexpected added/deleted/changed refs outside the enumerated rewrite-ref set or replacement refs (Python: `src/ai_repo_sanitize/rewrite.py`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_added_during_filter_is_refused`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_deleted_during_filter_is_refused`; Go: `go/rewrite.go`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefAddedDuringFilter`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefDeletedDuringFilter`). Disposable fail-closed injection evidence (Python): normal branch ref, tag ref, note ref, remote-tracking ref, custom keep-around ref injected during filter (`tests/test_integration.py` cases named `..._ref_added_during_filter_is_not_published_or_lost`); corrupted injected loose object fails closed. Contract records cases (`docs/reference/go-migration-contract.md` SCAN-01/RW-02). | OID changes to existing allowed refs during rewrite are permitted by design; benign non-attributed OID changes to existing allowed refs, concurrent ref transactions, post-fingerprint/pre-publish races, custom namespaces not fixtured, full namespace freeze, real-remote behavior unproven. |
| Publish binding | Python verifies backup/origin/branch-tip equality, post-rewrite tip/tree, residual scan includes verified tip, refuses local branch change after verification, pushes exact `<verified_tip>:refs/heads/<branch>` with backup-bound lease (`src/ai_repo_sanitize/pipeline.py`, `publish.py`). Evidence: existing integration/publish tests including push-failure boundary (`test_push_failure_after_rewrite_leaves_remote_unchanged`) and local/remote mismatch/refusal cases (`tests/test_integration.py`, `tests/test_platform.py`). Go parallel behavior partially covered. | Mid-push transport interruption ambiguity, real-remote behavior, concurrent remote mutation during transport beyond lease refusal, crash between local ref transaction and publish decision unproven. Differential Go/Python publish side-effect matrix incomplete. |
| Unsupported-repo matrix | Go and Python rewrite refuse bare repositories with explicit unsupported-repo errors (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_bare_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsBareRepository`), linked worktrees as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_linked_worktree_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsLinkedWorktree`), object alternates (configured file or `GIT_ALTERNATE_OBJECT_DIRECTORIES`) as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_alternates_repository_refused`, `test_env_alternates_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsObjectAlternates`, `TestRewriteRejectsEnvObjectAlternates`), partial clones / promisor remotes as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_partial_clone_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsPartialClone`), and non-SHA-1 object-format repositories as unsupported (`src/ai_repo_sanitize/pipeline.py`, `tests/test_integration.py::RewritePreflightTest::test_sha256_repository_refused`; `go/git.go`, `go/rewrite_failure_test.go::TestRewriteRejectsSHA256Repository`), plus shallow and dirty/staged/unstaged/untracked worktrees. Python refuses detached HEAD, unborn HEAD, and missing/unresolvable target branch before backup/mutation (`tests/test_integration.py::RewritePreflightTest`). Go now refuses detached HEAD, unborn HEAD, and missing/unresolvable target branch before backup/mutation (`go/rewrite_failure_test.go::TestRewriteRejectsDetachedHeadBeforeBackup`, `TestRewriteRejectsUnbornHead`, `TestRewriteRejectsMissingTargetBranchBeforeBackup`). Both require Git repo and fail on malformed/NUL/replacement-ref scan cases. | Full explicit preflight matrix for other shapes still incomplete in both implementations. Bare remains unsupported/refused but still lacks an "allowed" contract (by design). Linked worktree, configured/env object alternates, and partial clone/promisor remotes are now explicitly refused as unsupported; other alternate-delivery mechanisms and unknown/unreadable object-format shapes remain unproven/unsupported until specified+fixture-proven. Need command-level differential fixtures per supported/unsupported shape and parity review for remaining cases. |
| Crash/interrupt state machine | Boundary map recorded from code order (backup/rewrite/verify/publish/nudge). Python oracle now writes minimal durable JSON phase marker next to backup (`<backup>.rewrite-state.json`, atomic replace; phases backup-ready/rewritten-unverified/verified/publish-started/pushed/nudge-started/completed) via `src/ai_repo_sanitize/pipeline.py`. Evidence: rewrite failure after backup leaves `backup-ready` marker (`tests/test_integration.py::EndToEndRewriteTest::test_rewrite_failure_after_backup_leaves_backup_ready_marker`); post-rewrite verification failure leaves `rewritten-unverified` marker (`tests/test_integration.py::EndToEndRewriteTest::test_verification_failure_after_rewrite_leaves_rewritten_unverified_marker`); push-failure-after-local-rewrite leaves remote unchanged and records `publish-started` marker with verified tip/expected remote (`tests/test_integration.py::EndToEndRewriteTest::test_push_failure_after_rewrite_leaves_remote_unchanged`); ambiguous nudge failure records `nudge-started` (`tests/test_integration.py::EndToEndRewriteTest::test_nudge_failure_records_nudge_started_marker`); successful push records `completed`+pushed (`test_full_sequence`); nudge SIGTERM/subprocess tests and ambiguous-scratch-push handling exist (`tests/test_platform.py`/integration). | Operator-action recovery/discard table recorded (no automated recovery/restore CLI commands); non-backup runs intentionally emit no marker (decision recorded/tested: `test_rewrite_without_backup_does_not_emit_phase_marker`); no nudge-internal scratch-push/default-branch phase granularity; marker writes fsync file then atomic-rename (directory fsync best-effort). Go parity: backup-using rewrite path writes same marker schema/path/phases (`go/rewrite.go`); Go evidence: completed marker and non-backup no-marker (`go/rewrite_state_test.go`); rewrite failure after backup leaves `backup-ready` marker (`go/rewrite_state_test.go::TestRewriteFailureAfterBackupLeavesBackupReadyMarker`); post-rewrite verification failure leaves `rewritten-unverified` marker (`go/rewrite_state_test.go::TestRewriteVerificationFailureLeavesRewrittenUnverifiedMarker`); push-failure leaves `publish-started` marker with verified tip/expected remote (`go/rewrite_failure_test.go::TestRewritePushFailureRecordsPublishStartedMarker`); successful push records `completed`+`pushed=true` marker (`go/rewrite_state_test.go::TestRewritePushRecordsCompletedMarker`); nudge failure leaves `nudge-started` marker with verified tip/expected remote (`go/rewrite_state_test.go::TestRewriteNudgeFailureRecordsNudgeStartedMarker`; minimal test seam, no real network). Mid-push ambiguity, crash between local ref transaction and publish decision, process-kill/power-loss at every boundary, real-remote behavior unproven. Requires full state machine + recovery fixtures before Python-free cutover. |
| Signature/header/encoding spec | Current behavior is message-only rewrite; scan raw-checks commit objects and refuses NUL/malformed bytes. Evidence: attribution matching/cleaning fixtures (`tests/fixtures/attribution-cases.json`, `tests/test_patterns.py`, `go/sanitize_test.go`), malformed/NUL/invalid-UTF-8 fail-closed tests, observed Claude/Sisyphus trailer fixtures. | No byte-identical preservation proof for all non-message commit/tag fields/headers. Signed commits/tags, unknown/multiline/extra headers, `encoding` header semantics, non-UTF-8 message policy beyond refusal/defined matching, tag-object rewrites, filter-repo-vs-Python-free output differences need explicit spec + fixtures. |
| Differential oracle | Python canonical gate is green locally when run (`uv run ty check`, `uv run ruff check .`, `uv run pytest -q`, docs/claims validators). Shared attribution fixtures used by Python/Go. Maintainer-port differential tests exist for check-doc-claims/coverage/commit-messages/validate-docs/verify-urls and PR readiness/hygiene fake-gh cases (`go/*_port_test.go`, `go/cmd/*/*_test.go`). Go race/vet run in local/CI job config. | Differential matrix is incomplete (full CLI JSON/text/exit/error parity, rewrite/publish/nudge side effects, all failure modes, supported Linux/macOS matrix). No cutover-grade evidence package; no explicit intentional-difference ledger beyond contract notes. |
| Cutover gate | Decisions recorded; migration contract + design doc capture gaps; CI has experimental `go-experimental` job and Python canonical gate. | No approved reviewed design, no exhaustive fixture matrix green on supported platforms, no Python-free runtime path, no maintainer/gate/release/downstream migration completion, no explicit delivery/cutover authorization. Python oracle/packaging removal remains blocked. |

## Executable fixture-matrix checklist (planning, no cutover)

The current Python and Go fingerprint guards reject a changed symbolic target
even when the ref was selected for rewriting. Disposable tests cover conversion
of a selected direct ref to a symbolic ref, with no remote update:
`tests/test_integration.py::EndToEndRewriteTest::test_symbolic_ref_change_during_filter_is_refused`
and `go/rewrite_failure_test.go::TestRewriteRejectsSymbolicRefChangeDuringFilter`.
OID changes to selected refs and changes after the fingerprint check remain
outside this evidence.

For the publish boundary, disposable Python and Go fixtures simulate a lost
client result after a local remote accepts the verified tip. Both report an
unknown outcome, do not retry, and leave the `publish-started` marker:
`tests/test_integration.py::EndToEndRewriteTest::test_push_accepted_then_error_reports_ambiguous_outcome`
and `go/rewrite_failure_test.go::TestRewritePushAcceptedThenErrorReportsAmbiguousOutcome`.
Mid-transport interruption and real-host behavior remain unproven.

A failed filter command can leave `backup-ready` after local refs changed.
Disposable Python and Go fixtures run the real filter and then report failure;
both preserve the original backup and remote tips:
`tests/test_integration.py::EndToEndRewriteTest::test_filter_failure_after_local_rewrite_leaves_backup_ready_marker`
and `go/rewrite_state_test.go::TestFilterFailureAfterLocalRewriteLeavesBackupReadyMarker`.
This is not process-kill or power-loss evidence.

An obstructed initial marker write stops Python and Go before local rewrite or
push, after backup creation, with all three branch tips unchanged:
`tests/test_integration.py::EndToEndRewriteTest::test_initial_marker_write_failure_refuses_before_rewrite`
and `go/rewrite_state_test.go::TestInitialMarkerWriteFailureRefusesBeforeRewrite`.
An obstructed `rewritten-unverified` marker write after the local rewrite also
stops before push and retains `backup-ready`, while backup and remote retain
their original tips:
`tests/test_integration.py::EndToEndRewriteTest::test_post_rewrite_marker_write_failure_preserves_previous_marker`
and `go/rewrite_state_test.go::TestPostRewriteMarkerWriteFailurePreservesPreviousMarker`.
An obstructed `pushed` marker update after a successful local push leaves
`publish-started` while the remote already holds the verified tip; both paths
make one push attempt and preserve the original backup:
`tests/test_integration.py::EndToEndRewriteTest::test_post_push_marker_failure_preserves_publish_started`
and `go/rewrite_failure_test.go::TestPostPushMarkerFailurePreservesPublishStarted`.
Other marker-write failure boundaries remain unverified.
Both implementations report the failed marker phase and advise inspecting the
backup, worktree and remote before retrying.

Use this checklist to turn the matrix above into gateable work. A row is "green"
only when the named fixture/test passes on a supported platform and the
contract/docs record the same claim. Disposable local fixtures only; no real
remotes/repos, no real-history rewrite.

| Decision row | Required executable fixture/test (add or keep green) | Pass criteria | Evidence owner | Platform / status |
| --- | --- | --- | --- | --- |
| Python-free endpoint | No rewrite-implementation fixture yet. Planning gate only: design review record + differential harness skeleton. | No claim of Python-free rewrite until runtime path uses Git + shipped Go binary only (no Python/filter-repo/callback) and parity matrix is green. | `docs/reference/python-free-rewrite-design.md`, `docs/reference/go-migration-contract.md` | All supported targets; **blocked** (not started). |
| Snapshot boundary | Keep/extend: malformed/NUL/invalid-UTF-8 scan/preview/git-output tests; snapshot-moved-branch test; residual-scan-bound-to-verified-tip test. Add: boundary-race fixtures for ref change between capture/scan/verify (deterministic injection/hook). | Command fails closed or uses only captured verified snapshot; no silent widened/narrowed scan; required tip present. | `tests/test_integration.py`, Go `*_test.go`, contract SCAN/RW rows | Linux CI required; macOS before cutover; **partial**. |
| Replacement discipline | Keep: replacement-ref refusal and replacement-ref-added-during-filter fail-closed (Py+Go). Add: replacement object/ref injection at pre-scan/post-scan/pre-publish boundaries where observable. | No replacement-ref/object influences scan, rewrite, or publish; fail closed with actionable error. | `tests/test_integration.py`, `go/rewrite_failure_test.go`, contract RW-02 | Linux CI required; macOS before cutover; **partial**. |
| Ref namespace policy | Keep: injected branch/tag/note/remote-tracking/custom ref fail-closed cases; corrupted injected object case. Python and Go now enforce pre/post ref fingerprint delta and have benign non-attributed added/deleted-ref fail-closed tests (Python: `src/ai_repo_sanitize/rewrite.py`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_added_during_filter_is_refused`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_deleted_during_filter_is_refused`; Go: `go/rewrite.go`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefAddedDuringFilter`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefDeletedDuringFilter`). Add: benign changed existing-ref cases where detectable (OID changes to allowed refs remain design-permitted). | Unexpected ref namespace delta fails closed unless explicitly allowed; no wrong ref published. | `tests/test_integration.py`, Go rewrite tests, contract SCAN-01/RW-02 | Linux CI required; macOS before cutover; **partial (Python+Go delta enforcement; deeper races unproven)**. |
| Publish binding | Keep: push-failure-after-local-rewrite, local/remote mismatch, lease/binding refusal tests. Add: mid-push interruption/transport ambiguity harness (simulated) and crash-between-local-ref-update-and-publish decision fixture. | No remote mutation on preflight mismatch; exact verified tip + expected lease only; ambiguous publish reports uncertainty (no auto-retry). | `tests/test_integration.py`, `tests/test_platform.py`, Go tests | Linux CI required; macOS before cutover; **partial**. |
| Unsupported-repo matrix | Keep: bare/linked-worktree/object-alternates/env-alternates/partial-clone-promisor/SHA-256/shallow/dirty/detached/unborn/missing-branch refusal tests (Py+Go) and command-level differential refusals. Add: any newly proven alternate-delivery mechanism; unknown/unreadable object-format case; per-shape command-level differential matrix as shapes are added. | Unsafe/unsupported shape => fail closed before backup/mutation with actionable error; no "clean/no attribution" result. | `tests/test_integration.py::RewritePreflightTest`, `go/rewrite_failure_test.go`, `go/unsupported_repo_preflight_port_test.go`, contract RW-01 | Linux CI required; macOS before cutover; **partial, actively evidenced**. |
| Crash/interrupt state machine | Keep: SIGTERM nudge/push-failure boundary tests. Python oracle now writes minimal durable phase markers next to backup (`backup-ready`, `rewritten-unverified`, `verified`, `publish-started`, `pushed`, `nudge-started`, `completed`) with evidence in `test_push_failure_after_rewrite_leaves_remote_unchanged`, `test_nudge_failure_records_nudge_started_marker`, and `test_full_sequence`. Go evidence: completed/non-backup no-marker, rewrite-failure-after-backup `backup-ready` (`go/rewrite_state_test.go::TestRewriteFailureAfterBackupLeavesBackupReadyMarker`), post-rewrite-verification-failure `rewritten-unverified` (`go/rewrite_state_test.go::TestRewriteVerificationFailureLeavesRewrittenUnverifiedMarker`), push-failure `publish-started` (`go/rewrite_failure_test.go::TestRewritePushFailureRecordsPublishStartedMarker`), successful-push `completed`+`pushed=true`, and nudge-failure `nudge-started` (`go/rewrite_state_test.go::TestRewriteNudgeFailureRecordsNudgeStartedMarker`). Add: automated recovery/restore commands, nudge-internal scratch-push/default-branch phase granularity, and interruption fixtures for remaining boundaries (nudge-internal steps, kill/power-loss, mid-push transport/crash boundaries). Marker file fsync+atomic-rename now implemented (directory fsync best-effort); power-loss durability still unproven. | Every interruption boundary leaves an explicit state and documented recovery/discard path; no silent publish/retry. | `src/ai_repo_sanitize/pipeline.py`, `go/rewrite.go`, tests + design doc recovery section | Linux CI required; macOS/manual before cutover; **partial (Python+Go marker boundary fixtures covered for push/publish-started/completed/nudge-started, backup-ready-on-rewrite-failure, and rewritten-unverified-on-post-rewrite-verification-failure (`tests/test_integration.py::EndToEndRewriteTest::test_verification_failure_after_rewrite_leaves_rewritten_unverified_marker`, `go/rewrite_state_test.go::TestRewriteVerificationFailureLeavesRewrittenUnverifiedMarker`); nudge-internal/power-loss/mid-push-ambiguity boundaries still missing)**. |
| Signature/header/encoding spec | Keep: attribution fixtures, malformed/NUL/invalid-UTF-8 fail-closed tests. Add: byte-identical-non-message-field fixtures, signed commit/tag refusal-or-explicit-policy fixtures, unknown-header/encoding/non-UTF-8 cases. | Only intended message bytes change; unsupported signature/header/encoding shapes fail closed unless explicitly supported with fixtures. | `tests/fixtures/attribution-cases.json`, Py/Go tests, contract/design doc | Linux CI required; macOS before cutover; **partial**. |
| Differential oracle | Keep: canonical Python gate + shared fixtures + maintainer-port differential tests + Go race/vet. Add: rewrite/publish side-effect parity, exit/output/error-class matrix, intentional-difference ledger, supported-platform runs. | Same input => same safety-relevant outcome (or documented intentional difference) across supported implementations/platforms. | pytest/ruff/ty/docs scripts, `go/*_port_test.go`, CI workflow | Linux+macOS matrix before cutover; **partial**. |
| Cutover gate | No code fixture; release/process checklist. | All rows above green on supported platforms; design reviewed/approved; Python-free endpoint proven; maintainer/gates/release/downstream docs updated; explicit delivery/cutover authorization recorded. | handoff + contract + CI/release docs | Linux+macOS; **blocked**. |

## Go nudge-started boundary fixture seam (implemented, minimal)

Goal: a disposable local Go test proving `Rewrite()` writes the `nudge-started`
phase marker and leaves it on an ambiguous nudge failure, with the same
safety-relevant marker fields as the Python oracle
(`tests/test_integration.py::EndToEndRewriteTest::test_nudge_failure_records_nudge_started_marker`).

Why blocked before (current coupling in `go/rewrite.go` / nudge path):
- `Rewrite()` required `--nudge-cache` => backup + github.com remote target +
  `gh` on PATH before rewrite work.
- Backup clone used `p.Remote` as source (`git clone --mirror -- <p.Remote> <backup>`),
  then verified backup source matches work origin and (for nudge) matches the
  GitHub API target; later nudge still verified origin and read/pushed via
  `origin`/`gh api --hostname github.com`.
- `p.Remote` was coupled as both GitHub-target identity and clone source
  identity. A github.com-shaped URL is not a local clonable path; a local path
  is not a github.com target.
- The nudge side effect itself was already unit-testable through `runNudge()`
  (`go/nudge_test.go`), but `Rewrite()` had no injectable boundary for the
  nudge call or for the GitHub/backup/gh preconditions.

Minimal seam options (smallest first):

1. **Fake-`gh` + local clonable github.com-shaped source (no production seam, preferred probe).**
   Probe result (2026-12-15, code inspection): not viable as pure no-seam fixture.
   `p.Remote` is used as (a) github.com target parse, (b) mirror clone source
   (`git clone --mirror -- <p.Remote> <backup>`), and (c) nudge identity compared
   against `remoteURL(backup)` (`githubTarget(backupSource)` must match
   `githubTarget(p.Remote)`). A github.com URL is not locally clonable; a local
   path is not a github.com target and would not match after clone. Pre-creating
   backup is also refused (`backup mirror already exists`). Option 1 confirms a
   seam/field split is required.

2. **Package-private test seam for the nudge external effect (minimal code change).**
   Add `var rewriteNudge = nudge` (or equivalent) in `go/rewrite.go` and call it
   from `Rewrite()`; tests override/restore it. This removes the real
   gh/scratch-push side effect but does **not** remove pre-nudge checks
   (github.com target, gh present, backup clone from remote, backup-source/origin
   verification, expected tip checks). Insufficient alone because backup clone
   still requires a github.com-shaped `p.Remote`.

3. **Narrow clone-seam + controlled fixture (recommended minimal code seam).**
   Add a package-private clone hook (e.g. `var cloneMirror = defaultCloneMirror`)
   used only by `Rewrite()` backup creation. Production default keeps current
   `git clone --mirror -- <remote> <backup>` behavior. Test override clones from
   a local bare repo and then sets the backup mirror's `origin` URL to the
   github.com-shaped `p.Remote` string so existing safety checks remain
   satisfiable and still execute: github.com target validation, backup-source
   origin readback, work-origin == backup-source verification, GitHub API target
   match, expected-remote tip equality, verified-tip checks. The test also needs
   a fake `gh` on PATH (or a narrow seam for default-branch read/PATCH) and must
   not perform real network calls. This is narrower than splitting Plan fields,
   but still a production-code seam requiring review.

4. **Split "clone source" from "GitHub nudge target" in Plan (explicit, reviewable).**
   Add an explicit field for backup-clone source / API target separation (name
   must make safety meaning obvious; no ambiguous overload). Production keeps
   one-value behavior by default. Larger API surface than option 3; only prefer
   if clone hook is judged too implicit. Same safety constraints apply.

Safety constraints (required for any implementation):
- No production behavior change; default CLI/config path unchanged.
- Do not bypass github.com host validation, backup-source/origin verification,
  expected-remote/verified-tip checks, or "no nudge without backup" rule.
- Do not weaken refusal on invalid/non-github targets.
- No real GitHub network, no real gh auth dependency; fixture uses disposable
  local repos and a controlled fake `gh` on PATH only when needed.
- Seam must be package-private/test-only (unexported var reset by test cleanup,
  or build-tagged test hook). No unsafe public API.
- Test must assert marker schema/fields (`phase=nudge-started`, version,
  branch, work_dir, backup_dir, remote_url, verified_tip, expected_remote,
  before_tree, after_tree, pushed) and that failure leaves marker (no
  `completed` overwrite).

Implemented outcome (2026-12-15): package-private seams in `go/rewrite.go`
(`cloneMirror`, `fetchContributors`, `rewriteNudge`; production defaults
unchanged) allow a disposable local fixture to satisfy existing safety checks
without real network/gh. `go/rewrite_state_test.go::TestRewriteNudgeFailureRecordsNudgeStartedMarker`
clones from a local bare repo, rewrites backup mirror origin to a
github.com-shaped identity string so github.com/backup-source/origin/expected-tip
checks still execute, uses a fake `gh` on PATH, injects contributor lookup
error (non-fatal path) and nudge failure (`scratch push failed; outcome may be
unknown`), then asserts `nudge-started` marker fields (version, phase, pushed,
branch, remote_url, work_dir, backup_dir, verified_tip, expected_remote,
before/after trees) and that `completed` is not written. Passes under
`go test -race ./...`.

## Performance baseline (prototype, 2026-12-16)

Measured on Linux amd64 (`13th Gen Intel(R) Core(TM) i7-13700K`), `go1.27.5`,
`go -C go test -run '^$' -bench 'BenchmarkPlanRewriteMapLinear200|BenchmarkPlanRewriteMapMergeHeavy50' -benchtime=1x -count=1 .`:

- `BenchmarkPlanRewriteMapLinear200` (200 commits, ~20% messages rewritten): `444154787 ns/op` (~444 ms), 1 iteration.
- `BenchmarkPlanRewriteMapMergeHeavy50` (151 commits, 50 merge commits, every side commit rewritten): `339813706 ns/op` (~340 ms), 1 iteration.

Subprocess count was not directly instrumented in the first run (structural
estimate was rough). After batch reads, a PATH-wrapped git counter
(`go/rewrite_perf_count_test.go::TestPlanRewriteMapSubprocessCountLinear200`)
measured **419 git subprocess invocations** for the 200-commit linear case
(20 commits with attribution; parent-remap cascade makes 199 rewritten commits).
Breakdown is dominated by per-rewritten-commit `hash-object -w` + read-back
`cat-file` in `rewriteCommitMessageInStaging` (2 per rewritten commit), plus
fixed repo/ref checks and one batch read. Peak RSS was not captured
(`/usr/bin/time`/strace unavailable in this environment). This is baseline
evidence only (single iteration, synthetic disposable repos, no cross-platform
claim).

After bounded `git cat-file --batch` read path (`readCommitObjectsBatch` in
`go/commit_object.go`, used by `planRewriteMap`/`planMessageRewrites`; verifier
still reads per-commit), same command/environment (2026-12-16):

- `BenchmarkPlanRewriteMapLinear200`: `310215043 ns/op` (~310 ms), 1 iteration.
- `BenchmarkPlanRewriteMapMergeHeavy50`: `236431252 ns/op` (~236 ms), 1 iteration.

After removing per-rewritten-commit staging read-back (write still verified by
in-memory parse; object written via `hash-object -w`), same command/environment:

- `BenchmarkPlanRewriteMapLinear200`: `165572475 ns/op` (~166 ms), 1 iteration.
- `BenchmarkPlanRewriteMapMergeHeavy50`: `128097342 ns/op` (~128 ms), 1 iteration.
- `TestPlanRewriteMapSubprocessCountLinear200`: **222 git subprocess invocations**
  for 200 commits (199 rewritten due parent-remap cascade).
- `TestVerifyStagingRewriteResultSubprocessCountLinear`: **22 git subprocess invocations**
  for 50 commits (batch-read staging + batch-read referenced source originals).
- `TestPlanLocalBranchApplySubprocessCountLinear`: **23 git subprocess invocations**
  for 50 commits (read-only plan: snapshot/ref checks + staging-result verification).
- `TestApplyStagingRewriteToSourceBranchesSubprocessCountLinear`: **27 git subprocess invocations**
  for 50 commits (plan + batched object transfer + CAS update-ref transaction + post-verify).
- `TestPreflightLocalBranchRewriteSubprocessCountLinear`: **113 git subprocess invocations**
  for 50 commits (end-to-end read-only preflight: snapshot + temp staging clone/rewrite + plan/verify; no source ref/object mutation).

The subprocess counts include the later object-store isolation checks. This
removes per-commit reads (one batch process per plan) and removes one
read-back subprocess per rewritten commit. Remaining planner cost is dominated by
one `hash-object -w` per rewritten commit plus fixed repo/ref checks. Local apply
transfer now batches rewritten-object writes via one `git hash-object -w -t commit --stdin-paths`
invocation (disposable-repo equivalence + failure-injection tests only; no cutover).
Planner-side rewrite-object writes remain sequential because each rewritten SHA depends
on parent remap; batch write is only evidenced where SHAs are already known (transfer path).

## Source-ref transaction / publish lease plan (partially prototyped, not wired)

This is a design boundary for future implementation, not evidence.

Experimental disposable-repo evidence (2026-12-16): `go/ref_tx.go` `atomicUpdateRefs`
and `go/apply_local.go` `applyStagingRewriteToSourceBranches` (tests only, non-wired)
prove compare-and-swap all-or-nothing local ref updates from a captured snapshot
after staging-result verification/object transfer in disposable repos. Failure-injection
tests prove stale snapshot / moved source ref / tampered staging fail closed without
partial source ref movement (`go/ref_tx_test.go`, `go/apply_local_test.go`). Follow-up
hardening (same day): apply requires an exact duplicate-free match between snapshot
local-branch scope and results; unchanged known branch refs are included in the CAS
transaction (so a moved unchanged ref fails closed atomically); update-ref command
failures and post-apply verification failures are reported as uncertain outcome (refs
may have changed; verify before retry); `AnalyzeRewriteScope` derives counts from one
traversal and refuses detectable ref drift. An internal preflight
(`planLocalBranchApplyPreflight`, non-wired) reports planned/changed/unchanged branch
updates from the same snapshot-bound plan; disposable tests prove it makes no ref
changes and fails closed on snapshot drift/incomplete scope. `PreflightLocalBranchRewrite`
composes this as a temp-staging library preflight intended to avoid source mutation,
and `ai-repo-sanitize preflight --format text|json` exposes the same report as an
experimental non-wired CLI evidence surface (CLI tests: JSON read-only success;
unsupported tag/remote ref fail closed with exit 1 and no ref mutation; selected
blocked Git routing/config-injection env overrides fail closed with exit 1 and source refs
unchanged, including `GIT_OBJECT_DIRECTORY`, `GIT_ALTERNATE_OBJECT_DIRECTORIES`,
`GIT_COMMON_DIR`, `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`,
`GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_0`, and `GIT_CONFIG_VALUE_0`).
`PlanLocalBranchApplyDryRun`/`PreflightLocalBranchRewriteDryRun` (library-only,
non-wired) expose the exact snapshot-bound CAS plan as per-ref `ref/old_tip/new_tip/status`
entries (including unchanged refs) with no ref/object mutation and no publish/push/lease
action; disposable tests prove exact scope, unchanged-ref inclusion, drift/incomplete-scope
fail-closed, and no source-ref mutation.
The apply planner rechecks the full ref fingerprint after branch verification;
even an all-unchanged apply runs the expected-old-value transaction and post-check.
Disposable failure-injection tests cover a ref created during verification and an
unchanged branch moved immediately before the transaction. These checks do not
freeze the ref namespace or prevent drift after the final observation.
The staging planners also explicitly refuse shallow source repositories; a
disposable depth-one clone fixture covers the preflight and dry-run paths.
An unreadable or unexpected depth query is refused rather than treated as complete.
The end-to-end preflight and local apply refuse staged, unstaged, and untracked
worktree changes observed by Git; ignored files remain outside this check. Disposable
fixtures verify refusal and preservation for each dirty state. Preflight checks
again after planning; apply rechecks after verification and immediately before the
ref transaction. Failure injection covers edits during planning, verification,
and object transfer. A refusal after object transfer can leave unreachable
objects but does not update refs. These observations do not lock the worktree
against concurrent changes after the final check.
The experimental preflight and local rewrite also bind the attached `HEAD`
branch to the captured ref snapshot, reject detached or unborn `HEAD`, and
check source and backup `HEAD` across planning and apply. A post-transaction
`HEAD` change is reported as an uncertain local outcome; fixtures exercise
switches during backup, planning, and after the ref transaction. These checks
do not lock `HEAD` against changes after the final observation.
`rewriteLocalBranches` composes snapshot, isolated staging, dry-run verification,
and guarded local apply for disposable repositories only. It has no backup,
publication, or crash-recovery orchestration and is not exposed by the CLI.
One disposable multi-branch merge fixture runs it with a PATH containing Git but
no Python or git-filter-repo, checks refs, trees, worktree and original object
availability, and confirms unsupported tags are refused without ref changes.
This establishes only that covered local prototype path; it is not runtime parity
or cutover evidence.
An additional multi-branch merge fixture compares the complete reachable commit
graphs from this local path and the Python rewrite: messages, ordered parents,
trees, and other commit headers. It requires the Python oracle and git-filter-repo
and skips if either executable is unavailable; a Python rewrite failure is fatal.
One fixture does not establish parity for all object or ref shapes.
The internal disposable-only `rewriteLocalBranchesWithBackup` variant creates a
local mirror outside the source worktree, compares its ref snapshot with the
source before apply, and writes `backup-ready`, `local-apply-started` (including
planned ref updates), and `completed` recovery markers. It refuses existing
backup or marker paths. A disposable failure-injection test observes an applied
transaction whose client reports failure: the backup retains the original refs,
the marker retains the plan, and the error requires inspection before retry.
Another fixture obstructs the plan marker and confirms that source and backup
refs stay unchanged with `backup-ready` retained. Backup and staging clone
commands restrict transport to local files and ignore global and system Git
configuration; a fixture tests a global URL rewrite. This does not establish
isolation against all Git configuration, environment, or filesystem races.
Before recording `backup-ready`, the prototype also runs Git's full object
integrity check on the mirror. A fixture removes the backed-up tip object after
clone and verifies refusal before source-ref mutation or marker creation.
A separate local-backup rewrite fixture succeeds with Git as the only executable
on PATH, with Python and git-filter-repo absent from PATH; this does not prove
the supported command, publish path, or packaging is Python-free.
These markers do not prove crash or power-loss durability, complete backup object
integrity, or any remote/publish behavior. This path remains non-wired.
The internal `inspectLocalRewriteRecovery` helper reads the marker, checks the
backup and source identity, and classifies observed local refs against the backup
and recorded plan as matching, original, rewritten, unchanged, mixed, or diverged;
it also reports whether Git sees worktree changes. Fixtures cover these states,
invalid markers, and worktree mismatch without changing refs or markers. The
observations are not atomic, do not inspect remote state, and do not authorize an
automatic retry or restore.
The local report also distinguishes a matching, changed, or detached source
`HEAD` relative to the recorded backup snapshot.
The separate internal `inspectLocalPublishRecovery` helper additionally requires
an explicitly named local bare remote matching the recorded publish target and
classifies its branch refs against the recorded lease plan. Disposable fixtures
cover original, rewritten, mixed and diverged remote branches and reject an
unrecorded target. It does not fetch, push, retry, inspect a hosted remote, or
provide an atomic observation across local and remote repositories.
`PlanPublishLease` (library-only, non-wired) computes a deterministic publish/lease
dry-run plan from a `LocalApplyDryRun` plus an explicit caller-supplied observed-remote
ref-state map (no network fetch, no push, no ref mutation). It fails closed unless the
observed set matches the dry-run ref set exactly, each observed ref is a non-symbolic OID,
and each observed OID equals the local pre-rewrite old tip (expected lease); unchanged refs
are lease-checked too. Missing/mismatched/extra/symbolic remote refs fail closed; the "new
branch" (missing remote) case is not supported by this prototype and fails closed.
Lease inputs require valid branch ref names and nonzero full-length lowercase SHA-1
object IDs; SHA-256 is not supported by the current rewrite prototype.
Disposable tests prove match, mismatch, missing, extra, symbolic, and bad-entry cases. Additional disposable local-bare-repo snapshot tests (no network; local `git fetch`/ref snapshot only) prove real git ref-state shape compatibility and fail-closed mismatch when the observed remote snapshot drifts. `ObserveLocalBranchRefs(dir)` is an exported read-only local-repo ref-snapshot helper (no network fetch/push, no mutation) for constructing the observed map from a local/bare snapshot path. `PlanLocalPublishLeaseDryRun(sourceDir, observedRemoteDir)` is an exported read-only composition (no network fetch/push, no ref/object mutation): it computes the local rewrite dry-run from `sourceDir` and compares it against local branch refs observed from `observedRemoteDir` (e.g. a local bare-repo snapshot path) via `PlanPublishLease`. Disposable local-bare-repo tests (no network) prove match and fail-closed lease-mismatch/drift behavior while source refs remain unchanged. Experimental, non-wired; no publish/cutover.
The staging clone avoids checkout and inherited templates, disables hooks on
staging ref updates, and refuses selected repository-routing/config-injection
environment overrides (`GIT_OBJECT_DIRECTORY`, `GIT_ALTERNATE_OBJECT_DIRECTORIES`,
`GIT_DIR`, `GIT_COMMON_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`,
`GIT_CONFIG_PARAMETERS`/`GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_*`/`GIT_CONFIG_VALUE_*`)
before snapshot capture.
Disposable tests cover inherited checkout and ref hooks, a checkout filter,
`GIT_OBJECT_DIRECTORY`, and a symlinked shared object directory; they check
source refs and object files as well as the hook/filter marker. These fixtures
do not establish isolation against every possible Git configuration or every
configuration-injection/environment variable, external process, filesystem race,
or interruption.
`TestPreflightWithNewlineInTempDirectory` covers an attributed history when the
temporary directory contains a newline; it confirms the source ref is unchanged.
This does **not** prove
publish/lease binding, remote behavior, crash/power-loss boundaries, new-ref-creation
freezing, concurrent writers beyond tested CAS cases, or cutover safety.

- **Snapshot binding:** capture source ref fingerprint + target branch tips + remote URL/fetch-push/HEAD metadata (as applicable) before planning. The rewrite plan/result is valid only for that named snapshot.
- **Staging isolation:** plan and write candidate objects only in disposable staging clone/object store; verify staging isolation before writes.
- **Verification gate:** verify every mapped original against the staged result (message, full header/parent mapping, reachability, no attribution) and re-check source ref fingerprint before any source mutation. Drift = fail closed.
- **Source mutation (if ever wired):** apply local source ref updates only through compare-and-swap/expected-old-value ref transactions (`update-ref` transaction or equivalent) bound to snapshot old OIDs; no partial success reporting.
- **Publish (if ever wired):** push only with explicit lease(s) bound to verified expected remote OIDs; treat transport/push ambiguity as uncertain outcome requiring inspection (no automatic retry of side effects).
- **Recovery:** on any failure before source mutation, no source refs changed. After source mutation/push ambiguity, record snapshot, planned map, staging result, and remote state for manual recovery; do not auto-retry.
- **Unsupported:** signed/mergetag/unknown headers, replacement refs, alternates/partial clone/worktree, unsupported ref scopes, encoding/extra-header policies not proven.

## Python-free rewrite implementation resolution (2026-12-17, recorded; not cutover approval)

This section resolves implementation-facing gaps for the experimental Python-free
rewrite path. It does **not** approve cutover, CLI wiring, or real-remote publish.

### Ref scope

- First Python-free canonical-replacement candidate scope is **local branches only**
  (`refs/heads/*`) with attached-`HEAD` binding to the same captured snapshot.
- Tags, remote-tracking refs, notes, `refs/replace/*`, custom refs, symbolic refs
  (other than normal attached HEAD handling), unborn/detached HEAD, and any
  unsupported/unknown ref namespace are **fail closed** for this path until
  separately specified and fixture-proven.
- This is intentionally narrower than the current Python/filter-repo path, which
  enumerates all refs from `refFingerprint` and passes them to git-filter-repo.
  Cutover therefore remains blocked until all-ref parity is either proven with
  differential/failure-injection evidence or an explicit narrower-scope contract
  is reviewed and approved.
- Snapshot/ref-delta rule remains: capture ref fingerprint before planning; refuse
  unexpected ref-scope drift before mutation; never silently overwrite/publish an
  unknown ref delta.

### Worktree consistency

- Rewrite planning/apply requires a clean worktree (staged, unstaged, untracked
  changes observed by Git are refused; ignored files remain outside this check).
- HEAD must be attached and resolvable to a local branch tip included in the
  captured snapshot; unborn/detached HEAD is refused.
- Preflight/planning rechecks snapshot/HEAD/worktree; apply rechecks before the ref
  transaction. These are observations, not locks: concurrent changes after the final
  check remain a risk and must fail closed when detected.
- After a local ref transaction rewrites branch tips, the working tree/index may be
  stale relative to rewritten history. The experimental path must not auto-reset or
  auto-checkout; it must report the outcome and require operator inspection/reconcile.
  (Canonical Python in-place filter-repo behavior is similar in effect; Python-free
  path must make this explicit.)

### Recovery

- No automated restore/recovery CLI exists. Backup mirror + recovery marker + recorded
  rewrite map/lease plan remain required evidence for backup/publish experiments.
- Before source mutation: failure must leave source refs unchanged (or be reported as
  uncertain only when mutation may have started).
- Local ref transaction uses expected-old-value CAS for all snapshot branches
  (including unchanged branches) and is atomic for the known ref set only; it cannot
  freeze new-ref creation. Any transaction/verification failure after mutation is
  reported as **uncertain outcome** requiring inspection before retry.
- Ambiguous publish/push outcome is always uncertain: no automatic retry of side effects.
  Operator compares recorded snapshot/marker/lease plan with source, backup, and remote
  refs before any manual action.
- Recovery markers remain local evidence, not authenticated proof.

### Publish binding

- Publish remains a separate, experimental local-bare-repo disposable-repository path
  (`publishLocalLeasePlan`) with explicit observed-remote snapshot input and lease plan;
  not CLI-wired, not real-remote proven.
- Preconditions: completed backup/recovery state matching source snapshot, independent
  backup+remote object stores (no alternates/partial/shared objects), clean worktree,
  no local URL rewrites, matching HEAD/refs/lease plan, graph verification, and recorded
  plan/report before side effects.
- Push binding: atomic push with explicit `--force-with-lease=<ref>:<expected_remote_oid>`
  per ref (expected OID comes from verified observed snapshot = local pre-rewrite old tip);
  no force-push without lease; unchanged refs unsupported by this experiment (fail closed).
- Post-push verification failures / marker-write failures / lost client results are
  uncertain outcomes requiring inspection; preserve markers and do not auto-retry.
- Real-remote/network behavior, process interruption/power-loss durability, namespace
  creation races, and general ref coverage remain unproven until separately evidenced.

## Publish command contract / evidence gates (not implemented)

This section defines required evidence gates for any future publish command. It is
**not** an implementation, not CLI wiring, and not cutover approval.

An internal disposable-local-repository experiment, `publishLocalLeasePlan`,
requires a completed local backup marker, an independent verified backup object
store, an explicit absolute local bare-repository path, a matching observed lease
plan, and matching local rewritten branch tips. It reports the plan and records a
`publish-started` marker before an atomic push with an explicit expected-old-value
lease per ref. It rejects unchanged refs, local URL rewrites, mismatched snapshots,
and report failures. Successful verification records `completed`; a failed push
or verification requires inspection and leaves the earlier marker. Local fixtures
cover success, mismatches, multi-ref refusal, lost client results, marker failures,
and Git-only PATH execution. This helper is not a publish command or approval to
use real remotes. Namespace creation, process interruption, configuration races,
remote/network behavior, power-loss durability, and general ref coverage remain
unproven; the unchanged-ref restriction is intentional until its lease behavior
has a sound contract.
The marker is local evidence, not an authenticated proof. Before this experiment
pushes, it clones the backup into disposable staging and independently checks
the relevant mapping and reachable commit graphs against the current source refs.
A forged-message fixture is refused before reporting or pushing. Ref and object
races remain possible, and this is not production publication authorization.
The prototype currently caps the recovery marker read at 4 MiB; histories whose
recorded maps exceed that limit cannot use this local publish experiment.
Disposable two-branch fixtures also cover a successful publish and a race in a
pre-push hook after remote ref advertisement: moving one remote branch causes
the atomic push to fail without advancing the other branch. This does not prove
equivalent behavior for hosted remotes, other Git versions, or other race timings.
The local source, backup, and remote must have independent object directories;
backup and remote alternates and partial-clone configurations are refused.
The publisher checks the recorded source and backup `HEAD` before and after the
push. If source or backup state changes after the push, it retains the
`publish-started` marker and requires inspection; disposable fixtures cover
these outcomes. This remains an observation, not a lock.

Any future publish command must remain separate from rewrite planning/apply and
must refuse to run unless all gates below are satisfied with recorded evidence:

- **Explicit input:** caller supplies source repo path and an explicit observed
  remote snapshot (local path/snapshot evidence in prototype terms; no implicit
  network fetch inside the plan). The command must print/report the exact ref
  lease plan (`ref`, expected remote OID, new tip, status) before any side effect.
  `FormatLocalPublishLeaseDryRun` provides deterministic NO-PUSH/no-network/
  no-mutation text rendering of that lease-plan shape (library-only, non-wired).
- **Preconditions:** clean preflight dry-run (`PreflightLocalBranchRewriteDryRun`
  or equivalent) succeeds for the same snapshot; local apply dry-run and
  publish-lease plan (`PlanPublishLease` / `PlanLocalPublishLeaseDryRun`) both
  succeed; no unsupported ref scope; no snapshot drift.
- **Lease binding:** every pushed ref uses an explicit expected-old-value lease
  equal to the observed remote OID and the local pre-rewrite old tip. No
  force-push without lease. Missing-remote/new-branch requires an explicit
  separately evidenced contract (current prototype fails closed).
- **No hidden side effects:** no push/fetch/mutation during planning; no
  automatic retry after an ambiguous push/transport outcome; no tag/remote
  namespace rewrite unless separately evidenced.
- **Uncertain outcome handling:** transport failure, non-zero exit after send,
  lease rejection, partial ref update, or post-push verification failure is
  reported as uncertain/requires-inspection with snapshot, dry-run, lease plan,
  and observed remote state recorded.
- **Evidence required before wiring:** disposable end-to-end fixture proving
  successful leased push to a local bare repo (no network), fail-closed lease
  mismatch/drift, fail-closed partial/ambiguous outcome reporting, and no source
  mutation on planning. Real-remote/network behavior remains unproven until
  separately evidenced.
