"""Unit tests for the commit-message policy checker."""

from __future__ import annotations

import importlib.util
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import ModuleType

_SCRIPT = Path(__file__).resolve().parent.parent / "scripts" / "check-commit-messages.py"


def _load_module() -> ModuleType:
    spec = importlib.util.spec_from_file_location("check_commit_messages", _SCRIPT)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


module = _load_module()


class CommitMessageTests(unittest.TestCase):
    @unittest.skipUnless(
        shutil.which("uv") and (_SCRIPT.parents[1] / ".venv").is_dir(),
        "hook requires a synced uv development environment",
    )
    def test_tracked_hook_rejects_branding_and_accepts_human_credit(self) -> None:
        root = _SCRIPT.parents[1]
        with tempfile.TemporaryDirectory() as tmp:
            message = Path(tmp) / "message with spaces"
            for credit, expected in (("Pat", 0), ("Devin Smith", 0), ("Sisyphus", 1)):
                message.write_bytes(
                    b"docs: caf\xe9\n\nCo-authored-by: " + credit.encode() + b" <a@b>"
                )
                result = subprocess.run(
                    [root / ".githooks/commit-msg", message],
                    cwd=root,
                    env={**os.environ, "UV_OFFLINE": "1"},
                    capture_output=True,
                )
                self.assertEqual(result.returncode, expected, result.stderr)
                if expected:
                    self.assertIn(b"AI-attribution", result.stderr)

    def test_ci_range_and_unavailable_base_fallback(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            env = {
                **os.environ,
                "GIT_CONFIG_GLOBAL": os.devnull,
                "GIT_CONFIG_NOSYSTEM": "1",
                "PYTHONPATH": str(_SCRIPT.parents[1] / "src"),
            }

            def git(*args: str) -> None:
                subprocess.run(["git", *args], cwd=tmp, env=env, check=True, capture_output=True)

            def policy(expected: int, *args: str) -> None:
                result = subprocess.run(
                    [sys.executable, _SCRIPT, *args], cwd=tmp, env=env, capture_output=True
                )
                self.assertEqual(result.returncode, expected, result.stderr)
                if expected == 1:
                    self.assertIn(b"AI-attribution", result.stderr)

            git("init")
            git("config", "user.name", "Tester")
            git("config", "user.email", "test@example.com")
            git("commit", "--allow-empty", "-m", "fix: historic bodyless change")
            policy(0, "--reachable-from", "HEAD")
            git(
                "commit",
                "--allow-empty",
                "-m",
                "docs: bad",
                "-m",
                "Ultraworked with Sisyphus",
                "--author",
                "dependabot[bot] <bot@example.com>",
            )
            git("commit", "--allow-empty", "-m", "docs: clean")
            policy(1, "--base", "HEAD~2", "--head", "HEAD")
            policy(0, "--base", "HEAD~1", "--head", "HEAD")
            policy(1, "--reachable-from", "HEAD")
            policy(2, "--base", "missing", "--head", "HEAD")
            policy(2, "--reachable-from", "missing")

    def test_implementation_commit_with_labeled_body_passes(self) -> None:
        message = (
            "fix: enforce commit policy\n\nwhat: add CI validation\n\n"
            "why: local hooks are bypassable\n"
        )
        self.assertEqual(module.findings(message, allow_bodyless=False), [])

    def test_implementation_commit_requires_what_and_why(self) -> None:
        findings = module.findings("ci: add policy check\n", allow_bodyless=False)
        self.assertEqual(
            findings,
            ["requires a non-empty what: paragraph", "requires a non-empty why: paragraph"],
        )

    def test_scoped_implementation_commit_requires_what_and_why(self) -> None:
        findings = module.findings("fix(hooks): add policy check\n", allow_bodyless=False)
        self.assertEqual(
            findings,
            ["requires a non-empty what: paragraph", "requires a non-empty why: paragraph"],
        )

    def test_docs_commit_does_not_require_a_body(self) -> None:
        self.assertEqual(module.findings("docs: clarify policy\n", allow_bodyless=False), [])

    def test_generated_bot_commit_can_skip_body_requirement(self) -> None:
        self.assertEqual(module.findings("Bump ruff from 0.1 to 0.2\n", allow_bodyless=True), [])

    def test_attribution_is_rejected_even_for_generated_bot_commit(self) -> None:
        findings = module.findings("Bump ruff\n\nGenerated with Codex\n", allow_bodyless=True)
        self.assertEqual(findings, ["contains an AI-attribution trailer"])

    def test_empty_labeled_body_is_rejected(self) -> None:
        findings = module.findings("fix: guard commits\n\nwhat:\nwhy:\n", allow_bodyless=False)
        self.assertEqual(
            findings,
            ["requires a non-empty what: paragraph", "requires a non-empty why: paragraph"],
        )


if __name__ == "__main__":
    unittest.main()
