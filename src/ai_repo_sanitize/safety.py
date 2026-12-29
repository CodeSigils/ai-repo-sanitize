"""Common repository checks for the CLI and the lower-level rewrite API."""

from __future__ import annotations

import os
from pathlib import Path

from . import git_utils


class PipelineError(RuntimeError):
    """Raised when a precondition or safety invariant fails."""


def _is_linked_worktree(work: Path) -> bool:
    git_dir = git_utils.git(work, "rev-parse", "--git-dir", check=False)
    if git_dir.returncode != 0:
        raise PipelineError(f"cannot determine git dir: {work}: {git_dir.stderr.strip()}")
    common_dir = git_utils.git(work, "rev-parse", "--git-common-dir", check=False)
    if common_dir.returncode != 0:
        raise PipelineError(f"cannot determine git common dir: {work}: {common_dir.stderr.strip()}")
    git_dir_text = git_dir.stdout.strip()
    common_dir_text = common_dir.stdout.strip()
    if not git_dir_text or not common_dir_text:
        raise PipelineError(f"git dir metadata is empty: {work}")
    return (work / git_dir_text).resolve() != (work / common_dir_text).resolve()


def _has_object_alternates(work: Path) -> bool:
    """Return True when repository configures Git object alternates."""
    raw = git_utils.git(work, "rev-parse", "--git-path", "objects/info/alternates", check=False)
    if raw.returncode != 0:
        raise PipelineError(f"cannot determine alternates path: {work}: {raw.stderr.strip()}")
    rel = raw.stdout.strip()
    if not rel:
        return False
    path = Path(rel)
    if not path.is_absolute():
        path = (work / path).resolve()
    try:
        content = path.read_text(encoding="utf-8", errors="replace")
    except OSError as err:
        if isinstance(err, FileNotFoundError):
            return False
        raise PipelineError(f"cannot read alternates file {path}: {err}") from err
    return any(line.strip() for line in content.splitlines())


def _has_env_object_alternates() -> bool:
    """Return True when the environment configures Git object alternates."""
    return bool(os.environ.get("GIT_ALTERNATE_OBJECT_DIRECTORIES", "").strip())


def _has_partial_clone(work: Path) -> bool:
    """Return True when local config indicates a partial clone/promisor remote."""
    checks = [
        (
            "config",
            "--local",
            "--get",
            "extensions.partialclone",
        ),
        (
            "config",
            "--local",
            "--get-regexp",
            r"^remote\..*\.promisor$",
        ),
        (
            "config",
            "--local",
            "--get-regexp",
            r"^remote\..*\.partialclonefilter$",
        ),
    ]
    for args in checks:
        result = git_utils.git(work, *args, check=False)
        if result.returncode == 0:
            if result.stdout.strip():
                return True
            continue
        if result.returncode == 1:
            continue  # key absent
        raise PipelineError(
            f"cannot determine partial-clone configuration: {work}: "
            f"git {' '.join(args)} failed ({result.returncode}): {result.stderr.strip()}"
        )
    return False


def _require_supported_object_format(work: Path) -> None:
    result = git_utils.git(work, "rev-parse", "--show-object-format", check=False)
    if result.returncode != 0:
        raise PipelineError(f"cannot determine repository object format: {work}")
    fmt = result.stdout.strip()
    if fmt != "sha1":
        raise PipelineError(f"unsupported repository object format {fmt!r}: {work}")


def require_git_repo(work: Path) -> None:
    result = git_utils.git(work, "rev-parse", "--is-inside-work-tree", check=False)
    if result.returncode != 0 or result.stdout.strip() != "true":
        bare = git_utils.git(work, "rev-parse", "--is-bare-repository", check=False)
        if bare.returncode == 0 and bare.stdout.strip() == "true":
            raise PipelineError(f"bare repository is not supported: {work}")
        raise PipelineError(f"not a git repository: {work}")
    _require_supported_object_format(work)
    if _is_linked_worktree(work):
        raise PipelineError(f"linked worktree is not supported: {work}")
    if _has_env_object_alternates() or _has_object_alternates(work):
        raise PipelineError(f"repository with object alternates is not supported: {work}")
    if _has_partial_clone(work):
        raise PipelineError(f"partial clone / promisor remote is not supported: {work}")

    shallow = git_utils.git(work, "rev-parse", "--is-shallow-repository", check=False)
    if shallow.returncode != 0:
        detail = (shallow.stderr or shallow.stdout).strip()
        suffix = f": {detail}" if detail else ""
        raise PipelineError("could not determine repository depth" + suffix)
    if shallow.stdout.strip() == "true":
        raise PipelineError("cannot scan a shallow repository; obtain complete history first")
    if shallow.stdout.strip() != "false":
        raise PipelineError("could not determine repository depth")


def require_rewrite_ready(work: Path) -> None:
    head = git_utils.git(work, "symbolic-ref", "-q", "HEAD", check=False)
    if head.returncode != 0:
        raise PipelineError("cannot rewrite with detached HEAD; check out the target branch first")
    unborn = git_utils.git(
        work,
        "--no-replace-objects",
        "rev-parse",
        "--verify",
        "--quiet",
        "HEAD^{commit}",
        check=False,
    )
    if unborn.returncode != 0:
        raise PipelineError(
            "cannot rewrite a repository with unborn HEAD; create an initial commit first"
        )
    worktrees = git_utils.git_bytes(work, "worktree", "list", "--porcelain", "-z", check=False)
    if (
        worktrees.returncode
        or sum(field.startswith(b"worktree ") for field in worktrees.stdout.split(b"\0")) != 1
    ):
        raise PipelineError("rewrite requires a single registered worktree")
    index = git_utils.git_bytes(work, "ls-files", "-v", "-z", "--", ":/", check=False)
    if index.returncode or any(
        entry[:1].islower() or entry.startswith(b"S ") for entry in index.stdout.split(b"\0")
    ):
        raise PipelineError("cannot verify index with assume-unchanged or skip-worktree entries")
    status = git_utils.git(
        work,
        "status",
        "--porcelain=v1",
        "-z",
        "--untracked-files=normal",
        check=False,
    )
    if status.returncode != 0:
        detail = (status.stderr or status.stdout).strip()
        suffix = f": {detail}" if detail else ""
        raise PipelineError("could not check working tree status" + suffix)
    if status.stdout:
        raise PipelineError(
            "cannot rewrite with staged, unstaged, or untracked changes; "
            "preserve them outside the work tree first"
        )
