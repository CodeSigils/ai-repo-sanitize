"""One byte-oriented policy for history, hooks, preview and the rewrite callback."""

from __future__ import annotations

import re

AGENT_NAMES = ("sisyphus", "claude", "opencode", "codex", "copilot", "cursor", "devin")
_AGENT = rb"(?:" + b"|".join(re.escape(n.encode()) for n in AGENT_NAMES) + rb")"
_NAME = rb"(?:" + _AGENT + rb"(?:-dev-ai| code| cli|\[bot\])?|github copilot)"
_KNOWN_CREDIT = re.compile(
    rb"(?i)^co-authored-by:[ \t]*(?:claude(?: code)? <noreply@anthropic\.com>"
    rb"|sisyphus <clio-agent@sisyphuslabs\.ai>"
    rb"|sisyphus-dev-ai <sisyphus-dev-ai@users\.noreply\.github\.com>)[ \t]*\r?$"
)
# Match complete standalone lines. A word in a person's name or ordinary prose
# is insufficient. Account-only matches are candidates for review, never proof.
ATTRIBUTION_RE = re.compile(
    rb"(?i)^(?:co-authored-by:[ \t]*(?:"
    + _NAME
    + rb"(?:[ \t]+<[^<>\r\n]+>)?|[^<>\r\n]*<"
    + _NAME
    + rb"@[^<>\r\n]+>)"
    rb"|(?:\xf0\x9f\xa4\x96[ \t]+)?(?:ultraworked|generated|assisted)\s+with:?[ \t]+(?:"
    + _NAME
    + rb"|\["
    + _NAME
    + rb"\](?:\(https?://[^()\s]+\))?))[ \t]*\r?$"
)


def has_attribution(message: bytes) -> bool:
    """Detect recognized credits, including identities that need a decision."""
    return any(ATTRIBUTION_RE.fullmatch(line) for line in message.split(b"\n"))


def review_lines(message: bytes) -> dict[int, str]:
    """Return one-based source lines requiring an explicit deletion decision."""
    review = {}
    lines = message.split(b"\n")
    # A trailer block must be separated from the subject or body by a
    # blank line. Allow blank lines between trailers (e.g. repeated git -m).
    start = len(lines)
    for index in range(len(lines) - 1, 0, -1):
        line = lines[index]
        if not line.strip():
            start = index + 1
        elif not ATTRIBUTION_RE.fullmatch(line) and not re.match(rb"^[A-Za-z0-9-]+:[ \t]+", line):
            break
    for index, line in enumerate(lines):
        if not ATTRIBUTION_RE.fullmatch(line):
            continue
        number = index + 1
        if index < start:
            review[number] = "subject or body text"
        elif line.lower().startswith(b"co-authored-by:") and not _KNOWN_CREDIT.fullmatch(line):
            review[number] = "unverified co-author identity"
    return review


def strip_attribution(message: bytes, *, reviewed: bool = False) -> bytes:
    """Preserve ambiguous lines unless the caller has verified exact approvals."""
    if not has_attribution(message):
        return message
    protected = {} if reviewed else review_lines(message)
    lines = message.split(b"\n")
    kept = [
        line
        for n, line in enumerate(lines, 1)
        if n in protected or not ATTRIBUTION_RE.fullmatch(line)
    ]
    if len(kept) == len(lines):
        return message
    while kept and not kept[-1].strip():
        kept.pop()
    return b"\n".join(kept) + (b"\n" if kept else b"")
