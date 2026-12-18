# Go migration: runtime contract and evidence

This is a migration inventory, not a new user-facing policy. The supported
Python implementation, [README](../../README.md), [security policy](../../SECURITY.md),
and [maintenance guide](../../MAINTENANCE.md) remain authoritative. The
parallel Go code is experimental and must not be used on real histories. The
matrix identifies existing test evidence and required migration work; it does
not assert complete coverage or approve cutover.

**Strategic decision (2026-12-18, maintainer-agreed):** keep `git-filter-repo`
as the supported rewrite engine. Do **not** attempt a full Go reimplementation of
`git-filter-repo`. The Go rewrite engine remains a narrow, non-wired,
evidence-gated experiment inside this repository only (no separate repo, no CLI
cutover) and is worth further investment only if a Python-free runtime becomes a
concrete product requirement. Even then, cutover requires the migration
completion gates below; otherwise retain filter-repo and treat Go slices as
experimental safety/evidence work.

## Interface and matching

| ID | Existing behavior to preserve or explicitly decide | Existing evidence | Go status |
| --- | --- | --- | --- |
| CLI-01 | `--version`; `check`, `preview`, `rewrite`; `--path` defaults to current directory. Read-only modes accept `--format text` or `json`, default text. Rewrite defaults to branch `master` and accepts `--remote-url`, `--backup-dir`, `--push`, `--nudge-cache`. | `tests/test_cli.py` parser and exit-code tests; `src/ai_repo_sanitize/cli.py`; command-level `--version` parity and parse-error/top-level-help/unknown-flag exit-code differential (`go/check_preview_port_test.go::TestCLIVersionPortMatchesPython`, `go/check_preview_port_test.go::TestCLIParseErrorPortMatchesPython`) | Partial CLI test; top-level and subcommand `--help` exit-code parity and unknown-flag exit-code parity for `check`/`preview`/`rewrite` now evidenced (Go emits minimal/flag usage text, not argparse's full help/error text). Full options, usage/help text, and all argument-error text still need differential tests. |
| CLI-02 | `check` returns 0 when clean, 1 for findings; `preview` returns 0 for a successful scan, including findings; parser errors return 2. Documented operation failures return 1, but some subprocess and decoding exceptions escape the current Python handler. | `tests/test_cli.py`; README exit-code table; command-level Python-vs-Go differential for clean pass and attribution-detected `check`/`preview --path` exit/text on disposable repos (`go/check_preview_port_test.go::TestCheckPreviewPortMatchesPython`); parse-error exit-code differential for unknown command and invalid `--format` (`go/check_preview_port_test.go::TestCLIParseErrorPortMatchesPython`); command-level no-reachable-commits error parity for `check`/`preview --path` (text and `--format json`) on an empty repository (`go/check_preview_port_test.go::TestCheckPreviewEmptyRepoPortMatchesPython`) | Go returns failure for output write errors or short writes, tested with injected writers for version, JSON check and text preview. A rewrite may already have changed history or pushed before its final report fails to write. Full failure differences remain unresolved. |
| CLI-03 | JSON schema version 1 uses `scope: all_refs`. Check includes `command`, `scanned_commit_count`, and `offending_commits`; preview includes `command` and `matching_commits`. Each commit has full `sha` and `subject`. | `tests/test_cli.py` JSON tests; downstream workflow; command-level Python-vs-Go differential for clean and attribution-detected `check`/`preview --format json --path` exit/payload parity on disposable repos (`go/check_preview_port_test.go::TestCheckPreviewJSONPortMatchesPython`); command-level multi-commit linear-history ordering parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewMultiCommitOrderPortMatchesPython`); command-level multi-ref (divergent-branch) all-refs scan count/order parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewMultiRefOrderPortMatchesPython`); command-level lightweight-tag-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewTagRefScanPortMatchesPython`); command-level annotated-tag-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewAnnotatedTagRefScanPortMatchesPython`); command-level note-ref-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewNoteRefScanPortMatchesPython`); command-level remote-tracking-ref-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewRemoteTrackingRefScanPortMatchesPython`); command-level pull-request-ref-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewPullRefScanPortMatchesPython`); command-level custom keep-around-ref-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewKeepAroundRefScanPortMatchesPython`); command-level stash-ref-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewStashRefScanPortMatchesPython`); command-level bisect-ref-only-reachable ref scan parity for text/JSON check/preview (`go/check_preview_port_test.go::TestCheckPreviewBisectRefScanPortMatchesPython`) | Differential fixtures compare Python and Go payloads and exit codes, including a SHA-256 repository where Git supports it and a Unicode subject. Multi-commit linear-history, divergent-branch multi-ref ordering/count, lightweight/annotated-tag-only-reachable, note-ref-only-reachable, remote-tracking-ref-only-reachable, pull-request-ref-only-reachable, custom keep-around-ref-only-reachable, stash-ref-only-reachable, and bisect-ref-only-reachable ref scans are now evidenced; other ref shapes/output contexts and additional Unicode/edge cases still need evidence. |
| SCAN-01 | Check reads messages reachable from all refs; subject decoding uses UTF-8 replacement. Preview uses Git's case-insensitive extended-regex search over full messages and displays subjects. Both implementations refuse NUL bytes and existing replacement refs before scanning, and disable replacement lookup during the scan. | `tests/test_integration.py::AllRefScanTest`; `tests/test_cli.py` JSON tests; `tests/test_integration.py::EndToEndRewriteTest::test_replacement_added_before_filter_is_not_published_or_lost`; `tests/test_integration.py::EndToEndRewriteTest::test_non_replacement_ref_added_during_filter_is_not_published_or_lost`; `tests/test_integration.py::EndToEndRewriteTest::test_tag_ref_added_during_filter_is_not_published_or_lost`; `tests/test_integration.py::EndToEndRewriteTest::test_note_ref_added_during_filter_is_not_published_or_lost`; `tests/test_integration.py::EndToEndRewriteTest::test_remote_tracking_ref_added_during_filter_is_not_published_or_lost`; `tests/test_integration.py::EndToEndRewriteTest::test_custom_ref_added_during_filter_is_not_published_or_lost`; `tests/test_integration.py::EndToEndRewriteTest::test_corrupted_injected_object_during_filter_fails_closed` | Both feed verified commit IDs to the formatted scan; tests move a branch or add a replacement ref after verification and confirm the original snapshot is used. Ref changes after capture are not necessarily included. Disposable failure-injection tests show a replacement ref added during filter causes fail-closed refusal (Python/Go), and a normal branch ref, tag ref, note ref, remote-tracking ref, or custom keep-around ref injected during filter is observed by the post-rewrite residual scan and causes fail-closed refusal with remote unchanged (Python, 2026-12-15). A corrupted/unreadable injected loose object during the filter window was observed to fail closed with remote unchanged (Python, 2026-12-15). Silent valid-object mutation during rewrite, replacement-object races at all timings, other custom ref namespaces not covered by fixtures, concurrent ref transactions, and crash/concurrency cases remain unverified. Other fixtures cover clean, empty, missing, detached, bare, shallow, malformed UTF-8 and multiple refs. |
| MATCH-01 | Python bytes pattern detects listed agent names in `Co-authored-by:` lines and `Ultraworked`, `Generated`, or `Assisted` followed by whitespace and `with` at a word boundary. Human trailers are preserved. | `tests/test_patterns.py`; `src/ai_repo_sanitize/patterns.py`; `SECURITY.md` | Twelve shared byte fixtures cover selected case, boundaries, invalid bytes and near matches in both languages; expand for complete pattern coverage. |
| MATCH-02 | Rewrite removes matching lines, trims trailing blank lines, preserves remaining content and adds one final newline if nonempty. The callback is derived from the Python pattern. | `tests/test_patterns.py` stripping tests; `src/ai_repo_sanitize/rewrite.py` | The twelve shared fixtures also test the Go-embedded Python callback byte-for-byte. The expressions remain separately maintained and require drift protection. |

## Rewrite, publishing and platform effects

Backup-using Python and filter-repo-backed Go rewrites preserve the local ref
snapshot in the remote mirror under `refs/sanitize-backup/`, verify backup
objects, and refuse a detected ref change before rewrite. Saved symbolic refs
are resolved to object IDs. These checks do not lock concurrent writers. Both
publish paths disable automatic tag following and submodule pushes.

| ID | Existing behavior to preserve or explicitly decide | Existing evidence | Go status |
| --- | --- | --- | --- |
| RW-01 | Verify a work tree. If backup is specified, refuse an existing destination, require a remote URL, and clone it as a mirror before rewrite. `--push` or `--nudge-cache` requires a backup. | `src/ai_repo_sanitize/pipeline.py`; `tests/test_integration.py::test_full_sequence`; `tests/test_integration.py::RewritePreflightTest`; `go/rewrite_failure_test.go` | Go and Python refuse bare repositories with an explicit unsupported-repo error (`tests/test_integration.py::RewritePreflightTest::test_bare_repository_refused`; `go/rewrite_failure_test.go::TestRewriteRejectsBareRepository`; command-level differential `check`/`preview --path` refusal: `go/unsupported_repo_preflight_port_test.go::TestUnsupportedRepoPreflightPortMatchesPython`), linked worktrees as unsupported (`tests/test_integration.py::RewritePreflightTest::test_linked_worktree_refused`; `go/rewrite_failure_test.go::TestRewriteRejectsLinkedWorktree`; command-level differential `check`/`preview --path` refusal: `go/unsupported_repo_preflight_port_test.go::TestUnsupportedRepoPreflightPortMatchesPython`), repositories with object alternates (configured file or `GIT_ALTERNATE_OBJECT_DIRECTORIES`) as unsupported (`tests/test_integration.py::RewritePreflightTest::test_alternates_repository_refused`, `test_env_alternates_repository_refused`; `go/rewrite_failure_test.go::TestRewriteRejectsObjectAlternates`, `TestRewriteRejectsEnvObjectAlternates`; command-level differential `check`/`preview --path` refusal: `go/unsupported_repo_preflight_port_test.go::TestUnsupportedRepoPreflightPortMatchesPython`), partial clones / promisor remotes as unsupported (`tests/test_integration.py::RewritePreflightTest::test_partial_clone_repository_refused`; `go/rewrite_failure_test.go::TestRewriteRejectsPartialClone`; command-level differential `check`/`preview --path` refusal: `go/unsupported_repo_preflight_port_test.go::TestUnsupportedRepoPreflightPortMatchesPython`), and non-SHA-1 object-format repositories as unsupported (`tests/test_integration.py::RewritePreflightTest::test_sha256_repository_refused`; `go/rewrite_failure_test.go::TestRewriteRejectsSHA256Repository`; command-level differential `check`/`preview --path` refusal: `go/unsupported_repo_preflight_port_test.go::TestUnsupportedRepoPreflightPortMatchesPython`). Go and Python refuse shallow repositories and staged, unstaged or untracked changes before rewrite (Python in `run_rewrite()`; Go in `Rewrite()`); ignored files are outside that status check. Python also refuses detached HEAD, unborn HEAD, and a missing/unresolvable target branch before backup/mutation (`tests/test_integration.py::RewritePreflightTest::test_detached_head_refused_before_backup`, `test_unborn_head_refused`, `test_missing_target_branch_refused_before_backup`). Go now applies the same detached HEAD, unborn HEAD, and missing/unresolvable target-branch refusals before backup/mutation (`go/rewrite_failure_test.go::TestRewriteRejectsDetachedHeadBeforeBackup`, `TestRewriteRejectsUnbornHead`, `TestRewriteRejectsMissingTargetBranchBeforeBackup`; command-level differential `rewrite --path` bare-repo, SHA-256-repository, linked-worktree, object-alternates (configured/env), partial-clone/promisor-remote, detached-HEAD, unborn-HEAD, missing-target-branch, shallow-repository, and dirty-worktree refusals: `go/unsupported_repo_preflight_port_test.go::TestUnsupportedRepoPreflightPortMatchesPython`). Command-level differential `check`/`preview`/`rewrite --path` refusal for a plain non-git path is also evidenced (`go/unsupported_repo_preflight_port_test.go::TestUnsupportedRepoPreflightPortMatchesPython`). Disposable tests cover dirty/shallow refusal (Go and Python), existing destinations and failed clones. Additional backup and filesystem failure modes remain unverified. |
| RW-02 | Obtain the selected branch tree, preview, call `git-filter-repo --force` with a message callback, compare selected branch trees, then scan all reachable refs for residual matches. Abort before publishing when verification fails. | `pipeline.py`, `rewrite.py`, `verify.py`; `test_full_sequence` | Go snapshots all existing local branch-tip trees and aborts if one changes or disappears; a side-branch failure test confirms the disposable remote remains unchanged. A fresh multi-ref fixture checks every mapped commit tree, including a merge and annotated tag. Python and Go capture pre/post ref fingerprints (name -> OID+symref) around filter-repo and fail closed on unexpected deltas (added, deleted, or changed outside the enumerated rewrite-ref set; replacement refs) before post-rewrite verification (Python: `src/ai_repo_sanitize/rewrite.py`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_added_during_filter_is_refused`, `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_deleted_during_filter_is_refused`; Go: `go/rewrite.go`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefAddedDuringFilter`, `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefDeletedDuringFilter`; injected-ref-during-filter tests also fail closed at ref-delta check). Historical-commit and tag-tree checks are not yet runtime gates; interruptions and additional ref formats need tests. |

| RW-03 | `--push` explicitly requests publication. Restore `origin` if missing, fetch the branch, then push with a backup-bound explicit lease; propagate failures. | `publish.py`; `tests/test_platform.py::PublishTests`; local end-to-end test; `tests/test_integration.py::EndToEndRewriteTest::test_push_failure_after_rewrite_leaves_remote_unchanged` | Both paths require the post-rewrite commit to be in the residual-scan snapshot and push that exact ID. Both check backup/local tips and origin URLs, and use the backup tip as the remote lease. Disposable tests cover local and remote advances, unsynced tips, mismatched push URLs, and a simulated push failure after rewrite (command fails closed; remote and backup unchanged; local rewritten). Equivalent URL spellings, mid-push interruption, and remaining concurrency/endpoint identity cases need review. |
| RW-04 | When a remote parses as owner/repository, query contributors; the snapshot is informational. Token order is `GH_TOKEN`, then `GITHUB_TOKEN`. Python retries a transient network failure once but does not retry HTTP errors. | `platform.py`; `tests/test_platform.py` | Fake-transport tests cover Go request and response-read retries, HTTP errors, malformed responses, and token precedence. Go rejects responses larger than 4 MiB; Python has no equivalent size limit. Full API-response parity remains unverified. |
| RW-05 | `--nudge-cache` is separately opt-in and may push a scratch branch and change the default branch, even without `--push`. This is not a read-only operation. | `platform.py::toggle_default_branch`; `pipeline.py` | Both paths restrict the API target to github.com, check origin against the backup and compare the live default branch. Both bind scratch creation to the verified commit, require a newly created ref, protect deletion with a lease, and attempt restore after an ambiguous switch. Fake-API and disposable-remote tests exercise refusal and recovery. Both have subprocess tests for SIGTERM after a fake switch; Python requires the main thread and restores its previous handler. SIGTERM during scratch creation may leave an orphan ref; external default-branch races, other signal timings and actual GitHub behavior remain unverified. Never test on a real remote. |

For RW-05, both paths report that the scratch branch is retained if restoring
the default branch after the wait fails. Python exercises a mocked restore and
disposable remote in
`tests/test_platform.py::PublishTests::test_nudge_reports_retained_scratch_when_restore_after_wait_fails`;
Go covers the operation sequence in `go/nudge_test.go::TestNudgeRecovery`. Actual
GitHub behavior and concurrent default-branch changes remain unverified.
Both implementations report a scratch deletion failure as an unknown outcome
and name the ref. Disposable concurrent-advance fixtures confirm the lease
preserves the newer scratch ref (`tests/test_platform.py::PublishTests::test_nudge_does_not_delete_concurrently_advanced_scratch`,
`go/scratch_test.go::TestScratchDeletionRejectsConcurrentAdvance`); another Go
fixture shows a failed client result after the local remote accepted deletion
(`go/scratch_test.go::TestScratchDeletionAcceptedThenErrorReportsUnknownOutcome`).
Real-host and interrupted-deletion behavior remain unverified.
On a failed default-branch switch followed by a failed restore or scratch
cleanup, Python reports both failures. A disposable concurrent-advance case
preserves the scratch ref
(`tests/test_platform.py::PublishTests::test_nudge_reports_switch_and_cleanup_failures`);
Go combines switch and recovery errors in `go/nudge_test.go::TestNudgeRecovery`.

For RW-02, Python and Go also reject a symbolic-target change on an enumerated
ref, while allowing its OID to change. Disposable tests convert a direct ref
to a symbolic ref during filter-repo and verify refusal and an unchanged remote:
`tests/test_integration.py::EndToEndRewriteTest::test_symbolic_ref_change_during_filter_is_refused`
and `go/rewrite_failure_test.go::TestRewriteRejectsSymbolicRefChangeDuringFilter`.
This does not prevent changes after the fingerprint comparison.

For publish binding, a disposable fixture in each implementation lets the
local remote accept the verified tip and then makes the push command report an
error. Both report that the outcome may be unknown, make one push attempt, and
leave a `publish-started` marker with the old and verified tips:
`tests/test_integration.py::EndToEndRewriteTest::test_push_accepted_then_error_reports_ambiguous_outcome`
and `go/rewrite_failure_test.go::TestRewritePushAcceptedThenErrorReportsAmbiguousOutcome`.
This simulates a lost result after acceptance, not a mid-transport failure.

If filter-repo changes the local branch and its command then reports failure,
the last marker can still be `backup-ready`. Disposable Python and Go tests
verify the backup and remote retain their original tips in that scenario:
`tests/test_integration.py::EndToEndRewriteTest::test_filter_failure_after_local_rewrite_leaves_backup_ready_marker`
and `go/rewrite_state_test.go::TestFilterFailureAfterLocalRewriteLeavesBackupReadyMarker`.
This does not prove process-kill or power-loss behavior.

An obstructed initial marker write stops both paths after backup and before
rewrite or push, with local, backup and remote branch tips unchanged:
`tests/test_integration.py::EndToEndRewriteTest::test_initial_marker_write_failure_refuses_before_rewrite`
and `go/rewrite_state_test.go::TestInitialMarkerWriteFailureRefusesBeforeRewrite`.
Both implementations identify the failed phase and advise inspecting the
backup, worktree and remote before retrying; the fixture errors identify the
obstructed path.
When the next marker write is obstructed after a local rewrite, both retain
the previous `backup-ready` marker and stop before push, with backup and remote
unchanged:
`tests/test_integration.py::EndToEndRewriteTest::test_post_rewrite_marker_write_failure_preserves_previous_marker`
and `go/rewrite_state_test.go::TestPostRewriteMarkerWriteFailurePreservesPreviousMarker`.
An obstructed `pushed` marker write after a successful local push leaves
`publish-started` while the remote holds the verified tip; both paths attempt
push once and retain the original backup:
`tests/test_integration.py::EndToEndRewriteTest::test_post_push_marker_failure_preserves_publish_started`
and `go/rewrite_failure_test.go::TestPostPushMarkerFailurePreservesPublishStarted`.
Marker-write failures at other phases remain unverified.

For RW-02, both implementations now pass an explicit list of refs with
replacement lookup disabled and select `--replace-refs update-no-add`. In
disposable tests, a replacement ref introduced after enumeration survives
unchanged and causes the post-rewrite check to refuse the push. Python and Go
both capture a pre/post ref fingerprint (name -> OID+symref) around filter-repo
and fail closed on unexpected deltas (added, deleted, or changed outside the
enumerated rewrite-ref set; replacement refs), including a benign non-attributed
ref added during filter (Python: `test_benign_ref_added_during_filter_is_refused`;
Go: `TestRewriteRejectsBenignRefAddedDuringFilter`). This uses filter-repo's
partial mode, which retains origin and reflogs and skips automatic garbage
collection; old objects can remain. Changes to existing allowed refs' OIDs
during rewrite are still permitted by design (filter-repo may rewrite them);
concurrent ref transactions, post-fingerprint/pre-publish races, partial-mode
effects, and replacement refs introduced at other timings remain unproven.

The README describes a mandatory backup as a design principle, but the current
pipeline permits a local `rewrite` without a backup when neither `--push` nor
`--nudge-cache` is set. Do not silently decide which policy is intended during
porting. Likewise, a successful tree check covers the selected branch tip, not
an independently verified tree for every rewritten commit or ref. Go's added
branch-tip check is stricter but does not close that broader gap. These are
contract questions for a deliberate safety review.

### Experimental local branch+tag rewrite engine (non-wired, no cutover)

`go/rewrite_engine.go::applyBranchAndLightweightTagRewriteToSource` is a
disposable-repo, local-only experimental path. It is not wired into `Rewrite()`
or the CLI and does not authorize cutover.

Intentional differences from the canonical Python/filter-repo path:

- **Scope (narrower, fail-closed):** rewrites only local `refs/heads/*` and
  lightweight commit tags whose targets are commits. Refuses remotes, notes,
  replace refs, symbolic refs, other refs, and annotated/non-commit tags.
  Python/filter-repo behavior for unsupported shapes is not claimed equivalent.
- **Preconditions (stricter):** requires a clean worktree, attached non-unborn
  HEAD bound across planning/verification/transaction, isolated staging
  environment, and no snapshot drift. These are safety gates, not parity claims.
- **Apply shape:** verifies the full union of branch-reachable and tag-reachable
  rewritten commit graphs (including tag-only ancestry) before mutation,
  transfers rewritten commit objects before ref updates, then applies one
  compare-and-swap `git update-ref` transaction over all known in-scope refs
  (including unchanged refs). It cannot freeze creation of new refs outside the
  transaction.
- **Failure/uncertainty contract:** object-read/transfer failures occur before
  ref mutation and leave refs unchanged (objects may already have been
  transferred; error states this boundary where applicable). Ref-transaction
  command failure is reported as uncertain (`refs may have changed; verify
  before retry`) because git may commit a transaction before reporting error.
  Post-apply verification also reports uncertainty.

Evidence (disposable fixtures, local only): `go/rewrite_engine_test.go`,
`go/rewrite_engine_safety_test.go`,
`go/rewrite_engine_e2e_differential_test.go::TestApplyBranchAndTagRewriteDifferentialWithPythonOracle_E2E`
(differential vs Python `rewrite_messages` oracle on equivalent repos with
multiple branches, a merge, and a tag-only ancestor; compares reachable graphs,
ordered parents, trees, messages, headers, and tag targets; failure injection
asserts object-transfer failure leaves refs unchanged and ref-transaction
failure reports recovery/uncertainty).

Backup/recovery orchestration (2026-12-18, experimental, non-wired, disposable
local repos): `rewriteBranchesAndLightweightTagsWithBackup` composes
mirror-backup creation, backup/snapshot verification,
`backup-ready`/`local-apply-started`/`completed` recovery markers, and the
branch+tag engine apply hook (marker written before object/ref mutation).
`inspectLocalRewriteRecovery` accepts branch+tag ref scopes for local rewrite
recovery validation. Evidence: `go/rewrite_engine_backup_test.go` covers the
happy path with local-only branch/tag plus recovery classification, existing
marker/tmp-path refusal without mutation, uncertain ref-transaction outcome
(backup preserved, `local-apply-started` marker recorded, recovery reports
rewritten local refs), marker-write failure before apply (`backup-ready`
only, source/backup refs unchanged), source-ref snapshot drift detected
during backup creation (fake-git clone hook adds a source ref after clone;
rewrite refused, no recovery marker written), a new ref created outside the
transaction after CAS apply (post-verify reports ref-set change /
verify-before-retry uncertainty; backup preserved; `local-apply-started`
marker preserved; recovery reports `local-apply-started`/`diverged`, not
silent success), a planned ref moved by a concurrent writer before the
CAS transaction (transaction fails atomically with no partial apply; writer's
ref value preserved; tag/other planned refs unchanged; backup preserved;
`local-apply-started` marker preserved; recovery reports
`local-apply-started`/`diverged`), a planned branch ref deleted by a concurrent
writer before the CAS transaction (atomic CAS failure/uncertainty; deleted ref
stays deleted; tag/other planned refs unchanged; backup preserved;
`local-apply-started` marker preserved; recovery reports
`local-apply-started`/`diverged`), and a planned lightweight tag moved by a
concurrent writer before the CAS transaction (atomic CAS failure/uncertainty;
writer's tag value preserved; branch/other planned refs unchanged; backup
preserved; `local-apply-started` marker preserved; recovery reports
`local-apply-started`/`diverged`), object-transfer failure after the
`local-apply-started` marker but before ref mutation (source/backup refs
unchanged; started marker preserved; recovery reports
`local-apply-started`/`original`), ref-transaction command failure
without applying the transaction (conservative uncertain outcome; source/
backup refs unchanged; started marker preserved; recovery reports
`local-apply-started`/`original`), and bounded process-kill interruption after
`local-apply-started` marker write but before object transfer/ref mutation
(helper subprocess killed after pre-mutation hook; source/backup refs unchanged;
started marker preserved; recovery reports `local-apply-started`/`original`),
and bounded process-group-kill interruptions during source object transfer
(`hash-object`) and during `git update-ref --stdin` transaction (started marker
preserved; backup refs unchanged; interrupted transfer left source refs
unchanged/recovery original; interrupted tx left source refs original or fully
planned with no mixed partial ref state and recovery reported original/rewritten
accordingly; `go/rewrite_engine_backup_test.go`), an experimental
repo-scoped backup lock artifact (`rewriteBranchesAndLightweightTagsWithBackup*`:
atomic lock creation, existing-lock refusal, lock metadata in markers, lock
released only on completed/pre-started abort, lock retained on uncertain apply;
`inspectLocalRewriteRecovery` reports lock presence/path), and bounded
process-kill during backup creation after lock acquisition but before
backup-ready marker write (clone intercepted; lock remained fail-closed with no
rewrite-state marker; source refs unchanged; rerun refused by existing
lock/partial state; `go/rewrite_engine_backup_test.go`), and bounded
process-kill after backup-ready marker write but before local-apply-started
marker/mutation (status-porcelain interception after backup-ready marker; lock
and backup-ready marker remained, no started marker, source/backup refs
unchanged; recovery reported `backup-ready`/`matches-backup` with lock present;
rerun refused by existing lock/backup/state; `go/rewrite_engine_backup_test.go`).
This does not prove crash/power-loss/fsync durability, deterministic
mid-window timing, object-store corruption, real-remote behavior, complete
write freeze/lock coverage against all concurrent writers, or all drift shapes.

Concurrency / write-freeze boundary (partially implemented for experimental backup path; not cutover proof):

- The core engine apply path (`applyBranchAndLightweightTagRewriteToSource*`) still does **not** take a repository write lock. The experimental backup-wrapped path (`rewriteBranchesAndLightweightTagsWithBackup*`) now acquires an atomic repo-scoped lock artifact (`<backup>.rewrite.lock`, backup/state namespace, `O_CREATE|O_EXCL`) before snapshot/backup work, records lock path/metadata in recovery markers, and refuses when the lock already exists/unreadable/cannot be written. The lock is released only on proven terminal outcomes (completed success, or pre-started/pre-mutation abort); it is **not** released on uncertain tx/post-verify/object-transfer outcomes. `inspectLocalRewriteRecovery` reports lock presence/path and manual guidance (no auto-delete).
- This is not a complete freeze/lock proof. Current safety still relies on precondition snapshots, CAS ref updates (`old` value required for planned ref changes), full in-scope post-verify, and uncertainty reporting that requires inspection before retry. Covered evidence is bounded: planned-ref CAS mismatch (including a moved branch, deleted branch, or moved lightweight tag before the CAS transaction) fails closed with uncertainty and no partial planned-transaction apply; a new ref created outside the CAS transaction is detected post-verify and reported as uncertainty with diverged recovery evidence. Other concurrent-writer/drift windows (type-change, races during planning/snapshot/backup before lock-covered hook points, object-store races, pack/gc interactions, external worktree/ref mutation not covered by preconditions) are not proven safe.
- **Stale-lock handling policy (manual, evidence-based; no auto-delete):** if a lock is present, do not remove it automatically. Inspect `inspectLocalRewriteRecovery` output (phase, local refs, marker/lock metadata consistency), source/backup refs, and host/process evidence to confirm no active rewrite owns the lock. Remove `<backup>.rewrite.lock` manually only after that evidence shows it is stale; if ownership/state is uncertain, keep the lock and stop. There is no automated stale-lock cleanup.
- Remaining lock gaps (migration blocker until evidenced): crash windows around lock/marker creation are only partially evidenced (bounded process-kill after lock acquisition but before backup-ready marker leaves lock/no marker and fail-closed rerun refusal; bounded process-kill after backup-ready marker write but before local-apply-started marker/mutation leaves lock+backup-ready marker, unchanged source/backup refs, and recovery reports backup-ready/matches-backup with lock guidance while rerun is refused fail-closed; recovery now reports lock-held/backup-missing, lock-held/state-missing, or lock-held/state-unreadable when a lock is present but backup/marker evidence is missing/corrupt; broader lock/marker/fsync/power-loss windows remain unproven), and there is no proof that the lock prevents all external writers outside this process. Absence of complete design+implementation+evidence is not an accepted limitation for cutover.

Write-freeze / admissibility-gate design (partially implemented for experimental backup path; remaining gaps):

- **Goal:** deny or fail closed on concurrent mutating ref writers during the backup→apply window, rather than detecting only some races after the fact. Detection (CAS/post-verify) remains required; the gate is an additional precondition, not a replacement.
- **Implemented (non-wired, backup-wrapped path only):** `rewriteBranchesAndLightweightTagsWithBackup*` creates `<backup>.rewrite.lock` atomically (`O_CREATE|O_EXCL`) with JSON metadata (source/backup/head/pid/host/time) before snapshot/backup work; refuses if lock/state/backup paths already exist or lock cannot be written; records lock path+metadata in backup-ready/local-apply-started/completed markers; releases lock only on completed success or pre-started/pre-mutation abort; keeps lock on uncertain apply. `inspectLocalRewriteRecovery` reports lock presence/path without auto-delete.
- **Stale-lock handling policy (explicit):** no silent break/removal on uncertainty and no auto-delete. Operator removes `<backup>.rewrite.lock` manually only after evidence shows no active rewrite owns it (process/host evidence) and recovery/refs/markers are inspected; if uncertain, keep lock and stop. Recovery inspection validates/reports lock metadata readability and consistency against backup/source/marker head (mismatch/read errors reported as evidence) and surfaces manual guidance.
- **Remaining design/gaps:** no automated stale-lock cleanup/tooling; crash windows around lock/marker creation are only partially evidenced (recovery can report lock-held/backup-missing, lock-held/state-missing, or lock-held/state-unreadable when backup/marker evidence is missing/corrupt, but broader windows remain unproven); no proof the lock prevents external writers outside this process; core engine apply path remains lockless. Any wiring needs deterministic tests for stale-lock handling, crash-between-lock-and-marker windows, and interaction with existing recovery markers.
- **Non-goals / not proof:** this lock does not replace CAS old-value checks, full in-scope post-verify, backup identity/snapshot checks, or inspect-before-retry. It does not prove crash/power-loss/fsync durability, real-remote/network behavior, or absence of object-store/pack/gc races.

Composition boundary (not wired): `rewriteBranchesAndLightweightTagsWithBackup`
currently provides local mirror backup, source-scope/clean-worktree/HEAD
snapshot, backup-ready + local-apply-started + completed markers, CAS
transaction over all in-scope branch/tag refs, post-verify, uncertainty
reporting, and local branch+tag recovery inspection. It does **not** satisfy
the supported `rewrite` flow: no remote URL/source-identity verification, no
remote mirror backup source selection, no publish lease / `--push` / origin
fetch+force-push / `--nudge-cache`, no annotated-tag preservation, no
remotes/notes/replace/symbolic ref support, no integration with `Rewrite()`
CLI/flags or the Python/filter-repo path, and no crash/power-loss or
real-remote/network proof. Any future composition must preserve existing
safety gates (Python/filter-repo canonical, explicit push authorization,
remote-scope/publish-lease checks, backup identity checks, recovery markers)
and must not widen supported behavior by implication.

Composition readiness checklist (experimental; no supported-flow integration):
- **Keep Python/filter-repo canonical**: no CLI flag, default path, or
  `Rewrite()` routing selects the Go engine; differential evidence remains
  oracle-based against Python.
- **Local-only scope first**: any diagnostic surface must be explicitly
  non-default, refuse remotes/notes/replace/symbolic/annotated-tag refs and
  unsupported shapes, and state "disposable local repo / no push" in output.
- **Preserve backup/identity gates**: require explicit backup path outside
  source, mirror backup from verified source identity, refuse existing
  backup/state/tmp paths, and keep backup-ready/started/completed markers.
- **Preserve publish gates before any remote use**: remote URL +
  source-identity verification, fetch/lease (`PlanPublishLease` or stricter
  branch+tag lease with explicit design), explicit `--push` equivalent,
  per-ref force-with-lease from observed remote tips, and no concurrent-writer
  bypass claims.
- **Recovery remains inspect-before-retry**: uncertainty errors and markers
  must keep reporting "verify before retry"; do not auto-retry mutating ref
  updates after uncertain tx/post-verify failure.
- **Evidence required before wiring**: crash/power-loss/interruption
  durability proof, authorized disposable real-remote/network proof, and
  differential parity for every supported shape being composed (including
  annotated tags/remotes/notes/replace where claimed).

### Manual evidence runbook (not executed; authorized disposable runs only)

These are proposed evidence passes only. Do not run them against real histories,
production remotes, or non-disposable repositories. Do not wire the Go engine
into `Rewrite()`/CLI because a runbook exists.

1. **Interruption/crash durability (disposable local repo)**
   - Fixture: disposable repo with multiple branches, merge, lightweight tags,
     tag-only ancestor, and known attribution.
   - Run: execute backup-wrapped branch+tag rewrite under a controlled fault
     injector (kill/signal/power-loss simulation) at phases: before backup-ready
     marker, after backup-ready before started marker, after started marker
     before tx, during/around tx uncertainty window, and after tx before
     completed marker.
   - Evidence to capture: exit/result, source refs, backup refs, marker phase,
     `inspectLocalRewriteRecovery` output, and whether refs/history match
     original or fully rewritten graph (no silent partial mixed state without a
     marker/uncertainty signal).
   - Pass criteria: no unmarked mixed outcome; backup remains valid; recovery
     report is actionable; no ref mutation before started-marker boundary except
     explicitly documented transfer-object presence.

2. **Authorized disposable real-remote/network proof (no production remote)**
   - Fixture: disposable local source + disposable remote mirror (local file
     remote or authorized throwaway host) with matching source identity; no
     `--push` to real remotes.
   - Run: backup from remote source identity, local rewrite, then a deliberately
     scoped publish simulation using existing publish-lease safety path (not the
     non-wired engine) or a separate design proving the composed path.
   - Evidence to capture: remote URL/source-identity checks, lease observation,
     push refusal on drift, successful push only with explicit authorization and
     lease, and remote unchanged on failures.
   - Pass criteria: no remote mutation without explicit push path + verified
     lease; failures leave remote unchanged or report ambiguous outcome with
     inspect-before-retry evidence.

3. **Concurrent-writer/drift window proof (bounded)**
   - Extend deterministic fault injection for any remaining window not covered
     by CAS-mismatch/post-verify-new-ref cases (e.g. ref deletion/target-type
     change during apply window) using disposable repos/fake git.
   - Pass criteria: fail closed or report uncertainty with preserved evidence;
     never silent success.

Still missing before any wiring/cutover consideration: crash/power-loss/fsync
durability and broader/deterministic interruption coverage (bounded pre-mutation,
object-transfer, and mid-tx process-kill evidence exists, plus bounded
process-kill after lock acquisition but before backup-ready marker, and bounded
process-kill after backup-ready marker write but before local-apply-started
marker/mutation; kill timing is not deterministic and there is no
fsync/power-cut/object-store-corruption proof), real-remote/network proof,
incomplete write-freeze/lock coverage (backup path has an atomic lock guard and
recovery reports lock metadata readability/consistency; stale-lock handling
policy is explicit/manual with no auto-delete, but there is no automated
cleanup/tooling, lock/marker crash windows are only partially evidenced, core
apply path is lockless, and no proof prevents external writers outside this
process), no proof for other concurrent-writer/drift windows beyond the covered
CAS-mismatch and post-verify new-ref cases, and all migration completion gates.

## Migration completion gates

The advisory documentation-coverage checker has an experimental Go port at
`go/cmd/check-doc-coverage`. A Go differential test
(`go/check_doc_coverage_port_test.go`) compares Python and Go exit status/output
on disposable git fixture repos for pass (code+docs changed), warning
(code-only changed), and invalid-argument cases. Python accepts `--root` for the repository root
(defaults to its own repository); the Go command uses its current working
directory. The Python entry point previously ignored the CI-supplied arguments;
it now forwards
them. The claims checker also has an experimental Go port at
`go/cmd/check-doc-claims`; a Go differential test (`go/check_doc_claims_port_test.go`)
compares Python and Go exit status/output on disposable pass, missing-path, and
invalid-argument fixture cases. Its Python entry point previously ignored `--root`; it now forwards
the argument. The Go command defaults to its working directory, whereas the
Python script defaults to its own repository. CI exercises their differential
tests. The commit-message checker also has an experimental Go port at
`go/cmd/check-commit-messages`; a Go differential test
(`go/check_commit_messages_port_test.go`) compares Python and Go on disposable
fixtures for a passing message file, missing `what`/`why` body labels, a
commit-range case with an attribution trailer, `--allow-bodyless` subject-only
message-file acceptance, Dependabot-authored bodyless range acceptance, an empty
`base==head` range pass (0 commits checked), a multi-commit passing range
(`checked 2 commit(s)`), conflicting-argument
exit-code parity, missing-argument exit-code parity, base-without-head
exit-code parity, head-without-base exit-code parity, missing message-file
read-error parity (exit 2 with matching "could not read messages"/"no such file or directory" signals), bad-revision range read-error parity (exit 2 with matching "could not read messages"/"unknown revision" signals), message-file-directory read-error parity (exit 2 with matching "could not read messages"/"is a directory" signals), and range-outside-git-repo read-error parity (exit 2 with identical "could not read messages"/"not a git repository" output), CRLF/no-final-newline message-file pass parity, and UTF-8-BOM message-file pass parity (`go/check_commit_messages_port_test.go`).
Go commit-message parsing now splits lines using Python-equivalent Unicode line boundaries (CR/LF/CRLF/VT/FF/FS/GS/RS/NEL/U+2028/U+2029) so `what`/`why` body-label detection matches Python; differential parity fixture covers CR, NEL, VT, FF, FS, GS, RS, U+2028, and U+2029 message-file separators (`go/check_commit_messages_port_test.go`, 2026-12-16). Argument-error text differs by implementation (Python argparse vs Go flag/custom usage); local probe (2026-12-16) confirmed both exit 2 for unknown-flag and missing-args cases while text differs. Exit-code parity for listed argument-error cases (invalid-args, missing-args, unknown-flag, base-without-head, head-without-base, missing-message-file read error, bad-revision range read error, message-file directory read error) is covered by `go/check_commit_messages_port_test.go`.
An experimental URL verifier at `go/cmd/verify-urls` has
offline tests for extraction, hidden files, HEAD-to-GET fallback, failures,
and request retries. A differential fixture checks Unicode whitespace and
line boundaries, including a fenced example. A Go differential test
(`go/verify_urls_port_test.go`) compares Python and Go on a disposable fixture
root served by a local HTTP server for a reachable URL pass case, a zero-URL
pass case (no links in scanned docs), redirect
(301/302/303/307/308) URL pass cases, HEAD 405/501 to GET fallback cases, mixed Markdown and bare URLs
with a duplicate and an ignored inline-code URL, fenced-code-block URLs
ignored while a reachable URL outside the fence is checked (backtick and tilde
fences, and an unclosed fence), an indented 4-space code-block URL extracted (current parity; not treated as fenced/ignored), an inline markdown link URL (`[text](https://...)`) extracted, an angle-bracket autolink URL (`<https://...>`) extracted, a reference-style link definition URL (`[ref]: https://...`) extracted, a bare query-string URL (`https://.../ok?q=1&x=y`) extracted, unreachable HTTP
400/401/403/404/410/429/500/502/503/504 failure cases, an invalid-UTF-8
unreadable-doc failure case, and invalid-argument exit-code parity (`--root`;
Python `--root` added for fixture targeting, defaulting to the script
repository as before). A bound, non-listening local socket fixture verifies
matching connection-refused `URLError` output and exit status. Full
extraction and broader network, redirect, and error-shape parity have not
been established. None of the Go ports replaces a
hook or workflow command. An experimental pull-request readiness checker at
`go/cmd/check-pr-readiness` has differential tests with a fake GitHub CLI
(`go/cmd/check-pr-readiness/main_test.go`) for passing, blocked, missing-check
and unknown-check scenarios, including the approval option and an incomplete
metadata payload. CLI error text, other malformed metadata shapes, quoting and
live GitHub behavior need further comparison.
An experimental pull-request hygiene checker at `go/cmd/check-pr-hygiene`
compares fake-CLI output and summaries with Python
(`go/cmd/check-pr-hygiene/main_test.go`), including stale findings and the
1,000-pull refusal. Timestamp, error and live GitHub behavior need broader
comparison. An experimental
documentation validator at `go/cmd/validate-docs` has a Go differential test
(`go/validate_docs_port_test.go`) comparing Python and Go on disposable fixture
roots for clean, broken-link, stale-review, and workflow-map-drift cases
(unmapped workflow-invoked script; mapped script not invoked by workflow;
missing CI workflow-map marker; `--root`/`--today`).
The existing Python fixture suite also runs against the Go
validator: 17 findings tests exercise Go, while the usage-error test still
exercises Python. Direct heading-slug comparisons cover selected Unicode,
inline links and adjacent emphasis; they exposed and now guard a Go mismatch
for multiple emphasized spans. More Markdown edge cases (duplicate/fenced
headings, usage/default-root/error parity beyond invalid-argument exit/message) need
broader parity testing. All seven maintainer commands now have experimental
Go counterparts; none replaces its Python workflow or hook, and all need
broader validation before cutover.

- Share behavioral fixtures between implementations and compare structured
  output, exit status, side effects, and relevant failure behavior. Preserve
  existing tests until equivalent Go evidence exists.
- Cover all seven Python maintenance scripts and their tests, hooks, scheduled
  workflows, downstream usage, and release artifacts. This runtime matrix does
  not cover those maintainer tools.
- The current Go rewrite still depends on Python-based `git-filter-repo` and
  embeds a Python callback. A Python-free rewrite engine is a separate design
  and evidence decision; removing repository-owned Python alone is insufficient.
  The [candidate design](python-free-rewrite-design.md) and its read-only
  inventory experiment do not approve or implement a replacement writer.
- Do not replace supported releases or remove Python until the failure, safety,
  platform and distribution gaps above are closed and the documented validation
  and review gates are updated.
