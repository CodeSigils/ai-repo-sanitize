"""Unit tests for publish, platform helpers and the remote splitter.

No network: ``urlopen`` is mocked for the API-call paths; the publish tests
run against a local bare repository.
"""

from __future__ import annotations

import http.client
import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
from pathlib import Path
from unittest import mock

from ai_repo_sanitize import platform, publish
from ai_repo_sanitize.git_utils import GitError
from ai_repo_sanitize.pipeline import split_remote
from ai_repo_sanitize.platform import get_json, resolve_token


def _git(cwd: Path, *args: str) -> None:
    subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True, text=True)


class _FakeResponse:
    """Minimal stand-in for an ``urllib`` response: json.load only calls read()."""

    def __init__(self, payload: object) -> None:
        self._data = json.dumps(payload).encode()

    def __enter__(self) -> _FakeResponse:
        return self

    def __exit__(self, *exc: object) -> None:
        return None

    def read(self) -> bytes:
        return self._data


class SplitRemoteTests(unittest.TestCase):
    def test_nudge_gh_commands_select_github_host(self) -> None:
        response = subprocess.CompletedProcess(args=[], returncode=0, stdout="master\n", stderr="")
        with (
            mock.patch.object(platform.shutil, "which", return_value="/fake/gh"),
            mock.patch.object(platform.subprocess, "run", return_value=response) as run,
        ):
            self.assertEqual(platform._current_default_branch("owner", "repo"), "master")
            platform._gh_api(["-X", "PATCH", "/repos/owner/repo", "-f", "default_branch=master"])
        for call in run.call_args_list:
            self.assertEqual(call.args[0][:4], ["/fake/gh", "api", "--hostname", "github.com"])

    def test_nudge_only_accepts_github_targets(self) -> None:
        cases = {
            "https://github.com/owner/repo.git": ("owner", "repo"),
            "ssh://git@github.com/owner/repo": ("owner", "repo"),
            "git@github.com:owner/repo.git": ("owner", "repo"),
            "https://example.com/owner/repo": None,
            "https://github.com.evil.example/owner/repo": None,
            "https://github.com/owner/repo?x=1": None,
            "https://token@github.com/owner/repo": None,
            "https://github.com/owner/%72epo": None,
            "ssh://alice@github.com/owner/repo": None,
            "git@github.com:owner/../repo": None,
        }
        for remote, expected in cases.items():
            with self.subTest(remote=remote):
                self.assertEqual(platform.github_target(remote), expected)

    def test_https_owner_repo(self) -> None:
        self.assertEqual(
            split_remote("https://github.com/CodeSigils/ai-repo-sanitize.git"),
            ("CodeSigils", "ai-repo-sanitize"),
        )

    def test_https_without_git_suffix(self) -> None:
        self.assertEqual(split_remote("https://github.com/o/r"), ("o", "r"))

    def test_scp_style(self) -> None:
        self.assertEqual(
            split_remote("git@github.com:CodeSigils/ai-repo-sanitize.git"),
            ("CodeSigils", "ai-repo-sanitize"),
        )

    def test_ssh_url(self) -> None:
        self.assertEqual(
            split_remote("ssh://git@github.com/CodeSigils/ai-repo-sanitize.git"),
            ("CodeSigils", "ai-repo-sanitize"),
        )

    def test_local_path_is_rejected(self) -> None:
        # Regression: a local-path remote used to produce a bogus (tmp, repo)
        # pair and a doomed API call; it must be treated as unparseable.
        self.assertIsNone(split_remote("/tmp/scratch/bare.git"))
        self.assertIsNone(split_remote("relative/path/repo.git"))
        self.assertIsNone(split_remote("plain-name.git"))


class ResolveTokenTests(unittest.TestCase):
    def test_none_when_unset(self) -> None:
        with mock.patch.dict("os.environ", {}, clear=True):
            self.assertIsNone(resolve_token())

    def test_github_token_fallback(self) -> None:
        with mock.patch.dict("os.environ", {"GITHUB_TOKEN": "tok"}, clear=True):
            self.assertEqual(resolve_token(), "tok")

    def test_gh_token_wins(self) -> None:
        with mock.patch.dict(
            "os.environ", {"GH_TOKEN": "gh", "GITHUB_TOKEN": "actions"}, clear=True
        ):
            self.assertEqual(resolve_token(), "gh")


