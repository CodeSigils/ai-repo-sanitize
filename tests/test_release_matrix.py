"""Run identical raw messages through the hook, scans, review and rewrite."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
INSTALLED = os.environ.get("SANITIZE_TEST_CLI")
CLI = [INSTALLED] if INSTALLED else [sys.executable, "-m", "ai_repo_sanitize.cli"]
CASES: list[tuple[str, bytes, bytes | None, list[int]]] = [
    ("human", b"docs: human\n\nCo-authored-by: Devin Smith <devin.smith@example.org>\n", None, []),
    (
        "quote",
        b'docs: explain "Generated with Claude" here\n\nExample: Generated with Codex\n',
        None,
        [],
    ),
    (
        "duplicates",
        b"docs: two\n\nCo-authored-by: Claude <some@example.org>\n"
        b"Co-authored-by: Claude <some@example.org>\n",
        b"docs: two\n",
        [3, 4],
    ),
    (
        "crlf",
        b"docs: mixed\r\n\r\nCo-authored-by: Pat <pat@example.org>\nGenerated with Claude\r\n",
        b"docs: mixed\r\n\r\nCo-authored-by: Pat <pat@example.org>\n",
        [],
    ),
    (
        "body",
        b"docs: describe\n\nGenerated with Claude\npreserve tail\n",
        b"docs: describe\n\npreserve tail\n",
        [3],
    ),
    (
        "unicode",
        "docs: café\u2028rest\n\nGenerated with GitHub Copilot\n".encode(),
        "docs: café\u2028rest\n".encode(),
        [],
    ),
    (
        "incident",
        b"docs: known\n\n"
        b"Co-authored-by: sisyphus-dev-ai <sisyphus-dev-ai@users.noreply.github.com>\n",
        b"docs: known\n",
        [],
    ),
    ("no-final-newline", b"docs: old\r\n\r\nCo-authored-by: Alice <a@example.org>", None, []),
]


@unittest.skipUnless(
    INSTALLED
    or (shutil.which("uv") and shutil.which("git-filter-repo") and (ROOT / ".venv").is_dir()),
    "requires the synced development environment",
)
class ReleaseMatrix(unittest.TestCase):
    def test_credit_decisions(self) -> None:
        for name, message, cleaned, review in CASES:
            with self.subTest(case=name), tempfile.TemporaryDirectory() as tmp:
                self.check_case(Path(tmp), message, cleaned, review)

    def check_case(
        self, tmp: Path, message: bytes, cleaned: bytes | None, review: list[int]
    ) -> None:
        repo = tmp / "work"
        repo.mkdir()
        env = {
            **{k: v for k, v in os.environ.items() if not k.startswith("GIT_")},
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_ALLOW_PROTOCOL": "file",
            "UV_OFFLINE": "1",
        }

        def git(*args: str, data: bytes | None = None) -> bytes:
            return subprocess.check_output(["git", *args], input=data, cwd=repo, env=env)

        def run(*args: str, expected: int = 0) -> bytes:
            result = subprocess.run(args, cwd=ROOT, env=env, capture_output=True)
            self.assertEqual(result.returncode, expected, (result.stdout, result.stderr))
            return result.stdout + result.stderr

        git("init", "-q", "-b", "master")
        tree = git("mktree", data=b"").strip()
        identity = b"Tester <test@example.invalid> 1700000000 +0000"
        raw = b"tree " + tree + b"\nauthor " + identity + b"\ncommitter " + identity + b"\n\n"
        oid = (
            git("hash-object", "-t", "commit", "-w", "--stdin", data=raw + message).decode().strip()
        )
        git("update-ref", "refs/heads/master", oid)
        msg = tmp / "message"
        msg.write_bytes(message)
        for command in (
            [*CLI, "check", "--message-file", str(msg)],
            [str(ROOT / ".githooks/commit-msg"), str(msg)],
            [*CLI, "check", "--path", str(repo)],
        ):
            output = run(*command, expected=int(cleaned is not None))
            if cleaned is not None:
                self.assertIn(b"attribution", output.lower())

        preview = json.loads(run(*CLI, "preview", "--path", str(repo), "--format", "json"))
        self.assertEqual(
            [x["sha"] for x in preview["matching_commits"]], [oid] if cleaned is not None else []
        )
        self.assertEqual(
            [x["id"] for x in preview["review_required"]], [f"{oid}:{line}" for line in review]
        )

        def rewrite(lines: list[int], expected: int) -> None:
            flags = [arg for line in lines for arg in ("--approve-removal", f"{oid}:{line}")]
            run(*CLI, "rewrite", "--path", str(repo), *flags, expected=expected)

        before = git("show-ref")
        if review:
            for subset in ([], review[:-1], [99]):
                rewrite(subset, 1)
                self.assertEqual(git("show-ref"), before)
        rewrite(review, 0)
        actual = git("cat-file", "commit", "HEAD").partition(b"\n\n")[2]
        self.assertEqual(actual, message if cleaned is None else cleaned)
        if cleaned is None:
            self.assertEqual(git("show-ref"), before)
