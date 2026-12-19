"""The rewrite pass: ``git filter-repo`` with a generated ``--message-callback``.

Filter-repo is the tool Git itself recommends over ``filter-branch``; we wrap
it rather than reimplement history rewriting. The callback body is derived
from the one canonical pattern set, so the rewrite can never disagree with
the preview or the check mode.
"""

from __future__ import annotations

import os
import shutil
import subprocess
import sys
from pathlib import Path

from .git_utils import GitError, git_bytes
from .patterns import ATTRIBUTION_RE

__all__ = ["callback_source", "rewrite_messages"]

#: Function body embedded by filter-repo (it wraps the code as a function of
#: ``message`` that must return the new message). Shape verified against
#: git-filter-repo 2.47: a multi-line body (import + list comprehension +
#: trailing-blank trim + return) is supported.
_CALLBACK_TEMPLATE = """\
import re
_PATTERN = re.compile({pattern!r})
kept = [line for line in message.split(b"\\n") if not _PATTERN.search(line)]
while kept and not kept[-1].strip():
    kept.pop()
return b"\\n".join(kept) + (b"\\n" if kept else b"")
"""


def callback_source() -> str:
    """Return the self-contained Python body for ``--message-callback``."""
    return _CALLBACK_TEMPLATE.format(pattern=ATTRIBUTION_RE.pattern)


def _find_filter_repo() -> str:
    """Locate the git-filter-repo executable, PATH then the active env bin."""
    executable = shutil.which("git-filter-repo")
    if executable is not None:
        return executable
    candidate = Path(sys.executable).parent / "git-filter-repo"
    if candidate.is_file():
        return str(candidate)
    raise GitError(
        "git-filter-repo not found; install it first, e.g. "
        "`uv tool install git-filter-repo` or `pip install git-filter-repo`"
    )


def _ref_fingerprint(work: Path) -> dict[str, tuple[str, str]]:
    """Return refname -> (objectname, symref) for all refs."""
    result = git_bytes(
        work,
        "--no-replace-objects",
        "for-each-ref",
        "--format=%(refname)%00%(objectname)%00%(symref)",
        check=False,
    )
    if result.returncode != 0:
        raise GitError("could not enumerate refs for rewrite fingerprint")
    fingerprint: dict[str, tuple[str, str]] = {}
    for line in result.stdout.splitlines():
        if not line:
            continue
        parts = line.split(b"\0")
        if len(parts) < 3:
            raise GitError("could not parse ref fingerprint during rewrite")
        name = os.fsdecode(parts[0])
        oid = os.fsdecode(parts[1])
        symref = os.fsdecode(parts[2])
        if not name or not oid:
            raise GitError("could not parse ref fingerprint during rewrite")
        fingerprint[name] = (oid, symref)
    return fingerprint


def _unexpected_ref_changes(
    before: dict[str, tuple[str, str]],
    after: dict[str, tuple[str, str]],
    allowed: set[str],
) -> list[str]:
    """Return unexpected ref deltas; planned rewritten refs may change OID."""
    changes: list[str] = []
    for name in sorted(before):
        if name not in after:
            changes.append(f"deleted {name}")
            continue
        if before[name][1] != after[name][1] or (
            before[name][0] != after[name][0] and name not in allowed
        ):
            changes.append(f"changed {name}")
    for name in sorted(after):
        if name not in before:
            changes.append(f"added {name}")
    for name in sorted(after):
        if name.startswith("refs/replace/"):
            changes.append(f"replacement ref present {name}")
    # Deduplicate while preserving order.
    seen: set[str] = set()
    out: list[str] = []
    for change in changes:
        if change not in seen:
            seen.add(change)
            out.append(change)
    return out


def rewrite_messages(
    work: Path, *, expected_refs: dict[str, tuple[str, str]] | None = None
) -> subprocess.CompletedProcess[str]:
    """Rewrite commit messages in the clone at *work* (no push happens here).

    ``--force`` is required because filter-repo refuses to run outside a
    fresh clone; the clone is fresh by construction, so the flag only guards
    against the check being fooled by a reused directory.
    """
    executable = _find_filter_repo()
    before = _ref_fingerprint(work)
    if expected_refs is not None and before != expected_refs:
        raise GitError("local refs changed after backup; refusing rewrite")
    refs = list(before)
    if not refs:
        raise GitError("no refs to rewrite")
    if any(ref.startswith("refs/replace/") for ref in refs):
        raise GitError("replacement refs are present; refusing rewrite")
    result = subprocess.run(
        [executable, "--force", "--replace-refs", "update-no-add",
         f"--message-callback={callback_source()}", "--refs", *refs],
        cwd=work,
        env={**os.environ, "GIT_NO_REPLACE_OBJECTS": "1"},
        check=False,
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        detail = (result.stderr or result.stdout).strip()
        raise GitError("git filter-repo failed" + (f": {detail}" if detail else ""))
    after = _ref_fingerprint(work)
    changes = _unexpected_ref_changes(before, after, allowed=set(refs))
    if changes:
        detail = "; ".join(changes[:5])
        if len(changes) > 5:
            detail += f" (+{len(changes) - 5} more)"
        raise GitError(f"unexpected ref changes detected during rewrite: {detail}")
    return result
