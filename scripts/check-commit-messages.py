#!/usr/bin/env python3
"""Validate new commit messages locally and in CI."""

from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path
from typing import Final

from ai_repo_sanitize.git_utils import visit_commits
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


def _range_findings(base: str | None, head: str, allow_bodyless: bool) -> tuple[int, list[str]]:
    """Only keep findings in memory, even when a missing base requires a full scan."""
    revision_range = _commit(head)
    if base is not None:
        revision_range = f"{_commit(base)}..{revision_range}"
    problems: list[str] = []

    def inspect(oid: bytes, raw: bytes) -> None:
        header, separator, message = raw.partition(b"\n\n")
        if not separator:
            raise RuntimeError(f"invalid commit {oid.decode('ascii')}")
        bot = any(line.startswith(b"author dependabot[bot] <") for line in header.split(b"\n"))
        for problem in findings(
            message.decode("utf-8", "surrogateescape"),
            allow_bodyless=allow_bodyless or base is None or bot,
        ):
            problems.append(f"{oid.decode('ascii')}: {problem}")

    count = visit_commits(Path.cwd(), inspect, revision_range=revision_range)
    return count, problems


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
            message = arguments.message_file.read_bytes().decode("utf-8", "surrogateescape")
            count = 1
            problems = [
                f"{arguments.message_file}: {problem}"
                for problem in findings(message, allow_bodyless=arguments.allow_bodyless)
            ]
        else:
            count, problems = _range_findings(
                arguments.base, arguments.reachable_from or arguments.head, arguments.allow_bodyless
            )
    except (OSError, RuntimeError) as error:
        print(f"check-commit-messages: could not read messages: {error}", file=sys.stderr)
        return 2

    if problems:
        print("\n".join(f"FAIL: {problem}" for problem in problems), file=sys.stderr)
        return 1
    print(f"check-commit-messages: PASS: checked {count} commit(s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
