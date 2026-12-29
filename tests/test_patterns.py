"""Regression tests for the attribution pattern set.

Runnable by both ``pytest`` and ``python3 -m unittest discover -s tests``
(the python-compat CI job uses the latter so it exercises the stdlib runner).
"""

from __future__ import annotations

import json
import unittest
from pathlib import Path

from ai_repo_sanitize.patterns import (
    AGENT_NAMES,
    ATTRIBUTION_RE,
    has_attribution,
    review_lines,
    strip_attribution,
)


class StripAttributionTests(unittest.TestCase):
    def test_removes_claude_co_author_trailer(self) -> None:
        # CRLF line endings in the commit message are preserved by design
        # (only matching lines are removed; trailing blanks are trimmed).
        message = b"fix: flaky retry\r\n\r\nCo-authored-by: Claude <noreply@anthropic.com>\n"
        self.assertEqual(strip_attribution(message), b"fix: flaky retry\r\n")

    def test_removes_ultraworked_branding_line(self) -> None:
        message = b"docs: explain caches\n\nUltraworked with [Sisyphus](https://sisyphuslabs.ai)\n"
        self.assertEqual(strip_attribution(message), b"docs: explain caches\n")

    def test_removes_generated_with_line(self) -> None:
        message = b"feat: add panel\n\nGenerated with [Claude Code]\n"
        self.assertEqual(strip_attribution(message), b"feat: add panel\n")

    def test_preserves_human_co_author(self) -> None:
        message = b"fix: clamp bounds\n\nCo-authored-by: Pat <pat@example.com>\n"
        self.assertEqual(strip_attribution(message), message)

    def test_preserves_verified_awesome_agent_trust_contributors(self) -> None:
        # Given: contributor identities observed in awesome-agent-trust.
        message = (
            b"docs: preserve contributor trailers\n\n"
            b"Co-authored-by: InsightFactoryAPP <insightfactoryapp@users.noreply.github.com>\n"
            b"Co-authored-by: piiiico <piiiico@users.noreply.github.com>\n"
            b"Co-authored-by: CodeSigils <toolsoftrade.web@gmail.com>\n"
            b"Co-authored-by: dependabot[bot] <49699333+dependabot[bot]@users.noreply.github.com>\n"
        )

        # When: the shared attribution stripper evaluates their trailers.
        actual = strip_attribution(message)

        # Then: no non-agent contributor trailer is removed.
        self.assertEqual(actual, message)

    def test_trims_trailing_blank_lines_left_by_removal(self) -> None:
        message = b"chore: bump pin\n\nCo-authored-by: Claude <noreply@anthropic.com>\n\n\n"
        self.assertEqual(strip_attribution(message), b"chore: bump pin\n")

    def test_empty_result_is_empty_bytes(self) -> None:
        message = b"Co-authored-by: Claude <noreply@anthropic.com>\n"
        self.assertEqual(strip_attribution(message, reviewed=True), b"")

    def test_unmatched_bytes_survive(self) -> None:
        for message in (b"", b"\n", b"no LF", b"\xff\r\n\r\n", b"end\n \t\n"):
            self.assertEqual(strip_attribution(message), message)

    def test_agent_name_inside_trailer_still_matches(self) -> None:
        message = (
            b"fix: retry logic\n\nCo-authored-by: Alice <alice@example.com>\n"
            b"Co-authored-by: Claude <noreply@anthropic.com>\n"
        )
        self.assertEqual(
            strip_attribution(message),
            b"fix: retry logic\n\nCo-authored-by: Alice <alice@example.com>\n",
        )


class AttributionDetectionTests(unittest.TestCase):
    def test_shared_migration_fixtures(self) -> None:
        fixture_path = Path(__file__).parent / "fixtures" / "attribution-cases.json"
        for case in json.loads(fixture_path.read_text(encoding="utf-8")):
            with self.subTest(case=case["name"]):
                message = (
                    bytes.fromhex(case["input_hex"])
                    if "input_hex" in case
                    else case["input"].encode("utf-8")
                )
                cleaned = (
                    bytes.fromhex(case["clean_hex"])
                    if "clean_hex" in case
                    else case["clean"].encode("utf-8")
                )
                self.assertEqual(has_attribution(message), case["match"])
                self.assertEqual(strip_attribution(message), cleaned)

    def test_detects_attribution(self) -> None:
        self.assertTrue(has_attribution(b"subject\n\nCo-authored-by: Devin <dev@example.com>\n"))
        self.assertFalse(has_attribution(b"subject\n\nCo-authored-by: Pat <pat@example.com>\n"))
        self.assertFalse(has_attribution(b"plain message without trailers\n"))

    def test_agents_are_all_escaped_in_pattern(self) -> None:
        # Names are re.escape()d so regex metacharacters cannot leak through.
        for name in AGENT_NAMES:
            self.assertIn(name, ATTRIBUTION_RE.pattern.decode("ascii"))

    def test_ambiguous_names_require_review(self) -> None:
        message = b"subject\n\nCo-authored-by: Devin <dev@example.com>\n"
        self.assertEqual(review_lines(message), {3: "unverified co-author identity"})
        self.assertEqual(strip_attribution(message), message)
        self.assertEqual(strip_attribution(message, reviewed=True), b"subject\n")

    def test_named_product_and_unrelated_prose(self) -> None:
        self.assertTrue(has_attribution(b"Generated with GitHub Copilot"))
        self.assertFalse(has_attribution(b"Fix reports generated with Python"))
        self.assertFalse(has_attribution(b"Co-authored-by: Devin Smith <devin.smith@example.org>"))

    def test_subject_and_body_are_protected(self) -> None:
        for msg in (
            b"Generated with Codex",
            b"text\nGenerated with Claude\nmore prose",
            b"subject\n\nThe output reads\nGenerated with Claude\n",
            b"subject\nGenerated with Codex",
        ):
            self.assertTrue(review_lines(msg))
            self.assertEqual(strip_attribution(msg), msg)

    def test_branded_line_without_trailing_content_matches(self) -> None:
        self.assertTrue(has_attribution(b"Ultraworked with Sisyphus\n"))
        self.assertTrue(has_attribution(b"Assisted with [Cursor]\n"))


if __name__ == "__main__":
    unittest.main()
