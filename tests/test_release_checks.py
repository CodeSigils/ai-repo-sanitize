"""Refuse stale versions and unwanted files before installing a release."""

from __future__ import annotations

import importlib.util
import io
import tarfile
import tempfile
import unittest
from pathlib import Path

from ai_repo_sanitize import __version__

SCRIPT = Path(__file__).resolve().parents[1] / "scripts/check-release.py"
spec = importlib.util.spec_from_file_location("check_release", SCRIPT)
assert spec is not None and spec.loader is not None
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class ReleaseChecks(unittest.TestCase):
    def test_refuse_different_tag(self) -> None:
        with self.assertRaisesRegex(ValueError, "tag"):
            release.check_archives(Path("."), "v0.0.0-wrong")

    def test_refuse_stale_metadata(self) -> None:
        with self.assertRaisesRegex(ValueError, "version"):
            release.check_metadata(b"Name: ai-repo-sanitize\nVersion: 0.0.0-wrong\n")

    def test_refuse_untracked_analysis_in_source(self) -> None:
        base = f"ai_repo_sanitize-{__version__}"
        with tempfile.TemporaryDirectory() as tmp:
            dist = Path(tmp)
            (dist / f"{base}-py3-none-any.whl").touch()
            with tarfile.open(dist / f"{base}.tar.gz", "w:gz") as archive:
                entry = tarfile.TarInfo(f"{base}/graphify-out/graph.json")
                entry.size = 2
                archive.addfile(entry, io.BytesIO(b"{}"))
            with self.assertRaisesRegex(ValueError, "unexpected source archive entry"):
                release.check_archives(dist, f"v{__version__}")
