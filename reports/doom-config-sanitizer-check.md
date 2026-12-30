# Signed history in `doom-config`

Observed 2026-12-29 with `ai-repo-sanitize` 0.1.0 at `0996743` and
`git-filter-repo` revision `a40bce548d2c`.

## Read-only verification

A full clone of `CodeSigils/doom-config` at
`ad3c88bdb883d094064d07a963133a9f5d8eb215` had 194 commits on
`master` and 194 across all fetched refs. The former maintenance recipe
used a partial clone. Both read-only commands rejected its promisor remote.
The procedure now requests a full clone.

`check` exited 1. Both JSON reports identified exactly `e40e78b` and
`35fde6d`. Each message contained one Sisyphus branding line and one
co-author trailer. GitHub's per-commit authors confirmed the additional
identity even though the contributors endpoint omitted it. The original
commit signatures were valid.

## Separate local rewrite trial

A disposable copy backed by a local mirror underwent `rewrite` without
publication. All 194 corresponding file trees matched and the residual
scan was clean. The trial still changed 41 commit IDs and stripped all
41 existing commit signatures. Besides the two expected message edits,
`66b05e2` and `15128dc` each gained a final newline. The trial output
was discarded as a publication candidate.

The owner separately approved a narrower repair. Only the two reviewed
message replacements were used. The first 168 commits retained their
IDs. The remaining 26 were re-signed by the original signing identity.
Every tree, author, committer and timestamp matched. GitHub verified
all 26 signatures and listed only the original author for those commits.
A fresh clone at `626fbb4eb3f05261ff00250b08d72a037afcba1a` returned
zero matches from both commands across 194 commits.

## Follow-up verification (2026-12-29)

The first push after the repair exposed a separate CI problem. The old
push base was absent from the fresh checkout, so comparing the two revisions
failed. Doom recovered in `1a3a920f225f732ad8c83a5c09bf460d647e65b7`.
The [validation run](https://github.com/CodeSigils/doom-config/actions/runs/52604229566)
passed. A new full clone at that tip had 195 commits on `master` and 195
across fetched refs. From a clean checkout of the sanitizer at `0996743`,
both JSON commands exited 0 with empty match lists. No further history
repair is recommended.

## Contributor display follow-up (2026-12-30)

The maintainer reported that the removed identity appeared again in the
repository sidebar after disappearing the previous day. The initial page
response contained a placeholder. The rendered widget was unavailable for
independent inspection. Its cause and refresh time remain unknown.

At 10:00 UTC, the remote default `master` and a fresh full clone of
`CodeSigils/doom-config` pointed to
`001f075d34fa2b8412c39b34cd62a2ba84f739ce`. All four advertised pull
request heads were ancestors of that tip. There were no other advertised
branches or tags. After fetching the pull refs, both the default branch
and all fetched refs contained the same 201 commits.

- From the clean sanitizer revision
  `db98c97d7eff649ed9e7f54c3efb0805547f2454`, `check` and `preview`
  both exited 0 in JSON mode. Each scanned 201 commits and found zero
  matches. Preview had zero entries requiring review.
- GitHub GraphQL history matched all 201 local IDs. Every commit had
  exactly one returned author. The repository owner accounted for 200
  commits and Dependabot for one. The REST contributor list including
  anonymous entries reported the same two identities and counts.
- Contributor statistics separately returned those identities with
  counts of 196 and one. Different totals on different surfaces do not
  establish a missing commit. No scan covered inaccessible server records,
  private copies or historical contribution caches.

### Did the recovery commit bring the attribution back?

No. Comparing the preserved original mirror with the repaired tip again
matched all 194 trees, author and committer records, and mapped parents.
Only the two expected messages differed. None of the 26 replaced IDs
was reachable from the current refs. The seven later commits cover the
CI fix, attribution prevention, checker updates and their merges.
[The CI fix](https://github.com/CodeSigils/doom-config/commit/1a3a920f225f732ad8c83a5c09bf460d647e65b7)
has the repaired tip as its only parent and changed only the workflow
and README. GitHub returned the owner as its sole author and committer.

A separate GraphQL lookup by full object ID still returned two authors
on each original commit (`e40e78b`, `35fde6d`) and only the owner on
their replacements (`96c799b`, `2e399d8`, respectively). An old object
can still resolve by ID after it leaves the branch history. This does
not establish which records the widget uses. Preserve the local recovery
copies and reflogs.

**Recommendation.** Keep prevention enabled. No further repair, default
branch switch or sanitizer pattern change is recommended. The push of
`626fbb4` was recorded on 2026-12-29 at 20:09 UTC. This observation was
within [GitHub's approximate refresh window](../RESEARCH.md#github-contributor-sidebar-and-reachable-attribution).
[Recheck the sidebar](../MAINTENANCE.md#when-the-contributors-sidebar-disagrees)
around 2026-12-30 20:10 UTC. If the discrepancy persists, preserve a
timestamped screenshot and ask GitHub Support to investigate.
Recheck reachability first if the tip or published refs change.

## Regression evidence

The local development version was exercised separately on disposable Git
fixtures in `tests/test_integration.py`. A signed side branch and a signed
tag each blocked filtering before backup. Explicit approval allowed a local
rewrite and the test observed signature loss. Clean signed history skipped
filtering and publication. Reparented messages retained missing final LF,
trailing whitespace, CRLF, legacy bytes and embedded commit IDs. An injected
message change after filtering stopped the push to the local bare remote.

The hook and CI tests in `tests/test_check_commit_messages.py` cover human
credit, agent branding, bot authors, and missing-base recovery. A clean
head commit cannot hide a prior attributed commit in the inspected range.

## Recommendation

Keep the existing detection patterns for this incident. Use the local
message check and a full-history CI checkout to prevent recurrence. When a
previous push base is unavailable, scan attribution throughout the new tip's
history. Retain the default refusal on signed history unless the owner
accepts signature loss. Where valid signatures are required, plan a separate
owner-controlled re-signing procedure. The sanitizer does not re-sign.
