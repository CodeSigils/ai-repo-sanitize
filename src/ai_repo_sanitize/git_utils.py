"""Thin, shell-free wrappers around git subprocess calls.

Every invocation passes an explicit argv list and never a shell, so quoting
bugs and fragile pipelines cannot leak into the tool. Git itself is the only
binary consulted here; the one place shell is used at all is the optional
POSIX commit-msg hook, which lives outside this package on purpose.
"""

from __future__ import annotations

import shutil
import subprocess
import tempfile
from collections.abc import Callable
from pathlib import Path

from .patterns import GIT_GREP_PATTERN

__all__ = [
    "GitError",
    "current_tree",
    "git",
    "preview_matches",
]

_RAW_FORMAT = "%H%x00%B%x00"


class GitError(RuntimeError):
    """Raised when a git command fails or git is not available."""


def git(cwd: Path, *args: str, check: bool = True) -> subprocess.CompletedProcess[str]:
    """Run ``git -C <cwd> <args>`` and return the CompletedProcess."""
    executable = shutil.which("git")
    if executable is None:
        raise GitError("git executable not found on PATH")
    try:
        return subprocess.run(
            [executable, "-C", str(cwd), *args],
            check=check,
            text=True,
            capture_output=True,
        )
    except subprocess.CalledProcessError as exc:
        detail = (exc.stderr or exc.stdout or "").strip()
        raise GitError(f"git {args[0]} failed: {detail or f'exit {exc.returncode}'}") from exc
    except UnicodeDecodeError as exc:
        raise GitError(f"git output is not valid UTF-8: {' '.join(args)}") from exc


def git_bytes(cwd: Path, *args: str, check: bool = True) -> subprocess.CompletedProcess[bytes]:
    """Byte-preserving variant; used where messages may contain non-UTF-8."""
    executable = shutil.which("git")
    if executable is None:
        raise GitError("git executable not found on PATH")
    return subprocess.run(
        [executable, "-C", str(cwd), *args],
        check=check,
        capture_output=True,
    )


def current_tree(work: Path, branch: str) -> str:
    """Return the tree SHA of *branch* in *work* (empty string when absent)."""
    result = git(work, "rev-parse", "-q", "--verify", f"refs/heads/{branch}^{{tree}}", check=False)
    return result.stdout.strip()


def _checked_commit_ids(
    work: Path, *, inspect: Callable[[bytes, bytes], None] | None = None
) -> bytes:
    replacements = git_bytes(
        work, "--no-replace-objects", "for-each-ref", "--format=%(refname)", "refs/replace/",
        check=False,
    )
    if replacements.returncode:
        raise GitError("could not inspect Git replacement refs")
    if replacements.stdout.strip():
        raise GitError("replacement refs are present; refusing scan")
    ids = git_bytes(work, "--no-replace-objects", "rev-list", "--all", check=False)
    if ids.returncode:
        raise GitError(f"git rev-list failed: {ids.stderr.decode('utf-8', 'replace').strip()}")
    commits = ids.stdout.splitlines()
    if not commits:
        raise GitError("no reachable commits to scan")
    executable = shutil.which("git")
    if executable is None:
        raise GitError("git executable not found on PATH")
    with tempfile.TemporaryFile() as input_file, tempfile.TemporaryFile() as error_file:
        input_file.write(ids.stdout)
        input_file.seek(0)
        process = subprocess.Popen(
            [executable, "--no-replace-objects", "-C", str(work), "cat-file", "--batch"],
            stdin=input_file,
            stdout=subprocess.PIPE,
            stderr=error_file,
        )
        assert process.stdout is not None
        try:
            for commit in commits:
                fields = process.stdout.readline().split()
                if len(fields) != 3 or fields[0] != commit or fields[1] != b"commit":
                    raise GitError("unexpected git cat-file response")
                try:
                    size = int(fields[2])
                except ValueError as exc:
                    raise GitError("invalid git cat-file commit size") from exc
                if size < 0:
                    raise GitError("invalid git cat-file commit size")
                raw = bytearray() if inspect is not None else None
                while size:
                    data = process.stdout.read(min(size, 32768))
                    if not data:
                        raise GitError("truncated git cat-file commit")
                    if b"\x00" in data:
                        commit_id = commit.decode("ascii", "replace")
                        raise GitError(
                            f"commit {commit_id} contains NUL bytes; refusing incomplete scan"
                        )
                    if raw is not None:
                        raw.extend(data)
                    size -= len(data)
                if inspect is not None and raw is not None:
                    inspect(commit, bytes(raw))
                if process.stdout.read(1) != b"\n":
                    raise GitError("invalid git cat-file separator")
            if process.wait() != 0:
                error_file.seek(0)
                detail = error_file.read().decode("utf-8", "replace").strip()
                raise GitError(f"git cat-file failed: {detail}")
        finally:
            process.stdout.close()
            if process.poll() is None:
                process.terminate()
                process.wait()
    return ids.stdout


