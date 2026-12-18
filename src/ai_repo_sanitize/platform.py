"""GitHub-facing helpers: the contributors snapshot and the cache nudge.

The default-branch toggle is the "flush the sidebar cache" workaround from the
article that this project grew out of: it temporarily flips the default branch
to a scratch branch and flips it back, which nudges GitHub's widget caches to
recompute the contributor list. It is a personal-observation remedy, not a
documented GitHub feature, so it only ever runs when explicitly requested
(``rewrite --nudge-cache``) and never automatically.
"""

from __future__ import annotations

import contextlib
import dataclasses
import json
import os
import re
import shutil
import signal
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
from collections.abc import Generator
from pathlib import Path
from types import FrameType
from typing import Any

from .git_utils import GitError, git

__all__ = [
    "ContributorsSnapshot",
    "contributors_via_api",
    "gh_available",
    "toggle_default_branch",
]

_REFRESH_BRANCH = "refresh/sidebar-flush"
_GH_BASE = "https://api.github.com"
_GH_API_VERSION = "2022-11-28"
_GITHUB_NAME = re.compile(r"[A-Za-z0-9_.-]+")


@dataclasses.dataclass(frozen=True)
class ContributorsSnapshot:
    """Logins returned by the public contributors endpoint."""

    owner: str
    repo: str
    logins: tuple[str, ...]


def gh_available() -> bool:
    return shutil.which("gh") is not None


def github_target(remote: str) -> tuple[str, str] | None:
    if remote.startswith("git@github.com:"):
        path = remote.removeprefix("git@github.com:")
    else:
        try:
            parsed = urllib.parse.urlsplit(remote)
            if (
                parsed.scheme not in ("https", "ssh") or parsed.hostname != "github.com"
                or parsed.port is not None or parsed.query or parsed.fragment or "%" in parsed.path
                or (parsed.scheme == "https" and parsed.username is not None)
                or (parsed.scheme == "ssh" and parsed.username != "git")
                or parsed.password is not None
            ):
                return None
        except ValueError:
            return None
        path = parsed.path.removeprefix("/")
    owner, separator, repo = path.removesuffix(".git").partition("/")
    if (
        not separator or owner in (".", "..") or repo in (".", "..")
        or _GITHUB_NAME.fullmatch(owner) is None or _GITHUB_NAME.fullmatch(repo) is None
    ):
        return None
    return owner, repo


def resolve_token() -> str | None:
    """Return a GitHub token from the environment, if any.

    Never printed or stored; lets CI authenticate via the automatic
    GITHUB_TOKEN. None keeps the caller on the anonymous, rate-limited path.
    """
    token = os.environ.get("GH_TOKEN") or os.environ.get("GITHUB_TOKEN")
    return token or None


def api_request(url: str, token: str | None) -> urllib.request.Request:
    headers = {
        "Accept": "application/vnd.github+json",
        "User-Agent": "ai-repo-sanitize",
        "X-GitHub-Api-Version": _GH_API_VERSION,
    }
    if token:
        headers["Authorization"] = f"Bearer {token}"
    return urllib.request.Request(url, headers=headers)


def get_json(url: str, token: str | None) -> Any:
    """GET *url* and return the decoded JSON; retry once on transient errors.

    HTTP errors are server decisions and are not retried (they will not
    resolve in a second); network failures get a single retry.
    """
    request = api_request(url, token)
    attempts = 0
    while True:
        try:
            with urllib.request.urlopen(request, timeout=30) as response:
                return json.load(response)
        except urllib.error.HTTPError:
            raise
        except (urllib.error.URLError, TimeoutError, OSError):
            attempts += 1
            if attempts > 1:
                raise


def contributors_via_api(owner: str, repo: str) -> ContributorsSnapshot:
    """Query the public ``/repos/{owner}/{repo}/contributors`` endpoint.

    Uses a token when one is available (CI's GITHUB_TOKEN) and falls back to
    the auth-less, rate-limited path otherwise. Good enough for a post-push
    sanity print. Raises :class:`urllib.error.URLError` on network problems.
    """
    data = get_json(f"{_GH_BASE}/repos/{owner}/{repo}/contributors", resolve_token())
    logins = tuple(item["login"] for item in data if isinstance(item, dict) and item.get("login"))
    return ContributorsSnapshot(owner=owner, repo=repo, logins=logins)


def _gh_api(args: list[str]) -> None:
    gh = shutil.which("gh")
    if gh is None:
        raise GitError("gh CLI is required for the cache nudge; install it and retry")
    result = subprocess.run(
        [gh, "api", "--hostname", "github.com", *args], check=False, capture_output=True, text=True
    )
    if result.returncode != 0:
        detail = (result.stderr or result.stdout).strip()
        raise GitError(f"gh api {' '.join(args)} failed" + (f": {detail}" if detail else ""))


