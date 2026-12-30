# Research and Decisions (RESEARCH.md)

Last reviewed: 2026-12-30. Reference document: cites the external sources and records the
design decisions built on them. Re-verify relevant findings when a behavior or validation
contract changes.

## 1. Primary domain source

- **"When an AI Agent Signs Your Commits"** (Zensical blog, `when-an-ai-signs-your-commits.md`,
  October 2026): the incident and remediation this tool generalizes. Provides the validated
  rewrite flow — filter-repo `--message-callback`, origin-remote deletion, tree-SHA gate,
  residual scan, `--force-with-lease` push, and the last-resort default-branch cache nudge —
  plus its Sources section linking Claude Code issues (#48145, #7422, #53259, #79909, #64019,
  #83813), Codex (#19799), community discussions, declaudify (ParkerrDev), and
  Londopy/git-attribution.

## 2. Git and CI mechanics (empirically verified)

- **Go quality guidance (checked 2026-12-16):** Go's [race detector](https://go.dev/doc/articles/race_detector)
  observes races on executed paths; it is not proof of Git ref or process
  safety. [Go fuzzing](https://go.dev/doc/security/fuzz/) supports deterministic
  input exploration and retained regressions; [Go diagnostics](https://go.dev/doc/diagnostics)
  describes profiling to identify performance costs. Local decision: apply
  these proportionately to the experimental port, alongside disposable Git
  fixtures and the existing migration contract, in the retired Go quality
  standard (removed with the Go port). This does not change the canonical gate
  or approve cutover.
  [Go cancellation guidance](https://go.dev/doc/database/cancel-operations)
  describes propagating cancellation and releasing context resources; locally,
  mutation boundaries also require explicit ambiguous-outcome handling.
  [Go security best practices](https://go.dev/doc/security/best-practices)
  recommend vulnerability scanning. Local decision: evaluate `govulncheck`
  with tool ownership and an update process before requiring it as a gate.

- **Go URL verifier connection refusal (2026-12-16):** A local bound,
  non-listening socket produced `URLError` in Python and a transport error in
  Go. The Go port now maps only `ECONNREFUSED` to `URLError`; the differential
  fixture `go/verify_urls_port_test.go::TestVerifyURLsPortMatchesPython`
  compares output and exit status. Go's [`errors` documentation](https://pkg.go.dev/errors@go1.25.3)
  and [`net.OpError` documentation](https://pkg.go.dev/net@go1.25.3#OpError.Unwrap)
  describe error wrapping and unwrapping (checked 2026-12-16). Other network
  error classifications and supported-platform parity remain unverified.

- **Filtering and preview (rechecked 2026-12-29).** Earlier versions used
  formatted `git log --grep` output. An embedded Unicode line separator in
  a subject produced a spurious commit ID. The current reader pairs raw
  batch objects with their captured IDs. The commit-only filter callback
  leaves tag messages alone. The operator supplies a disposable work clone.
  The backend uses `--force` after local preflight and the publisher verifies
  the origin URL even when the remote already exists.
- **GitHub Actions does not support YAML anchors/aliases in workflow files.**
  Empirically verified 2026-10-09: run 37915474228 on this repo failed with
  "This run likely failed because of a workflow file issue" and *zero jobs*
  (`jobs: []`) after `x-checkout: &checkout ...` + `uses: *checkout` anchors
  were introduced; the workflow stayed `state: active` and no check runs or
  logs were created, so the failure is invisible in the Actions job list.
  Long-standing feature request actions/runner#1182 and the historical hard
  rejection "Anchors are not currently supported" (action-validator#7/#70)
  confirm the runner uses a partial YAML implementation; GitHub's docs
  (2025) now describe *basic* anchors/aliases but explicitly exclude merge
  keys (`<<:`), which is what makes anchors useful for composition.
  Dealing with it: pin actions explicitly per job with `# vX.Y.Z` comments
  and accept duplication; never centralize via anchors, and never trust a
  tag defined but not aliased to be meaningful. Detection pattern for this
  whole class: a failed run with no jobs and no logs is a workflow-file-
  level failure, not a step failure — check `gh run view <id>` and
  `gh api /repos/{owner}/{repo}/actions/workflows`.
- **Remote splitting (`split_remote`)** — scheme URLs (`https`/`ssh`-prefixed, with a host
  segment) and scp-style (`git@host:owner/repo`) parse to `(owner, repo)`;
  local paths return `None`. An earlier version returned a bogus pair such as `("tmp", "smoke")`
  for a `/tmp/...` remote — a doomed API call and a misleading 404 warning. Fixed 2026-10-09
  during the test-hardening pass and locked by `tests/test_platform.py`.

- **URL-checker backtick capture** — the naive `https?://[^\s)\]}>]+`
  extraction captured a closing markdown code-span backtick into the URL,
  producing a false `404` failure (first observed 2026-10-09). Fix: strip the
   backtick with the punctuation set — ``url.rstrip(".,;:!?")``. No documented
  URL contains a real trailing backtick, so the strip is safe.
- **GitHub Actions operational gotchas (2026-10-09)** — three things that
  bit this repo's workflows and are now encoded into them:
  - `gh` in a workflow ignores the auto-provisioned token unless passed
    explicitly: `env: GH_TOKEN: ${{ github.token }}`. The release job failed
    with exit code 4 ("To use GitHub CLI in a GitHub Actions workflow, set
    the GH_TOKEN environment variable") until the env line was added.
  - Pinned action SHAs must be verified against the action's release tag via
    the refs/tags API: a silent typo (setup-python `...c45a2b` vs real
    `...c90a2b`) and a nonexistent setup-uv SHA both died at "Set up job"
    before any step ran (run 37911302858). Pin by full-length commit SHA and
    re-verify on upgrades.
  - Tag pushes re-run the full ci.yml in practice even when the changed
    files would be filtered out by `paths`: the v0.1.0 annotated tag push
    fired the whole validate workflow (run 37927693277, green). Workflows
    run independently, however, so a successful validation run cannot gate a
    same-event release job. The release workflow therefore owns its own
    canonical-gate preflight and checks that the tag commit is reachable from
    `master` before granting the publishing job `contents: write`.
  - **Workflow scope, ordering, and privilege** — GitHub documents that a
    push using both branch and path filters must satisfy both, so a path filter
    could suppress the documentation contract. The validation workflow now
    runs for every `master` push. GitHub also documents `needs` as a job
    dependency within one workflow; consequently, the release workflow owns a
    `verify-release` job and makes the write-permitted publisher depend on it,
    instead of assuming the separately triggered validation workflow gates a
    release. The workflow defaults to `contents: read` and elevates only the
    publisher to `contents: write`. Finally, `git merge-base --is-ancestor`
    has the exact zero/non-zero ancestry contract needed to reject a tag that
    is not reachable from `master`.
  - **Ruleset/default-CodeQL reconciliation (2026-11-06)** — GitHub's default
    CodeQL setup is active for Python and GitHub Actions and produces
    code-scanning analyses on pull requests, but its aggregate check is named
    `CodeQL`; it does not provide the stale advanced-workflow contexts
    `Analyze (python)` and `Analyze (actions)` as required status checks.
    `protect-master` therefore requires the real canonical CI checks only and
    leaves CodeQL as an independently configured alerting control. The ruleset
    also now requires pull requests and an up-to-date branch, blocks deletion
    and force-pushes, and has no bypass actors; approval remains optional for
    the sole-maintainer policy. A maintainer-triggered GitHub branch update
    exposed a related CI bug: `github.actor` is the updater, not the PR owner.
    The workflow then used `github.event.pull_request.user.login` to identify
    Dependabot PRs. The 2026-12-29 change below narrows the body exemption
    to individual commits. Sources checked 2026-11-06: GitHub's default/advanced setup,
    setup-type, and default-setup evaluation documentation.

  - **Explicit push lease during Go migration (2026-12-13)** — [Git's
    push documentation](https://git-scm.com/docs/git-push) describes
    `--force-with-lease=<refname>:<expect>` as requiring the remote ref to
    equal a specified expected commit. Its implicit lease can be weakened
    by background fetches that update remote-tracking refs. The experimental
    Go path records the tip in the mirror backup, requires it to match the
    local branch before rewriting, checks that the origin fetch/push URLs
    match the backup source, and uses that explicit tip for the push. Local
    fixture tests advance the remote after backup and verify that the push
    fails without overwriting the new commit. This is a deliberately stricter
    experimental behavior at that point. On 2026-12-14 the local Python
    pipeline adopted the same explicit lease and origin/tip checks; separate
    disposable tests cover a remote advance, unsynced local tip and different
    push destination. These uncommitted changes are not a released fix;
    endpoint identity and all concurrent-update scenarios still need review.

  - **Nudge endpoint and scratch lease (2026-12-13)** — The [GitHub CLI API
    reference](https://cli.github.com/manual/gh_api) documents `--hostname`
    for choosing the API host. The experimental Go nudge explicitly selects
    github.com, requires the requested repository to match the backup/origin,
    and uses an empty expected-value lease for scratch creation and a commit
    lease for deletion. Git's push documentation above defines the empty
    expectation as requiring a nonexistent ref. Local bare-remote tests also
    reject an existing ref at the same commit, where a no-op push could
    otherwise be mistaken for creation. This does not resolve races involving
    GitHub's default-branch setting; no real remote nudge was tested.

  - **Commit maps and tree verification (2026-12-13)** — The
    [git-filter-repo manual](https://github.com/newren/git-filter-repo/blob/main/Documentation/git-filter-repo.txt)
    describes `commit-map` as mapping rewritten commits, but a continuation
    can retain mappings from the original history rather than the immediately
    preceding run. A local disposable multi-ref test compared every mapped
    commit tree for one fresh run, including a merge and an annotated tag.
    That evidence cannot by itself justify a general runtime verifier that
    assumes every commit-map key is the immediate pre-rewrite commit. The
    experimental Go implementation separately snapshots existing local
    branch-tip trees and refuses to publish if one changes or disappears;
    it does not yet verify all historical commit or tag trees at runtime.

  - **Python-free rewrite alternatives (checked 2026-12-13)** — Git's
    [fast-export documentation](https://git-scm.com/docs/git-fast-export)
    describes signature and encoding controls and warns that excluding
    history can change parentage. The [git-filter-repo manual](https://github.com/newren/git-filter-repo/blob/main/Documentation/git-filter-repo.txt)
    says its export/import pipeline strips extended commit headers and
    invalidated commit and tag signatures. Its
    [FAQ](https://github.com/newren/git-filter-repo/blob/main/Documentation/FAQ.md)
    also describes canonicalization by that pipeline. A Go stream filter
    would avoid the Python runtime but must handle those effects, arbitrary
    refs, binary messages, merges, tags, recovery and concurrency; the
    current prototype and fixtures do not establish that it can safely do
    so. Retain the existing engine during migration and require a reviewed
    design and broader fixture evidence before replacement. Git's
    [filter-branch documentation](https://git-scm.com/docs/git-filter-branch)
    recommends an alternative such as git-filter-repo; substituting
    filter-branch is not supported by this evidence.

  - **Python-free rewrite design evidence (checked 2026-12-14)** — The
    [Git fast-export documentation at `effcdde`](https://github.com/git/git/blob/effcdde351a5f37d13f21ce6d2af9c61f156cfe6/Documentation/git-fast-export.adoc)
    describes signature, encoding and tag limitations. The
    [filter-repo manual at `7d9720d`](https://github.com/newren/git-filter-repo/blob/7d9720d39de633c7a135102904a3e53004743c73/Documentation/git-filter-repo.txt)
    records inherited export/import limitations and partial-rewrite behavior.
    [Git update-ref documentation at `effcdde`](https://github.com/git/git/blob/effcdde351a5f37d13f21ce6d2af9c61f156cfe6/Documentation/git-update-ref.adoc)
    describes expected-old-value transactions and notes that concurrent
    readers can see a subset of a multi-ref transaction. The
    [go-git compatibility matrix at `8c59b67`](https://github.com/go-git/go-git/blob/8c59b6798c4f077f90642be9881ec9a191c8d857/COMPATIBILITY.md)
    describes supported and partial Git capabilities, not proof of rewrite
    parity. Local design inference: stage independently and separate object
    generation, full-graph verification, expected-old-value ref updates and
    publication. A ref transaction cannot by itself guard the creation of a
    previously unknown ref. A retired candidate design (removed with the Go
    port) recorded the alternatives, unresolved choices and test gates. It was
    not approved implementation or evidence for removing filter-repo.

  - **Read-only inventory experiment (2026-12-14)** — The pinned
    [Git command documentation](https://github.com/git/git/blob/effcdde351a5f37d13f21ce6d2af9c61f156cfe6/Documentation/git.adoc)
    describes disabling replacement lookup, lazy fetching and optional locks.
    A Go-only internal experiment uses these controls and denies transport
    protocols while inspecting ref and HEAD metadata. Disposable fixtures
    cover SHA-1/SHA-256 and several ref shapes without observed ref or worktree
    changes. The test verifies subprocess environment settings, not every Git
    version or repository configuration; the inventory is not an atomic
    snapshot, is not wired into rewrite, and does not establish object or
    history-rewrite safety.

  - **Ref transaction fixture (2026-12-14)** — On Linux with Git 2.53.0, two
    disposable SHA-1 repository tests exercised `git update-ref --stdin`:
    a stale expected value caused the queued updates to fail without changing
    either tested ref, while a new branch was successfully created during a
    prepared transaction for another ref. This matches the bounded guarantees
    described by the pinned update-ref documentation above and demonstrates
    why locking selected refs does not freeze a namespace. It does not test
    crash consistency, reader isolation, all backends or other Git versions.

  - **Normal ref injected during filter-repo (2026-12-15, disposable local
    fixture)** — A disposable end-to-end Python rewrite test injected
    `refs/heads/injected` (pointing to a commit containing
    `Co-authored-by: Claude`) while the wrapped `git-filter-repo` process ran.
    The rewrite failed closed with "attribution still present in refs/heads/...",
    the remote branch remained unchanged, the injected ref was not published to
    the remote, and the local injected ref was preserved. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_non_replacement_ref_added_during_filter_is_not_published_or_lost`.
    This shows the post-rewrite residual scan can observe a normal ref that
    becomes reachable during the filter window.

  - **Tag ref injected during filter-repo (2026-12-15, disposable local
    fixture)** — Same failure-injection shape as the normal-branch case, but
    the wrapper created `refs/tags/injected` pointing to a commit containing
    `Co-authored-by: Claude` during filter-repo. The rewrite failed closed with
    "attribution still present in refs/tags/...", the remote branch remained
    unchanged, the injected tag was not published to the remote, and the local
    tag ref was preserved. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_tag_ref_added_during_filter_is_not_published_or_lost`.
    This extends the observed fail-closed evidence to a non-branch ref
    namespace (tag).

  - **Note ref injected during filter-repo (2026-12-15, disposable local
    fixture)** — Same failure-injection shape, but the wrapper created
    `refs/notes/injected` pointing to a commit containing
    `Co-authored-by: Claude` during filter-repo. The rewrite failed closed with
    "attribution still present in refs/notes/...", the remote branch remained
    unchanged, the injected note ref was not published to the remote, and the
    local note ref was preserved. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_note_ref_added_during_filter_is_not_published_or_lost`.
    This extends observed fail-closed evidence to the notes namespace.

  - **Remote-tracking ref injected during filter-repo (2026-12-15, disposable
    local fixture)** — Same failure-injection shape, but the wrapper created
    `refs/remotes/origin/injected` pointing to a commit containing
    `Co-authored-by: Claude` during filter-repo. The rewrite failed closed with
    "attribution still present in refs/remotes/origin/injected...", the remote
    branch remained unchanged, the injected remote-tracking ref was not
    published to the remote, and the local ref was preserved. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_remote_tracking_ref_added_during_filter_is_not_published_or_lost`.
    This extends observed fail-closed evidence to a remote-tracking ref
    namespace. It does not prove safety for object mutation during rewrite,
    replacement-object races at all timings, other custom ref namespaces not
    covered by fixtures, concurrent ref transactions, crash consistency, or
    real-remote behavior.

  - **Custom ref namespace injected during filter-repo (2026-12-15, disposable
    local fixture)** — Same failure-injection shape, but the wrapper created
    `refs/keep-around/injected` pointing to a commit containing
    `Co-authored-by: Claude` during filter-repo. The rewrite failed closed with
    "attribution still present in refs/keep-around/injected...", the remote
    branch remained unchanged, the injected custom ref was not published to the
    remote, and the local ref was preserved. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_custom_ref_added_during_filter_is_not_published_or_lost`.
    This extends observed fail-closed evidence to a custom keep-around ref
    namespace. It does not prove safety for object mutation during rewrite,
    replacement-object races at all timings, every possible custom ref
    namespace, concurrent ref transactions, crash consistency, or real-remote
    behavior.

  - **Cache-nudge combined failures (2026-12-16, disposable local fixture)**
    — A mocked default-branch switch failed, restoration was attempted, and a
    concurrent scratch advance caused lease-protected cleanup to fail. Python
    now reports both the switch and cleanup failures instead of hiding the
    switch error; the advanced scratch ref remains. It also reports both switch
    and restore failures when restoration fails. Evidence:
    `tests/test_platform.py::PublishTests::test_nudge_reports_switch_and_cleanup_failures`
    and `tests/test_platform.py::PublishTests::test_nudge_retains_scratch_when_restore_fails`.
    Actual GitHub behavior and concurrent default-branch changes remain unverified.

  - **Cache-nudge scratch deletion failure (2026-12-16, disposable local
    fixture)** — A concurrent update advanced the scratch ref before its
    lease-protected deletion. Git refused the deletion and preserved the
    advanced ref. Python previously raised an unhandled subprocess exception;
    it now reports the affected ref and an unknown deletion outcome for
    operator inspection. Evidence:
    `tests/test_platform.py::PublishTests::test_nudge_does_not_delete_concurrently_advanced_scratch`.
    Go now reports the ref and unknown outcome as well. Go fixtures cover both
    a rejected lease preserving an advanced scratch ref and a deletion accepted
    by the local remote followed by a failed client result:
    `go/scratch_test.go::TestScratchDeletionRejectsConcurrentAdvance` and
    `go/scratch_test.go::TestScratchDeletionAcceptedThenErrorReportsUnknownOutcome`.
    This does not prove real-host or interrupted-deletion behavior.

  - **Cache-nudge restore failure after wait (2026-12-16, disposable local
    fixture)** — After a mocked successful default-branch switch, a mocked
    restore failure left the scratch ref on a local bare remote. Python now
    reports both the restore failure and that the scratch branch is retained,
    consistent with Go's existing nudge error. Evidence:
    `tests/test_platform.py::PublishTests::test_nudge_reports_retained_scratch_when_restore_after_wait_fails`
    and `go/nudge_test.go::TestNudgeRecovery` (restore-failure case). The fixture
    does not establish actual GitHub behavior or concurrent default changes.

  - **Post-push marker write failure (2026-12-16, disposable local fixtures)**
    — A wrapper let a push to a local bare remote succeed, then obstructed the
    temporary marker path before returning success. Both implementations stopped
    when writing `pushed`, left `publish-started` with the original and verified
    tips, made one push attempt, and preserved the original backup. The remote
    already held the verified tip. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_post_push_marker_failure_preserves_publish_started`
    and `go/rewrite_failure_test.go::TestPostPushMarkerFailurePreservesPublishStarted`.
    Go now identifies the attempted marker phase and tells the operator to
    inspect the backup, worktree and remote before retrying, matching Python's
    recovery guidance. This is a marker-write failure after a successful local push, not evidence
    for interrupted transport, process kill, power loss, or real-host behavior.

  - **Post-rewrite marker write failure (2026-12-16, disposable local fixtures)**
    — A wrapper ran filter-repo and then obstructed the temporary marker path.
    The attempted `rewritten-unverified` update failed after the local branch
    changed; Python and Go stopped before push and retained `backup-ready` with
    the original backup and remote tips. The obstruction was preserved.
    Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_post_rewrite_marker_write_failure_preserves_previous_marker`
    and `go/rewrite_state_test.go::TestPostRewriteMarkerWriteFailurePreservesPreviousMarker`.
    This covers one marker write boundary, not later phases or power loss.

  - **Initial marker write failure (2026-12-16, disposable local fixtures)**
    — A directory at the temporary marker path prevented the first marker write.
    Python and Go stopped after creating the mirror backup, before changing the
    local branch or remote, and preserved the obstruction. Python previously
    printed a traceback; it now reports the failed phase and marker path and
    asks the operator to inspect state before retrying. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_initial_marker_write_failure_refuses_before_rewrite`
    and `go/rewrite_state_test.go::TestInitialMarkerWriteFailureRefusesBeforeRewrite`.
    Later marker-write failures and power-loss behavior are not covered by that fixture.

  - **Filter fails after modifying local refs (2026-12-16, disposable local
    fixtures)** — A wrapper ran filter-repo successfully, then returned a
    failure before its caller could mark the rewrite complete. Python and Go
    left `backup-ready` even though the local branch had changed; both retained
    the original backup and remote tips and did not publish. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_filter_failure_after_local_rewrite_leaves_backup_ready_marker`
    and `go/rewrite_state_test.go::TestFilterFailureAfterLocalRewriteLeavesBackupReadyMarker`.
    Treat `backup-ready` as potentially modified local state. This fixture
    models a failed command result, not process kill or power loss.

  - **Accepted push with failed client result (2026-12-16, disposable local
    fixtures)** — A wrapper let a push to a local bare remote succeed, then
    returned an error to the caller. Python and Go both stopped without retrying,
    retained `publish-started` with the original remote and verified tips, and
    the remote held the verified tip. Their errors now explicitly say the
    outcome may be unknown and direct the operator to inspect the remote before
    retrying. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_push_accepted_then_error_reports_ambiguous_outcome`
    and `go/rewrite_failure_test.go::TestRewritePushAcceptedThenErrorReportsAmbiguousOutcome`.
    This simulates a lost result after successful local push; it does not prove
    mid-transport interruption, power-loss, or real-host behavior.

  - **Symbolic-ref change during rewrite (2026-12-16, disposable local fixtures)**
    — A wrapper changed an enumerated direct branch ref into a symbolic ref
    after filter-repo. Before the fix, both Python and Go accepted the change
    and published to the disposable remote. Both now refuse symbolic-target
    changes even for enumerated refs, while still allowing their OIDs to change
    during a rewrite. Tests preserve the changed local ref and verify the
    remote tip remains unchanged:
    `tests/test_integration.py::EndToEndRewriteTest::test_symbolic_ref_change_during_filter_is_refused`
    and `go/rewrite_failure_test.go::TestRewriteRejectsSymbolicRefChangeDuringFilter`.
    This does not freeze refs or cover changes after the fingerprint comparison.

  - **Benign ref added/deleted during rewrite window (2026-12-15, disposable local
    fixtures)** — Added case: wrapper created `refs/heads/benign-injected`
    pointing to a clean commit (no attribution) during filter-repo. Before this
    change the rewrite could publish while leaving the benign injected ref local
    (gap: attribution-only post-scan). Python and Go rewrite now capture
    pre/post ref fingerprints (name -> OID+symref) around filter-repo and fail
    closed on unexpected ref deltas (added, deleted, or changed outside the
    enumerated rewrite-ref set; replacement refs). The added-ref fixture fails
    closed with `unexpected ref changes detected during rewrite: added ...`,
    remote master unchanged, injected ref not published, local injected ref
    preserved. Deleted case: wrapper ran real filter-repo, then deleted existing
    `refs/heads/keep-me` (present in pre-rewrite fingerprint) before control
    returned; rewrite fails closed with `unexpected ref changes detected during
    rewrite: deleted ...`, remote master unchanged. Evidence (Python):
    `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_added_during_filter_is_refused`,
    `tests/test_integration.py::EndToEndRewriteTest::test_benign_ref_deleted_during_filter_is_refused`,
    `src/ai_repo_sanitize/rewrite.py`. Evidence (Go parity, 2026-12-15):
    `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefAddedDuringFilter`,
    `go/rewrite_failure_test.go::TestRewriteRejectsBenignRefDeletedDuringFilter`,
    `go/rewrite.go`. Does not prove safety for OID changes to existing allowed
    refs during rewrite (permitted by design), concurrent ref transactions,
    post-fingerprint/pre-publish races, full namespace freeze, or real-remote
    behavior.

  - **Push failure after local rewrite (2026-12-15, disposable local fixture)**
    — A fake `git` wrapper made `git push` fail after the rewrite completed
    locally. The command failed closed (`git push failed`), the remote
    master ref and mirror-backup tip remained at the original commit, and the
    local worktree was rewritten (AI co-author/Ultraworked trailer removed,
    human co-author preserved). Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_push_failure_after_rewrite_leaves_remote_unchanged`.
    This covers a publish-boundary failure postcondition, not mid-push
    interruption, concurrent remote mutation during transport, or real-remote
    behavior.

  - **Corrupted injected loose object during filter-repo (2026-12-15, disposable
    local fixture)** — A wrapper injected `refs/keep-around/injected` during
    filter-repo and then corrupted that injected commit's loose object file
    before exec'ing `git-filter-repo`. The command failed closed (nonzero), the
    remote master ref remained unchanged, and the injected ref was not published
    to the remote. Evidence:
    `tests/test_integration.py::EndToEndRewriteTest::test_corrupted_injected_object_during_filter_fails_closed`.
    This covers a corrupted/unreadable loose object case in the rewrite window.
    It does not prove safety for silent valid-object mutation, replacement-object
    races at all timings, concurrent ref transactions, crash consistency, or
    real-remote behavior.

  - **Clean baseline gate (2026-12-15, local, master tip at run time)** —
    Canonical/local evidence pass on clean `master` (62 commits ahead of
    `origin/master`, no uncommitted changes): Python `uv run ty check` PASS,
    `uv run ruff check .` PASS, `uv run pytest -q` PASS (143 passed, 33
    subtests), `uv run python scripts/validate-docs.py` PASS,
    `uv run python scripts/check-doc-claims.py` PASS; Go `gofmt -l go` clean (0
    files), `go -C go vet ./...` PASS, `go -C go test -race ./...` PASS (all
    packages `ok`). This is baseline evidence only; it does not close
    handoff-13 #2/#4 gaps (real-remote/concurrency/crash/mid-push timing,
    Python-free runtime/cutover).

  - **Experimental Go CI (checked 2026-12-13)** — [Go's release
    history](https://go.dev/doc/devel/release) lists 1.27.5 as a supported
    security release. [setup-go's documentation](https://github.com/actions/setup-go/blob/d8cbb8045d7f43706b9177cceb36c1f91a6644d5/README.md)
    describes exact version selection and optional caching. CI pins that Go
    version and action revision and disables caching for the dependency-free
    module. This job is experimental until it has run on GitHub and does not
    change release or branch-protection policy.

  - **NUL in malformed commits (2026-12-13)** — A disposable commit created
    with Git's literal object mode contained a NUL before an attribution
    trailer. The experimental Go formatted-log scan reported it clean before
    hardening; the supported Python scanner also relied on formatted Git log
    output. Git's
    [cat-file documentation](https://git-scm.com/docs/git-cat-file#_batch_output)
    specifies that batch output includes the raw object and its byte length.
    Go and Python now check each ref-reachable raw commit for NUL before
    check or preview; rewrite uses preview before filtering. Disposable
    integration tests cover the three Python commands. The extra traversal
    costs time. Each scanner now feeds its verified commit IDs to the formatted
    log with `--stdin --no-walk=unsorted`; [Git's revision options](https://git-scm.com/docs/git-rev-list#Documentation/git-rev-list.txt---no-walksortedunsorted)
    describe the explicit-order behavior. Tests move a branch between raw
    verification and formatting and observe the original snapshot. New refs
    after capture are not necessarily included. [Git's replacement-ref
    documentation](https://git-scm.com/docs/git-replace) explains that Git
    normally substitutes objects and that `--no-replace-objects` disables
    that behavior. Both scanners refuse existing replacement refs and disable
    lookup for the snapshot, raw check and formatting. Tests add a replacement
    after verification and confirm the original message remains visible;
    replacement refs introduced during rewrite, object mutation and other
    malformed objects remain unverified.

  - **Replacement ref introduced during rewrite (2026-12-14)** — A disposable
    Go integration test added a replacement ref immediately before the real
    filter-repo invocation. The original implementation removed the ref and
    pushed the rewritten branch. Disabling replacement lookup and requesting
    `update-no-add` alone did not preserve a replacement target whose message
    was rewritten. Passing a captured explicit ref list as `--refs` preserved
    that ref in this fixture; the subsequent scan rejected it and no push
    occurred. The [filter-repo manual](https://github.com/newren/git-filter-repo/blob/main/Documentation/git-filter-repo.txt)
    says `--refs` implies partial mode, which retains origin and reflogs and
    skips automatic garbage collection. This is a material Go behavior change,
    not complete concurrency proof. A separate disposable Python integration
    fixture reproduced the original lost-ref and push behavior. Python now
    uses the same explicit-ref and disabled-replacement approach; the fixture
    preserves the replacement ref and refuses publication. The Python change
    likewise enables partial mode and its retained-history trade-off.

  - **Local tip changes before push (2026-12-14)** — Publishing a branch name
    after the residual scan could resolve a different local commit at push
    time. Python and Go now capture the rewritten tip, check its tree and
    require it in the scan snapshot, then push the captured object ID. They
    refuse a branch change observed after fetch; disposable tests also move the
    branch immediately before push and confirm only the verified commit is
    published. Both paths now use the backup-bound explicit remote lease
    described above. Both cache-nudge paths
    now bind the scratch ref to the verified tip and refuse a detected local
    branch change; tests use disposable remotes and fake API calls. Python now
    also uses explicit scratch creation/deletion leases and attempts restore
    after an ambiguous switch. Actual GitHub default-branch races, Python
    SIGTERM behavior and other concurrent changes were then unverified. On
    2026-12-14 Python also adopted github.com-only target parsing, pre-rewrite
    backup/origin and branch-tip checks, explicit GitHub CLI host selection,
    and a default-branch check before scratch creation. Refusal and host
    selection are covered by fake CLI and disposable-repository tests; no
    real GitHub nudge was run.

  - **Python cache-nudge SIGTERM (2026-12-14)** — [Python's signal
    documentation](https://docs.python.org/3/library/signal.html#signal.signal)
    specifies that handlers are installed from the main thread and that
    `signal.signal` returns the previous handler. Python now installs a
    temporary handler, attempts restoration and scratch deletion after SIGTERM
    during a switched-default wait, and restores the previous handler. A
    subprocess fixture sends SIGTERM after a fake GitHub CLI switch against a
    disposable bare remote; a separate test rejects non-main-thread use before
    the scratch push. SIGTERM during scratch creation may leave an orphan ref,
    and real GitHub/default-branch races remain unverified.


### Pruning during cleanup

[Fetch pruning](https://git-scm.com/docs/git-fetch) follows mapped
destinations. With a tag refspec in a disposable repository,
[remote prune in dry-run mode](https://git-scm.com/docs/git-remote)
listed a local recovery tag and a stale tracking ref. Actual pruning
removed both. Keep preview and scope checks in the [cleanup procedure](MAINTENANCE.md#post-merge-cleanup).
Recheck on refspec, pruning or delivery policy changes.

### Agent instructions and message prevention

Checked 2026-12-30. [Codex](https://learn.chatgpt.com/docs/agent-configuration/agents-md)
and [OpenCode](https://opencode.ai/docs/rules/) document user and project
instructions. The maintainer reported that new unwanted credit stopped
after adding the same attribution guidance to both. The two user files
contained identical attribution sections. This was an observation without
a control. It does not show which clients read the rules at commit time
or separate their effect from hooks, workflow changes and CI.

[Co-author credit](https://docs.github.com/en/pull-requests/committing-changes-to-your-project/creating-and-editing-commits/creating-a-commit-with-multiple-authors)
and [signature verification](https://docs.github.com/en/authentication/managing-commit-signature-verification/about-commit-signature-verification)
answer different questions. The [Git hook](https://git-scm.com/docs/githooks)
can reject a proposed message. In a disposable POSIX checkout with an
ephemeral SSH key, [the integration test](tests/test_integration.py)
`test_message_hook_keeps_human_credit_and_ssh_signing` rejected a branding
line and an agent trailer without advancing HEAD. It accepted a human
trailer and preserved the exact message and an SSH signature header.
No hosting provider or signature trust decision was involved.

Keep personal defaults with the user, shared policy with the repository
and matching in the existing checker. Recheck if the instruction chain,
message generation, hook path or CI scope changes. A sidebar discrepancy
alone cannot diagnose whether new credit was generated.

### Which refs did the agent actually check?

Checked 2026-12-30. [Git revision traversal](https://git-scm.com/docs/git-rev-list)
explains why an object can resolve without appearing in a scan of all
local refs. The [integration test](tests/test_integration.py) named
`test_pull_head_changes_scan_scope_but_object_lookup_does_not` kept a
flagged commit available by ID. With a clean default branch, both JSON
commands found it only while a pull head pointed to it. Removing that
fixture ref left the object available. This local test does not model
GitHub's display logic. Repeat if scan traversal or CLI output changes.

The [agent instructions](AGENTS.md#evidence-and-ci) route recurring
attribution reports to the existing procedure. [OpenAI's repository
guidance](https://learn.chatgpt.com/docs/agent-configuration/agents-md)
explains how Codex loads project instructions. Use the same safeguards
even when an optional skill is unavailable.

### GitHub contributor sidebar and reachable attribution

The 2026-12-15 review found two different explanations for a sidebar
discrepancy. [Discussion 202538](https://github.com/orgs/community/discussions/202538)
shows that a pull request head can retain attribution outside the default
branch. In [discussion 205858](https://github.com/orgs/community/discussions/205858)
GitHub staff refreshed contributor data. Related reports include
[201982](https://github.com/orgs/community/discussions/201982),
[205779](https://github.com/orgs/community/discussions/205779),
[204093](https://github.com/orgs/community/discussions/204093),
[202540](https://github.com/orgs/community/discussions/202540) and
[198886](https://github.com/orgs/community/discussions/198886).
These reports cannot identify the cause in a different repository.

Rechecked 2026-12-30. [GitHub's contributor guidance](https://docs.github.com/en/repositories/viewing-activity-and-data-for-your-repository/viewing-a-projects-contributors)
allows about 24 hours after a history change before escalating through
available support channels. This is an estimate. [REST contributors](https://docs.github.com/en/rest/repos/repos#list-repository-contributors)
can lag and [statistics](https://docs.github.com/en/rest/metrics/statistics#best-practices-for-caching)
are cached by default-branch tip. Neither endpoint establishes what the
homepage currently renders. A default-branch switch changes repository
state and has no documented refresh guarantee.

The [Doom comparison](reports/doom-config-sanitizer-check.md#contributor-display-follow-up-2026-12-30)
covered all 201 commits including four pull heads. Only direct lookups of
the two superseded IDs returned the old co-author. The recovery commit
did not reintroduce the credit. Use the [sidebar checks](MAINTENANCE.md#when-the-contributors-sidebar-disagrees)
before considering remediation. No matcher change follows from a display
discrepancy alone.

### Verification method lesson (Go-migration experiment, 2026-12-18/19)

- **Observation:** The Go migration attempt did not justify a Go rewrite, but it surfaced real safety/contract gaps (recovery-marker handling, CAS/uncertainty boundaries, ref-drift windows, interruption handling) and produced a clear keep-Python decision.
- **Why it worked:** small evidence-based slices; disposable-repo fixtures; differential checks against a known-good oracle (Python/filter-repo or Git behavior) for equivalent cases; and failure injection at mutation boundaries (before/after marker writes, object transfer, ref transaction, concurrent drift).
- **Cost/limit:** using a parallel reimplementation as the forcing function was intense and took days; it created maintenance noise.
- **Reusable rule:** for high-risk rewrite/publish paths, prefer the same verification pattern directly against the canonical implementation (one boundary per slice, disposable fixture, oracle/differential check, failure injection, recorded contract/gap) instead of building a parallel port.

## 3. Documentation-maintenance literature (2026)

| Source | Finding adopted | Decision |
| --- | --- | --- |
| sourcegraph.com/blog/documentation-as-code | docs-as-code = git + markdown + review + CI; the code-changer is the best doc-updater; agents read docs as input | one-change-one-commit rule; CI-checkable claims |
| lycheeverse/lychee | fast Rust link checker; schedule-friendly; anchor fragment support | rejected as binary dep — stdlib `verify-urls.py` suffices |
| cosmocoder/doc-freshness-checker | validate doc references (paths, URLs, versions, symbols) in CI | Layer-1 contract; semantic layers rejected as overkill |
| datadef.io docs-checks-in-ci | 4 checks: links (on a **schedule**), prose (Vale), freshness (`last_reviewed` window), diff-coverage warn-not-fail | schedule-based verify-urls; `last_reviewed` gate shipped 2026-10-09 (v0.2; 90-day window in validate-docs); warn-not-fail diff rule shipped 2026-10-09 (scripts/check-doc-coverage.py, warn-only) |
| Arthur920/Staleguard | deterministic Layer-1 drift checks; agent guardrail: run check after edits | our validate-docs.py + AGENTS.md gate mirror this |
| andimrob/docrot | `last_reviewed` frontmatter + interval / until_date / **code_changes** strategies | the 90-day freshness gate is implemented; documentation coverage remains advisory |
| codocia (docs.rs) | docs drift checker FOR agents: `covers` patterns + snapshot hashes; "docs are source of truth" | patterns/checker idea adopted conceptually; tool itself overkill now |
| GitLab technical-writing/markdown-link-check | lychee-powered CI component, `--offline --include-fragments` | corroborates schedule-based link checking |
| CodeSigils skill-catalogue / Addy Osmani agent-skills / GitHub Docs | no catalogue entry yet covered Markdown fragments; the local `agent-skills` validator checks GitHub-style heading slugs and duplicate suffixes; GitHub documents the same lowercasing, punctuation removal, spacing, and duplicate-heading rules | extend the stdlib docs validator with GitHub-compatible fragment checks and regression tests; retain no additional dependency |
| GitHub section-link rules / github-slugger / CommonMark fences (follow-up 2026-11-01) | GitHub slugs rendered heading text: link markup contributes its visible text, HTML tags disappear, entities are decoded, and both backtick and tilde fences hide heading-like lines | render reference-style links and entities before slugging; skip both fence styles; keep the stdlib implementation and add regression tests |
| Diátaxis how-to and reference guides | how-to guides are action-oriented procedures for real work; reference is information-oriented and should describe rather than instruct | file the canonical validation gate under **Do**, not **Look up**; keep the index a navigation layer over existing docs |

Key quote governing the whole strategy (datadef.io): *"CI detects proxies for outdatedness
rather than outdatedness itself."*

## 4. CodeSigils org conventions (evidence-based)

Comparable repositories use different documentation and validation stacks. Their
implementation details are historical comparison evidence, not a shared baseline for this
repository; verify each repository's current controls locally before relying on them.

Workflow linting (2026-11-22): CI downloads actionlint v1.7.12 from its
upstream release and verifies the published Linux AMD64 SHA-256 before running
it. This adds static validation for workflow-specific syntax, expressions,
action inputs, shell snippets, and script-injection patterns that the existing
workflow-to-script map and hook shellcheck do not cover. The binary version and
checksum are intentionally explicit because third-party Actions dependencies
are SHA-pinned elsewhere in this repository. Sources: actionlint's
[checks documentation](https://github.com/rhysd/actionlint/blob/main/docs/checks.md),
[usage documentation](https://github.com/rhysd/actionlint/blob/main/docs/usage.md),
and [v1.7.12 release](https://github.com/rhysd/actionlint/releases/tag/v1.7.12).

Dependency-update practice (2026-10-09): four of five inspected repos carry
a GitHub-native `.github/dependabot.yml` (repo-health-scan,
python-project-workflow-skill, repo-architecture-skill, awesome-agent-trust);
py-review-skill instead relies on a scheduled dependency-freshness workflow,
and repo-health-scan adds a cron-driven dependency-backlog script that
comments on stale dependency PRs. repo-architecture-skill's config
implements its research note (docs/research/automation-bots-and-workflows.md):
disjoint update-type groups (actions-maintenance minor+patch,
uv-maintenance patch, ruff-minor-review and ty-minor-review minors isolated
because zero-major toolchain minors break the locked contract), a two-PR cap
per ecosystem, group labels, no exclude-patterns (excluded deps resurface as
ungrouped PRs and double review load), no auto-merge. Hook practice varies:
python-project-workflow-skill's pre-commit is the richest (hook-integrity
self-check first, then a conditional uv guard that skips lint when uv is
absent); awesome-agent-trust has no hooks at all.

## 5. Design decisions

1. **One detector.** The Python modes, repository policy and generated
   callback share a line pattern. Check and preview use raw object messages.
2. **Review before removal.** The original substring match caught ordinary
   prose and a human surname-bearing credit. Anchor recognized lines and
   require explicit per-line approval for ambiguous matches. See
   [matching and review](README.md#matching-and-review).
3. **Message and identity preservation.** Keep unmatched message bytes and
   compare author and committer headers. For matched messages, remove
   reviewed lines and trim trailing blanks. A mismatch prevents publication.
4. **Batch scanning.** Read objects from one captured revision list via Git's
   batch reader. The policy checker retains findings rather than entire
   histories and does not start a new process per commit.
5. **Explicit publication.** The audit reproduced a clean local result
   alongside a remote branch retaining the credit. Refuse a push when only
   other branches match. Report local changes outside the one push target.
   GitHub lookups require explicit opt-in after a GitHub push. A cache nudge
   requires separate opt-in and verification of the published tip.
6. **filter-repo is a dev tool, not a runtime dep.** The package is stdlib-only; the CLI
   errors with an install hint when `git-filter-repo` is missing
   (`uv tool install git-filter-repo`).
7. **The docs contract.** `scripts/validate-docs.py` (logic rewritten from py-review-skill's
   `validate-readme.py` pattern, CC-BY-4.0 terms of that repo): README and CONTRIBUTING must
   list the 4 canonical commands verbatim; ci.yml must run them verbatim (a plain substring
   check — that is why ci.yml never uses `--no-sync`); the hook runs its defined fast suite;
   required docs exist; internal links and GitHub-style heading fragments resolve.

8. **Dependency updates stay GitHub-native and group-gated** — Dependabot
   (`.github/dependabot.yml`) proposes weekly grouped updates: action pins
   under `actions-maintenance` (minor+patch), uv patches under
   `uv-maintenance`, ruff/ty minor releases isolated for separate review
   (`ruff-minor-review`, `ty-minor-review`); no
   exclude-patterns, no auto-merge; the protect-master ruleset and the
   canonical 4-command gate govern every Dependabot PR. Rationale: the org
   research note automation-bots-and-workflows.md (repo-architecture-skill)
   plus the empirical GITHUB_TOKEN/permissions model recorded in §2.
9. **PR freshness and merge automation need separate controls** — Dependabot
   stops rebasing an unmerged PR after 30 days, so a passing PR can silently
   become stale. The optimal fit here is a separate daily, read-only
   `pr-hygiene.yml` workflow, offset from the hour and manually dispatchable:
   it queries only open PR metadata, writes a job summary, and fails at seven
   days for Dependabot PRs and 14 days for unreviewed, stale, or stacked PRs.
   A dedicated job bounds detection to about one day after the threshold
   without running the full validation matrix daily. It needs only `contents: read` and
   `pull-requests: read`; comments, labels, closure, approval, and merge are
   deliberately out of scope. Each finding must be explicitly merged,
   rebased, or closed. Keep autonomous auto-merge disabled:
   Dependabot-triggered workflows receive a read-only token by default, and a
   write-capable GitHub App or PAT would be a separate security decision.
   Reconsider GitHub native auto-merge only after the branch ruleset is
   established, a maintainer explicitly opts in to a patch-only PR, and a
   documented recurring failure shows the benefit outweighs the added
   authority. Minor, major, security-sensitive, and non-Dependabot PRs remain
   manual review work.

10. **Agent Git hygiene is an execution gate, not a reminder** — before a
    write, the agent records the branch, upstream, and worktree state. Before
    staging, it separates unrelated changes; before a push or a user-requested
    merge, it refreshes the remote state and inspects the PR's review,
    mergeability, and required-check status. This catches stale bases and
    accidental mixed commits before they become a remote recovery problem.

11. **CI wiring remains YAML-first, with a checked navigation layer** — a
    local Graphify probe on 2026-11-07 confirmed that its YAML extraction sees
    workflow structure but does not create edges from scalar `run:` shell text
    to repository scripts. The repository therefore keeps workflow behavior in
    YAML and adds `docs/reference/ci-workflow-map.md`: a concise map of each
    workflow-to-script pair. `scripts/validate-docs.py` mechanically compares
    the map with every checked-in workflow's `scripts/*.py` references, so the
    navigational aid cannot silently become stale. This is deliberately not a
    reason to move workflow orchestration into scripts: triggers, permissions,
    matrices, conditions, cache, artifacts, and shell control flow remain
    clearer and reviewable in workflow YAML. Sources checked 2026-11-07:
    Graphify's YAML extractor at
    <https://github.com/Graphify-Labs/graphify/blob/16218bfc80d4ca2799734d045039f7ed1a5fa9fb/graphify/extractors/yaml_config.py>
    and its documented configuration surface at
    <https://github.com/Graphify-Labs/graphify/blob/16218bfc80d4ca2799734d045039f7ed1a5fa9fb/graphify/rcfile.py>.

12. **Local comparator evidence (2026-10-09)** — three recent repositories
    document the same recurring class of failure. `repo-health-scan` found two
    mergeable Dependabot PRs left for 12 days and now runs a seven-day
    dependency-backlog detector that comments once and fails its scheduled
    run, while retaining disabled auto-merge. `python-project-workflow` treats
    PRs without a review after three days, PRs untouched for 14 days, stacked
    PRs, and stale branches as hygiene errors. `zensical-skill` requires a
    stale-state preflight and a roadmap after-action gate. Decision: adopt the
    common read-only preflight and a dedicated daily scheduled report first;
    defer comments, write permissions, and auto-merge until a later policy
    review proves they are necessary.

12. **Commit-message policy needs a server-visible check** — a local
    `commit-msg` hook is valuable fast feedback but can be skipped, so it
    cannot be the sole control. `scripts/check-commit-messages.py` now uses
    the runtime's canonical attribution matcher for both the local hook and
    CI. CI validates commits introduced by the exact push/PR range, requires
    non-empty `what:` and `why:` paragraphs for implementation and workflow
    prefixes, and permits Dependabot's generated format to omit those labels
    without exempting it from the attribution rule. This detects bypasses
    before a PR merge. It cannot prevent an authorized direct push; moving to
    PR-only rules remains the separate maintainer-governance choice recorded
    in ROADMAP.md.

13. **Freshness checks and merge checks operate at different times** — a daily
    hygiene report identifies neglected PRs, but it cannot establish that a PR
    is still mergeable when a maintainer acts. The companion
    `check-pr-readiness.py` checks one PR's live default-base target, draft
    state, merge-state status, status-check rollup, and optional approved
    review immediately before a requested merge. It is exposed as a manual,
    read-only workflow so agents can perform the chore consistently without
    receiving permission to merge. This preserves the evidence-before-action
    workflow while branch protection remains a maintainer policy decision.

14. **Attribution scans must cover all fetched refs** — adopt all-ref scope
    for `check`, `preview`, and residual verification. In the 2026-10-11
    `python-project-workflow-skill` observation, the checked-out `main`
    ancestry held 138 commits while the clone held 241 commits across fetched
    refs; the prior `git log` calls examined only the former. Git's official
    documentation defines `git log` as walking commits reachable from supplied
    commits and defines `--all` as supplying every ref plus `HEAD`.
    <https://git-scm.com/docs/git-log#Documentation/git-log.txt---all>
    All-ref scope therefore fulfills the existing “every commit” promise and
    prevents a clean result from overlooking a trailer found only on a remote,
    local, or tag ref. The implementation adds `--all` to the shared log
    calls, tests a trailer reachable only from a second ref, and documents
    that scope precisely; all three actions landed 2026-10-11. This read-only
    inspection does not expand rewrite or publishing authority: both remain
    controlled by the explicit branch and push plan. Evidence and the exact
    alternatives are in
    `reports/python-project-workflow-skill-sanitizer-check.md`.

15. **Evidence outranks speculation** — recommendations must follow primary
    official documentation and recorded empirical observations. When those
    sources conflict with an inference, preference, or unverified assumption,
    state the uncertainty and retain the evidence-backed conclusion. This
    keeps agent and maintainer decisions reviewable and makes the provenance
    of a recommendation discoverable in the research record.

16. **Structured read-only output is evidence, not a report writer** — `check`
    and `preview` offer `--format json` for agents and automation. Both retain
    their text-mode exit codes and all-ref scope; their versioned payloads are
    a stable raw-evidence interface. The CLI does not write report files:
    reports require a maintainer or agent to add context, a recommendation, and
    a research link. Limiting the initial structured interface to read-only
    commands avoids conflating evidence capture with rewrite or publish
    authority.

17. **Structured payload keys name the value's shape** — the `check` payload
    exposes the scanned total as `scanned_commit_count` (an integer) beside
    `offending_commits` (a list), and `preview` exposes `matching_commits` (a
    list). Naming a count apart from a commit list keeps the read-only evidence
    unambiguous for agents. The key predates release (`v0.1.0` shipped before
    `--format json`), so it was renamed without a `schema_version` bump; the
    version stays `1` until the feature ships.

18. **External-verification reports record the scanned scope** — a dated report
    from the read-only procedure must state the scanned ref scope and the
    scanned commit count, adding the checked-ref count only when it differs.
    This replaced an earlier "both counts" rule that fit only the observation
    which prompted the all-ref change; mandating a count pair for every
    repository would record numbers the evidence does not need.

19. **A downstream consumer runs `check` as one isolated step** — the ephemeral
    `uvx --from git+<repository-url>@<version|sha> ai-repo-sanitize check`
    form installs nothing persistently and needs no git-filter-repo, so the
    bare exit code (0 clean / 1 found) gates the downstream job directly. A
    standalone step, not a custom composite action, preserves the read-only
    boundary: a consumer who only asked for `check` receives no rewrite
    capability alongside it. Recorded 2026-10-11;
    `.github/workflows/downstream-check.yml` exercises the shape on every push
    against disposable clean and attributed repositories.

20. **Source-pinned `uvx` is the distribution policy** — this is a focused
    maintainer tool, so the verified `uvx --from git+<repository-url>@<version|sha>`
    route remains the supported way to consume it. It provides a reproducible
    GitHub release tag or commit SHA without taking on a PyPI package's broader
    support and compatibility commitment. Reconsider a registry release only
    if recorded downstream use shows source-pinned consumption is materially
    insufficient. Decided 2026-10-12; this is an owner-maintenance policy,
    informed by the existing verified `uvx` workflow and uv tools guide.

21. **External-link checks ignore non-documentation examples** — inline code
    spans (with any backtick delimiter), backtick- or tilde-fenced blocks, and hidden Markdown
    paths may contain illustrative URL-shaped placeholders or generated data,
    not navigable references. `verify-urls.py` excludes them before extraction
    and treats a malformed URL as an ordinary unreachable finding rather than
    crashing the scheduled audit. Regression tests cover both cases. The fence
    and code-span rules follow the CommonMark specification (a fenced code block
    may use backticks or tildes; the closing fence is the same character and at
    least as long as the opener; a code span is closed by a backtick run of equal
    length). Excluding hidden (dot-prefixed) paths is a repository scoping
    decision, not a spec rule. Sources:
    <https://spec.commonmark.org/0.31.2/#fenced-code-blocks> and
    <https://spec.commonmark.org/0.31.2/#code-spans>. Decided 2026-10-12.

22. **External-link audit is isolated from push validation** — GitHub scheduled
    workflows run against the default branch, while `concurrency.cancel-in-progress:
    true` cancels currently running or queued jobs in the same concurrency group.
    `url-audit.yml` therefore owns the weekly/manual URL check with a non-canceling
    group; `ci.yml` remains the fast push/PR validation gate. The hygiene query
    requests up to 1,000 open PRs and fails at that cap instead of silently
    certifying a partial audit. Sources: the `schedule` trigger (runs on the
    default branch), <https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule>;
    the `concurrency`/`cancel-in-progress` reference, <https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#concurrency>;
    and `gh pr list` (its fetch limit), <https://cli.github.com/manual/gh_pr_list>.
    Decided 2026-10-12.

23. **Configuration audit (Python + CI): findings and follow-ups** — a
    correctness/efficiency/duplication/coverage audit of the Python sources,
    scripts, and workflows on 2026-10-12 produced the following findings. None
    is fixed by this entry; each is recorded here as the evidence base for a
    later change.

    Correctness:

    - `cli.py` prints the contributors snapshot with
      `"contributors snapshot: " + ", ".join(logins[:10]) or "… (empty)"`; `+`
      binds tighter than `or`, so the left operand is always a non-empty
      string and the `(empty)` fallback is unreachable. An empty snapshot
      prints a bare label instead of the intended message.
    - `git_utils.full_messages` is dead code (referenced only by `__all__` and
      its own definition) and `git_utils.branch_exists` has no references at
      all.
    - The `ci.yml` header comment states GitHub Actions "does not support YAML
      anchors/aliases". GitHub's own docs (2025-09-18) now describe *basic*
      anchor/alias support (merge keys `<<:` still excluded), which conflicts
      with this repository's direct observation (anchors rejected on
      2026-10-09, run 37915474228, "workflow file issue" and zero jobs). Per
      the evidence-priority rule the per-job pinning stance stands, but the
      comment is now only partially accurate and the feature is worth
      re-verifying before any attempt to de-duplicate pins.
    - `ty` gates every push while still Beta (0.0.x, latest 0.0.86, unstable
      diagnostics). The lockfile pins it; keep the version at or above 0.0.84
      (which fixed GHSA-vxvm-j4xq-q7m4) and gate upgrades through PRs.

    Efficiency and duplication:

    - Action pins repeat per job: `actions/checkout` in five workflow files,
      `actions/setup-python` in five, `astral-sh/setup-uv` in three. Anchors
      would centralize them but are empirically unreliable here (above).
    - The canonical gate runs twice on a release: `ci.yml` triggers on the
      `v*.*.*` tag *and* `release.yml`'s `verify-release` re-runs the gate.
    - `shellcheck` runs in `ci.yml` and `release.yml` but not in
      `.githooks/pre-commit`, so a shellcheck failure is invisible to the local
      gate and only surfaces in CI.
    - `downstream-check.yml` exercises a network `uvx --from git+…@sha` install
      on every push and pull request, adding cost and flakiness surface.

    Coverage: the repository configures no coverage tooling (no `pytest-cov`,
    no `[tool.coverage]` section). A measured run
    (`coverage run --source=ai_repo_sanitize,scripts`) reports 67% total (937
    statements, 313 missed). The largest untested surfaces are `cli.py` 64%
    (the whole `rewrite` CLI branch and the text output paths), `pipeline.py`
    79% (the safety-gate error paths), `platform.py` 69% (contributors API,
    token headers, `toggle_default_branch`), and the scripts at 35–73%. Since
    the runtime is stdlib-only, coverage measures the test thoroughness of this
    project's own logic. It is recorded here as a prioritization signal, not as
    a target: consistent with `ROADMAP.md` ("Behavior-completeness contract"),
    a blanket line-coverage percentage is deliberately not adopted because a
    percentage cannot prove the backup, unchanged-tree, residual-scan, or
    explicit-push guarantees. The untested surfaces above identify where that
    contract should focus.

    Sources: GitHub Actions secure use (pinning third-party actions to a
    full-length SHA), <https://docs.github.com/en/actions/reference/security/secure-use#using-third-party-actions>;
    OpenSSF Scorecard `Pinned-Dependencies`, <https://github.com/ossf/scorecard/blob/main/docs/checks.md#pinned-dependencies>;
    workflow concurrency, <https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency>;
    reusable workflows, <https://docs.github.com/en/actions/how-tos/reuse-automations/reuse-workflows>;
    Actions YAML-anchor changelog, <https://github.blog/changelog/2025-09-18-actions-yaml-anchors-and-non-public-workflow-templates/>;
    checkout credential handling changelog, <https://github.blog/changelog/2026-06-18-safer-pull_request_target-defaults-for-github-actions-checkout/>;
    Actions billing (matrix = one billed job per combination),
    <https://docs.github.com/en/billing/concepts/product-billing/github-actions>;
    preventing pwn requests (`persist-credentials: false`), <https://securitylab.github.com/resources/github-actions-preventing-pwn-requests/>;
    coverage.py configuration, <https://coverage.readthedocs.io/en/latest/config.html>;
    pytest-cov, <https://pytest-cov.readthedocs.io/en/latest/>;
    GitHub code coverage, <https://docs.github.com/en/code-security/how-tos/maintain-quality-code/set-up-code-coverage>;
    ruff configuration, <https://docs.astral.sh/ruff/configuration/>;
    ruff rule selection, <https://docs.astral.sh/ruff/linter/#rule-selection>;
    ty installation, <https://docs.astral.sh/ty/installation/>;
    ty type checking, <https://docs.astral.sh/ty/type-checking/>;
    ty version policy (Beta), <https://github.com/astral-sh/ty#version-policy>;
    ty beta announcement, <https://astral.sh/blog/ty>. Audited 2026-10-12.

24. **Configuration audit dispositions (2026-10-12)** - the follow-up to item
    23, recording what changed and what was deliberately retained. Fixed:
    (a) the `contributors snapshot` line in `cli.py` no longer relies on `+`
    binding tighter than `or` (the `(empty)` branch was dead), so an empty
    snapshot now prints the `(empty)` marker with a regression test;
    (b) the unreferenced `git_utils.full_messages` and `git_utils.branch_exists`
    helpers were removed;
    (c) the `ci.yml` header and `MAINTENANCE.md` no longer assert that GitHub
    Actions does not support YAML anchors at all - they state that anchors are
    documented but empirically unreliable here (item 23c, RESEARCH.md §2);
    (g) `.githooks/pre-commit` now shellchecks the hooks when `shellcheck` is on
    `PATH`, guarded so the hook still adds no hard tool dependency (SECURITY.md
    limits the required binaries to `git` and `gh`). Retained after review:
    (d) `ty` stays the gate while pre-1.0 because the lockfile pins the exact
    build and the floor is above the GHSA-vxvm-j4xq-q7m4 fix;
    (e) action pins stay repeated per job (anchors are empirically unreliable
    here, see §2);
    (f) the canonical gate intentionally runs twice on a release - `ci.yml` on
    the tag and `release.yml` independently before it gets write permission
    (see §2);
    (h) `downstream-check.yml` intentionally exercises the published `uvx`
    entrypoint on every push and PR;
    (i) no coverage tooling is added - the 67% figure is a prioritization
    signal only, and `ROADMAP.md`'s behavior-completeness contract deliberately
    rejects a blanket line-coverage target.

25. **Source archive contents (2026-12-29).** At `5dc446b`, Git reported a clean
    checkout while the locally built source archive included 68 generated
    Graphify files (3,649,939 bytes) ignored via Git's local exclude file.
    A fresh clone and the downloaded v0.2.0 source archive contained only
    tracked files plus `PKG-INFO`. Exclude the generated directory in the
    build configuration and compare published paths and bytes with the
    checkout using [the release checker](scripts/check-release.py).
    The installed-wheel drill uses disposable file-only remotes and checks
    recovery after a lost response. It never switches a live GitHub default.

### Unfinished merges and stashes

On 2026-12-29, v0.3.0 (`1e86828`) was tested with Git
`2.53.0.697.g625c4fb2daa` and git-filter-repo `a40bce548d2c`. Each trial
used a new temporary repository with a matching credit in an ancestor, a
tracked file and an empty porcelain status. Global and system Git settings
were isolated. Only file transport was enabled. The CLI used a mirror of
a local bare remote without `--push`. The Python helper ran separately
on equivalent fixtures. Neither test used an existing project as input.

- **Pending merge.** Add an empty commit on a side branch, return to the
  original branch and start a no-fast-forward merge with `--no-commit`.
  Both entry points returned success and changed refs. `MERGE_HEAD` and
  `MERGE_MSG` disappeared. The checked-out tree stayed identical, but the
  pending merge was gone.
- **Stash stack.** Stash two different edits of the tracked file, older
  first. Both entry points returned success. The list changed from
  `new, old` to `new, new, old`, confirmed by reading each entry's file.
  Both edits remained locally accessible. The CLI mirror contained the
  original newest stash object and lacked the older one. A mirror of the
  current stash ref cannot be relied on to restore the full stack.
- **Control.** With no merge or stash, both entry points rewrote the
  matching history and retained the checked-out tree. The local bare
  remote's branch tip stayed unchanged in all three CLI trials.

Git documents that [status](https://git-scm.com/docs/git-status) describes
path differences, [merge](https://git-scm.com/docs/git-merge) can stop
before creating the commit, and [older stashes](https://git-scm.com/docs/git-stash)
reside in the stash reflog. These references explain why the trial inspected
operation state and individual stash entries in addition to the file tree.
The observed effects above are specific to the tested versions.

**Regression check, 2026-12-30.** With the same Git and filter versions,
[seven integration cases](tests/test_integration.py) ran against the
archived v0.3.0 source and the working fix. The released CLI rewrote and
pushed to the disposable bare remote when asked to publish in both initial
cases. The helper also proceeded, including with a packed stash ref. A
merge started after backup changed no refs and slipped through the final
check. A late stash already triggered the generic ref-change check in
v0.3.0. That case failed only the new requirement for a stash-specific
refusal. The clean control passed on both versions.

All seven cases passed with the [shared preflight](src/ai_repo_sanitize/safety.py).
Initial refusals created no mirror or state marker. Late checks preserved
the work introduced after backup. Snapshots compared merge metadata,
ordered stash IDs and edits, index bytes, tracked contents, local refs
and remote tips. Read-only scans still reported the seeded credit. The
[wheel gate](scripts/check-release.py) repeats both initial CLI refusals
and the clean control. No published history changed. These checks do not
lock out concurrent writers. The [roadmap](ROADMAP.md#next-audit-and-release-checks)
tracks the release decision.

### Paused operations and hidden work

On 2026-12-30, the [integration tests](tests/test_integration.py) compared
archived v0.3.0 source with the working changes using Git
`2.53.0.697.g625c4fb2daa` and git-filter-repo `a40bce548d2c`. Each case
used an isolated temporary history, file-only transport and a bare remote.
The CLI requested a push to expose the actual publication boundary.

- An empty cherry-pick, a conflicted revert resolved to the current file
  and a [bisect without checkout](https://git-scm.com/docs/git-bisect)
  all had empty porcelain output. v0.3.0 rewrote and published in each
  case. An interactive rebase paused by a failing command already stopped
  at detached HEAD. The new check names the operation.
- [Git's special refs](https://git-scm.com/docs/git-rev-parse) include
  `CHERRY_PICK_HEAD` and `REVERT_HEAD`. A reftable trial kept the former
  without a loose file. Check with Git when these files are absent.
  File and reftable cherry-picks both reproduced the original failure.
- An ignored draft and a modified submodule with `ignore=dirty` each
  allowed publication. This establishes missed work, not loss of those
  files. [Git status](https://git-scm.com/docs/git-status) supports
  `--ignored` and `--ignore-submodules=none`. Both are now explicit.
  This check covers the superproject's status, not every nested repository.
- With `ignore=all` in local configuration or
  [`.gitmodules`](https://git-scm.com/docs/gitmodules), even a clean
  submodule failed tree verification after local refs changed. The remote
  stayed intact. On the local configuration fixture, `git fast-export --all`
  omitted the mode-160000 entry. Adding `--ignore-submodules=none` to that
  diagnostic restored it. The preflight conservatively refuses either
  source of `ignore=all`, including an overridden entry. A normal clean
  submodule retained its exact gitlink after rewriting.

Both entry points now refuse the unsafe fixtures before backup or filtering.
Tests compare operation files, local refs, index bytes, tracked contents,
hidden edits and remote tips. The read-only scan and preview still work.

### Interrupted recovery and shared history

On 2026-12-30 the same [disposable suite](tests/test_integration.py) and
tool versions exercised three additional boundaries. These checks also
passed against archived v0.3.0.

- **Interrupted filtering.** Pause after the real fast-import updates
  local refs, while filter-repo is waiting. Terminate the isolated CLI
  process group with SIGKILL. In a separate trial, make the next marker
  write fail after filtering. Both left changed local history, an unchanged
  remote and a `backup-ready` marker. Fetching the saved local branches
  and annotated tag into an empty bare repository reproduced every original
  ID. Both the mirror and restored object store passed `git fsck --full
  --no-reflogs`. No push was retried. These trials do not simulate disk
  loss or prove durability after a power failure.
- **Signed shared history.** A five-commit fixture used an ephemeral SSH
  key, a signed merge and tag, two remote branches and one local-only
  branch. Refusal without consent left all tips intact. With explicit
  fixture-only consent the expected raw commits matched, including parent
  order, trees, author and committer timestamps, and message bytes. The
  local signatures were removed. Only the leased remote branch changed.
  A fresh clone retained the original signed tag and still reported the
  credit on other refs.

See the [recovery procedure](MAINTENANCE.md#logging-and-state) and
[installed-wheel checks](scripts/check-release.py).

### Inherited Git paths

On 2026-12-30 a review of the unguarded environment on the v0.3.0 base
with Git `2.53.0.697.g625c4fb2daa` and git-filter-repo `a40bce548d2c`
used two throwaway clones with the same initial tip and file-only
transport. Each trial set one variable for the invocation.

- With `GIT_DIR` targeting the other clone, `rewrite_messages()` changed
  that clone's tip and left the requested one untouched. Pointing at a
  separate clean repository made `check` and `preview` miss a seeded credit.
- An alternate `GIT_INDEX_FILE` containing the original index hid a staged
  draft when the worktree matched HEAD. The helper rewrote the branch.
- With `GIT_OBJECT_DIRECTORY` pointing into the other clone, the requested
  branch moved but `git fsck --full` failed after the override was removed.

The [shared checks](src/ai_repo_sanitize/safety.py) refuse repository
redirection before Git discovery. Both rewrite paths also reject an
alternate index and repeat the repository checks before filtering. The
[regressions](tests/test_integration.py) verify unchanged refs and index,
object integrity without the overrides, no backup, and the independent
file-only hook. The [release checker](scripts/check-release.py) isolates
its manifest and fixtures from inherited Git paths and removes pytest
selection overrides. This is a guard against accidental redirection, not
a sandbox for untrusted Git configuration or executables.

## 6. Reference URLs

- man page: <https://manpages.debian.org/testing/git-filter-repo/git-filter-repo.1.en.html>
- filter-repo issue #282 (origin removal by design): <https://github.com/newren/git-filter-repo/issues/282>
- filter-repo issue #347 (`--mirror` clone is exempt from origin removal): <https://github.com/newren/git-filter-repo/issues/347>
- git-filter-branch warning: <https://git-scm.com/docs/git-filter-branch>
- git log docs: <https://git-scm.com/docs/git-log>
- git log `--all` scope: <https://git-scm.com/docs/git-log#Documentation/git-log.txt---all>
- git rev-list `--all` definition: <https://git-scm.com/docs/git-rev-list#Documentation/git-rev-list.txt---all>
- GitHub co-authored commits: <https://docs.github.com/en/pull-requests/committing-changes-to-your-project/creating-and-editing-commits/creating-a-commit-with-multiple-authors>
- GitHub repository API (default_branch): <https://docs.github.com/en/rest/repos/repos>
- sourcegraph docs-as-code: <https://sourcegraph.com/blog/documentation-as-code>
- datadef docs-checks-in-ci: <https://datadef.io/guides/en/docs-checks-in-ci>
- lychee: <https://github.com/lycheeverse/lychee>
- doc-freshness-checker: <https://github.com/cosmocoder/doc-freshness-checker>
- Staleguard: <https://github.com/Arthur920/Staleguard>
- docrot: <https://pkg.go.dev/github.com/andimrob/docrot> (GitHub source 404s since 2026-10; the pkg.go.dev snapshot of v0.1.1 is the durable reference)
- codocia: <https://docs.rs/codocia>
- GitLab markdown-link-check component: <https://gitlab.com/gitlab-org/technical-writing/markdown-link-check>
- CodeSigils skill-catalogue review: no prior Markdown-fragment finding as of 2026-10-31
- Addy Osmani agent-skills fragment validator: <https://github.com/addyosmani/agent-skills/blob/main/scripts/validate-reference-links.js>
- GitHub Markdown heading-link rules: <https://docs.github.com/en/get-started/writing-on-github/getting-started-with-writing-and-formatting-on-github/basic-writing-and-formatting-syntax#section-links>
- github-slugger (rendered-text contract): <https://github.com/Flet/github-slugger>
- Diátaxis how-to guides: <https://diataxis.fr/how-to-guides/>
- Diátaxis reference: <https://diataxis.fr/reference/>
- declaudify: <https://github.com/ParkerrDev/declaudify>
- Historical source `Londopy/git-attribution` returned HTTP 404 in the
  2026-12-28 URL audit and again on 2026-12-29. No current decision relies on it.
- GitHub Actions YAML anchors feature request: <https://github.com/actions/runner/issues/1182>
- action-validator "anchors aren't allowed": <https://github.com/mpalmer/action-validator/issues/7>
- action-validator "YAML references aren't supported": <https://github.com/mpalmer/action-validator/issues/70>
- GitHub docs on anchors/aliases (reusing workflow configurations): <https://docs.github.com/en/actions/reference/workflows-and-actions/reusing-workflow-configurations#yaml-anchors-and-aliases>
- frenck.dev analysis of the partial anchor support (no merge keys, 2025-10): <https://frenck.dev/github-actions-yaml-anchors-aliases-merge-keys/>
- GitHub CLI environment variables (GH_TOKEN): <https://cli.github.com/manual/gh_help_environment>
- GitHub security hardening for GitHub Actions (pin third-party actions by full-length SHA): <https://docs.github.com/en/actions/security-guides/security-hardening-for-github-actions>
- GitHub Actions events that trigger workflows (push): <https://docs.github.com/en/actions/writing-workflows/choosing-when-your-workflow-runs/events-that-trigger-workflows#push>
- GitHub token security (GITHUB_TOKEN): <https://docs.github.com/en/actions/concepts/security/github_token>
- GitHub Actions workflow syntax (permissions): <https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax>
- GitHub Actions events and branch/path filter behavior: <https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows>
- GitHub Actions job dependencies (`needs`): <https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#jobsjob_idneeds>
- GitHub CLI pull-request listing and its fetch limit: <https://cli.github.com/manual/gh_pr_list>
- GitHub Actions scheduled events (runs on the default branch): <https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule>
- GitHub Actions concurrency and `cancel-in-progress`: <https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#concurrency>
- CommonMark spec, fenced code blocks (backtick or tilde fences): <https://spec.commonmark.org/0.31.2/#fenced-code-blocks>
- CommonMark spec, code spans (backtick-run delimiters): <https://spec.commonmark.org/0.31.2/#code-spans>
- Git ancestry checks (`merge-base --is-ancestor`): <https://git-scm.com/docs/git-merge-base>
- GitHub ruleset controls and required checks: <https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets>
- GitHub ruleset bypass modes: <https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/creating-rulesets-for-a-repository>
- GitHub CodeQL default setup: <https://docs.github.com/en/code-security/how-tos/find-and-fix-code-vulnerabilities/configure-code-scanning/configure-code-scanning>
- GitHub CodeQL setup types: <https://docs.github.com/en/code-security/concepts/code-scanning/setup-types>
- GitHub CodeQL default-setup evaluation: <https://docs.github.com/en/code-security/tutorials/customize-code-scanning/evaluate-default-setup>
- GitHub Actions choosing when your workflow runs: <https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run>
- GitHub Dependabot grouped version updates (PR optimization): <https://docs.github.com/en/code-security/tutorials/secure-your-dependencies/optimizing-pr-creation-version-updates>
- Dependabot configuration options reference: <https://docs.github.com/en/code-security/reference/supply-chain-security/dependabot-options-reference>
- Dependabot for GitHub Actions: <https://docs.github.com/en/code-security/reference/supply-chain-security/dependabot-on-actions>
- Managing aging Dependabot pull requests: <https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/manage-your-dependency-security/manage-dependabot-prs>
- Native pull-request auto-merge: <https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/automatically-merging-a-pull-request>
- Dependabot automation and token constraints: <https://docs.github.com/en/code-security/tutorials/secure-your-dependencies/automate-dependabot-with-actions>
- uv tools guide (`uvx` = `uv tool run`; `--from` sources): <https://docs.astral.sh/uv/guides/tools/>
- uv CLI reference (tool commands): <https://docs.astral.sh/uv/reference/cli/>
- astral-sh/setup-uv: <https://github.com/astral-sh/setup-uv>
- GitHub Actions secure use (pin third-party actions by full-length SHA): <https://docs.github.com/en/actions/reference/security/secure-use>
- OpenSSF Scorecard Pinned-Dependencies check: <https://github.com/ossf/scorecard/blob/main/docs/checks.md#pinned-dependencies>
- GitHub Actions control workflow concurrency: <https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/control-workflow-concurrency>
- GitHub Actions reusing workflow configurations (reusable workflows, composite actions): <https://docs.github.com/en/actions/how-tos/reuse-automations/reuse-workflows>
- GitHub Actions YAML anchors/aliases changelog (2025-09-18): <https://github.blog/changelog/2025-09-18-actions-yaml-anchors-and-non-public-workflow-templates/>
- GitHub Actions checkout safer pull_request_target defaults changelog (2026-06-18): <https://github.blog/changelog/2026-06-18-safer-pull_request_target-defaults-for-github-actions-checkout/>
- GitHub Actions billing (per-job matrix cost): <https://docs.github.com/en/billing/concepts/product-billing/github-actions>
- GitHub Security Lab, preventing pwn requests (`persist-credentials: false`): <https://securitylab.github.com/resources/github-actions-preventing-pwn-requests/>
- coverage.py configuration reference: <https://coverage.readthedocs.io/en/latest/config.html>
- pytest-cov: <https://pytest-cov.readthedocs.io/en/latest/>
- GitHub code coverage (upload-code-coverage): <https://docs.github.com/en/code-security/how-tos/maintain-quality-code/set-up-code-coverage>
- python-coverage-comment-action (alternative, no third-party server): <https://github.com/py-cov-action/python-coverage-comment-action>
- Ruff configuration (target-version inference, per-file-ignores): <https://docs.astral.sh/ruff/configuration/>
- Ruff rule selection (recommended rule set): <https://docs.astral.sh/ruff/linter/#rule-selection>
- ty installation: <https://docs.astral.sh/ty/installation/>
- ty type checking: <https://docs.astral.sh/ty/type-checking/>
- ty version policy (Beta): <https://github.com/astral-sh/ty#version-policy>
- ty beta announcement: <https://astral.sh/blog/ty>

## 7. Future research (queued 2026-10-09)

Research-first entries for the queued next steps; each is an inquiry that must
land *before* implementation so the change is informed, not improvised.

- **Real-history fixture testing** — completed 2026-10-11. The observed
  [awesome-agent-trust report](reports/awesome-agent-trust-sanitizer-check.md)
  records the contributor-preservation fixture and its matching regression
  test. The follow-up [repo-health-scan report](reports/repo-health-scan-sanitizer-check.md)
  repeats the read-only check on a second repository. Both scans found zero AI
  attributions. A third [python-project-workflow-skill report](reports/python-project-workflow-skill-sanitizer-check.md)
  records zero findings and the resolved scan-scope defect: `check` now
  follows every available local and fetched ref. These results confirm
  name-pattern behavior, not GitHub identity verification: names alone cannot establish
  whether a candidate is machine credit.
- **Signed history (2026-12-29)** — the [doom-config report](reports/doom-config-sanitizer-check.md)
  records two confirmed matches and the separate disposable rewrite trial.
  [Git signature formats](https://git-scm.com/docs/gitformat-signature)
  distinguish commit headers, embedded merge tags and signed tag payloads.
  Inspect raw objects across the planned refs before filtering. Presence is
  sufficient to require consent, regardless of trust or signature validity.
  The [filter-repo manual](https://github.com/newren/git-filter-repo/blob/main/Documentation/git-filter-repo.txt)
  documents hash substitution and message re-encoding. Disable both, apply the
  cleaner only to commit messages and independently compare expected message
  digests and trees along ordered parent paths. This avoids reliance on
  cumulative commit maps. Clean history skips the backend entirely.
- **Prevention (2026-12-29)** — [Git hooks](https://git-scm.com/docs/githooks)
  document the message-file argument and nonzero rejection status. Offer
  `check --message-file` for downstream hooks. The project hook also checks
  rationale labels. For mixed ranges, applying one bot exemption to a whole
  push or PR could exempt unrelated human commits. Evaluate each commit's
  author for label policy only and always scan attribution. When the old
  push tip is missing, the Doom incident above shows why range checks need
  an attribution scan from the new tip. Skip only the unavailable comparison.
- **Third-party CI integration** — completed 2026-10-11. The downstream shape
  is the one-step `uvx --from git+<repository-url>@<version|sha> ai-repo-sanitize check`
  under setup-uv: a plain step, not a custom action, so a consumer who asked
  only for `check` receives no rewrite capability with it. The bare exit code
  (0 clean / 1 found) is the gate and `--format json` stays available for
  machine-readable evidence. `.github/workflows/downstream-check.yml` exercises
  the shape on every push against disposable clean and attributed
  repositories. Custom composite actions re-enter consideration only when
  recorded downstream use demonstrates that the plain source-pinned step is
  inadequate. References: <https://docs.astral.sh/uv/guides/tools/>,
  <https://github.com/astral-sh/setup-uv>.