def _snapshot_log(work: Path, ids: bytes, *args: str) -> subprocess.CompletedProcess[bytes]:
    executable = shutil.which("git")
    if executable is None:
        raise GitError("git executable not found on PATH")
    return subprocess.run(
        [
            executable, "--no-replace-objects", "-C", str(work), "log",
            "--no-walk=unsorted", "--encoding=none", "--stdin", *args,
        ],
        input=ids,
        check=False,
        capture_output=True,
    )


def preview_matches(work: Path) -> list[tuple[str, str]]:
    """List ``(full_sha, subject)`` for commits whose *full message* matches.

    ``--grep`` searches subject and body; ``--format`` only controls what is
    printed. ``-i -E`` are git's own flags and behave identically on Linux
    and macOS, so no external grep binary is involved.
    """
    ids = _checked_commit_ids(work)
    result = _snapshot_log(
        work, ids,
        "--format=%H %s",
        "-i",
        "-E",
        f"--grep={GIT_GREP_PATTERN}",
    )
    if result.returncode != 0:
        # git log --grep exits 0 even with no matches; non-zero means error.
        detail = (result.stderr or result.stdout).decode("utf-8", "replace").strip()
        raise GitError(f"git log failed: {detail}")
    matches: list[tuple[str, str]] = []
    try:
        lines = result.stdout.decode("utf-8").splitlines()
    except UnicodeDecodeError as exc:
        raise GitError("git log output is not valid UTF-8") from exc
    for line in lines:
        if line.strip():
            full_sha, _, subject = line.partition(" ")
            matches.append((full_sha, subject))
    return matches


def commit_messages(work: Path, *, required_commit: str | None = None) -> list[tuple[str, bytes]]:
    """Return ``(full_sha, raw_message)`` pairs for every ref-reachable commit.

    Reject malformed commit objects with NUL bytes before parsing the
    NUL-delimited formatted log.
    """
    ids = _checked_commit_ids(work)
    if required_commit is not None and required_commit.encode("ascii") not in ids.splitlines():
        raise GitError("verified branch tip is absent from scan snapshot; refusing to continue")
    result = _snapshot_log(work, ids, f"--format={_RAW_FORMAT}")
    if result.returncode:
        raise GitError(f"git log failed: {result.stderr.decode('utf-8', 'replace').strip()}")
    # Every commit contributes two NUL-delimited fields: SHA, then the raw
    # message (a trailing NUL is stripped so the field list stays even).
    fields = result.stdout.rstrip(b"\x00").split(b"\x00")
    pairs: list[tuple[str, bytes]] = []
    for i in range(0, len(fields) - 1, 2):
        try:
            sha = fields[i].decode("ascii").strip()
        except UnicodeDecodeError as exc:
            raise GitError("git log output contains a non-ASCII commit ID") from exc
        pairs.append((sha, fields[i + 1]))
    return pairs