class GetJsonTests(unittest.TestCase):
    def test_returns_decoded_json(self) -> None:
        with mock.patch("urllib.request.urlopen", return_value=_FakeResponse({"a": 1})) as urlopen:
            self.assertEqual(get_json("https://api.github.com/x", None), {"a": 1})
        urlopen.assert_called_once()

    def test_http_error_is_not_retried(self) -> None:
        error = urllib.error.HTTPError(
            "https://api.github.com/x", 404, "not found", http.client.HTTPMessage(), None
        )
        with (
            mock.patch("urllib.request.urlopen", side_effect=error) as urlopen,
            self.assertRaises(urllib.error.HTTPError),
        ):
            get_json("https://api.github.com/x", None)
        urlopen.assert_called_once()

    def test_transient_error_retried_once_then_raises(self) -> None:
        error = urllib.error.URLError("boom")
        with (
            mock.patch("urllib.request.urlopen", side_effect=error) as urlopen,
            self.assertRaises(urllib.error.URLError),
        ):
            get_json("https://api.github.com/x", None)
        self.assertEqual(urlopen.call_count, 2)

    def test_transient_error_then_success(self) -> None:
        error = urllib.error.URLError("boom")
        with mock.patch(
            "urllib.request.urlopen",
            side_effect=[error, _FakeResponse({"ok": True})],
        ) as urlopen:
            self.assertEqual(get_json("https://api.github.com/x", None), {"ok": True})
        self.assertEqual(urlopen.call_count, 2)


