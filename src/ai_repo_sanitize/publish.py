from __future__ import annotations

from pathlib import Path

from .git_utils import GitError, git

__all__ = ["add_origin", "fetch_branch", "force_push", "publish"]


def add_origin(work: Path, remote_url: str) -> None:
    """Re-add origin unless a remote named origin already exists."""
    existing = git(work, "remote", "get-url", "origin", check=False)
    if existing.returncode == 0:
        return
    git(work, "remote", "add", "origin", remote_url)


def fetch_branch(work: Path, branch: str) -> None:
    git(work, "fetch", "origin", branch)


def origin_url(work: Path, *, push: bool = False) -> str:
    args = ["remote", "get-url", "--all"]
    if push:
        args.append("--push")
    result = git(work, *args, "origin", check=False)
    urls = result.stdout.strip().splitlines()
    if result.returncode or len(urls) != 1 or not urls[0]:
        raise GitError("origin must have exactly one URL")
    return urls[0]


def verify_origin(work: Path, source: str) -> None:
    if origin_url(work) != source or origin_url(work, push=True) != source:
        raise GitError("origin fetch and push URLs must match the backup source")


def force_push(
    work: Path, branch: str, *, verified_tip: str | None = None, expected_remote: str | None = None
) -> None:
    target = f"{verified_tip}:refs/heads/{branch}" if verified_tip else branch
    lease = (
        f"--force-with-lease=refs/heads/{branch}:{expected_remote}"
        if expected_remote is not None else "--force-with-lease"
    )
    result = git(
        work, "push", "--no-follow-tags", "--recurse-submodules=no",
        lease, "origin", target, check=False,
    )
    if result.returncode:
        raise GitError(
            "git push failed; outcome may be unknown; inspect the remote before retrying: "
            f"{(result.stderr or result.stdout).strip()}"
        )


def publish(
    work: Path, remote_url: str, branch: str, *, verified_tip: str | None = None,
    expected_remote: str | None = None, backup_source: str | None = None,
) -> None:
    """Re-add origin, fetch the branch, then push with force-with-lease."""
    add_origin(work, remote_url)
    if backup_source is not None:
        verify_origin(work, backup_source)
    fetch_branch(work, branch)
    if verified_tip is not None:
        current = git(
            work, "--no-replace-objects", "rev-parse", "--verify",
            f"refs/heads/{branch}^{{commit}}", check=False,
        )
        if current.returncode or current.stdout.strip() != verified_tip:
            raise GitError("local branch changed after verification; refusing to push")
    force_push(work, branch, verified_tip=verified_tip, expected_remote=expected_remote)
