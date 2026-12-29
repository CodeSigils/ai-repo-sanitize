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

from .patterns import has_attribution

__all__ = [
    "GitError",
    "current_tree",
    "git",
    "preview_matches",
]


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


def visit_commits(
    work: Path,
    inspect: Callable[[bytes, bytes], None],
    *,
    revision_range: str | None = None,
    required_commit: str | None = None,
) -> int:
    """Read each object once from the same immutable revision list."""
    depth = git(work, "rev-parse", "--is-shallow-repository")
    if depth.stdout.strip() != "false":
        raise GitError("cannot scan a shallow repository; obtain complete history first")
    replacements = git_bytes(
        work,
        "--no-replace-objects",
        "for-each-ref",
        "--format=%(refname)",
        "refs/replace/",
        check=False,
    )
    if replacements.returncode:
        raise GitError("could not inspect Git replacement refs")
    if replacements.stdout.strip():
        raise GitError("replacement refs are present; refusing scan")
    revisions = ["--all"] if revision_range is None else ["--reverse", revision_range]
    ids = git_bytes(work, "--no-replace-objects", "rev-list", *revisions, check=False)
    if ids.returncode:
        raise GitError(f"git rev-list failed: {ids.stderr.decode('utf-8', 'replace').strip()}")
    commits = ids.stdout.splitlines()
    if required_commit is not None and required_commit.encode("ascii") not in commits:
        raise GitError("verified branch tip is absent from scan snapshot; refusing to continue")
    if not commits:
        if revision_range is not None:
            return 0
        raise GitError("no reachable commits to scan")
    _read_batch(work, ids.stdout, inspect)
    return len(commits)


def _read_batch(work: Path, ids: bytes, inspect: Callable[[bytes, bytes], None]) -> None:
    executable = shutil.which("git")
    if executable is None:
        raise GitError("git executable not found on PATH")
    with tempfile.TemporaryFile() as input_file, tempfile.TemporaryFile() as error_file:
        input_file.write(ids)
        input_file.seek(0)
        process = subprocess.Popen(
            [executable, "--no-replace-objects", "-C", str(work), "cat-file", "--batch"],
            stdin=input_file,
            stdout=subprocess.PIPE,
            stderr=error_file,
        )
        assert process.stdout is not None
        try:
            for commit in ids.splitlines():
                fields = process.stdout.readline().split()
                if len(fields) != 3 or fields[0] != commit or fields[1] != b"commit":
                    raise GitError("unexpected git cat-file response")
                try:
                    size = int(fields[2])
                except ValueError as exc:
                    raise GitError("invalid git cat-file commit size") from exc
                if size < 0:
                    raise GitError("invalid git cat-file commit size")
                raw = bytearray()
                while size:
                    data = process.stdout.read(min(size, 32768))
                    if not data:
                        raise GitError("truncated git cat-file commit")
                    if b"\x00" in data:
                        commit_id = commit.decode("ascii", "replace")
                        raise GitError(
                            f"commit {commit_id} contains NUL bytes; refusing incomplete scan"
                        )
                    raw.extend(data)
                    size -= len(data)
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


def commit_messages(work: Path, *, required_commit: str | None = None) -> list[tuple[str, bytes]]:
    """Read raw messages without Git log formatting, recoding or line splitting."""
    pairs: list[tuple[str, bytes]] = []

    def collect(oid: bytes, raw: bytes) -> None:
        _, separator, message = raw.partition(b"\n\n")
        if not separator:
            raise GitError("malformed commit message")
        pairs.append((oid.decode("ascii"), message))

    visit_commits(work, collect, required_commit=required_commit)
    return pairs


def preview_rows(messages: list[tuple[str, bytes]]) -> list[tuple[str, str]]:
    """Parse only LF as the subject boundary. Never derive an ID from display text."""
    matches = []
    for sha, message in messages:
        if has_attribution(message):
            try:
                subject = message.partition(b"\n")[0].rstrip(b"\r").decode("utf-8")
            except UnicodeDecodeError as exc:
                raise GitError("preview subject is not valid UTF-8") from exc
            matches.append((sha, subject))
    return matches


def preview_matches(work: Path) -> list[tuple[str, str]]:
    """Return one subject per matching object, keyed by its verified object ID."""
    return preview_rows(commit_messages(work))
