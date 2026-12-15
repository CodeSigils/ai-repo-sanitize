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

- **Signature/header/encoding spec (recorded 2026-12-15, not cutover approval):** current rewrite is message-only (filter-repo `--message-callback` changes commit message bytes by attribution/branding-line rule; tree/parents/author/committer/timestamps/other headers are not intentionally rewritten). Scans refuse NUL/malformed commit objects and read raw message bytes from an explicit snapshot. Python-free rule: parse commit/tag objects as bytes; only the commit message field may change by the specified rule; all other fields/headers/bytes must remain identical unless explicitly specified and fixture-proven. Signed commits/tags are unsupported for rewriting (fail closed) until an explicit signature policy exists (refuse is default; never silently invalidate or present an invalid signature as valid). Unknown/multiline/extra headers, `encoding` semantics, non-UTF-8/invalid bytes beyond defined byte-safe matching, malformed objects/NUL bytes, and tag-object rewrites are unsupported unless separately specified and proven. Record any intentional filter-repo difference with differential fixtures.
- **Ref scope:** specify branch, tag, remote-tracking, custom and symbolic refs,
  detached HEAD, non-commit tags, nested tags, concurrent creation/deletion and
  namespace changes. Do not silently drop unsupported objects.
- **Runtime boundary:** endpoint definition recorded 2026-12-15 (see decision checklist): supported rewrite runtime path must be Git + shipped Go binary only; Python may remain temporarily as dev/test/oracle tooling until cutover proof. Still unresolved: supported Git versions/platforms, third-party dependency policy, and installation artifacts replacing the existing `uvx` path.
- **Publish binding (recorded 2026-12-15, not cutover approval):** publish only the validated selected commit to a verified endpoint. Preconditions: mirror backup exists; backup source URL is known; `origin` fetch and push URLs each resolve to exactly one URL and both match backup source; backed-up `refs/heads/<branch>` tip is available; local branch tip equals backed-up tip before rewrite. After rewrite: rewritten tip must exist, its tree must equal original tree, and the residual attribution scan snapshot must include that verified tip. Publish only when requested and only by bound refspec: refuse if local `refs/heads/<branch>` changed after verification; push exact `<verified_tip>:refs/heads/<branch>` (never bare/current-branch push) with explicit lease `--force-with-lease=refs/heads/<branch>:<expected_remote>` where `<expected_remote>` is the backed-up remote tip. Remote endpoint must remain the verified backup-source/origin target. Cache nudge remains a separate opt-in with its own verified target/tip binding. Unproven: mid-push/transport interruption ambiguity, concurrent remote mutation during transport beyond lease refusal, real-remote GitHub behavior, and crash consistency around local-ref update vs push ordering.
- **Snapshot boundary (recorded 2026-12-15, not cutover approval):** attribution scans use an explicit commit-ID snapshot, not formatted-log traversal alone. For each scan: refuse if replacement refs exist; capture reachable commit IDs with replacement lookup disabled over the full ref scope in effect (`rev-list --all --no-replace-objects` in current Python behavior); raw-check every captured commit object before formatted scan (type/size/complete bytes; reject NUL bytes/malformed object responses); then run formatted scan over exactly that ID set (`--no-walk=unsorted --stdin`, replacement lookup disabled). Pre-rewrite and post-rewrite scans are separate fresh snapshots. Post-rewrite residual scan must include the verified rewritten tip (absence = fail closed) and must scan currently reachable refs at verification time; any attribution found is fail closed. This does not claim an atomic all-namespace freeze (Git ref transactions do not freeze namespace creation); ref/object mutations after snapshot capture remain a risk unless detected. Required compensating controls: replacement-ref refusal + no-replace-objects on relevant commands, fresh post-rewrite all-ref residual scan, bound publish (exact tip + lease), and explicit refusal on detectable namespace/ref delta. Unproven: true concurrent ref-transaction races, object mutation/replacement-object visibility at internal timings, crash/interruption boundaries.
- **Replacement discipline (recorded 2026-12-15, not cutover approval):** replacement refs/objects are untrusted for safety decisions. Refuse when any `refs/replace/` exists before scan and before rewrite. Disable replacement lookup for every safety-relevant Git read (`--no-replace-objects` on rev-parse/rev-list/cat-file/log/ref/tree reads as applicable); set `GIT_NO_REPLACE_OBJECTS=1` for subprocesses that invoke Git internally (e.g. filter-repo). Rewrite enumerates explicit target refs and passes them explicitly (no implicit default ref discovery), excludes `refs/replace/*`, and uses no-add replacement handling (`--replace-refs update-no-add` in current Python path) so rewrite cannot create replacement refs. If a replacement ref/object appears during the rewrite window, treatment is fail closed when detected; no silent trust/fallback to replacement-aware reads. Detection is not atomic across all timings (namespace/object race remains), so Snapshot/Publish compensating controls apply. Unproven: replacement-object visibility at all internal timings, concurrent ref transactions, crash/interruption boundaries.
- **Ref namespace policy (recorded 2026-12-15, not cutover approval):** in scope for safety consideration are all refs visible to Git ref enumeration/reachability (`refs/heads/*`, `refs/tags/*`, `refs/notes/*`, `refs/remotes/*`, `refs/replace/*`, and other custom refs) because any reachable object can carry attribution. Current proven controls: pre-rewrite enumerate refs via `for-each-ref` (explicit ref list to filter-repo) and refuse `refs/replace/*`; scans use `rev-list --all --no-replace-objects` (all reachable refs) with fresh post-rewrite residual scan requiring verified rewritten tip; publish binds exact verified tip + remote lease and refuses local tip drift. Disposable evidence shows fail-closed when attribution-carrying refs are injected during rewrite window (branch/tag/note/remote-tracking/custom namespace) because fresh all-ref residual scan detects reachable attribution. Policy: never silently overwrite/publish on unknown ref namespace delta. Preferred rule for Python-free path: capture pre-rewrite ref fingerprint (name->OID/symbolic target) for in-scope namespaces, refuse on unexpected new/moved/deleted/symbolic-target change except explicitly planned rewritten refs; at minimum require fresh post-rewrite all-ref attribution scan and bound publish. Unproven: benign non-attributed ref creation/deletion races not caught by attribution scan alone, concurrent ref transactions, full namespace freeze, real-remote behavior.
- **Unsupported-repo matrix (recorded 2026-12-15, not cutover approval):** preflight repository shape before source mutation; fail closed as `refused unsupported` (never "clean/no attribution") when shape is unsupported or cannot be proven safe. Current grounding: Go rewrite refuses shallow (`is-shallow-repository=true`) and dirty/staged/unstaged/untracked worktrees (`status --porcelain=v1 -z --untracked-files=normal`); both paths require a Git repository and fail on Git errors; scan refuses replacement refs and missing/malformed/NUL commit objects. Python rewrite currently lacks an explicit full matrix. Target matrix: shallow/partial clone/promisor/missing objects = unsupported until object-complete proof; dirty worktree = unsupported for rewrite; linked worktree/alternates = unsupported unless worktree-admin/ref/index consistency is specified and fixture-proven; bare repo = needs explicit supported contract (no worktree-status check, explicit ref/HEAD semantics) before allowed; unborn HEAD / detached HEAD / missing target branch = unsupported for rewrite unless explicitly scoped; malformed refs/objects/NUL bytes = unsupported; SHA-256 or non-SHA-1 object format = needs explicit fixture-backed support before allowed; unknown/unreadable shape = unsupported. Every allowed shape requires command-level preflight and differential fixture evidence.
- **Crash/interrupt state machine (recorded 2026-12-15, not cutover approval):** current Python path has no durable phase marker; safety relies on code-order fail-closed checks. Phases/postconditions: (1) preflight/backup — no source refs mutated before backup; interrupted/failed mirror clone may leave partial backup dir and rerun refuses overwrite (operator discards only after confirming unused). (2) rewrite — `git-filter-repo` rewrites local objects/refs; interruption before post-rewrite verification leaves ambiguous local state and must not be published (discard work clone or restore from backup). (3) verification — tree/tip/residual checks fail closed; no push on failure. (4) publish — verify origin/backup-source/lease inputs, refuse local tip drift, push exact verified tip with explicit lease; interruption during/after push is ambiguous (remote may/may not accept) so no automatic retry without re-verifying remote state, lease, and local verified tip. (5) optional nudge — separate from publish; SIGTERM guarded on main thread; ambiguous scratch push reports unknown outcome and names scratch ref; default-branch flip failure attempts restore then deletes scratch, retains scratch if restore fails. Python-free path must define durable phase markers and operator recovery/discard commands per boundary. Unproven: mid-push transport ambiguity, crash between local ref transaction and publish decision, process kill at every boundary, real-remote behavior.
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
- [x] **Ref namespace policy:** recorded 2026-12-15 (not cutover approval). In scope: all Git refs/namespaces reachable/enumerable (`heads`, `tags`, `notes`, `remotes`, `replace`, custom). Never silently overwrite/publish on unknown ref namespace delta. Current controls: explicit `for-each-ref` enumeration + `refs/replace/*` refusal; fresh all-ref (`rev-list --all`) pre/post scans; post-rewrite residual scan requires verified tip and fails on reachable attribution; bound publish refuses local tip drift and uses explicit lease. Evidence: injected attribution-carrying branch/tag/note/remote-tracking/custom refs during rewrite fail closed. Python-free path should add pre/post ref fingerprint comparison (name->OID/symbolic target) and refuse unexpected delta except explicitly planned rewritten refs. Unproven: benign non-attributed ref races not caught by attribution scan alone, concurrent ref transactions, full namespace freeze, real-remote behavior.
- [x] **Publish binding:** recorded 2026-12-15 (not cutover approval). Remote/ref/lease binding: publish only to verified backup-source/origin endpoint; backup tip == local tip before rewrite; after rewrite verify tip/tree and residual-scan snapshot includes verified tip; refuse local branch change after verification; push exact `<verified_tip>:refs/heads/<branch>` with `--force-with-lease=refs/heads/<branch>:<backed_up_remote_tip>`; forbid bare/current-branch push. Unproven: transport/mid-push interruption ambiguity, concurrent remote mutation beyond lease refusal, real-remote behavior, local-ref-vs-push crash ordering.
- [x] **Unsupported-repo matrix:** recorded 2026-12-15 (not cutover approval). Python-free rewrite must preflight repo shape and fail closed (`refused unsupported`, not "clean/no attribution") for shapes without explicit fixture-backed support. Current grounding: Go rewrite refuses shallow (`rev-parse --is-shallow-repository`) and dirty/staged/unstaged/untracked worktrees (`status --porcelain=v1 -z --untracked-files=normal`); both paths require a Git repo and fail on Git errors; scan refuses replacement refs and missing/malformed/NUL commit objects. Python rewrite currently lacks an explicit full matrix. Matrix (target): shallow/partial clone/promisor/missing objects -> unsupported until object-complete proof; dirty/staged/unstaged/untracked worktree -> unsupported for rewrite; linked worktree/alternates -> unsupported unless worktree-admin/ref/index consistency is specified and fixture-proven; bare repo -> needs explicit supported contract (no worktree-status check) before allowed; unborn HEAD / detached HEAD / target branch missing -> unsupported for rewrite unless explicitly scoped; malformed refs/objects/NUL bytes -> unsupported (fail closed); SHA-256/object-format != SHA-1 -> needs explicit fixture-backed support before allowed; unknown/unreadable shape -> unsupported. Each allowed shape needs command-level preflight and differential fixtures.
- [x] **Crash/interrupt state machine:** recorded 2026-12-15 (not cutover approval). No durable phase marker exists in current Python path; fail-closed postconditions are code-order based. Preflight/backup: no source mutation before backup; `clone --mirror` failure/interrupt may leave partial backup dir and next run refuses overwrite (operator discards only after confirming unused). Rewrite: `git-filter-repo` may mutate local refs/objects; interruption before post-rewrite verification means state is ambiguous and must not be pushed (recover by discarding work clone / restoring from backup mirror). Post-rewrite verification failure is fail closed (no publish). Publish: origin/lease checks happen before push; push uses exact `<verified_tip>:refs/heads/<branch>` with `--force-with-lease=refs/heads/<branch>:<expected_remote>`; interruption during/around push is ambiguous (remote may or may not have accepted) — no automatic retry without re-verifying remote tip/lease and local verified tip. Nudge (optional, separate): SIGTERM guarded on main thread; on ambiguous scratch push raises explicit "outcome may be unknown; inspect scratch ref"; on default-branch flip failure attempts restore then deletes scratch, or retains scratch if restore fails. Python-free path must define durable phase markers + explicit recovery commands for each boundary. Unproven: mid-push transport ambiguity, crash between local ref transaction and publish decision, process kill at every boundary.
- [x] **Signature/header/encoding spec:** recorded 2026-12-15 (not cutover approval). Current behavior is message-only rewrite: filter-repo callback rewrites commit message bytes only (drops matching attribution/branding lines; trims trailing blanks) and does not intentionally touch tree/parents/author/committer/timestamps/encoding/extra headers. Scans raw-check commit objects and refuse NUL/malformed objects; formatted scan reads raw message bytes (`%H%x00%B%x00`) from an explicit snapshot. Python-free path rule: treat commit/tag objects as structured byte objects; only the commit message field may change by the defined rule; all other bytes/headers/metadata must remain identical unless a field is explicitly specified and fixture-proven. Unsupported/unsafe without explicit spec+proof: signed commits/tags (must refuse; never silently invalidate signatures), unknown/multiline/extra headers not preserved byte-identically, `encoding` header semantics beyond byte-preserving pass-through, non-UTF-8/invalid-byte message handling beyond defined byte-safe matching, malformed objects/NUL bytes, and tag message/target rewrites unless separately specified. Any intentional difference from filter-repo output must be recorded with differential fixtures.
- [x] **Python-free endpoint:** defined (2026-12-15, recorded decision; not cutover approval). Target: the supported `check/preview/rewrite` runtime path runs with Git + a shipped Go binary only; no Python interpreter, no `git-filter-repo`, and no Python callback in that path. Transition: Python may remain temporarily as dev/test/oracle tooling (pytest/scripts/differential fixtures) while Go is experimental, because it is the current safety oracle. Not acceptable as "Python-free": Go binary that still delegates rewrite to git-filter-repo/Python callback. Cutover requires differential parity + failure-injection matrix green on supported platforms before Python runtime packaging/path is deprecated.
- [ ] **Differential oracle:** define required parity cases vs intentional differences against current supported Python+filter-repo path, including failure-injection matrix and supported platforms.
- [ ] **Cutover gate:** state "no implementation replaces filter-repo path until checklist resolved and fixture matrix green on supported platforms"; keep Go/Python wrappers experimental until then.
