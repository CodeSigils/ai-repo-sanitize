"""check-the-checker for scripts/check-doc-claims.py (codocia-class checks)."""
from __future__ import annotations

import importlib.util
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import ModuleType


def _load_checker() -> ModuleType:
    script = Path(__file__).resolve().parent.parent / "scripts" / "check-doc-claims.py"
    spec = importlib.util.spec_from_file_location("check_doc_claims", script)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    assert module is not None
    spec.loader.exec_module(module)
    return module


class ClaimsTests(unittest.TestCase):
    def test_cli_root_argument(self) -> None:
        with tempfile.TemporaryDirectory() as root:
            Path(root, "README.md").write_text("see `src/missing.py`\n", encoding="utf-8")
            script = Path(__file__).resolve().parent.parent / "scripts" / "check-doc-claims.py"
            result = subprocess.run(
                [sys.executable, str(script), "--root", root],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(result.returncode, 1)
            self.assertIn("src/missing.py", result.stdout)

    @classmethod
    def setUpClass(cls) -> None:
        cls.checker = _load_checker()

    def setUp(self) -> None:
        self.tmp = Path(tempfile.mkdtemp(prefix="claims-"))
        (self.tmp / "src").mkdir()
        (self.tmp / "scripts").mkdir()
        (self.tmp / "src" / "mod.py").write_text("", encoding="utf-8")
        self.doc = self.tmp / "README.md"

    def test_existing_path_no_finding(self) -> None:
        self.doc.write_text("see `src/mod.py`\n", encoding="utf-8")
        self.assertEqual(self.checker.findings(root=self.tmp), [])

    def test_missing_path_finding(self) -> None:
        self.doc.write_text("see `src/gone.py`\n", encoding="utf-8")
        result = self.checker.findings(root=self.tmp)
        self.assertEqual(len(result), 1)
        self.assertIn("README.md", result[0])
        self.assertIn("src/gone.py", result[0])

    def test_space_token_skipped(self) -> None:
        self.doc.write_text("run `uv sync --locked`\n", encoding="utf-8")
        self.assertEqual(self.checker.findings(root=self.tmp), [])

    def test_missing_recovery_document_is_reported(self) -> None:
        self.doc.write_text(
            "```sh\ncommand\n```\nRead `docs/reference/recovery.md`", encoding="utf-8"
        )
        self.assertEqual(len(self.checker.findings(root=self.tmp)), 1)

    def test_http_token_skipped(self) -> None:
        self.doc.write_text("see `https://example.com/x`\n", encoding="utf-8")
        self.assertEqual(self.checker.findings(root=self.tmp), [])

    def test_bare_project_files_exist(self) -> None:
        (self.tmp / "pyproject.toml").write_text("", encoding="utf-8")
        (self.tmp / "uv.lock").write_text("", encoding="utf-8")
        self.doc.write_text("uses `pyproject.toml` and `uv.lock`\n", encoding="utf-8")
        self.assertEqual(self.checker.findings(root=self.tmp), [])

    def test_bare_project_file_missing(self) -> None:
        self.doc.write_text("uses `pyproject.toml`\n", encoding="utf-8")
        self.assertEqual(len(self.checker.findings(root=self.tmp)), 1)

    def test_no_false_positives_on_realistic_text(self) -> None:
        self.doc.write_text(
            "# Workflow\n"
            "`uv run ty check` and `uv run pytest` pass.\n"
            "${{ github.ref }} is the ref. See src/mod.py and src/gone.py.\n",
            encoding="utf-8",
        )
        # Plain prose paths and command spans are not claimed; only backticked
        # repo-path tokens are.
        self.assertEqual(self.checker.findings(root=self.tmp), [])

    def test_required_doc_inventory_matches_validate_docs(self) -> None:
        script = Path(__file__).resolve().parent.parent / "scripts" / "validate-docs.py"
        spec = importlib.util.spec_from_file_location("validate_docs", script)
        assert spec is not None and spec.loader is not None
        validator = importlib.util.module_from_spec(spec)
        assert validator is not None
        spec.loader.exec_module(validator)
        self.assertEqual(self.checker.REQUIRED_DOCS, validator.REQUIRED_DOCS)


if __name__ == "__main__":
    unittest.main()
