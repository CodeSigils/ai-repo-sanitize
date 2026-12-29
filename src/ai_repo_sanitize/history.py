"""Audit raw commit data independently of filter-repo's cumulative commit map."""

from __future__ import annotations

from dataclasses import dataclass, field
from hashlib import sha256
from pathlib import Path

from . import git_utils
from .git_utils import GitError
from .patterns import has_attribution, review_lines, strip_attribution

_SIGNATURES = (
    b"-----BEGIN PGP SIGNATURE-----",
    b"-----BEGIN PGP MESSAGE-----",
    b"-----BEGIN SSH SIGNATURE-----",
    b"-----BEGIN SIGNED MESSAGE-----",
)


@dataclass(frozen=True)
class Commit:
    tree: bytes
    parents: tuple[str, ...]
    message_digest: bytes
    identities: tuple[bytes, ...]


@dataclass
class Snapshot:
    commits: dict[str, Commit] = field(default_factory=dict)
    tips: dict[str, str] = field(default_factory=dict)
    matches: set[str] = field(default_factory=set)
    signed_commits: int = 0
    signed_tags: set[str] = field(default_factory=set)
    review: dict[str, str] = field(default_factory=dict)

    def has_match(self, ref: str) -> bool:
        pending = [self.tips[ref]]
        seen: set[str] = set()
        while pending:
            oid = pending.pop()
            if oid in self.matches:
                return True
            if oid not in seen:
                pending.extend(self.commits[oid].parents)
                seen.add(oid)
        return False

    def require_consent(self, approved: bool, approvals: tuple[str, ...] = ()) -> None:
        if set(approvals) - self.review.keys():
            raise GitError("unknown or stale removal approval; run preview again")
        missing = self.review.keys() - set(approvals)
        if missing:
            key = min(missing)
            raise GitError(
                f"review required at {key} ({self.review[key]}). Inspect preview and use "
                "--approve-removal FULL_SHA:LINE only for each confirmed agent credit"
            )
        if (self.signed_commits or self.signed_tags) and approved is not True:
            raise GitError(
                f"rewrite risks signature loss across all refs: {self.signed_commits} signed "
                f"commit(s), {len(self.signed_tags)} signed tag(s). Review the affected history "
                "and pass --allow-signature-loss only if you accept losing these signatures"
            )

    def verify(self, actual: Snapshot) -> None:
        """Pair by ref and ordered parent path, including merges and shared ancestors."""
        if self.tips.keys() != actual.tips.keys():
            raise GitError("commit-bearing refs changed during rewrite")
        pending = [(tip, actual.tips[ref]) for ref, tip in self.tips.items()]
        seen: dict[str, str] = {}
        while pending:
            old, new = pending.pop()
            if old in seen:
                if seen[old] != new:
                    raise GitError("inconsistent ancestry after rewrite")
                continue
            seen[old] = new
            before, after = self.commits[old], actual.commits[new]
            if before.tree != after.tree or len(before.parents) != len(after.parents):
                raise GitError(f"tree or parent count changed at {old}; refusing publication")
            if before.identities != after.identities:
                raise GitError(f"author or committer changed at {old}; refusing publication")
            if before.message_digest != after.message_digest:
                raise GitError(f"unexpected message change at {old}; refusing publication")
            pending.extend(zip(before.parents, after.parents, strict=True))
        if (
            len(seen) != len(self.commits)
            or len(seen) != len(actual.commits)
            or len(set(seen.values())) != len(seen)
        ):
            raise GitError("reachable commit set changed during rewrite")


def capture(work: Path, refs: dict[str, tuple[str, str]], *, clean: bool) -> Snapshot:
    """Hash the expected cleaned bytes before rewriting, actual bytes afterwards."""
    result = Snapshot()

    def inspect(oid: bytes, raw: bytes) -> None:
        header, sep, message = raw.partition(b"\n\n")
        if not sep or not header.startswith(b"tree "):
            raise GitError("malformed commit during history inspection")
        lines = header.split(b"\n")
        if any(line.startswith((b"gpgsig ", b"gpgsig-sha256 ", b"mergetag ")) for line in lines):
            result.signed_commits += 1
        key = oid.decode("ascii")
        if has_attribution(message):
            result.matches.add(key)
            if clean:
                for number, reason in review_lines(message).items():
                    result.review[f"{key}:{number}"] = reason
                message = strip_attribution(message, reviewed=True)
        parents = tuple(line[7:].decode("ascii") for line in lines if line.startswith(b"parent "))
        identities = tuple(x for x in lines if x.startswith((b"author ", b"committer ")))
        result.commits[key] = Commit(lines[0], parents, sha256(message).digest(), identities)

    git_utils.visit_commits(work, inspect)
    for commit in result.commits.values():
        if any(parent not in result.commits for parent in commit.parents):
            raise GitError("incomplete ancestry during history inspection")
    for ref, (oid, _) in refs.items():
        # A tag can point to another tag. Inspect every layer before peeling.
        while oid not in result.commits:
            kind = git_utils.git(work, "--no-replace-objects", "cat-file", "-t", oid)
            if kind.stdout.strip() in {"tree", "blob"}:
                break
            if kind.stdout.strip() != "tag":
                raise GitError("ref outside the captured commit graph")
            tag = git_utils.git_bytes(
                work, "--no-replace-objects", "cat-file", "tag", oid, check=False
            )
            first, _, body = tag.stdout.partition(b"\n")
            if tag.returncode or not first.startswith(b"object "):
                raise GitError("could not inspect annotated tag")
            if any(line.startswith(_SIGNATURES) for line in body.split(b"\n")):
                result.signed_tags.add(oid)
            oid = first[7:].decode("ascii")
        else:
            result.tips[ref] = oid
    return result