def _current_default_branch(owner: str, repo: str) -> str:
    gh = shutil.which("gh")
    if gh is None:
        raise GitError("gh CLI is required for the cache nudge")
    result = subprocess.run(
        [gh, "api", "--hostname", "github.com", f"/repos/{owner}/{repo}",
         "--jq", ".default_branch"],
        check=False, capture_output=True, text=True,
    )
    if result.returncode:
        raise GitError(f"could not read current default branch: {result.stderr.strip()}")
    return result.stdout.strip()


@contextlib.contextmanager
def _sigterm_guard() -> Generator[None, None, None]:
    def interrupt(_signum: int, _frame: FrameType | None) -> None:
        signal.signal(signal.SIGTERM, signal.SIG_IGN)
        raise GitError("cache nudge interrupted by SIGTERM")

    try:
        previous = signal.signal(signal.SIGTERM, interrupt)
    except ValueError as exc:
        raise GitError("cache nudge requires the main thread for SIGTERM recovery") from exc
    try:
        yield
    finally:
        signal.signal(signal.SIGTERM, previous)


def toggle_default_branch(
    work: Path,
    owner: str,
    repo: str,
    branch: str,
    sleep_s: int = 90,
    *,
    verified_tip: str | None = None,
) -> None:
    """Push a scratch branch, flip the default to it, sleep, then restore.

    An interrupted wait attempts to restore the default before deleting the
    scratch branch. If restoration fails, the scratch branch is retained.
    """
    default_branch = _current_default_branch(owner, repo)
    if default_branch != branch:
        raise GitError(
            f"default branch is {default_branch!r}, not {branch!r}; refusing cache nudge"
        )
    current = git(
        work, "--no-replace-objects", "rev-parse", "--verify",
        f"refs/heads/{branch}^{{commit}}", check=False,
    )
    if current.returncode or not current.stdout.strip():
        raise GitError("cannot read cache-nudge source branch")
    source = current.stdout.strip()
    if verified_tip is not None and source != verified_tip:
        raise GitError("local branch changed after verification; refusing cache nudge")
    scratch_ref = f"refs/heads/{_REFRESH_BRANCH}"

    def remove_scratch() -> None:
        try:
            git(
                work, "push", "--no-follow-tags", "--recurse-submodules=no",
                f"--force-with-lease={scratch_ref}:{source}",
                "origin", f":{scratch_ref}",
            )
        except (subprocess.CalledProcessError, GitError) as error:
            detail = (
                error.stderr if isinstance(error, subprocess.CalledProcessError) else str(error)
            )
            raise GitError(
                f"scratch deletion failed; outcome may be unknown; inspect {scratch_ref}: {detail}"
            ) from error

    with _sigterm_guard():
        try:
            pushed = git(
                work, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no",
                f"--force-with-lease={scratch_ref}:", "origin",
                f"{source}:{scratch_ref}",
            )
        except BaseException as error:
            raise GitError(
                f"scratch push failed or was interrupted; outcome may be unknown; "
                f"inspect {scratch_ref}: {error}"
            ) from error
        if not any(line.startswith("*\t") for line in pushed.stdout.splitlines()):
            raise GitError("scratch branch was not created; refusing to alter an existing branch")
        try:
            _gh_api(
                ["-X", "PATCH", f"/repos/{owner}/{repo}", "-f", f"default_branch={_REFRESH_BRANCH}"]
            )
        except BaseException as switch_error:
            try:
                _gh_api(["-X", "PATCH", f"/repos/{owner}/{repo}", "-f", f"default_branch={branch}"])
            except BaseException as restore_error:
                raise GitError(
                    f"default branch switch failed: {switch_error}; "
                    f"could not restore default branch; scratch branch retained: {restore_error}"
                ) from restore_error
            try:
                remove_scratch()
            except GitError as cleanup_error:
                raise GitError(
                    f"default branch switch failed: {switch_error}; {cleanup_error}"
                ) from cleanup_error
            raise
        try:
            print(f"cache nudge: default branch is {_REFRESH_BRANCH}; waiting {sleep_s}s")
            time.sleep(sleep_s)
        finally:
            try:
                _gh_api(
                    ["-X", "PATCH", f"/repos/{owner}/{repo}", "-f", f"default_branch={branch}"]
                )
            except BaseException as restore_error:
                raise GitError(
                    f"could not restore default branch; scratch branch retained: {restore_error}"
                ) from restore_error
            remove_scratch()
            print("cache nudge: default branch restored and scratch branch deleted")
