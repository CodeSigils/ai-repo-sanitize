"""End-to-end: the guarded rewrite sequence against a local bare remote.

The whole safety arc runs for real: a scratch repository is seeded with
attribution trailers, then the pipeline is driven (check -> preview -> rewrite
with a mirror backup -> push), the remote is cloned back, and both safety
invariants are asserted (same tree, attribution gone, human co-authors kept).

Skipped where git-filter-repo is unavailable (for example the stdlib matrix
job, which has no uv/venv); the dev environment and the CI quality job install
it via the dev dependency group.
"""

from __future__ import annotations

import json
import os
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from collections.abc import Callable
from pathlib import Path
from unittest import mock

from ai_repo_sanitize import cli, git_utils, pipeline, rewrite
from ai_repo_sanitize.pipeline import RewritePlan


def _git(cwd: Path, *args: str) -> None:
    subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True, text=True)


def _cli_command() -> list[str]:
    installed = os.environ.get("SANITIZE_TEST_CLI")
    return [installed] if installed else [sys.executable, "-m", "ai_repo_sanitize.cli"]


def _filter_repo_available() -> bool:
    return shutil.which("git-filter-repo") is not None or Path(sys.executable).parent.joinpath(
        "git-filter-repo"
    ).is_file()


@unittest.skipUnless(_filter_repo_available(), "git-filter-repo is not installed")
class EndToEndRewriteTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.bare = self.root / "remote.git"
        self.work = self.root / "work"
        isolated = mock.patch.dict(os.environ, {
            **{k: v for k, v in os.environ.items() if not k.startswith("GIT_")},
            "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_ALLOW_PROTOCOL": "file",
        }, clear=True)
        isolated.start()
        self.addCleanup(isolated.stop)
        _git(self.root, "init", "--bare", "--initial-branch", "master", str(self.bare))
        _git(self.root, "clone", str(self.bare), str(self.work))
        _git(self.work, "config", "user.name", "Tester")
        _git(self.work, "config", "user.email", "t@example.com")
        (self.work / "guide.txt").write_text("first\n", encoding="utf-8")
        _git(self.work, "add", "guide.txt")
        _git(
            self.work,
            "commit",
            "-m",
            "feat: first commit",
            "-m",
            "Co-authored-by: Claude <noreply@anthropic.com>",
            "-m",
            "Ultraworked with [Sisyphus](https://sisyphuslabs.ai)",
        )
        # A human-only co-author commit that must survive the rewrite.
        (self.work / "guide.txt").write_text("first\nsecond\n", encoding="utf-8")
        _git(self.work, "add", "guide.txt")
        _git(
            self.work,
            "commit",
            "-m",
            "feat: second commit",
            "-m",
            "Co-authored-by: Pat <pat@example.com>",
        )
        _git(self.work, "push", "-u", "origin", "master")

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def _signing_key(self) -> None:
        if not shutil.which("ssh-keygen"):
            self.skipTest("ssh-keygen unavailable")
        key = self.root / "ephemeral"
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)], check=True)
        _git(self.work, "config", "gpg.format", "ssh")
        _git(self.work, "config", "user.signingkey", str(key))

    def _raw(self, *args: str) -> bytes:
        return subprocess.check_output(["git", *args], cwd=self.work)

    def _amend_preserving_time(self, *args: str) -> None:
        # Keep the mutation under test independent of a wall-clock second rolling over.
        timestamp = self._raw("show", "-s", "--format=%cI", "HEAD").decode().strip()
        with mock.patch.dict(os.environ, {"GIT_COMMITTER_DATE": timestamp}):
            _git(self.work, "commit", "--amend", *args)

    @unittest.skipUnless(os.name == "posix", "requires executable shell hooks")
    def test_message_hook_keeps_human_credit_and_ssh_signing(self) -> None:
        self._signing_key()
        hook = self.work / ".git/hooks/commit-msg"
        hook.write_text(
            f'#!/bin/sh\nexec {shlex.join(_cli_command())} check --message-file "$1"\n',
            encoding="utf-8",
        )
        hook.chmod(0o755)
        before = self._raw("rev-parse", "HEAD")
        for credit in ("Generated with Codex", "Co-authored-by: Claude <noreply@anthropic.com>"):
            with self.subTest(credit=credit):
                with self.assertRaises(subprocess.CalledProcessError) as rejected:
                    _git(self.work, "commit", "-S", "--allow-empty", "-m", "trial", "-m", credit)
                self.assertIn("contains AI attribution", rejected.exception.stderr)
                self.assertEqual(self._raw("rev-parse", "HEAD"), before)

        human = "Co-authored-by: Pat <pat@example.invalid>"
        _git(self.work, "commit", "-S", "--allow-empty", "-m", "reviewed", "-m", human)
        commit = self._raw("cat-file", "commit", "HEAD")
        headers, message = commit.split(b"\n\n", 1)
        self.assertIn(b"gpgsig -----BEGIN SSH SIGNATURE-----", headers)
        self.assertEqual(message, f"reviewed\n\n{human}\n".encode())

    def test_signature_loss_requires_explicit_approval_even_for_clean_side_branch(self) -> None:
        self._signing_key()
        _git(self.work, "checkout", "-b", "side")
        _git(self.work, "commit", "-S", "--allow-empty", "-m", "signed human message")
        _git(self.work, "checkout", "master")
        before = self._raw("show-ref")
        self.assertIn(b"gpgsig ", self._raw("cat-file", "commit", "side"))
        backup = self.root / "backup.git"
        with self.assertRaisesRegex(git_utils.GitError, "--allow-signature-loss"):
            plan = RewritePlan(self.work, "master", str(self.bare), backup, push=True)
            pipeline.run_rewrite(plan)
        with self.assertRaisesRegex(git_utils.GitError, "1 signed commit"):
            rewrite.rewrite_messages(self.work)
        self.assertFalse(backup.exists())
        self.assertEqual(self._raw("show-ref"), before)
        args = ["rewrite", "--path", str(self.work), "--allow-signature-loss"]
        self.assertEqual(cli.main(args), 0)
        self.assertNotIn(b"gpgsig ", self._raw("cat-file", "commit", "side"))
        self.assertTrue(pipeline.run_check(self.work).clean)

    def test_merge_and_shared_ancestors_preserve_unmatched_messages(self) -> None:
        _git(self.work, "checkout", "-b", "side", "HEAD~1")
        _git(self.work, "commit", "--allow-empty", "-m", "human side branch")
        _git(self.work, "checkout", "master")
        _git(self.work, "merge", "--no-ff", "-m", "human merge", "side")
        before = self._raw("cat-file", "commit", "HEAD").partition(b"\n\n")[2]
        pipeline.run_rewrite(RewritePlan(self.work, "master"))
        self.assertEqual(self._raw("rev-parse", "HEAD^2"), self._raw("rev-parse", "side"))
        self.assertEqual(self._raw("cat-file", "commit", "HEAD").partition(b"\n\n")[2], before)

    def test_signed_tag_alone_blocks_rewrite(self) -> None:
        self._signing_key()
        _git(self.work, "tag", "-s", "release", "-m", "release")
        before = self._raw("show-ref")
        with self.assertRaisesRegex(git_utils.GitError, "1 signed tag"):
            pipeline.run_rewrite(RewritePlan(self.work, "master"))
        self.assertEqual(self._raw("show-ref"), before)

    def test_signed_merge_and_tag_publish_only_leased_branch(self) -> None:
        self._signing_key()
        _git(self.work, "switch", "-c", "side", "HEAD^")
        _git(self.work, "commit", "--allow-empty", "-m", "shared side")
        _git(self.work, "switch", "master")
        _git(self.work, "merge", "-S", "--no-ff", "-m", "signed merge", "side")
        _git(self.work, "tag", "-s", "release", "-m", "preserve tag message")
        _git(self.work, "push", "origin", "master", "side", "refs/tags/release")
        _git(self.work, "switch", "-c", "local-only")
        _git(self.work, "commit", "--allow-empty", "-m", "local child")
        _git(self.work, "switch", "master")

        def remote_refs() -> dict[bytes, bytes]:
            lines = subprocess.check_output(["git", "show-ref"], cwd=self.bare).splitlines()
            return {name: oid for oid, name in (line.split() for line in lines)}

        # Explicit fixture graph, independent of the sanitizer's verification and commit map.
        graph = {
            "master^^": (), "master^": ("master^^",), "side": ("master^^",),
            "master": ("master^", "side"), "local-only": ("master",),
        }
        original = {rev: self._raw("cat-file", "commit", rev) for rev in graph}
        tag = self._raw("cat-file", "tag", "release")
        self.assertIn(b"gpgsig -----BEGIN SSH SIGNATURE-----", original["master"])
        self.assertIn(b"-----BEGIN SSH SIGNATURE-----", tag)
        before = self._local_state()
        remote = remote_refs()
        backup = self.root / "backup.git"
        refused = self._rewrite_cli(backup, "--push")
        self.assertEqual(refused.returncode, 1)
        self.assertIn("1 signed commit(s), 1 signed tag(s)", refused.stderr)
        self.assertEqual(self._local_state(), before)
        self.assertEqual(remote_refs(), remote)
        self.assertFalse(backup.exists())

        # Only the ephemeral fixture signatures may be removed.
        result = self._rewrite_cli(backup, "--push", "--allow-signature-loss")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(len(self._raw("rev-list", "--all").splitlines()), len(graph))
        for rev, parents in graph.items():
            header, _, message = original[rev].partition(b"\n\n")
            lines = header.splitlines()
            expected = [lines[0]]
            expected.extend(b"parent " + self._raw("rev-parse", p).strip() for p in parents)
            expected.extend(line for line in lines if line.startswith((b"author ", b"committer ")))
            if rev == "master^^":
                message = b"feat: first commit\n"
            self.assertEqual(self._raw("cat-file", "commit", rev),
                             b"\n".join(expected) + b"\n\n" + message)
        tip = self._raw("rev-parse", "master").strip()
        self.assertEqual(
            self._raw("cat-file", "tag", "release"),
            b"object " + tip + b"\n" + tag.partition(b"\n")[2].partition(b"-----BEGIN SSH")[0],
        )
        self.assertNotEqual(tip, remote[b"refs/heads/master"])
        self.assertEqual(remote_refs(), {**remote, b"refs/heads/master": tip})
        fresh = self.root / "fresh"
        _git(self.root, "clone", str(self.bare), str(fresh))
        self.assertEqual(self._raw("-C", str(fresh), "rev-parse", "HEAD").strip(), tip)
        self.assertEqual(self._raw("-C", str(fresh), "cat-file", "tag", "release"), tag)
        self.assertFalse(pipeline.run_check(fresh).clean)  # Old remote side and tag still match.

    def test_clean_signed_history_skips_backup_filter_and_push(self) -> None:
        pipeline.run_rewrite(RewritePlan(self.work, "master"))
        self._signing_key()
        _git(self.work, "commit", "-S", "--allow-empty", "-m", "signed")
        before = self._raw("show-ref")
        backup = self.root / "clean-backup.git"
        with mock.patch.object(rewrite, "_apply") as filtering:
            report = pipeline.run_rewrite(RewritePlan(
                self.work, "master", str(self.bare), backup, push=True
            ))
        self.assertTrue(report.skipped)
        self.assertFalse(report.pushed)
        filtering.assert_not_called()
        self.assertFalse(backup.exists())
        self.assertEqual(self._raw("show-ref"), before)

    def test_unmatched_raw_messages_survive_reparenting(self) -> None:
        root = self._raw("rev-parse", "HEAD~1").strip()
        messages = [b"no final newline", b"ref " + root + b"\n\n", b"caf\xe9\r\n \r\n", b"\n"]
        for message in messages:
            header = self._raw("cat-file", "commit", "HEAD").partition(b"\n\n")[0]
            lines = [line for line in header.split(b"\n")
                     if not line.startswith((b"parent ", b"encoding "))]
            lines.insert(1, b"parent " + self._raw("rev-parse", "HEAD").strip())
            if b"\xe9" in message:
                lines.append(b"encoding ISO-8859-1")
            oid = subprocess.check_output(
                ["git", "hash-object", "-t", "commit", "-w", "--stdin"], cwd=self.work,
                input=b"\n".join(lines) + b"\n\n" + message,
            ).strip()
            _git(self.work, "update-ref", "HEAD", oid.decode())
        _git(self.work, "tag", "-a", "note", "-m", "Generated with example")
        pipeline.run_rewrite(RewritePlan(self.work, "master"))
        for depth, expected in enumerate(reversed(messages)):
            raw = self._raw("cat-file", "commit", f"HEAD~{depth}")
            self.assertEqual(raw.partition(b"\n\n")[2], expected)
        self.assertIn(b"Generated with example", self._raw("cat-file", "tag", "note"))

    def test_unexpected_message_change_blocks_publication(self) -> None:
        original = rewrite._apply
        remote = subprocess.check_output(["git", "rev-parse", "master"], cwd=self.bare)

        def tamper(work: Path, refs: dict[str, tuple[str, str]]) -> None:
            original(work, refs)
            self._amend_preserving_time("-m", "unexpected change")
            _git(work, "update-ref", "refs/remotes/origin/master", "HEAD")

        with (
            mock.patch.object(rewrite, "_apply", side_effect=tamper),
            self.assertRaisesRegex(git_utils.GitError, "unexpected message change"),
        ):
            pipeline.run_rewrite(RewritePlan(
                self.work, "master", str(self.bare), self.root / "backup.git", push=True
            ))
        self.assertEqual(subprocess.check_output(["git", "rev-parse", "master"], cwd=self.bare),
                         remote)

    def _create_side_branch(self) -> None:
        _git(self.work, "switch", "-c", "side")
        _git(self.work, "commit", "--allow-empty", "-m", "side")
        _git(self.work, "switch", "master")

    def _start_merge(self) -> None:
        _git(self.work, "merge", "--no-ff", "--no-commit", "side")
        self.assertEqual(self._raw("rev-parse", "MERGE_HEAD"), self._raw("rev-parse", "side"))
        self.assertTrue((self.work / ".git/MERGE_MSG").read_bytes())

    def _stash_edits(self) -> None:
        for edit in ("old", "new"):
            (self.work / "guide.txt").write_text(edit, encoding="utf-8")
            _git(self.work, "stash", "push", "-m", edit)
        self.assertEqual(self._stash_contents(), [b"new", b"old"])

    def _stash_contents(self) -> list[bytes]:
        return [
            self._raw("show", f"{oid}:guide.txt")
            for oid in self._raw("stash", "list", "--format=%H").decode().splitlines()
        ]

    def _local_state(self) -> dict[str, object]:
        git_dir = self.work / ".git"
        operations = (
            "MERGE_*", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_*",
            "rebase-*/**/*", "sequencer/**/*", "AUTO_MERGE", "REBASE_HEAD",
        )
        return {
            "head": (git_dir / "HEAD").read_bytes(),
            "refs": self._raw("show-ref"),
            "operation": {
                p.relative_to(git_dir): p.read_bytes()
                for pattern in operations for p in git_dir.glob(pattern) if p.is_file()
            },
            "stash": self._raw("stash", "list", "--format=%H %gs"),
            "contents": self._stash_contents(),
            "index": (self.work / ".git/index").read_bytes(),
            "guide": (self.work / "guide.txt").read_bytes(),
            "status": self._raw("--no-optional-locks", "status", "--porcelain"),
        }

    def _rewrite_cli(self, backup: Path, *flags: str) -> subprocess.CompletedProcess[str]:
        command = _cli_command()
        return subprocess.run(
            [*command, "rewrite", "--path", str(self.work), "--remote-url", str(self.bare),
             "--backup-dir", str(backup), *flags],
            capture_output=True, text=True, check=False,
        )

    def _assert_refused(self, reason: str, *, via_cli: bool) -> None:
        before = self._local_state()
        self.assertEqual(before["status"], b"")
        self.assertFalse(pipeline.run_check(self.work).clean)
        self.assertTrue(pipeline.preview_commits(self.work))
        remote = subprocess.check_output(["git", "show-ref"], cwd=self.bare)
        backup = self.root / "backup.git"
        if via_cli:
            result = self._rewrite_cli(backup, "--push")
            self.assertEqual(result.returncode, 1, (result.stdout, result.stderr))
            self.assertIn(reason, result.stderr)
        else:
            with self.assertRaisesRegex(pipeline.PipelineError, reason):
                rewrite.rewrite_messages(self.work)
        self.assertEqual(self._local_state(), before)
        self.assertEqual(subprocess.check_output(["git", "show-ref"], cwd=self.bare), remote)
        self.assertFalse(list(self.root.glob("backup.git*")))
        self.assertFalse((self.work / ".git/filter-repo").exists())

    def test_redirected_git_paths_cannot_rewrite_another_clone(self) -> None:
        other = self.root / "other"
        _git(self.root, "clone", str(self.bare), str(other))
        alternate = self.root / "other-index"
        with mock.patch.dict(os.environ, {"GIT_INDEX_FILE": str(alternate)}):
            _git(self.work, "read-tree", "HEAD")
        for variable, path in (
            ("GIT_DIR", other / ".git"),
            ("GIT_OBJECT_DIRECTORY", other / ".git/objects"),
            ("GIT_WORK_TREE", other),
            ("GIT_COMMON_DIR", other / ".git"),
            ("GIT_INDEX_FILE", alternate),
        ):
            with self.subTest(variable=variable):
                if variable == "GIT_INDEX_FILE":
                    (self.work / "guide.txt").write_bytes(b"staged draft")
                    _git(self.work, "add", "guide.txt")
                    _git(self.work, "restore", "--source=HEAD", "--worktree", "guide.txt")
                before = self._local_state()
                other_refs = self._raw("-C", str(other), "show-ref")
                remote = self._raw("-C", str(self.bare), "show-ref")
                with mock.patch.dict(os.environ, {variable: str(path)}):
                    result = self._rewrite_cli(self.root / "backup.git", "--push")
                    self.assertEqual(result.returncode, 1)
                    self.assertIn(variable, result.stderr)
                    self.assertNotIn(str(path), result.stderr)
                    with self.assertRaisesRegex(pipeline.PipelineError, variable):
                        rewrite.rewrite_messages(self.work)
                self.assertEqual(self._local_state(), before)
                self.assertEqual(self._raw("-C", str(other), "show-ref"), other_refs)
                self.assertEqual(self._raw("-C", str(self.bare), "show-ref"), remote)
                self.assertFalse(list(self.root.glob("backup.git*")))
                for repo in (self.work, other, self.bare):
                    _git(repo, "fsck", "--full")

    def test_redirected_history_cannot_certify_a_different_repository(self) -> None:
        other = self.root / "clean"
        _git(self.root, "init", "--initial-branch", "master", str(other))
        _git(other, "-c", "user.name=Tester", "-c", "user.email=t@example.com",
             "commit", "--allow-empty", "-m", "clean")
        self.assertTrue(pipeline.run_check(other).clean)
        self.assertFalse(pipeline.run_check(self.work).clean)
        message = self.root / "message"
        message.write_bytes(b"docs: keep the file-only hook working\n")
        with mock.patch.dict(os.environ, {"GIT_DIR": str(other / ".git")}):
            for command in ("check", "preview"):
                result = subprocess.run(
                    [*_cli_command(), command, "--path", str(self.work)],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(result.returncode, 1)
                self.assertIn("GIT_DIR", result.stderr)
            subprocess.run([*_cli_command(), "check", "--message-file", str(message)], check=True)

    def test_cli_refuses_unfinished_merge(self) -> None:
        self._create_side_branch()
        self._start_merge()
        self._assert_refused("unfinished merge", via_cli=True)

    def test_helper_refuses_unfinished_merge(self) -> None:
        self._create_side_branch()
        self._start_merge()
        self._assert_refused("unfinished merge", via_cli=False)

    def test_cli_refuses_stash_stack(self) -> None:
        self._stash_edits()
        self._assert_refused("stash", via_cli=True)

    def test_helper_refuses_stash_stack(self) -> None:
        self._stash_edits()
        _git(self.work, "pack-refs", "--all")
        self._assert_refused("stash", via_cli=False)

    def _assert_both_refuse(self, reason: str) -> None:
        self._assert_refused(reason, via_cli=True)
        self._assert_refused(reason, via_cli=False)

    def test_paused_cherry_pick(self) -> None:
        self._pause_cherry_pick()
        self._assert_both_refuse("cherry-pick")

    def test_paused_cherry_pick_reftable(self) -> None:
        result = git_utils.git(self.work, "refs", "migrate", "--ref-format=reftable", check=False)
        if result.returncode:
            self.skipTest("reftable migration unavailable")
        self._pause_cherry_pick()
        self.assertFalse((self.work / ".git/CHERRY_PICK_HEAD").exists())
        self._assert_both_refuse("cherry-pick")

    def _pause_cherry_pick(self) -> None:
        # Picking the current commit again stops on an empty change.
        with self.assertRaises(subprocess.CalledProcessError):
            _git(self.work, "cherry-pick", "HEAD")
        self.assertEqual(self._raw("rev-parse", "CHERRY_PICK_HEAD"), self._raw("rev-parse", "HEAD"))

    def test_paused_revert(self) -> None:
        # Resolve the modify/delete conflict with the current file, leaving a clean index.
        with self.assertRaises(subprocess.CalledProcessError):
            _git(self.work, "revert", "--no-edit", "HEAD^")
        _git(self.work, "restore", "--source=HEAD", "--staged", "--worktree", "guide.txt")
        self.assertEqual(self._raw("rev-parse", "REVERT_HEAD"), self._raw("rev-parse", "HEAD^"))
        self._assert_both_refuse("revert")

    def test_paused_rebase(self) -> None:
        with (
            mock.patch.dict(os.environ, {"GIT_SEQUENCE_EDITOR": ":"}),
            self.assertRaises(subprocess.CalledProcessError),
        ):
            _git(self.work, "rebase", "-i", "--exec", "false", "HEAD^")
        self.assertTrue((self.work / ".git/rebase-merge").is_dir())
        self._assert_both_refuse("rebase")

    def test_paused_bisect(self) -> None:
        _git(self.work, "commit", "--allow-empty", "-m", "bad")
        _git(self.work, "push", "origin", "master")
        _git(self.work, "bisect", "start", "--no-checkout", "HEAD", "HEAD~2")
        self.assertEqual(self._raw("rev-parse", "BISECT_HEAD"), self._raw("rev-parse", "HEAD^"))
        self._assert_both_refuse("bisect")

    def _add_submodule(self) -> None:
        source = self.root / "library"
        _git(self.root, "init", "-b", "master", str(source))
        (source / "guide.txt").write_bytes(b"library guide")
        _git(source, "add", "guide.txt")
        _git(source, "-c", "user.name=Tester", "-c", "user.email=t@example.com",
             "commit", "-m", "library")
        _git(self.work, "submodule", "add", str(source), "nested")
        _git(self.work, "commit", "-m", "add nested project")
        _git(self.work, "push", "origin", "master")

    def test_hidden_submodule_edits(self) -> None:
        self._add_submodule()
        _git(self.work, "config", "submodule.nested.ignore", "dirty")
        path = self.work / "nested/guide.txt"
        path.write_bytes(b"unfinished\n")
        tip = self._raw("-C", "nested", "rev-parse", "HEAD")
        self._assert_both_refuse("submodule")
        self.assertEqual(path.read_bytes(), b"unfinished\n")
        self.assertEqual(self._raw("-C", "nested", "rev-parse", "HEAD"), tip)

    def test_hidden_submodule_gitlink(self) -> None:
        self._add_submodule()
        _git(self.work, "config", "submodule.nested.ignore", "all")
        self._assert_both_refuse("submodule")

    def test_hidden_submodule_gitlink_in_gitmodules(self) -> None:
        self._add_submodule()
        _git(self.work, "config", "--file", ".gitmodules", "submodule.nested.ignore", "all")
        _git(self.work, "commit", "-am", "hide submodule")
        _git(self.work, "push", "origin", "master")
        self._assert_both_refuse("submodule")

    def test_visible_submodule_clean_control(self) -> None:
        self._add_submodule()
        before = self._raw("ls-tree", "HEAD", "nested")
        self.assertTrue(before.startswith(b"160000 commit "))
        result = self._rewrite_cli(self.root / "backup.git")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self._raw("ls-tree", "HEAD", "nested"), before)

    def test_hidden_ignored_file(self) -> None:
        (self.work / ".git/info/exclude").write_text("private/\n", encoding="utf-8")
        path = self.work / "private" / "draft"
        path.parent.mkdir()
        path.write_bytes(b"local only\n")
        self._assert_both_refuse("ignored")
        self.assertEqual(path.read_bytes(), b"local only\n")

    def test_recheck_unfinished_merge_before_filtering(self) -> None:
        # Starting the merge after backup must not change any refs.
        self._create_side_branch()
        self._assert_late_refusal(self._start_merge, "unfinished merge")

    def test_recheck_stash_stack_before_filtering(self) -> None:
        self._assert_late_refusal(self._stash_edits, "stash")

    def _assert_late_refusal(self, introduce: Callable[[], None], reason: str) -> None:
        backup = self.root / "late.git"
        before: dict[str, object] = {}
        executable = rewrite._find_filter_repo()

        def start_after_backup() -> str:
            self.assertTrue(backup.is_dir())
            introduce()
            before.update(self._local_state())
            return executable

        remote = subprocess.check_output(["git", "show-ref"], cwd=self.bare)
        plan = RewritePlan(self.work, "master", str(self.bare), backup, push=True)
        with (
            mock.patch.object(rewrite, "_find_filter_repo", side_effect=start_after_backup),
            self.assertRaisesRegex(pipeline.PipelineError, reason),
        ):
            pipeline.run_rewrite(plan)
        self.assertEqual(self._local_state(), before)
        self.assertEqual(subprocess.check_output(["git", "show-ref"], cwd=self.bare), remote)
        self.assertFalse((self.work / ".git/filter-repo").exists())

    def test_cli_clean_rewrite_control(self) -> None:
        remote = subprocess.check_output(["git", "show-ref"], cwd=self.bare)
        head = self._raw("rev-parse", "HEAD")
        tree = self._raw("rev-parse", "HEAD^{tree}")
        result = self._rewrite_cli(self.root / "backup.git")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertNotEqual(self._raw("rev-parse", "HEAD"), head)
        self.assertEqual(self._raw("rev-parse", "HEAD^{tree}"), tree)
        self.assertEqual(
            self._raw("cat-file", "commit", "HEAD").partition(b"\n\n")[2],
            b"feat: second commit\n\nCo-authored-by: Pat <pat@example.com>\n",
        )
        self.assertEqual(
            self._raw("cat-file", "commit", "HEAD^").partition(b"\n\n")[2],
            b"feat: first commit\n",
        )
        self.assertEqual(subprocess.check_output(["git", "show-ref"], cwd=self.bare), remote)

    def test_guard_rejects_dirty_or_hidden_index_before_both_rewrite_apis(self) -> None:
        file = self.work / "guide.txt"
        before = self._raw("show-ref")
        file.write_bytes(b"pending work")
        for flag in ("ordinary", "assume-unchanged", "skip-worktree"):
            with self.subTest(flag=flag):
                if flag != "ordinary":
                    _git(self.work, "update-index", "--" + flag, "guide.txt")
                index = self._raw("ls-files", "-v", "--stage")
                with self.assertRaises(pipeline.PipelineError):
                    rewrite.rewrite_messages(self.work)
                with self.assertRaises(pipeline.PipelineError):
                    pipeline.run_rewrite(RewritePlan(self.work, "master"))
                self.assertEqual(self._raw("show-ref"), before)
                self.assertEqual(self._raw("ls-files", "-v", "--stage"), index)
                self.assertEqual(file.read_bytes(), b"pending work")
                if flag != "ordinary":
                    _git(self.work, "update-index", "--no-" + flag, "guide.txt")

    def test_main_checkout_with_linked_worktree_cannot_move_other_head(self) -> None:
        linked = self.root / "linked"
        _git(self.work, "worktree", "add", "-b", "other", str(linked))
        before = self._raw("show-ref")
        for work in (self.work, linked):
            with self.assertRaisesRegex(pipeline.PipelineError, "worktree"):
                pipeline.run_rewrite(RewritePlan(work, "master"))
            with self.assertRaisesRegex(pipeline.PipelineError, "worktree"):
                rewrite.rewrite_messages(work)
        self.assertEqual(self._raw("show-ref"), before)

    def test_target_must_be_an_exact_branch_before_backup(self) -> None:
        before = self._raw("show-ref")
        backup = self.root / "untouched.git"
        for name in ("master~1", "master^", "master@{0}", "missing"):
            with self.assertRaisesRegex(pipeline.PipelineError, "target branch"):
                pipeline.run_rewrite(RewritePlan(self.work, name, str(self.bare), backup))
            self.assertFalse(backup.exists())
            self.assertEqual(self._raw("show-ref"), before)
        _git(self.work, "branch", "topic/valid")
        self.assertTrue(pipeline.run_rewrite(RewritePlan(self.work, "topic/valid")).target_changed)

    def test_shallow_history_is_never_certified_clean(self) -> None:
        shallow = self.root / "shallow"
        _git(self.root, "clone", "--depth=1", self.bare.as_uri(), str(shallow))
        for mode in ("preview", "check"):
            self.assertEqual(cli.main([mode, "--path", str(shallow), "--format", "json"]), 1)
        with self.assertRaisesRegex(pipeline.PipelineError, "shallow"):
            rewrite.rewrite_messages(shallow)

    def test_preview_uses_object_ids_and_requires_exact_credit_decisions(self) -> None:
        import contextlib
        import io
        import json

        subject = "Fix reports generated with Python\u2028separate"
        _git(self.work, "commit", "--allow-empty", "-m", subject, "-m",
             "Co-authored-by: Devin Smith <devin.smith@example.invalid>\n"
             "Co-authored-by: Claude <person@example.invalid>")
        before = self._raw("show-ref")
        sha = self._raw("rev-parse", "HEAD").decode().strip()
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            self.assertEqual(cli.main(["preview", "--path", str(self.work), "--format", "json"]), 0)
        data = json.loads(output.getvalue())
        self.assertEqual(len(data["matching_commits"]), 2)
        self.assertIn({"sha": sha, "subject": subject}, data["matching_commits"])
        self.assertEqual(data["review_required"], [
            {"id": sha + ":4", "reason": "unverified co-author identity"}
        ])
        self.assertIn((sha, subject), pipeline.preview_commits(self.work))
        with self.assertRaisesRegex(git_utils.GitError, "review required"):
            rewrite.rewrite_messages(self.work)
        for approvals in ((), (sha + ":3",)):
            with self.assertRaises(git_utils.GitError):
                pipeline.run_rewrite(RewritePlan(self.work, "master", approve_removal=approvals))
            self.assertEqual(self._raw("show-ref"), before)
        args = ["rewrite", "--path", str(self.work), "--approve-removal", sha + ":4"]
        self.assertEqual(cli.main(args), 0)
        raw = self._raw("cat-file", "commit", "HEAD").partition(b"\n\n")[2]
        self.assertEqual(raw, subject.encode() + b"\n\nCo-authored-by: Devin Smith "
                         b"<devin.smith@example.invalid>\n")

    def test_unchanged_target_does_not_claim_publication(self) -> None:
        _git(self.work, "checkout", "--orphan", "clean")
        _git(self.work, "commit", "-m", "unrelated clean branch")
        _git(self.work, "push", "origin", "clean")
        before = self._raw("show-ref")
        backup = self.root / "not-created"
        with self.assertRaisesRegex(pipeline.PipelineError, "outside the publication target"):
            pipeline.run_rewrite(RewritePlan(self.work, "clean", str(self.bare), backup, push=True))
        self.assertFalse(backup.exists())
        self.assertEqual(self._raw("show-ref"), before)

    def test_publication_reports_affected_refs_outside_the_target(self) -> None:
        _git(self.work, "branch", "side")
        _git(self.work, "tag", "keep")
        _git(self.work, "push", "origin", "side", "keep")
        old = self._raw("rev-parse", "side")
        result = pipeline.run_rewrite(RewritePlan(
            self.work, "master", str(self.bare), self.root / "backup", push=True
        ))
        self.assertTrue(result.pushed)
        self.assertTrue(result.target_changed)
        for ref in ("refs/heads/side", "refs/tags/keep"):
            self.assertIn(ref, result.outside_target)
            self.assertEqual(subprocess.check_output(["git", "rev-parse", ref], cwd=self.bare), old)
        fresh = self.root / "full"
        _git(self.root, "clone", str(self.bare), str(fresh))
        self.assertFalse(pipeline.run_check(fresh).clean)

    def test_contributor_lookup_requires_opt_in_and_verified_github_publication(self) -> None:
        private = "https://git.example.invalid/team/private.git"
        with mock.patch.object(pipeline, "contributors_via_api") as api:
            with self.assertRaisesRegex(pipeline.PipelineError, "check-contributors"):
                pipeline.run_rewrite(RewritePlan(
                    self.work, "master", private, push=True, check_contributors=True
                ))
            pipeline.run_rewrite(RewritePlan(self.work, "master", private))
            api.assert_not_called()

    def test_reject_embedded_credentials_before_creating_backup_or_state(self) -> None:
        backup = self.root / "no-backup"
        for url in ("https://user:example@host.invalid/team/repo", "https://host.invalid/r?key=x"):
            with self.assertRaises(pipeline.PipelineError) as error:
                pipeline.run_rewrite(RewritePlan(self.work, "master", url, backup))
            self.assertNotIn(url, str(error.exception))
            self.assertFalse(backup.exists())
            self.assertFalse(backup.with_suffix(".rewrite-state.json").exists())

    def test_nudge_alone_cannot_publish_or_change_settings(self) -> None:
        before = self._raw("show-ref")
        with (
            mock.patch.object(pipeline, "toggle_default_branch") as toggle,
            self.assertRaisesRegex(pipeline.PipelineError, "requires --push"),
        ):
            pipeline.run_rewrite(RewritePlan(
                self.work, "master", "https://github.com/example/project",
                self.root / "never-created", nudge_cache=True
            ))
        toggle.assert_not_called()
        self.assertEqual(self._raw("show-ref"), before)

    def test_remote_tip_must_match_before_nudge(self) -> None:
        from ai_repo_sanitize import publish

        backup = self.root / "backup"
        with (
            mock.patch.object(pipeline, "github_target", return_value=("example", "project")),
            mock.patch.object(pipeline, "gh_available", return_value=True),
            mock.patch.object(pipeline, "toggle_default_branch") as toggle,
            mock.patch.object(pipeline, "contributors_via_api") as api,
            mock.patch.object(publish, "publish"),
            self.assertRaisesRegex(pipeline.PipelineError, "remote tip changed"),
        ):
            pipeline.run_rewrite(RewritePlan(
                self.work, "master", str(self.bare), backup, push=True, nudge_cache=True
            ))
        toggle.assert_not_called()
        api.assert_not_called()

    def test_opted_in_contributors_are_queried_only_after_push(self) -> None:
        observed_tips: list[bytes] = []

        def lookup(owner: str, name: str) -> None:
            tip = subprocess.check_output(["git", "rev-parse", "master"], cwd=self.bare)
            observed_tips.append(tip)

        with (
            mock.patch.object(pipeline, "github_target", return_value=("example", "project")),
            mock.patch.object(pipeline, "contributors_via_api", side_effect=lookup) as api,
        ):
            result = pipeline.run_rewrite(RewritePlan(
                self.work, "master", str(self.bare), self.root / "backup",
                push=True, check_contributors=True
            ))
        api.assert_called_once_with("example", "project")
        self.assertTrue(result.pushed)
        self.assertEqual(observed_tips, [self._raw("rev-parse", "master")])

    def test_author_drift_prevents_publication(self) -> None:
        original = rewrite._apply
        remote = self._raw("rev-parse", "HEAD")

        def drift(work: Path, refs: dict[str, tuple[str, str]]) -> None:
            original(work, refs)
            self._amend_preserving_time("--no-edit", "--author", "Other <o@example.invalid>")
            _git(work, "update-ref", "refs/remotes/origin/master", "HEAD")

        with (
            mock.patch.object(rewrite, "_apply", side_effect=drift),
            self.assertRaisesRegex(git_utils.GitError, "author or committer changed"),
        ):
            pipeline.run_rewrite(RewritePlan(
                self.work, "master", str(self.bare), self.root / "backup", push=True
            ))
        self.assertEqual(subprocess.check_output(["git", "rev-parse", "master"], cwd=self.bare),
                         remote)

    def test_full_sequence(self) -> None:
        # check: exactly the agent commit is flagged, nothing else.
        result = pipeline.run_check(self.work)
        self.assertEqual(result.total, 2)
        self.assertEqual(len(result.offending), 1)
        self.assertFalse(result.clean)

        # preview: one commit would change.
        self.assertEqual(len(pipeline.preview_commits(self.work)), 1)

        # rewrite with a mirror backup and a push to the local bare remote.
        backup = self.root / "backup.git"
        plan = RewritePlan(
            work_dir=self.work,
            branch="master",
            remote_url=str(self.bare),
            backup_dir=backup,
            push=True,
        )
        report = pipeline.run_rewrite(plan)

        self.assertTrue(report.pushed)
        self.assertIsNotNone(report.before_tree)
        self.assertEqual(report.before_tree, report.after_tree)
        self.assertEqual(report.residual, [])
        self.assertTrue(backup.is_dir())  # escape hatch existed before the push
        state_path = backup.with_name(backup.name + ".rewrite-state.json")
        self.assertTrue(state_path.exists(), state_path)
        import json
        state = json.loads(state_path.read_text(encoding="utf-8"))
        self.assertEqual(state["version"], 1)
        self.assertEqual(state["phase"], "completed")
        self.assertTrue(state["pushed"])
        self.assertEqual(state["branch"], "master")
        self.assertEqual(state["remote_url"], str(self.bare))
        self.assertEqual(state["work_dir"], str(self.work.resolve()))
        self.assertEqual(state["backup_dir"], str(backup.resolve()))
        self.assertIsNotNone(state.get("verified_tip"))
        self.assertIsNotNone(state.get("expected_remote"))
        self.assertIsNotNone(state.get("before_tree"))
        self.assertEqual(state.get("after_tree"), state.get("before_tree"))

        # The rewritten remote: agent attribution gone, human co-author kept,
        # tree identical to the pre-rewrite tree.
        probe = self.root / "probe"
        _git(self.root, "clone", str(self.bare), str(probe))
        log = subprocess.run(
            ["git", "log", "--format=%B"], cwd=probe, capture_output=True, text=True, check=True
        ).stdout
        self.assertNotIn("Co-authored-by: Claude", log)
        self.assertNotIn("Ultraworked", log)
        self.assertIn("Co-authored-by: Pat <pat@example.com>", log)
        tree = subprocess.run(
            ["git", "rev-parse", "master^{tree}"],
            cwd=probe,
            capture_output=True,
            text=True,
            check=True,
        ).stdout.strip()
        self.assertEqual(tree, report.after_tree)

    def test_backup_preserves_local_only_refs(self) -> None:
        _git(self.work, "checkout", "-b", "local-only")
        _git(self.work, "commit", "--allow-empty", "-m", "local", "-m",
             "Co-authored-by: Claude <noreply@anthropic.com>")
        old = git_utils.git(self.work, "rev-parse", "HEAD").stdout.strip()
        _git(self.work, "checkout", "master")
        backup = self.root / "backup-local.git"
        pipeline.run_rewrite(RewritePlan(work_dir=self.work, branch="master",
                                        remote_url=str(self.bare), backup_dir=backup))
        saved = git_utils.git(backup, "rev-parse", "refs/sanitize-backup/heads/local-only")
        self.assertEqual(saved.stdout.strip(), old)
        self.assertNotEqual(git_utils.git(self.work, "rev-parse", "local-only").stdout.strip(), old)

    def test_ref_added_after_backup_is_not_rewritten(self) -> None:
        preview = git_utils.preview_matches

        def add_ref(work: Path) -> list[tuple[str, str]]:
            result = preview(work)
            _git(work, "branch", "added-after-backup")
            return result

        old = git_utils.git(self.work, "rev-parse", "master").stdout.strip()
        with (
            mock.patch.object(git_utils, "preview_matches", side_effect=add_ref),
            self.assertRaisesRegex(git_utils.GitError, "refs changed after backup"),
        ):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work, branch="master", remote_url=str(self.bare),
                backup_dir=self.root / "backup-drift.git",
            ))
        self.assertEqual(git_utils.git(self.work, "rev-parse", "master").stdout.strip(), old)
        added = git_utils.git(self.work, "rev-parse", "added-after-backup").stdout.strip()
        self.assertEqual(added, old)

    def test_push_does_not_follow_local_tags(self) -> None:
        _git(self.work, "tag", "-a", "local-only", "-m", "local tag")
        _git(self.work, "config", "push.followTags", "true")
        pipeline.run_rewrite(RewritePlan(work_dir=self.work, branch="master",
                                        remote_url=str(self.bare),
                                        backup_dir=self.root / "backup-tags.git", push=True))
        tag = git_utils.git(self.bare, "show-ref", "--verify", "refs/tags/local-only", check=False)
        self.assertNotEqual(tag.returncode, 0)

    def test_rewrite_without_backup_does_not_emit_phase_marker(self) -> None:
        plan = RewritePlan(work_dir=self.work, branch="master")
        report = pipeline.run_rewrite(plan)

        self.assertFalse(report.pushed)
        self.assertEqual(report.before_tree, report.after_tree)
        self.assertEqual(report.residual, [])
        self.assertEqual([], [p.name for p in self.root.rglob("*.rewrite-state.json")])

    def test_rewrite_with_backup_no_push_records_completed_marker(self) -> None:
        backup = self.root / "backup-no-push.git"
        report = pipeline.run_rewrite(RewritePlan(
            work_dir=self.work,
            branch="master",
            remote_url=str(self.bare),
            backup_dir=backup,
        ))

        self.assertFalse(report.pushed)
        self.assertEqual(report.before_tree, report.after_tree)
        self.assertEqual(report.residual, [])
        self.assertTrue(backup.is_dir())
        state_path = backup.with_name(backup.name + ".rewrite-state.json")
        self.assertTrue(state_path.exists(), state_path)
        import json
        state = json.loads(state_path.read_text(encoding="utf-8"))
        self.assertEqual(state["version"], 1)
        self.assertEqual(state["phase"], "completed")
        self.assertFalse(state["pushed"])
        self.assertIsNotNone(state.get("verified_tip"))
        self.assertEqual(state["branch"], "master")
        self.assertEqual(state["remote_url"], str(self.bare))
        self.assertEqual(state["work_dir"], str(self.work.resolve()))
        self.assertEqual(state["backup_dir"], str(backup.resolve()))
        self.assertEqual(state["before_tree"], report.before_tree)
        self.assertEqual(state["after_tree"], report.after_tree)
        self.assertIsNone(state.get("expected_remote"))

    def test_rewrite_failure_after_backup_leaves_backup_ready_marker(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        fake = self.root / "fakebin-filter-fail"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            "#!/bin/sh\n"
            "echo 'simulated filter-repo failure' >&2\n"
            "exit 17\n",
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment["PATH"] = str(fake) + os.pathsep + environment.get("PATH", "")
        backup = self.root / "backup-rewrite-fail.git"
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup)],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertTrue(backup.is_dir())
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        state_path = backup.with_name(backup.name + ".rewrite-state.json")
        self.assertTrue(state_path.exists(), state_path)
        import json
        state = json.loads(state_path.read_text(encoding="utf-8"))
        self.assertEqual(state["version"], 1)
        self.assertEqual(state["phase"], "backup-ready")
        self.assertEqual(state["branch"], "master")
        self.assertEqual(state["remote_url"], str(self.bare))
        self.assertEqual(state["work_dir"], str(self.work.resolve()))
        self.assertEqual(state["backup_dir"], str(backup.resolve()))
        self.assertIsNotNone(state.get("before_tree"))
        self.assertIsNone(state.get("expected_remote"))

    def test_existing_rewrite_state_marker_or_temp_refuses_before_backup(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        backup = self.root / "backup-existing-marker.git"
        marker = self.root / "backup-existing-marker.git.rewrite-state.json"
        marker.write_text('{"stale":true}\n', encoding="utf-8")
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("rewrite recovery state marker already exists", result.stderr)
        self.assertFalse(backup.exists())
        self.assertEqual(marker.read_text(encoding="utf-8"), '{"stale":true}\n')
        for repository in (self.work / ".git", self.bare):
            tip = subprocess.run(
                ["git", "--git-dir", str(repository), "rev-parse", "refs/heads/master"],
                capture_output=True, text=True, check=True,
            ).stdout.strip()
            self.assertEqual(tip, original)

        marker.unlink()
        tmp = self.root / "backup-existing-marker.git.rewrite-state.json.tmp"
        tmp.write_text("stale tmp\n", encoding="utf-8")
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("rewrite recovery state marker temp path already exists", result.stderr)
        self.assertFalse(backup.exists())
        self.assertEqual(tmp.read_text(encoding="utf-8"), "stale tmp\n")

        tmp.unlink()
        outside = self.root / "outside.txt"
        outside.write_text("keep\n", encoding="utf-8")
        marker.symlink_to(outside)
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("rewrite recovery state marker already exists", result.stderr)
        self.assertFalse(backup.exists())
        self.assertTrue(marker.is_symlink())
        self.assertEqual(outside.read_text(encoding="utf-8"), "keep\n")

    def test_initial_marker_write_failure_refuses_before_rewrite(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        backup = self.root / "backup-marker-fail.git"
        temporary_marker = self.root / "backup-marker-fail.git.rewrite-state.json.tmp"
        temporary_marker.mkdir()
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertTrue(
            "rewrite recovery state marker temp path already exists" in result.stderr
            or "could not write rewrite state" in result.stderr,
            (result.stdout, result.stderr),
        )
        self.assertNotIn("Traceback", result.stderr)
        if backup.exists():
            for repository in (self.work / ".git", self.bare, backup):
                tip = subprocess.run(
                    ["git", "--git-dir", str(repository), "rev-parse", "refs/heads/master"],
                    capture_output=True, text=True, check=True,
                ).stdout.strip()
                self.assertEqual(tip, original)
        else:
            for repository in (self.work / ".git", self.bare):
                tip = subprocess.run(
                    ["git", "--git-dir", str(repository), "rev-parse", "refs/heads/master"],
                    capture_output=True, text=True, check=True,
                ).stdout.strip()
                self.assertEqual(tip, original)
        self.assertTrue(temporary_marker.is_dir())
        self.assertFalse(backup.with_name(backup.name + ".rewrite-state.json").exists())

    def _recovery_snapshot(self) -> bytes:
        _git(self.work, "tag", "-a", "checkpoint", "-m", "preserve this tag")
        _git(self.work, "branch", "local-only", "HEAD^")
        return self._raw("show-ref", "--heads", "--tags")

    def _assert_restore(self, backup: Path, expected: bytes) -> None:
        _git(backup, "fsck", "--full", "--no-reflogs")
        restored = self.root / "restored.git"
        _git(self.root, "init", "--bare", "--initial-branch", "master", str(restored))
        _git(restored, "fetch", "--no-tags", str(backup),
             "refs/sanitize-backup/heads/*:refs/heads/*",
             "refs/sanitize-backup/tags/*:refs/tags/*")
        _git(restored, "fsck", "--full", "--no-reflogs")
        self.assertEqual(subprocess.check_output(["git", "show-ref"], cwd=restored), expected)

    @unittest.skipUnless(os.name == "posix", "requires an isolated POSIX process group")
    def test_hard_stop_during_filter_restores_branches_and_tags(self) -> None:
        import json

        expected = self._recovery_snapshot()
        remote = subprocess.check_output(["git", "show-ref"], cwd=self.bare)
        original = self._raw("rev-parse", "HEAD")
        backup = self.root / "backup.git"
        done = self.root / "imported"
        wrapper = self.root / "git"
        # Pause after the real import updates refs, before filter-repo can finish.
        wrapper.write_text(
            '#!/bin/sh\nfor arg in "$@"; do if [ "$arg" = fast-import ]; then\n'
            '  "$REAL_GIT" "$@" || exit $?\n'
            '  : > "$IMPORTED"\n  exec sleep 30\nfi; done\nexec "$REAL_GIT" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        env = {
            **os.environ, "PATH": str(self.root) + os.pathsep + os.environ["PATH"],
            "REAL_GIT": str(shutil.which("git")), "IMPORTED": str(done),
        }
        process = subprocess.Popen(
            [*_cli_command(), "rewrite", "--path", str(self.work), "--remote-url",
             str(self.bare), "--backup-dir", str(backup), "--push"],
            start_new_session=True, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        )
        try:
            deadline = time.monotonic() + 15
            while not done.exists() and process.poll() is None and time.monotonic() < deadline:
                time.sleep(0.01)
        finally:
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGKILL)
            _, stderr = process.communicate(timeout=10)
        self.assertTrue(done.exists(), stderr)
        self.assertEqual(process.returncode, -signal.SIGKILL)
        self.assertNotEqual(self._raw("rev-parse", "HEAD"), original)
        self.assertEqual(subprocess.check_output(["git", "show-ref"], cwd=self.bare), remote)
        state = json.loads(pipeline._state_path(backup).read_bytes())
        self.assertEqual(state["phase"], "backup-ready")
        self.assertEqual(state["expected_remote"], original.decode().strip())
        self._assert_restore(backup, expected)

    def test_post_rewrite_marker_write_failure_preserves_previous_marker(self) -> None:
        import json

        expected = self._recovery_snapshot()
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fake-post-rewrite-marker"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\n"$TEST_FILTER" "$@" || exit $?\n'
            'mkdir "$TEST_MARKER_TMP" || exit $?\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        backup = self.root / "backup-post-rewrite-marker.git"
        temporary_marker = self.root / "backup-post-rewrite-marker.git.rewrite-state.json.tmp"
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_FILTER": executable, "TEST_MARKER_TMP": str(temporary_marker),
        })
        result = subprocess.run(
            [*_cli_command(), "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn(
            "could not write rewrite state for phase 'rewritten-unverified'", result.stderr,
        )
        self.assertNotIn("Traceback", result.stderr)
        local = subprocess.run(
            ["git", "rev-parse", "refs/heads/master"], cwd=self.work,
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertNotEqual(local, original)
        for repository in (self.bare, backup):
            tip = subprocess.run(
                ["git", "--git-dir", str(repository), "rev-parse", "refs/heads/master"],
                capture_output=True, text=True, check=True,
            ).stdout.strip()
            self.assertEqual(tip, original)
        state = json.loads(backup.with_name(backup.name + ".rewrite-state.json").read_text())
        self.assertEqual(state["phase"], "backup-ready")
        self.assertEqual(state["expected_remote"], original)
        self.assertTrue(temporary_marker.is_dir())
        self._assert_restore(backup, expected)

    def test_filter_failure_after_local_rewrite_leaves_backup_ready_marker(self) -> None:
        import json

        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fake-filter-after-rewrite"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\n"$TEST_FILTER" "$@" || exit $?\n'
            'echo "simulated failure after filter" >&2\nexit 17\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_FILTER": executable,
        })
        backup = self.root / "backup-after-filter.git"
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("simulated failure after filter", result.stderr)
        local = subprocess.run(
            ["git", "rev-parse", "refs/heads/master"], cwd=self.work,
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertNotEqual(local, original)
        for repository in (self.bare, backup):
            tip = subprocess.run(
                ["git", "--git-dir", str(repository), "rev-parse", "refs/heads/master"],
                capture_output=True, text=True, check=True,
            ).stdout.strip()
            self.assertEqual(tip, original)
        state = json.loads(backup.with_name(backup.name + ".rewrite-state.json").read_text())
        self.assertEqual(state["phase"], "backup-ready")
        self.assertEqual(state["expected_remote"], original)

    def test_verification_failure_after_rewrite_leaves_rewritten_unverified_marker(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        backup = self.root / "backup-verify-fail.git"
        with (
            mock.patch(
                "ai_repo_sanitize.pipeline.verify.residual_commits",
                return_value=[("deadbeef", b"Co-authored-by: Claude <noreply@anthropic.com>\n")],
            ),
            self.assertRaisesRegex(pipeline.PipelineError, "attribution still present"),
        ):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work,
                branch="master",
                remote_url=str(self.bare),
                backup_dir=backup,
            ))
        self.assertTrue(backup.is_dir())
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        state_path = backup.with_name(backup.name + ".rewrite-state.json")
        self.assertTrue(state_path.exists(), state_path)
        import json
        state = json.loads(state_path.read_text(encoding="utf-8"))
        self.assertEqual(state["version"], 1)
        self.assertEqual(state["phase"], "rewritten-unverified")
        self.assertEqual(state["branch"], "master")
        self.assertEqual(state["remote_url"], str(self.bare))
        self.assertEqual(state["work_dir"], str(self.work.resolve()))
        self.assertEqual(state["backup_dir"], str(backup.resolve()))
        self.assertIsNotNone(state.get("before_tree"))
        self.assertIsNone(state.get("expected_remote"))

    def test_nudge_rejects_non_github_remote_before_backup(self) -> None:
        backup = self.root / "nudge-invalid.git"
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        with self.assertRaisesRegex(pipeline.PipelineError, "github.com"):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work, branch="master", remote_url=str(self.bare),
                backup_dir=backup, nudge_cache=True,
            ))
        self.assertFalse(backup.exists())
        after = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, before)

    def test_nudge_rejects_backup_from_different_api_target(self) -> None:
        real_git = git_utils.git

        def clone_local(
            cwd: Path, *args: str, check: bool = True
        ) -> subprocess.CompletedProcess[str]:
            if args and args[0] == "clone":
                return real_git(
                    cwd, "clone", "--mirror", "--", str(self.bare), args[-1], check=check
                )
            return real_git(cwd, *args, check=check)

        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        with (
            mock.patch.object(pipeline, "gh_available", return_value=True),
            mock.patch.object(git_utils, "git", side_effect=clone_local),
            self.assertRaisesRegex(pipeline.PipelineError, "backup source does not match"),
        ):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work, branch="master", remote_url="https://github.com/owner/repo",
                backup_dir=self.root / "nudge-mismatch.git", nudge_cache=True, push=True,
            ))
        after = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, before)

    def test_nudge_failure_records_nudge_started_marker(self) -> None:
        from ai_repo_sanitize import publish

        real_git = git_utils.git

        def clone_local(
            cwd: Path, *args: str, check: bool = True
        ) -> subprocess.CompletedProcess[str]:
            if args and args[0] == "clone":
                return real_git(
                    cwd, "clone", "--mirror", "--", str(self.bare), args[-1], check=check
                )
            return real_git(cwd, *args, check=check)

        backup = self.root / "nudge-marker.git"
        with (
            mock.patch.object(pipeline, "gh_available", return_value=True),
            mock.patch.object(git_utils, "git", side_effect=clone_local),
            mock.patch.object(publish, "origin_url", return_value="https://github.com/owner/repo.git"),
            mock.patch.object(publish, "verify_origin"),
            mock.patch.object(publish, "add_origin"),
            mock.patch.object(pipeline, "contributors_via_api", side_effect=RuntimeError("skip")),
            mock.patch.object(
                pipeline,
                "toggle_default_branch",
                side_effect=git_utils.GitError("scratch push failed; outcome may be unknown"),
            ),
            self.assertRaisesRegex(git_utils.GitError, "outcome may be unknown"),
        ):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work,
                branch="master",
                remote_url="https://github.com/owner/repo",
                backup_dir=backup,
                nudge_cache=True, push=True,
            ))
        state_path = backup.with_name(backup.name + ".rewrite-state.json")
        self.assertTrue(state_path.exists(), state_path)
        import json
        state = json.loads(state_path.read_text(encoding="utf-8"))
        self.assertEqual(state["version"], 1)
        self.assertEqual(state["phase"], "nudge-started")
        self.assertEqual(state["branch"], "master")
        self.assertEqual(state["remote_url"], "https://github.com/owner/repo")
        self.assertEqual(state["work_dir"], str(self.work.resolve()))
        self.assertEqual(state["backup_dir"], str(backup.resolve()))
        self.assertTrue(state["pushed"])
        self.assertIsNotNone(state.get("verified_tip"))
        self.assertIsNotNone(state.get("expected_remote"))
        self.assertIsNotNone(state.get("before_tree"))
        self.assertEqual(state.get("after_tree"), state.get("before_tree"))

    def test_push_refuses_mismatched_destination_before_rewrite(self) -> None:
        other = self.root / "other.git"
        _git(self.root, "init", "--bare", "--initial-branch", "master", str(other))
        _git(self.work, "remote", "set-url", "--push", "origin", str(other))
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        with self.assertRaisesRegex(git_utils.GitError, "URLs must match"):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work, branch="master", remote_url=str(self.bare),
                backup_dir=self.root / "backup-mismatch.git", push=True,
            ))
        after = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, before)

    def test_push_rejects_relative_remote_before_backup(self) -> None:
        backup = self.root / "backup-relative.git"
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        with self.assertRaisesRegex(pipeline.PipelineError, "absolute local path"):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work, branch="master", remote_url="../remote.git",
                backup_dir=backup, push=True,
            ))
        self.assertFalse(backup.exists())
        after = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, before)

    def test_push_refuses_unsynced_local_tip_before_rewrite(self) -> None:
        _git(self.work, "commit", "--allow-empty", "-m", "local-only")
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        with self.assertRaisesRegex(
            pipeline.PipelineError, "does not match the backed-up remote tip"
        ):
            pipeline.run_rewrite(RewritePlan(
                work_dir=self.work, branch="master", remote_url=str(self.bare),
                backup_dir=self.root / "backup-unsynced.git", push=True,
            ))
        after = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, before)

    def test_backup_lease_refuses_remote_advance_during_rewrite(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        other = self.root / "other-work"
        _git(self.root, "clone", str(self.bare), str(other))
        _git(other, "config", "user.name", "Tester")
        _git(other, "config", "user.email", "t@example.com")
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "lease-bin"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\n"$TEST_FILTER" "$@" || exit $?\n'
            'git -C "$TEST_OTHER" commit --allow-empty -qm concurrent || exit $?\n'
            'git -C "$TEST_OTHER" push -q origin master\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_FILTER": executable, "TEST_OTHER": str(other),
        })
        backup = self.root / "backup-lease.git"
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], env=environment, capture_output=True, text=True, check=False,
        )
        self.assertEqual(result.returncode, 1, (result.stdout, result.stderr))
        self.assertIn("git push failed", result.stderr)
        concurrent = subprocess.run(
            ["git", "-C", str(other), "rev-parse", "HEAD"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertNotEqual(concurrent, original)
        for repository, expected in ((self.bare, concurrent), (backup, original)):
            actual = subprocess.run(
                ["git", "--git-dir", str(repository), "rev-parse", "refs/heads/master"],
                capture_output=True, text=True, check=True,
            ).stdout.strip()
            self.assertEqual(actual, expected)

    def test_push_failure_after_rewrite_leaves_remote_unchanged(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        real_git = shutil.which("git")
        self.assertIsNotNone(real_git)
        fake = self.root / "fake-push-fail"
        fake.mkdir()
        wrapper = fake / "git"
        wrapper.write_text(
            '#!/bin/sh\nfor arg in "$@"; do if [ "$arg" = "push" ]; then '
            'echo "simulated push failure" >&2; exit 23; fi; done\n'
            'exec "$TEST_GIT" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_GIT": str(real_git),
        })
        backup = self.root / "backup-push-fail.git"
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("git push failed", result.stderr)
        remote = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote, original)
        backup_tip = subprocess.run(
            ["git", "--git-dir", str(backup), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(backup_tip, original)
        local = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertNotEqual(local, original)
        log = subprocess.run(
            ["git", "-C", str(self.work), "log", "--format=%B"],
            capture_output=True, text=True, check=True,
        ).stdout
        self.assertNotIn("Co-authored-by: Claude", log)
        self.assertNotIn("Ultraworked", log)
        self.assertIn("Co-authored-by: Pat <pat@example.com>", log)
        state_path = backup.with_name(backup.name + ".rewrite-state.json")
        self.assertTrue(state_path.exists(), state_path)
        import json
        state = json.loads(state_path.read_text(encoding="utf-8"))
        self.assertEqual(state["version"], 1)
        self.assertEqual(state["phase"], "publish-started")
        self.assertEqual(state["branch"], "master")
        self.assertEqual(state["remote_url"], str(self.bare))
        self.assertEqual(state["work_dir"], str(self.work.resolve()))
        self.assertEqual(state["backup_dir"], str(backup.resolve()))
        self.assertEqual(state["expected_remote"], original)
        self.assertEqual(state["verified_tip"], local)
        self.assertEqual(state["before_tree"], state["after_tree"])

    def test_push_accepted_then_error_reports_ambiguous_outcome(self) -> None:
        import json

        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        _git(self.work, "switch", "-c", "local-only")
        _git(self.work, "commit", "--allow-empty", "-m", "local child")
        local_tip = self._raw("rev-parse", "HEAD")
        _git(self.work, "switch", "master")
        real_git = shutil.which("git")
        self.assertIsNotNone(real_git)
        fake = self.root / "fake-ambiguous-push"
        fake.mkdir()
        wrapper = fake / "git"
        wrapper.write_text(
            '#!/bin/sh\nfor arg in "$@"; do if [ "$arg" = "push" ]; then '
            'printf "push\\n" >> "$TEST_PUSH_LOG"; "$TEST_GIT" "$@" || exit $?; '
            'echo "simulated lost response" >&2; exit 23; fi; done\n'
            'exec "$TEST_GIT" "$@"\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        log = self.root / "push-attempts"
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_GIT": str(real_git), "TEST_PUSH_LOG": str(log),
        })
        backup = self.root / "backup-ambiguous-push.git"
        command = _cli_command()
        result = subprocess.run(
            [*command, "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("outcome may be unknown", result.stderr)
        self.assertEqual(log.read_text(encoding="utf-8").splitlines(), ["push"])
        state = json.loads(backup.with_name(backup.name + ".rewrite-state.json").read_text())
        remote = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(state["phase"], "publish-started")
        self.assertEqual(state["expected_remote"], original)
        self.assertNotEqual(remote, original)
        self.assertEqual(remote, state["verified_tip"])

        fresh = self.root / "fresh"
        _git(self.root, "clone", str(self.bare), str(fresh))
        subprocess.run([*command, "check", "--path", str(fresh)], check=True, capture_output=True)
        _git(backup, "fsck", "--full", "--no-reflogs")
        restored = self.root / "restored.git"
        _git(self.root, "init", "--bare", "--initial-branch", "master", str(restored))
        _git(restored, "fetch", "--no-tags", str(backup),
             "refs/sanitize-backup/heads/*:refs/heads/*")
        self.assertEqual(subprocess.check_output(
            ["git", "rev-parse", "local-only"], cwd=restored
        ), local_tip)
        self.assertEqual(subprocess.check_output(
            ["git", "rev-parse", "master"], cwd=restored, text=True
        ).strip(), original)
        _git(restored, "fsck", "--full")

    def test_post_push_marker_failure_preserves_publish_started(self) -> None:
        import json

        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        real_git = shutil.which("git")
        self.assertIsNotNone(real_git)
        fake = self.root / "fake-post-push-marker"
        fake.mkdir()
        wrapper = fake / "git"
        wrapper.write_text(
            '#!/bin/sh\nfor arg in "$@"; do if [ "$arg" = "push" ]; then '
            'printf "push\\n" >> "$TEST_PUSH_LOG"; "$TEST_GIT" "$@" || exit $?; '
            'mkdir "$TEST_MARKER_TMP" || exit $?; exit 0; fi; done\n'
            'exec "$TEST_GIT" "$@"\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        backup = self.root / "backup-post-push-marker.git"
        temporary_marker = self.root / "backup-post-push-marker.git.rewrite-state.json.tmp"
        log = self.root / "post-push-attempts"
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_GIT": str(real_git), "TEST_PUSH_LOG": str(log),
            "TEST_MARKER_TMP": str(temporary_marker),
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir", str(backup),
             "--push"], env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("could not write rewrite state for phase 'pushed'", result.stderr)
        self.assertIn("inspect the backup, worktree and remote", result.stderr)
        self.assertEqual(log.read_text(encoding="utf-8").splitlines(), ["push"])
        state = json.loads(backup.with_name(backup.name + ".rewrite-state.json").read_text())
        remote = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        backup_tip = subprocess.run(
            ["git", "--git-dir", str(backup), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(state["phase"], "publish-started")
        self.assertEqual(state["expected_remote"], original)
        self.assertNotEqual(remote, original)
        self.assertEqual(state["verified_tip"], remote)
        self.assertEqual(backup_tip, original)
        self.assertTrue(temporary_marker.is_dir())

    def test_replacement_added_before_filter_is_not_published_or_lost(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        replacement = subprocess.run(
            ["git", "commit-tree", tree, "-m", "replacement", "-m", "Co-authored-by: Claude"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\ngit update-ref "refs/replace/$TEST_ORIGINAL" "$TEST_REPLACEMENT" '
            '|| exit $?\nexec "$TEST_FILTER" "$@"\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_ORIGINAL": before,
            "TEST_REPLACEMENT": replacement,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        remote = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote, before)
        preserved = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "--verify", f"refs/replace/{before}"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(preserved, replacement)

    def test_non_replacement_ref_added_during_filter_is_not_published_or_lost(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        injected = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-ref"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\ngit update-ref "refs/heads/injected" "$TEST_INJECTED" || exit $?\n'
            'exec "$TEST_FILTER" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_INJECTED": injected,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "ref-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("unexpected ref changes detected during rewrite", result.stderr)
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_injected = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify", "refs/heads/injected"],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_injected.returncode, 0)
        local_injected = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "--verify", "refs/heads/injected"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(local_injected, injected)

    def test_tag_ref_added_during_filter_is_not_published_or_lost(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        injected = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-tag"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\ngit update-ref "refs/tags/injected" "$TEST_INJECTED" || exit $?\n'
            'exec "$TEST_FILTER" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_INJECTED": injected,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "tag-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("unexpected ref changes detected during rewrite", result.stderr)
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_tag = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify", "refs/tags/injected"],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_tag.returncode, 0)
        local_tag = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "--verify", "refs/tags/injected"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(local_tag, injected)

    def test_note_ref_added_during_filter_is_not_published_or_lost(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        injected = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-note"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\ngit update-ref "refs/notes/injected" "$TEST_INJECTED" || exit $?\n'
            'exec "$TEST_FILTER" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_INJECTED": injected,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "note-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("unexpected ref changes detected during rewrite", result.stderr)
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_note = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify", "refs/notes/injected"],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_note.returncode, 0)
        local_note = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "--verify", "refs/notes/injected"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(local_note, injected)

    def test_remote_tracking_ref_added_during_filter_is_not_published_or_lost(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        injected = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-remote-ref"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\ngit update-ref "refs/remotes/origin/injected" "$TEST_INJECTED" || exit $?\n'
            'exec "$TEST_FILTER" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_INJECTED": injected,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "remote-ref-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("unexpected ref changes detected during rewrite", result.stderr)
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_injected = subprocess.run(
            [
                "git", "--git-dir", str(self.bare), "rev-parse", "--verify",
                "refs/remotes/origin/injected",
            ],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_injected.returncode, 0)
        local_injected = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "--verify", "refs/remotes/origin/injected"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(local_injected, injected)

    def test_custom_ref_added_during_filter_is_not_published_or_lost(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        injected = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-custom-ref"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\ngit update-ref "refs/keep-around/injected" "$TEST_INJECTED" || exit $?\n'
            'exec "$TEST_FILTER" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_INJECTED": injected,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "custom-ref-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("unexpected ref changes detected during rewrite", result.stderr)
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_injected = subprocess.run(
            [
                "git", "--git-dir", str(self.bare), "rev-parse", "--verify",
                "refs/keep-around/injected",
            ],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_injected.returncode, 0)
        local_injected = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "--verify", "refs/keep-around/injected"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(local_injected, injected)

    def test_benign_ref_added_during_filter_is_refused(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        injected = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late benign"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-benign-ref"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\ngit update-ref "refs/heads/benign-injected" "$TEST_INJECTED" || exit $?\n'
            'exec "$TEST_FILTER" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_INJECTED": injected,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "benign-ref-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("unexpected ref", result.stderr.lower())
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_injected = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/benign-injected"],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_injected.returncode, 0)
        local_injected = subprocess.run(
            ["git", "-C", str(self.work), "rev-parse", "--verify", "refs/heads/benign-injected"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(local_injected, injected)

    def test_benign_ref_deleted_during_filter_is_refused(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        subprocess.run(
            ["git", "-C", str(self.work), "update-ref", "refs/heads/keep-me", before],
            check=True,
        )
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-deleted-ref"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\n"$TEST_FILTER" "$@" || exit $?\n'
            'git update-ref -d "refs/heads/keep-me" || exit $?\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "deleted-ref-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("unexpected ref changes detected during rewrite", result.stderr)
        self.assertIn("deleted refs/heads/keep-me", result.stderr)
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_deleted = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify", "refs/heads/keep-me"],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_deleted.returncode, 0)

    def test_symbolic_ref_change_during_filter_is_refused(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        subprocess.run(
            ["git", "update-ref", "refs/heads/keep-me", before], cwd=self.work, check=True,
        )
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-symbolic-ref"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\n"$TEST_FILTER" "$@" || exit $?\n'
            'git symbolic-ref refs/heads/keep-me refs/heads/master || exit $?\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "symbolic-ref-race-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        self.assertIn("changed refs/heads/keep-me", result.stderr)
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        symbolic_target = subprocess.run(
            ["git", "symbolic-ref", "refs/heads/keep-me"], cwd=self.work,
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(symbolic_target, "refs/heads/master")

    def test_corrupted_injected_object_during_filter_fails_closed(self) -> None:
        before = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        injected = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude"],
            cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        executable = shutil.which("git-filter-repo") or str(
            Path(sys.executable).parent / "git-filter-repo"
        )
        fake = self.root / "fakebin-corrupt-object"
        fake.mkdir()
        wrapper = fake / "git-filter-repo"
        wrapper.write_text(
            '#!/bin/sh\n'
            'git update-ref "refs/keep-around/injected" "$TEST_INJECTED" || exit $?\n'
            'prefix=$(printf \'%s\' "$TEST_INJECTED" | cut -c1-2)\n'
            'suffix=$(printf \'%s\' "$TEST_INJECTED" | cut -c3-)\n'
            'obj=".git/objects/$prefix/$suffix"\n'
            'printf broken > "$obj" || exit $?\n'
            'exec "$TEST_FILTER" "$@"\n',
            encoding="utf-8",
        )
        wrapper.chmod(0o755)
        environment = os.environ.copy()
        environment.update({
            "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
            "TEST_INJECTED": injected,
            "TEST_FILTER": executable,
        })
        result = subprocess.run(
            [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(self.work),
             "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
             str(self.root / "corrupt-object-backup.git"), "--push"],
            env=environment, capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
        remote_master = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(remote_master, before)
        remote_injected = subprocess.run(
            [
                "git", "--git-dir", str(self.bare), "rev-parse", "--verify",
                "refs/keep-around/injected",
            ],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(remote_injected.returncode, 0)

    def test_push_is_bound_to_verified_commit_when_local_branch_changes(self) -> None:
        real_git = shutil.which("git")
        self.assertIsNotNone(real_git)
        before = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        for timing in ("fetch", "push"):
            with self.subTest(timing=timing):
                work = self.root / f"work-{timing}"
                _git(self.root, "clone", str(self.bare), str(work))
                _git(work, "config", "user.name", "Tester")
                _git(work, "config", "user.email", "t@example.com")
                tree = subprocess.run(
                    ["git", "rev-parse", "HEAD^{tree}"], cwd=work, capture_output=True,
                    text=True, check=True,
                ).stdout.strip()
                late = subprocess.run(
                    ["git", "commit-tree", tree, "-m", "late", "-m", "Co-authored-by: Claude"],
                    cwd=work, capture_output=True, text=True, check=True,
                ).stdout.strip()
                fake = self.root / f"fake-{timing}"
                fake.mkdir()
                wrapper = fake / "git"
                wrapper.write_text(
                    '#!/bin/sh\nif [ "$3" = push ] && [ "$TEST_TIMING" = push ]; then '
                    '"$TEST_GIT" -C "$2" update-ref refs/heads/master "$TEST_LATE" || exit $?; fi\n'
                    '"$TEST_GIT" "$@" || exit $?\n'
                    'if [ "$3" = fetch ] && [ "$TEST_TIMING" = fetch ]; then '
                    '"$TEST_GIT" -C "$2" update-ref refs/heads/master "$TEST_LATE" '
                    '|| exit $?; fi\n',
                    encoding="utf-8",
                )
                wrapper.chmod(0o755)
                environment = os.environ.copy()
                environment.update({
                    "PATH": str(fake) + os.pathsep + environment.get("PATH", ""),
                    "TEST_GIT": str(real_git), "TEST_TIMING": timing, "TEST_LATE": late,
                })
                result = subprocess.run(
                    [sys.executable, "-m", "ai_repo_sanitize.cli", "rewrite", "--path", str(work),
                     "--branch", "master", "--remote-url", str(self.bare), "--backup-dir",
                     str(self.root / f"backup-{timing}.git"), "--push"],
                    env=environment, capture_output=True, text=True, check=False,
                )
                remote = subprocess.run(
                    ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/master"],
                    capture_output=True, text=True, check=True,
                ).stdout.strip()
                if timing == "fetch":
                    self.assertNotEqual(result.returncode, 0, (result.stdout, result.stderr))
                    self.assertEqual(remote, before)
                else:
                    self.assertEqual(result.returncode, 0, (result.stdout, result.stderr))
                    self.assertNotIn(remote, (before, late))
                    log = subprocess.run(
                        ["git", "--git-dir", str(self.bare), "log", "--format=%B"],
                        capture_output=True, text=True, check=True,
                    ).stdout
                    self.assertNotIn("Claude", log)
                current = subprocess.run(
                    ["git", "-C", str(work), "rev-parse", "refs/heads/master"],
                    capture_output=True, text=True, check=True,
                ).stdout.strip()
                self.assertEqual(current, late)


class AllRefScanTest(unittest.TestCase):
    def test_pull_head_changes_scan_scope_but_object_lookup_does_not(self) -> None:
        env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1", GIT_ALLOW_PROTOCOL="file")
        with tempfile.TemporaryDirectory() as tmp, mock.patch.dict(os.environ, env, clear=True):
            work = Path(tmp)
            _git(work, "init", "--initial-branch", "main")
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.invalid")
            _git(work, "commit", "--allow-empty", "-m", "clean")
            flagged = git_utils.git(
                work, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "trial",
                "-m", "Co-authored-by: Claude",
            ).stdout.strip()
            pull = "refs/pull/42/head"
            for phase in ("object-only", "pull-head", "after-removal"):
                if phase == "pull-head":
                    _git(work, "update-ref", pull, flagged)
                elif phase == "after-removal":
                    _git(work, "update-ref", "-d", pull, flagged)
                _git(work, "cat-file", "-e", flagged)
                before = git_utils.git(work, "show-ref").stdout
                expected = [flagged] if phase == "pull-head" else []
                for command in ("check", "preview"):
                    with self.subTest(phase=phase, command=command):
                        result = subprocess.run(
                            [*_cli_command(), command, "--path", str(work), "--format", "json"],
                            capture_output=True, text=True, check=False,
                        )
                        self.assertEqual(
                            result.returncode, int(command == "check" and bool(expected)),
                            result.stderr,
                        )
                        data = json.loads(result.stdout)
                        self.assertEqual(data["scope"], "all_refs")
                        if command == "check":
                            self.assertEqual(data["scanned_commit_count"], 1 + len(expected))
                            rows = data["offending_commits"]
                        else:
                            rows = data["matching_commits"]
                        self.assertEqual([row["sha"] for row in rows], expected)
                        self.assertEqual(git_utils.git(work, "show-ref").stdout, before)

    def test_residual_scan_rejects_required_commit_outside_snapshot(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp) / "work"
            _git(Path(tmp), "init", "--initial-branch", "main", str(work))
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            _git(work, "commit", "--allow-empty", "-m", "base")
            tree = subprocess.run(
                ["git", "rev-parse", "HEAD^{tree}"], cwd=work, capture_output=True,
                text=True, check=True,
            ).stdout.strip()
            unreachable = subprocess.run(
                ["git", "commit-tree", tree, "-m", "unreachable"], cwd=work,
                capture_output=True, text=True, check=True,
            ).stdout.strip()
            with self.assertRaisesRegex(git_utils.GitError, "absent from scan snapshot"):
                git_utils.commit_messages(work, required_commit=unreachable)

    def test_replacement_ref_is_rejected_and_cannot_change_snapshot(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp) / "work"
            _git(Path(tmp), "init", "--initial-branch", "main", str(work))
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            _git(work, "commit", "--allow-empty", "-m", "flagged", "-m", "Co-authored-by: Claude")
            original = subprocess.run(
                ["git", "rev-parse", "HEAD"], cwd=work, capture_output=True, text=True, check=True,
            ).stdout.strip()
            tree = subprocess.run(
                ["git", "rev-parse", "HEAD^{tree}"], cwd=work, capture_output=True,
                text=True, check=True,
            ).stdout.strip()
            replacement = subprocess.run(
                ["git", "commit-tree", tree, "-m", "clean"], cwd=work,
                capture_output=True, text=True, check=True,
            ).stdout.strip()
            read_batch = git_utils._read_batch

            def replace_before_log(
                path: Path, ids: bytes, inspect: Callable[[bytes, bytes], None]
            ) -> None:
                _git(work, "update-ref", f"refs/replace/{original}", replacement)
                read_batch(path, ids, inspect)

            with mock.patch.object(git_utils, "_read_batch", side_effect=replace_before_log):
                result = pipeline.run_check(work)
            self.assertEqual([sha for sha, _ in result.offending], [original])
            for mode in ("check", "preview", "rewrite"):
                args = [sys.executable, "-m", "ai_repo_sanitize.cli", mode, "--path", str(work)]
                if mode == "rewrite":
                    args += ["--branch", "main"]
                result = subprocess.run(args, capture_output=True, text=True, check=False)
                self.assertEqual(result.returncode, 1, (mode, result.stderr))
                self.assertIn("replacement refs are present", result.stderr)

    def test_scans_use_verified_snapshot_after_ref_changes(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp) / "work"
            _git(Path(tmp), "init", "--initial-branch", "main", str(work))
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            _git(work, "commit", "--allow-empty", "-m", "base", "-m", "Co-authored-by: Claude")
            original = subprocess.run(
                ["git", "rev-parse", "HEAD"], cwd=work, capture_output=True, text=True, check=True,
            ).stdout.strip()
            tree = subprocess.run(
                ["git", "rev-parse", "HEAD^{tree}"], cwd=work, capture_output=True,
                text=True, check=True,
            ).stdout.strip()
            later = subprocess.run(
                ["git", "commit-tree", tree, "-p", original], cwd=work, input="later\n",
                capture_output=True, text=True, check=True,
            ).stdout.strip()
            read_batch = git_utils._read_batch

            def change_ref(
                path: Path, ids: bytes, inspect: Callable[[bytes, bytes], None]
            ) -> None:
                _git(work, "update-ref", "refs/heads/main", later)
                read_batch(path, ids, inspect)

            with mock.patch.object(git_utils, "_read_batch", side_effect=change_ref):
                result = pipeline.run_check(work)
            self.assertEqual(result.total, 1)
            self.assertEqual(result.offending[0][0], original)
            _git(work, "update-ref", "refs/heads/main", original)
            with mock.patch.object(git_utils, "_read_batch", side_effect=change_ref):
                preview = pipeline.preview_commits(work)
            self.assertEqual([sha for sha, _ in preview], [original])

    def test_nul_commit_refuses_check_preview_and_rewrite(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp) / "work"
            _git(Path(tmp), "init", "--initial-branch", "main", str(work))
            _git(
                work, "-c", "user.name=Tester", "-c", "user.email=t@example.com",
                "commit", "--allow-empty", "-m", "base",
            )
            tree = subprocess.run(
                ["git", "rev-parse", "HEAD^{tree}"], cwd=work, capture_output=True,
                text=True, check=True,
            ).stdout.strip()
            parent = subprocess.run(
                ["git", "rev-parse", "HEAD"], cwd=work, capture_output=True,
                text=True, check=True,
            ).stdout.strip()
            raw = (
                f"tree {tree}\nparent {parent}\n"
                "author Tester <t@example.com> 1700000000 +0000\n"
                "committer Tester <t@example.com> 1700000000 +0000\n\n"
            ).encode() + b"clean\x00\nCo-authored-by: Claude\n"
            commit = subprocess.run(
                ["git", "hash-object", "--literally", "-t", "commit", "-w", "--stdin"],
                cwd=work, input=raw, capture_output=True, check=True,
            ).stdout.decode().strip()
            _git(work, "update-ref", "refs/heads/main", commit)
            for mode in ("check", "preview", "rewrite"):
                args = [sys.executable, "-m", "ai_repo_sanitize.cli", mode, "--path", str(work)]
                if mode == "rewrite":
                    args += ["--branch", "main"]
                result = subprocess.run(args, capture_output=True, text=True, check=False)
                self.assertEqual(result.returncode, 1, (mode, result.stdout, result.stderr))
                self.assertIn("contains NUL bytes", result.stderr)
                self.assertNotIn("Traceback", result.stderr)
            after = subprocess.run(
                ["git", "rev-parse", "HEAD"], cwd=work, capture_output=True, text=True, check=True,
            ).stdout.strip()
            self.assertEqual(after, commit)

    def test_check_and_preview_include_attribution_on_a_second_ref(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            # Given: a clean main ref and a side ref with an attribution trailer.
            work = Path(tmp) / "work"
            _git(Path(tmp), "init", "--initial-branch", "main", str(work))
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            _git(work, "commit", "--allow-empty", "-m", "docs: main history")
            _git(work, "checkout", "-b", "side")
            _git(
                work,
                "commit",
                "--allow-empty",
                "-m",
                "docs: side history",
                "-m",
                "Co-authored-by: Claude <noreply@anthropic.com>",
            )
            _git(work, "checkout", "main")

            # When: the read-only pipeline scans the checked-out repository.
            result = pipeline.run_check(work)
            preview = pipeline.preview_commits(work)

            # Then: the attribution reachable only from side is still reported.
            self.assertEqual(result.total, 2)
            self.assertEqual(len(result.offending), 1)
            self.assertEqual([subject for _, subject in preview], ["docs: side history"])



class MalformedEncodingTest(unittest.TestCase):
    def test_preview_invalid_utf8_raises_git_error(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            work = Path(td) / "repo"
            work.mkdir()
            _git(work, "init", "--initial-branch", "master")
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            (work / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(work, "add", "f.txt")
            _git(work, "commit", "-m", "chore: normal")
            # craft a commit object with invalid UTF-8 in message
            tree = subprocess.run(
                ["git", "rev-parse", "HEAD^{tree}"],
                cwd=work, check=True, capture_output=True, text=True,
            ).stdout.strip()
            parent = subprocess.run(
                ["git", "rev-parse", "HEAD"],
                cwd=work, check=True, capture_output=True, text=True,
            ).stdout.strip()
            msg = b"feat: bad\xff subject\n\nCo-authored-by: Claude <noreply@anthropic.com>\n"
            commit_obj = (
                b"tree " + tree.encode() + b"\n"
                b"parent " + parent.encode() + b"\n"
                b"author Tester <t@example.com> 0 +0000\n"
                b"committer Tester <t@example.com> 0 +0000\n\n" + msg
            )
            proc = subprocess.run(
                ["git", "hash-object", "-t", "commit", "-w", "--stdin"],
                cwd=work, input=commit_obj, check=True, capture_output=True,
            )
            sha = proc.stdout.decode().strip()
            _git(work, "update-ref", "refs/heads/master", sha)
            with self.assertRaises(git_utils.GitError) as ctx:
                git_utils.preview_matches(work)
            self.assertIn("not valid UTF-8", str(ctx.exception))

    def test_git_invalid_utf8_output_raises_git_error(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            work = Path(td) / "repo"
            work.mkdir()
            _git(work, "init", "--initial-branch", "master")
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            (work / "ok.txt").write_text("ok\n", encoding="utf-8")
            _git(work, "add", "ok.txt")
            _git(work, "commit", "-m", "chore: normal")
            bad_name = b"bad-\xff-name.txt"
            fd = os.open(os.path.join(os.fsencode(work), bad_name), os.O_CREAT | os.O_WRONLY, 0o644)
            os.close(fd)
            with self.assertRaises(git_utils.GitError) as ctx:
                git_utils.git(work, "-c", "core.quotepath=false", "status", "--short")
            self.assertIn("not valid UTF-8", str(ctx.exception))


class RewritePreflightTest(unittest.TestCase):
    def test_bare_repository_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            bare = Path(td) / "repo.git"
            _git(Path(td), "init", "--bare", "--initial-branch=master", str(bare))
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=bare, branch="master"))
            self.assertIn("bare repository is not supported", str(ctx.exception))

    def test_linked_worktree_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            work = Path(td) / "repo"
            work.mkdir()
            _git(work, "init", "--initial-branch", "master")
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            (work / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(work, "add", "f.txt")
            _git(work, "commit", "-m", "chore: normal")
            linked = Path(td) / "wt"
            _git(work, "worktree", "add", "-b", "wtbranch", str(linked))
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=linked, branch="wtbranch"))
            self.assertIn("linked worktree is not supported", str(ctx.exception))

    def test_alternates_repository_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "src"
            src.mkdir()
            _git(src, "init", "--initial-branch", "master")
            _git(src, "config", "user.name", "Tester")
            _git(src, "config", "user.email", "t@example.com")
            (src / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(src, "add", "f.txt")
            _git(src, "commit", "-m", "chore: normal")
            other = Path(td) / "other"
            _git(Path(td), "init", str(other))
            alt = other / ".git" / "objects" / "info" / "alternates"
            alt.parent.mkdir(parents=True, exist_ok=True)
            alt.write_text(
                str((src / ".git" / "objects").resolve()) + "\n",
                encoding="utf-8",
            )
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=other, branch="master"))
            self.assertIn("object alternates is not supported", str(ctx.exception))

    def test_env_alternates_repository_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            work = Path(td) / "repo"
            work.mkdir()
            _git(work, "init", "--initial-branch", "master")
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            (work / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(work, "add", "f.txt")
            _git(work, "commit", "-m", "chore: normal")
            with mock.patch.dict(
                os.environ, {"GIT_ALTERNATE_OBJECT_DIRECTORIES": "/tmp/objects"}
            ), self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=work, branch="master"))
            self.assertIn("object alternates is not supported", str(ctx.exception))

    def test_sha256_repository_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            work = Path(td) / "repo"
            work.mkdir()
            _git(work, "init", "--initial-branch", "master", "--object-format=sha256")
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            (work / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(work, "add", "f.txt")
            _git(work, "commit", "-m", "chore: normal")
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=work, branch="master"))
            self.assertIn("unsupported repository object format", str(ctx.exception))
            self.assertIn("sha256", str(ctx.exception))

    def test_partial_clone_repository_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            src = Path(td) / "src"
            src.mkdir()
            _git(src, "init", "--initial-branch", "master")
            _git(src, "config", "user.name", "Tester")
            _git(src, "config", "user.email", "t@example.com")
            (src / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(src, "add", "f.txt")
            _git(src, "commit", "-m", "chore: normal")
            _git(src, "config", "uploadpack.allowfilter", "true")
            _git(src, "config", "uploadpack.allowanysha1inwant", "true")
            partial = Path(td) / "partial"
            _git(
                Path(td),
                "clone",
                "--filter=blob:none",
                "--no-checkout",
                f"file://{src.resolve()}",
                str(partial),
            )
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=partial, branch="master"))
            self.assertIn(
                "partial clone / promisor remote is not supported",
                str(ctx.exception),
            )

    def test_dirty_worktree_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            work = Path(td) / "repo"
            work.mkdir()
            _git(work, "init", "--initial-branch", "master")
            _git(work, "config", "user.name", "Tester")
            _git(work, "config", "user.email", "t@example.com")
            (work / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(work, "add", "f.txt")
            _git(work, "commit", "-m", "chore: normal")
            (work / "dirty.txt").write_text("dirty\n", encoding="utf-8")
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=work, branch="master"))
            self.assertIn("staged, unstaged, or untracked changes", str(ctx.exception))

    def test_shallow_worktree_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            origin = Path(td) / "origin.git"
            _git(Path(td), "init", "--bare", "--initial-branch=master", str(origin))
            src = Path(td) / "src"
            _git(Path(td), "clone", str(origin), str(src))
            _git(src, "config", "user.name", "Tester")
            _git(src, "config", "user.email", "t@example.com")
            (src / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(src, "add", "f.txt")
            _git(src, "commit", "-m", "chore: normal")
            _git(src, "push", "origin", "HEAD:master")
            shallow = Path(td) / "shallow"
            _git(Path(td), "clone", "--depth=1", f"file://{origin}", str(shallow))
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=shallow, branch="master"))
            self.assertIn("shallow repository", str(ctx.exception))

    def test_missing_target_branch_refused_before_backup(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            origin = Path(td) / "origin.git"
            _git(Path(td), "init", "--bare", "--initial-branch=master", str(origin))
            src = Path(td) / "src"
            _git(Path(td), "clone", str(origin), str(src))
            _git(src, "config", "user.name", "Tester")
            _git(src, "config", "user.email", "t@example.com")
            (src / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(src, "add", "f.txt")
            _git(src, "commit", "-m", "chore: normal")
            _git(src, "push", "origin", "HEAD:master")
            backup = Path(td) / "missing-branch-backup.git"
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(
                    RewritePlan(
                        work_dir=src,
                        branch="nope",
                        remote_url=str(origin),
                        backup_dir=backup,
                        push=True,
                    )
                )
            self.assertIn("target branch 'nope' does not exist", str(ctx.exception))
            self.assertFalse(backup.exists())

    def test_detached_head_refused_before_backup(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            origin = Path(td) / "origin.git"
            _git(Path(td), "init", "--bare", "--initial-branch=master", str(origin))
            src = Path(td) / "src"
            _git(Path(td), "clone", str(origin), str(src))
            _git(src, "config", "user.name", "Tester")
            _git(src, "config", "user.email", "t@example.com")
            (src / "f.txt").write_text("ok\n", encoding="utf-8")
            _git(src, "add", "f.txt")
            _git(src, "commit", "-m", "chore: normal")
            _git(src, "push", "origin", "HEAD:master")
            _git(src, "checkout", "--detach")
            backup = Path(td) / "detached-backup.git"
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(
                    RewritePlan(
                        work_dir=src,
                        branch="master",
                        remote_url=str(origin),
                        backup_dir=backup,
                        push=True,
                    )
                )
            self.assertIn("detached HEAD", str(ctx.exception))
            self.assertFalse(backup.exists())

    def test_unborn_head_refused(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            work = Path(td) / "repo"
            work.mkdir()
            _git(work, "init", "--initial-branch", "master")
            with self.assertRaises(pipeline.PipelineError) as ctx:
                pipeline.run_rewrite(RewritePlan(work_dir=work, branch="master"))
            self.assertIn("unborn HEAD", str(ctx.exception))

