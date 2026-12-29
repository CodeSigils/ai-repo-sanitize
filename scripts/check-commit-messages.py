#!/usr/bin/env python3
"""Validate new commit messages locally and in CI."""

from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path
from typing import Final

from ai_repo_sanitize.patterns import has_attribution

BODY_REQUIRED_TYPES: Final = frozenset(
    {
        "feat",
        "fix",
        "perf",
        "refactor",
        "build",
        "ci",
        "chore",
    }
)


def _requires_body(message: str) -> bool:
    """Return whether a conventional subject represents implementation work."""
    subject = message.splitlines()[0] if message.splitlines() else ""
    prefix = subject.split(":", maxsplit=1)[0].removesuffix("!")
    commit_type = prefix.split("(", maxsplit=1)[0]
    return commit_type in BODY_REQUIRED_TYPES


def _has_labeled_body(message: str, label: str) -> bool:
    """Return whether a non-empty labeled paragraph appears in a message."""
    prefix = f"{label}:"
    return any(
        line.strip().lower().startswith(prefix) and line.strip()[len(prefix) :].strip()
        for line in message.splitlines()
    )


def findings(message: str, *, allow_bodyless: bool) -> list[str]:
    """Return policy violations for one complete commit message."""
    problems: list[str] = []
    if "\0" in message:
        problems.append("contains NUL bytes")
    if has_attribution(message.encode("utf-8", "surrogateescape")):
        problems.append("contains an AI-attribution trailer")
    if _requires_body(message) and not allow_bodyless:
        for label in ("what", "why"):
            if not _has_labeled_body(message, label):
                problems.append(f"requires a non-empty {label}: paragraph")
    return problems


def _run(arguments: list[str]) -> str:
    """Run git and return its text output or raise a concise failure."""
    completed = subprocess.run(["git", "--no-replace-objects", *arguments], capture_output=True)
    if completed.returncode:
        raise RuntimeError(completed.stderr.decode("utf-8", "replace").strip() or "git failed")
    return completed.stdout.decode("utf-8", "surrogateescape")


def _commit(revision: str) -> str:
    return _run(["rev-parse", "--verify", "--end-of-options", revision + "^{commit}"]).strip()


def _range_messages(base: str | None, head: str) -> list[tuple[str, str, str]]:
    """Inspect raw commit bodies, even when Git would recode or truncate them."""
    if _run(["rev-parse", "--is-shallow-repository"]).strip() != "false":
        raise RuntimeError("commit policy requires a full checkout")
    revision_range = _commit(head)
    if base is not None:
        revision_range = f"{_commit(base)}..{revision_range}"
    entries = []
    for revision in _run(["rev-list", "--reverse", revision_range]).splitlines():
        raw = _run(["cat-file", "commit", revision])
        header, separator, message = raw.partition("\n\n")
        if not separator or "\0" in header:
            raise RuntimeError(f"invalid commit {revision}")
        bot = any(line.startswith("author dependabot[bot] <") for line in header.split("\n"))
        entries.append((revision, "dependabot[bot]" if bot else "", message))
    return entries


def _arguments() -> argparse.Namespace:
    """Parse the mutually exclusive local-file and CI-range inputs."""
    parser = argparse.ArgumentParser(description=__doc__)
    inputs = parser.add_mutually_exclusive_group(required=True)
    inputs.add_argument("--message-file", type=Path)
    inputs.add_argument("--base")
    inputs.add_argument("--reachable-from", help="check attribution in reachable history")
    parser.add_argument("--head", help="range endpoint; required with --base")
    parser.add_argument(
        "--allow-bodyless",
        action="store_true",
        help="skip what/why enforcement for generated bot messages",
    )
    arguments = parser.parse_args()
    if (arguments.base is None) != (arguments.head is None):
        parser.error("--base and --head must be supplied together")
    return arguments


def main() -> int:
    """Print every violation and return a CI-friendly status code."""
    arguments = _arguments()
    try:
        if arguments.message_file is not None:
            entries = [
                (
                    str(arguments.message_file),
                    "",
                    arguments.message_file.read_bytes().decode("utf-8", "surrogateescape"),
                )
            ]
        elif arguments.reachable_from is not None:
            entries = _range_messages(None, arguments.reachable_from)
        else:
            entries = _range_messages(arguments.base, arguments.head)
    except (OSError, RuntimeError) as error:
        print(f"check-commit-messages: could not read messages: {error}", file=sys.stderr)
        return 2

    problems = [
        f"{revision}: {problem}"
        for revision, author, message in entries
        for problem in findings(
            message,
            allow_bodyless=(
                arguments.allow_bodyless
                or arguments.reachable_from is not None
                or author == "dependabot[bot]"
            ),
        )
    ]
    if problems:
        print("\n".join(f"FAIL: {problem}" for problem in problems), file=sys.stderr)
        return 1
    print(f"check-commit-messages: PASS: checked {len(entries)} commit(s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