class PublishTests(unittest.TestCase):
    def setUp(self) -> None:
        default = mock.patch.object(platform, "_current_default_branch", return_value="master")
        default.start()
        self.addCleanup(default.stop)
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.bare = self.root / "remote.git"
        _git(self.root, "init", "--bare", "--initial-branch", "master", str(self.bare))
        self.work = self.root / "work"
        _git(self.root, "clone", str(self.bare), str(self.work))
        _git(self.work, "config", "user.name", "Tester")
        _git(self.work, "config", "user.email", "t@example.com")
        (self.work / "file.txt").write_text("hello\n", encoding="utf-8")
        _git(self.work, "add", "file.txt")
        _git(self.work, "commit", "-m", "feat: seed")
        _git(self.work, "push", "-u", "origin", "master")

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def test_add_origin_is_idempotent(self) -> None:
        # origin exists after the clone: must stay untouched.
        publish.add_origin(self.work, str(self.bare))
        url = self._origin_url()
        self.assertEqual(url, str(self.bare))
        # after removal it must be re-added (the filter-repo flow).
        _git(self.work, "remote", "remove", "origin")
        publish.add_origin(self.work, str(self.bare))
        self.assertEqual(self._origin_url(), str(self.bare))

    def test_publish_pushes_rewritten_history(self) -> None:
        (self.work / "file.txt").write_text("hello\nsecond\n", encoding="utf-8")
        _git(self.work, "add", "file.txt")
        _git(self.work, "commit", "-m", "feat: second")
        publish.publish(self.work, str(self.bare), "master")
        probe = self.root / "probe"
        _git(self.root, "clone", str(self.bare), str(probe))
        subject = subprocess.run(
            ["git", "log", "-1", "--format=%s"],
            cwd=probe,
            capture_output=True,
            text=True,
            check=True,
        ).stdout.strip()
        self.assertEqual(subject, "feat: second")

    def test_nudge_uses_verified_tip_when_branch_changes_at_push(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        tree = subprocess.run(
            ["git", "rev-parse", "HEAD^{tree}"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        late = subprocess.run(
            ["git", "commit-tree", tree, "-m", "late"], cwd=self.work,
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        real_git = shutil.which("git")
        self.assertIsNotNone(real_git)
        fake = self.root / "fakebin"
        fake.mkdir()
        wrapper = fake / "git"
        wrapper.write_text(
            '#!/bin/sh\nif [ "$3" = push ]; then '
            '"$TEST_GIT" -C "$2" update-ref refs/heads/master "$TEST_LATE" || exit $?; fi\n'
            'exec "$TEST_GIT" "$@"\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        observed: list[str] = []

        def fake_api(args: list[str]) -> None:
            if "default_branch=refresh/sidebar-flush" in args:
                scratch = subprocess.run(
                    [str(real_git), "--git-dir", str(self.bare), "rev-parse",
                     "refs/heads/refresh/sidebar-flush"],
                    capture_output=True, text=True, check=True,
                ).stdout.strip()
                observed.append(scratch)

        env = {"PATH": str(fake) + os.pathsep + os.environ.get("PATH", ""),
               "TEST_GIT": str(real_git), "TEST_LATE": late}
        with (
            mock.patch.dict(os.environ, env),
            mock.patch.object(platform, "_gh_api", side_effect=fake_api),
            mock.patch.object(platform.time, "sleep"),
        ):
            platform.toggle_default_branch(
                self.work, "owner", "repo", "master", verified_tip=original
            )
        self.assertEqual(observed, [original])
        after = subprocess.run(
            [str(real_git), "-C", str(self.work), "rev-parse", "refs/heads/master"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, late)

    def test_nudge_refuses_branch_changed_before_scratch_push(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        _git(self.work, "commit", "--allow-empty", "-m", "later")
        with (
            mock.patch.object(platform, "_gh_api") as api,
            self.assertRaisesRegex(GitError, "changed after verification"),
        ):
            platform.toggle_default_branch(
                self.work, "owner", "repo", "master", verified_tip=original
            )
        api.assert_not_called()
        scratch = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(scratch.returncode, 0)

    def test_nudge_refuses_unexpected_default_before_scratch_push(self) -> None:
        with (
            mock.patch.object(platform, "_current_default_branch", return_value="other"),
            mock.patch.object(platform, "_gh_api") as api,
            self.assertRaisesRegex(GitError, "default branch"),
        ):
            platform.toggle_default_branch(self.work, "owner", "repo", "master")
        api.assert_not_called()
        scratch = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(scratch.returncode, 0)

    def test_nudge_does_not_reuse_existing_scratch_ref(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        scratch = "refs/heads/refresh/sidebar-flush"
        _git(self.root, "--git-dir", str(self.bare), "update-ref", scratch, original)
        with (
            mock.patch.object(platform, "_gh_api") as api,
            self.assertRaises((GitError, subprocess.CalledProcessError)),
        ):
            platform.toggle_default_branch(
                self.work, "owner", "repo", "master", verified_tip=original
            )
        api.assert_not_called()
        after = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", scratch],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, original)

    def test_nudge_reports_ambiguous_push_without_deleting_scratch(self) -> None:
        original = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        real_git = shutil.which("git")
        self.assertIsNotNone(real_git)
        fake = self.root / "ambiguous-bin"
        fake.mkdir()
        wrapper = fake / "git"
        wrapper.write_text(
            '#!/bin/sh\n"$TEST_GIT" "$@" || exit $?\n'
            'if [ "$3" = push ]; then exit 17; fi\n', encoding="utf-8",
        )
        wrapper.chmod(0o755)
        env = {"PATH": str(fake) + os.pathsep + os.environ.get("PATH", ""),
               "TEST_GIT": str(real_git)}
        with (
            mock.patch.dict(os.environ, env),
            mock.patch.object(platform, "_gh_api") as api,
            self.assertRaisesRegex(GitError, "outcome may be unknown"),
        ):
            platform.toggle_default_branch(
                self.work, "owner", "repo", "master", verified_tip=original
            )
        api.assert_not_called()
        after = subprocess.run(
            [str(real_git), "--git-dir", str(self.bare), "rev-parse",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, original)

    def test_nudge_switch_failure_restores_before_deleting_scratch(self) -> None:
        with (
            mock.patch.object(
                platform, "_gh_api", side_effect=[RuntimeError("ambiguous"), None]
            ) as api,
            self.assertRaisesRegex(RuntimeError, "ambiguous"),
        ):
            platform.toggle_default_branch(self.work, "owner", "repo", "master")
        self.assertEqual(api.call_count, 2)
        self.assertIn("default_branch=master", api.call_args_list[1].args[0])
        scratch = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(scratch.returncode, 0)

    def test_nudge_reports_switch_and_cleanup_failures(self) -> None:
        _git(self.work, "commit", "--allow-empty", "-m", "future")
        advanced = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        original = subprocess.run(
            ["git", "rev-parse", "HEAD^"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        _git(self.work, "update-ref", "refs/heads/master", original)

        def fake_api(args: list[str]) -> None:
            if "default_branch=refresh/sidebar-flush" in args:
                raise GitError("simulated switch failure")
            _git(self.work, "push", "origin", f"{advanced}:refs/heads/refresh/sidebar-flush")

        with (
            mock.patch.object(platform, "_gh_api", side_effect=fake_api) as api,
            self.assertRaises(GitError) as error,
        ):
            platform.toggle_default_branch(
                self.work, "owner", "repo", "master", verified_tip=original
            )
        self.assertEqual(api.call_count, 2)
        self.assertIn("simulated switch failure", str(error.exception))
        self.assertIn("scratch deletion failed", str(error.exception))
        self.assertIn("outcome may be unknown", str(error.exception))
        after = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/refresh/sidebar-flush"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, advanced)

    def test_nudge_retains_scratch_when_restore_fails(self) -> None:
        with (
            mock.patch.object(
                platform, "_gh_api", side_effect=[RuntimeError("switch"), RuntimeError("restore")]
            ),
            self.assertRaisesRegex(RuntimeError, "scratch branch retained") as error,
        ):
            platform.toggle_default_branch(self.work, "owner", "repo", "master")
        self.assertIn("switch", str(error.exception))
        self.assertIn("restore", str(error.exception))
        scratch = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertEqual(scratch.returncode, 0)

    def test_nudge_reports_retained_scratch_when_restore_after_wait_fails(self) -> None:
        with (
            mock.patch.object(
                platform, "_gh_api", side_effect=[None, RuntimeError("restore")]
            ) as api,
            mock.patch.object(platform.time, "sleep"),
            self.assertRaisesRegex(GitError, "restore default branch.*scratch branch retained"),
        ):
            platform.toggle_default_branch(self.work, "owner", "repo", "master")
        self.assertEqual(api.call_count, 2)
        self.assertIn("default_branch=master", api.call_args_list[1].args[0])
        scratch = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertEqual(scratch.returncode, 0)

    def test_nudge_does_not_delete_concurrently_advanced_scratch(self) -> None:
        _git(self.work, "commit", "--allow-empty", "-m", "future")
        advanced = subprocess.run(
            ["git", "rev-parse", "HEAD"], cwd=self.work, capture_output=True, text=True, check=True,
        ).stdout.strip()
        original = subprocess.run(
            ["git", "rev-parse", "HEAD^"], cwd=self.work, capture_output=True,
            text=True, check=True,
        ).stdout.strip()
        _git(self.work, "update-ref", "refs/heads/master", original)

        def fake_api(args: list[str]) -> None:
            if "default_branch=master" in args:
                _git(self.work, "push", "origin", f"{advanced}:refs/heads/refresh/sidebar-flush")

        with (
            mock.patch.object(platform, "_gh_api", side_effect=fake_api),
            mock.patch.object(platform.time, "sleep"),
            self.assertRaisesRegex(
                GitError, "scratch deletion failed.*outcome may be unknown"
            ) as error,
        ):
            platform.toggle_default_branch(
                self.work, "owner", "repo", "master", verified_tip=original
            )
        self.assertIn("refs/heads/refresh/sidebar-flush", str(error.exception))
        after = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "refs/heads/refresh/sidebar-flush"],
            capture_output=True, text=True, check=True,
        ).stdout.strip()
        self.assertEqual(after, advanced)

    @unittest.skipUnless(os.name == "posix", "requires POSIX SIGTERM")
    def test_nudge_sigterm_restores_default_and_deletes_scratch(self) -> None:
        fake = self.root / "signal-bin"
        fake.mkdir()
        log = self.root / "gh.log"
        switched = self.root / "switched"
        gh = fake / "gh"
        gh.write_text(
            '#!/bin/sh\nprintf "%s\\n" "$*" >> "$TEST_GH_LOG"\n'
            'case "$*" in\n *--jq*) printf "master\\n" ;;\n'
            ' *default_branch=refresh/sidebar-flush*) : > "$TEST_SWITCHED" ;;\nesac\n',
            encoding="utf-8",
        )
        gh.chmod(0o755)
        env = os.environ.copy()
        env.update({
            "PATH": str(fake) + os.pathsep + env.get("PATH", ""),
            "TEST_GH_LOG": str(log), "TEST_SWITCHED": str(switched),
        })
        program = (
            "import sys; from pathlib import Path; "
            "from ai_repo_sanitize.platform import toggle_default_branch; "
            "toggle_default_branch(Path(sys.argv[1]), 'owner', 'repo', 'master')"
        )
        process = subprocess.Popen(
            [sys.executable, "-c", program, str(self.work)], env=env,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        )
        try:
            deadline = time.monotonic() + 10
            while not switched.exists() and process.poll() is None and time.monotonic() < deadline:
                time.sleep(0.01)
            self.assertTrue(switched.exists(), "fake switch was not reached")
            process.send_signal(signal.SIGTERM)
            _, stderr = process.communicate(timeout=10)
            self.assertNotEqual(process.returncode, 0)
            self.assertIn("interrupted by SIGTERM", stderr)
        finally:
            if process.poll() is None:
                process.kill()
                process.communicate()
        calls = log.read_text(encoding="utf-8").splitlines()
        self.assertEqual(len(calls), 3)
        self.assertIn("default_branch=master", calls[-1])
        scratch = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(scratch.returncode, 0)

    @unittest.skipUnless(os.name == "posix", "requires POSIX SIGTERM")
    def test_nudge_sigterm_during_scratch_push_reports_unknown_outcome(self) -> None:
        fake = self.root / "interrupted-bin"
        fake.mkdir()
        marker = self.root / "accepted"
        gh_log = self.root / "gh-interrupted.log"
        real_git = shutil.which("git")
        self.assertIsNotNone(real_git)
        git_wrapper = fake / "git"
        git_wrapper.write_text(
            '#!/bin/sh\n"$TEST_GIT" "$@" || exit $?\n'
            'if [ "$3" = push ]; then : > "$TEST_ACCEPTED"; while :; do :; done; fi\n',
            encoding="utf-8",
        )
        git_wrapper.chmod(0o755)
        gh = fake / "gh"
        gh.write_text(
            '#!/bin/sh\nprintf "%s\\n" "$*" >> "$TEST_GH_LOG"\nprintf "master\\n"\n',
            encoding="utf-8",
        )
        gh.chmod(0o755)
        env = os.environ.copy()
        env.update({
            "PATH": str(fake) + os.pathsep + env.get("PATH", ""),
            "TEST_GIT": str(real_git), "TEST_ACCEPTED": str(marker), "TEST_GH_LOG": str(gh_log),
        })
        program = (
            "import sys; from pathlib import Path; "
            "from ai_repo_sanitize.platform import toggle_default_branch; "
            "toggle_default_branch(Path(sys.argv[1]), 'owner', 'repo', 'master')"
        )
        process = subprocess.Popen(
            [sys.executable, "-c", program, str(self.work)], env=env,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        )
        try:
            deadline = time.monotonic() + 10
            while not marker.exists() and process.poll() is None and time.monotonic() < deadline:
                time.sleep(0.01)
            self.assertTrue(marker.exists(), "fake remote did not accept scratch")
            process.send_signal(signal.SIGTERM)
            _, stderr = process.communicate(timeout=10)
            self.assertNotEqual(process.returncode, 0)
            self.assertIn("outcome may be unknown", stderr)
            self.assertIn("interrupted by SIGTERM", stderr)
        finally:
            if process.poll() is None:
                process.kill()
                process.communicate()
        self.assertEqual(len(gh_log.read_text(encoding="utf-8").splitlines()), 1)
        scratch = subprocess.run(
            [str(real_git), "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertEqual(scratch.returncode, 0)

    def test_nudge_restores_previous_sigterm_handler(self) -> None:
        previous = signal.getsignal(signal.SIGTERM)
        with (
            mock.patch.object(platform, "_gh_api"),
            mock.patch.object(platform.time, "sleep"),
        ):
            platform.toggle_default_branch(self.work, "owner", "repo", "master")
        self.assertEqual(signal.getsignal(signal.SIGTERM), previous)

    def test_nudge_rejects_non_main_thread_before_push(self) -> None:
        failures: list[str] = []

        def run() -> None:
            try:
                platform.toggle_default_branch(self.work, "owner", "repo", "master")
            except GitError as error:
                failures.append(str(error))

        worker = threading.Thread(target=run)
        worker.start()
        worker.join(timeout=10)
        self.assertFalse(worker.is_alive())
        self.assertEqual(len(failures), 1)
        self.assertIn("requires the main thread", failures[0])
        scratch = subprocess.run(
            ["git", "--git-dir", str(self.bare), "rev-parse", "--verify",
             "refs/heads/refresh/sidebar-flush"], capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(scratch.returncode, 0)

    def _origin_url(self) -> str:
        result = subprocess.run(
            ["git", "remote", "get-url", "origin"],
            cwd=self.work,
            capture_output=True,
            text=True,
            check=True,
        )
        return result.stdout.strip()


if __name__ == "__main__":
    unittest.main()
