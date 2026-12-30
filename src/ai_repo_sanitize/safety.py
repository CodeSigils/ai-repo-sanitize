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
    # Git's environment can override -C and silently select another history.
    for name in (
        "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
        "GIT_NAMESPACE", "GIT_SHALLOW_FILE", "GIT_GRAFT_FILE",
    ):
        if name in os.environ:
            raise PipelineError(f"{name} is set. Run from a clean Git environment")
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


def _require_visible_submodules(root: Path) -> None:
    # With ignore=all, fast-export can silently omit the gitlink even in a clean clone.
    for source in ((), ("--file", ".gitmodules")):
        result = git_utils.git_bytes(
            root, "config", *source, "--name-only", "--get-regexp",
            r"^submodule\..*\.ignore$", "^[aA][lL][lL]$", check=False,
        )
        if result.returncode == 0:
            raise PipelineError("cannot rewrite with submodule ignore=all. Use a visible submodule")
        if result.returncode != 1 or result.stderr:
            raise PipelineError("cannot verify submodule settings")


def _operation_present(work: Path, git_dir: Path, name: str) -> bool:
    try:
        (git_dir / name).lstat()
        return True
    except FileNotFoundError:
        if name not in ("CHERRY_PICK_HEAD", "REVERT_HEAD"):
            return False
    except OSError as exc:
        raise PipelineError(f"cannot inspect {name}") from exc

    # Reftable stores these as root refs rather than loose files.
    ref = git_utils.git(work, "show-ref", "--verify", "--quiet", name, check=False)
    if ref.returncode not in (0, 1) or ref.stderr:
        raise PipelineError(f"cannot inspect {name}")
    return ref.returncode == 0


def _require_no_pending_work(work: Path) -> None:
    """Porcelain can be empty during an operation and omits the stash stack."""
    paths = git_utils.git_bytes(
        work, "rev-parse", "--absolute-git-dir", "--show-toplevel", check=False
    )
    locations = paths.stdout.splitlines()
    if paths.returncode or len(locations) != 2 or not all(map(os.path.isabs, locations)):
        raise PipelineError("cannot determine Git operation paths")
    git_dir, root = (Path(os.fsdecode(path)) for path in locations)
    for name, operation in (
        ("MERGE_HEAD", "merge"),
        ("rebase-merge", "rebase"),
        ("rebase-apply", "rebase or am"),
        ("BISECT_START", "bisect"),
        ("CHERRY_PICK_HEAD", "cherry-pick"),
        ("REVERT_HEAD", "revert"),
        ("sequencer", "cherry-pick or revert sequence"),
    ):
        if _operation_present(work, git_dir, name):
            raise PipelineError(f"unfinished {operation} detected. Rewrite only in a fresh clone")

    _require_visible_submodules(root)
    # Ask Git so packed refs are covered. A mirror of the tip omits older entries.
    stash = git_utils.git_bytes(
        work, "for-each-ref", "--format=%(refname)", "refs/stash", check=False
    )
    if stash.returncode or stash.stderr:
        raise PipelineError("cannot verify stash state")
    if b"refs/stash" in stash.stdout.splitlines():
        raise PipelineError("cannot rewrite with a stash. Leave it intact and use a fresh clone")


def require_rewrite_ready(work: Path) -> None:
    if "GIT_INDEX_FILE" in os.environ:
        raise PipelineError("GIT_INDEX_FILE is set. Rewrite only with the clone's own index")
    require_git_repo(work)
    _require_no_pending_work(work)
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
    status = git_utils.git_bytes(
        work,
        "--no-optional-locks",
        "status",
        "--porcelain=v1",
        "-z",
        "--untracked-files=normal",
        "--ignored",
        "--ignore-submodules=none",
        check=False,
    )
    if status.returncode != 0:
        raise PipelineError("could not check working tree status")
    if any(entry.startswith(b"!! ") for entry in status.stdout.split(b"\0")):
        raise PipelineError("cannot rewrite with ignored files. Keep them in the original clone")
    if status.stdout:
        raise PipelineError(
            "cannot rewrite with staged, unstaged, or untracked changes; "
            "check submodule edits too and use a fresh clone"
        )
