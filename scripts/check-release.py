"""Verify release archives against Git, then exercise the installed wheel offline."""

from __future__ import annotations

import argparse
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile
from email.parser import BytesParser
from pathlib import Path

from ai_repo_sanitize import __version__

ROOT = Path(__file__).resolve().parents[1]


def _isolated_environment() -> dict[str, str]:
    # The parent's repository paths and test selectors must not redirect the drills.
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "PYTEST_"))}
    env.pop("PYTHONPATH", None)
    env.update(GIT_ALLOW_PROTOCOL="file", GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
    return env


def check_metadata(raw: bytes) -> None:
    metadata = BytesParser().parsebytes(raw, headersonly=True)
    if metadata.get_all("Version") != [__version__] or metadata.get_all("Name") != [
        "ai-repo-sanitize"
    ]:
        raise ValueError("unexpected distribution name or version")


def check_archives(dist: Path, tag: str) -> Path:
    """Check the exact upload set, including files invisible to git status."""
    if tag != f"v{__version__}":
        raise ValueError(f"tag {tag!r} does not match v{__version__}")
    base = f"ai_repo_sanitize-{__version__}"
    source = dist / f"{base}.tar.gz"
    wheel = dist / f"{base}-py3-none-any.whl"
    if set(dist.glob("*")) - {dist / ".gitignore"} != {source, wheel}:
        raise ValueError("expected only the versioned source archive and wheel")
    names = subprocess.check_output(
        ["git", "ls-files", "-z"], cwd=ROOT, env=_isolated_environment()
    )
    tracked = {os.fsdecode(name) for name in names.split(b"\0") if name}
    with tarfile.open(source, "r:gz") as archive:
        expected = {f"{base}/{name}" for name in tracked | {"PKG-INFO"}}
        for entry in archive:
            if not entry.isfile() or entry.name not in expected:
                raise ValueError(f"unexpected source archive entry: {entry.name}")
            expected.remove(entry.name)
            stream = archive.extractfile(entry)
            if stream is None:
                raise ValueError(f"unreadable archive entry: {entry.name}")
            name = entry.name.removeprefix(f"{base}/")
            if name == "PKG-INFO":
                check_metadata(stream.read())
            elif stream.read() != (ROOT / name).read_bytes():
                raise ValueError(f"source content mismatch: {name}")
        if expected:
            raise ValueError(f"missing source archive entries: {sorted(expected)}")

    with zipfile.ZipFile(wheel) as package:
        modules = {name[4:] for name in tracked if name.startswith("src/")}
        metadata = f"{base}.dist-info/"
        expected = modules | {
            metadata + name
            for name in ("METADATA", "WHEEL", "entry_points.txt", "licenses/LICENSE", "RECORD")
        }
        if sorted(package.namelist()) != sorted(expected):
            raise ValueError("wheel contents differ from tracked modules and expected metadata")
        check_metadata(package.read(metadata + "METADATA"))
        for name in modules:
            if package.read(name) != (ROOT / "src" / name).read_bytes():
                raise ValueError(f"wheel content mismatch: {name}")
    return wheel


def exercise_wheel(wheel: Path) -> None:
    # The source suite can skip these fixtures. An artifact check must exercise them.
    for tool in ("git-filter-repo", "ssh-keygen"):
        if not shutil.which(tool):
            raise ValueError(f"installed-wheel checks require {tool} on PATH")
    with tempfile.TemporaryDirectory() as tmp:
        env = Path(tmp) / "env"
        python = env / "bin/python"
        cli = env / "bin/ai-repo-sanitize"
        subprocess.run(["uv", "venv", "--offline", "--python", sys.executable, env], check=True)
        subprocess.run(
            ["uv", "pip", "install", "--offline", "--python", python, "--no-deps", wheel],
            check=True,
        )
        isolated = {**_isolated_environment(), "SANITIZE_TEST_CLI": str(cli)}
        version = subprocess.check_output([cli, "--version"], cwd=tmp, env=isolated, text=True)
        if version.strip() != f"ai-repo-sanitize {__version__}":
            raise ValueError("installed CLI version mismatch")
        subprocess.run(
            [
                sys.executable,
                "-m",
                "pytest",
                "-q",
                "tests/test_release_matrix.py",
                *(
                    f"tests/test_integration.py::EndToEndRewriteTest::{case}"
                    for case in (
                        "test_redirected_git_paths_cannot_rewrite_another_clone",
                        "test_redirected_history_cannot_certify_a_different_repository",
                        "test_cli_refuses_unfinished_merge",
                        "test_cli_refuses_stash_stack",
                        "test_cli_clean_rewrite_control",
                        "test_paused_cherry_pick",
                        "test_paused_revert",
                        "test_paused_rebase",
                        "test_paused_bisect",
                        "test_hidden_ignored_file",
                        "test_hidden_submodule_edits",
                        "test_hidden_submodule_gitlink",
                        "test_hidden_submodule_gitlink_in_gitmodules",
                        "test_visible_submodule_clean_control",
                        "test_signed_merge_and_tag_publish_only_leased_branch",
                        "test_hard_stop_during_filter_restores_branches_and_tags",
                        "test_post_rewrite_marker_write_failure_preserves_previous_marker",
                        "test_push_accepted_then_error_reports_ambiguous_outcome",
                    )
                ),
            ],
            cwd=ROOT,
            env=isolated,
            check=True,
        )


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dist", type=Path, default=ROOT / "dist")
    parser.add_argument("--tag", required=True, help="prospective or actual release tag")
    args = parser.parse_args()
    wheel = check_archives(args.dist.resolve(), args.tag)
    exercise_wheel(wheel)
    print(f"check-release: PASS for {args.tag}")


if __name__ == "__main__":
    main()
