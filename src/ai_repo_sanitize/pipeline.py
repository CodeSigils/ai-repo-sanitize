"""End-to-end pipeline: the guarded sequence from the article.

A rewrite requires consent for signature loss and verifies reachable trees,
ancestry and message bytes. Publication also requires a mirror backup, a
clean residual scan and explicit ``push=True``.
"""

from __future__ import annotations

import contextlib
import json
import os
from dataclasses import dataclass, field
from pathlib import Path
from urllib.parse import urlsplit

from . import git_utils, history, publish, rewrite, verify
from .platform import (
    ContributorsSnapshot,
    contributors_via_api,
    gh_available,
    github_target,
    toggle_default_branch,
)
from .safety import PipelineError, require_git_repo, require_rewrite_ready

__all__ = [
    "PipelineError",
    "RewritePlan",
    "RewriteReport",
    "preview_commits",
    "run_check",
    "run_rewrite",
]


@dataclass(frozen=True)
class RewritePlan:
    """Everything the rewrite pass needs, decided up front."""

    work_dir: Path
    branch: str
    remote_url: str | None = None
    backup_dir: Path | None = None
    push: bool = False
    nudge_cache: bool = False
    allow_signature_loss: bool = False
    approve_removal: tuple[str, ...] = ()
    check_contributors: bool = False


@dataclass
class RewriteReport:
    """Observable outcome of a rewrite run."""

    plan: RewritePlan
    preview: list[tuple[str, str]] = field(default_factory=list)
    before_tree: str | None = None
    after_tree: str | None = None
    residual: list[tuple[str, bytes]] = field(default_factory=list)
    pushed: bool = False
    contributors: ContributorsSnapshot | None = None
    skipped: bool = False
    changed_refs: tuple[str, ...] = ()
    outside_target: tuple[str, ...] = ()
    target_changed: bool = False


def split_remote(url: str) -> tuple[str, str] | None:
    """Only a validated GitHub target may be used for GitHub API calls."""
    return github_target(url)


def preview_commits(work: Path) -> list[tuple[str, str]]:
    """Return matching commits, excluding descendants changed only by reparenting."""
    require_git_repo(work)
    return git_utils.preview_matches(work)


def run_check(work: Path) -> verify.CheckResult:
    """Scan *work* for AI attribution; never modifies anything."""
    require_git_repo(work)
    return verify.check_attribution(work)


def _require_target_branch(work: Path, branch: str, refs: dict[str, tuple[str, str]]) -> str:
    ref = f"refs/heads/{branch}"
    if (
        ref not in refs
        or refs[ref][1]
        or branch.startswith("-")
        or git_utils.git(work, "check-ref-format", ref, check=False).returncode
    ):
        raise PipelineError(f"target branch {branch!r} does not exist as a direct local branch")
    oid = refs[ref][0]
    tree = git_utils.git(
        work, "--no-replace-objects", "rev-parse", "--verify", f"{oid}^{{tree}}", check=False
    )
    if tree.returncode or not tree.stdout.strip():
        raise PipelineError(f"target branch {branch!r} cannot be resolved to a tree")
    return tree.stdout.strip()


def _state_path(backup_dir: Path) -> Path:
    backup = backup_dir.resolve()
    return backup.with_name(backup.name + ".rewrite-state.json")


def _state_temp_path(backup_dir: Path) -> Path:
    path = _state_path(backup_dir)
    return path.with_name(path.name + ".tmp")


def _require_no_existing_rewrite_state(backup_dir: Path) -> None:
    marker = _state_path(backup_dir)
    tmp = _state_temp_path(backup_dir)
    if marker.exists() or marker.is_symlink():
        raise PipelineError(
            f"rewrite recovery state marker already exists: {marker}; "
            "inspect or remove it only after confirming no rewrite is in progress"
        )
    if tmp.exists() or tmp.is_symlink():
        raise PipelineError(
            f"rewrite recovery state marker temp path already exists: {tmp}; "
            "inspect or remove it only after confirming no rewrite is in progress"
        )


def _write_state(backup_dir: Path | None, **fields: object) -> None:
    if backup_dir is None:
        return
    path = _state_path(backup_dir)
    payload = {"version": 1, "backup_dir": str(backup_dir.resolve()), **fields}
    tmp = _state_temp_path(backup_dir)
    data = json.dumps(payload, sort_keys=True) + "\n"
    try:
        if (path.exists() or path.is_symlink()) and (path.is_symlink() or not path.is_file()):
            raise PipelineError(f"rewrite recovery state marker is not a regular file: {path}")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                fh.write(data)
                fh.flush()
                os.fsync(fh.fileno())
        except Exception:
            with contextlib.suppress(OSError):
                os.unlink(tmp)
            raise
        os.replace(tmp, path)
    except PipelineError:
        raise
    except OSError as exc:
        raise PipelineError(
            f"could not write rewrite state for phase {fields.get('phase')!r} at {path}: {exc}; "
            "inspect the backup, worktree and remote before retrying"
        ) from exc
    try:
        dfd = os.open(path.parent, os.O_RDONLY)
    except OSError:
        return
    try:
        os.fsync(dfd)
    except OSError:
        pass
    finally:
        os.close(dfd)


def _validate_remote(remote: str) -> None:
    """Keep embedded credentials out of Git config, diagnostics and phase markers."""
    if Path(remote).is_absolute():
        return
    if any(c in remote for c in "\r\n\t?#"):
        raise PipelineError("remote must not contain control characters, query or fragment")
    if "://" not in remote:
        if "@" in remote and not remote.startswith("git@"):
            raise PipelineError("use a credential-free URL or git@host:path")
        return
    try:
        url = urlsplit(remote)
        if url.password is not None or (
            url.username is not None and (url.scheme != "ssh" or url.username != "git")
        ):
            raise PipelineError("use a credential-free remote URL and a Git credential helper")
    except ValueError as exc:
        raise PipelineError("invalid remote URL") from exc


def run_rewrite(plan: RewritePlan) -> RewriteReport:
    """Execute the full guarded sequence; pushes only when ``plan.push``."""
    work = plan.work_dir.resolve()
    require_git_repo(work)
    require_rewrite_ready(work)
    report = RewriteReport(plan=plan)
    if plan.remote_url:
        _validate_remote(plan.remote_url)
    if plan.push and not plan.remote_url:
        raise PipelineError("--push requires --remote-url")
    if (
        plan.push
        and plan.remote_url
        and not Path(plan.remote_url).is_absolute()
        and ":" not in plan.remote_url
    ):
        raise PipelineError("--push requires an absolute local path or a full remote URL")
    expected_remote: str | None = None
    backup_source: str | None = None
    nudge_target = github_target(plan.remote_url or "") if plan.nudge_cache else None
    if plan.nudge_cache and nudge_target is None:
        raise PipelineError("--nudge-cache requires a github.com HTTPS or SSH remote URL")
    if plan.nudge_cache and not plan.push:
        raise PipelineError("--nudge-cache requires --push and verified publication")
    if plan.check_contributors and (not plan.push or not github_target(plan.remote_url or "")):
        raise PipelineError("--check-contributors requires --push to a validated github.com remote")
    if plan.nudge_cache and not gh_available():
        raise PipelineError("--nudge-cache requires the gh CLI")

    backed_up_refs = rewrite._ref_fingerprint(work)
    before = _require_target_branch(work, plan.branch, backed_up_refs)
    report.before_tree = before
    if (plan.push or plan.nudge_cache) and plan.backup_dir is None:
        raise PipelineError("rewrite with --push/--nudge-cache requires --backup-dir")
    snapshot = history.capture(work, backed_up_refs, clean=True)
    if rewrite._ref_fingerprint(work) != backed_up_refs:
        raise PipelineError("local refs changed during preflight; refusing rewrite")
    if not snapshot.matches and plan.approve_removal:
        raise PipelineError("stale removal approval; run preview again")
    if not snapshot.matches:
        report.skipped = True
        report.after_tree = before
        return report
    snapshot.require_consent(plan.allow_signature_loss, plan.approve_removal)

    target_ref = f"refs/heads/{plan.branch}"
    if plan.push and not snapshot.has_match(target_ref):
        raise PipelineError(
            f"no matching commit on {plan.branch}; matches exist only outside the publication "
            "target. No rewrite or push performed"
        )

    # Step 0 - mirror backup (the escape hatch). Refuse to overwrite one.
    if plan.backup_dir is not None:
        _require_no_existing_rewrite_state(plan.backup_dir)
        backup = plan.backup_dir.resolve()
        if backup.exists():
            raise PipelineError(
                f"backup mirror already exists: {backup} "
                "(remove it only after confirming the rewrite is good)"
            )
        if plan.remote_url is None:
            raise PipelineError("--backup-dir requires --remote-url (mirror backup needs a source)")
        backup.parent.mkdir(parents=True, exist_ok=True)
        git_utils.git(work.parent, "clone", "--mirror", "--", plan.remote_url, str(backup))
        backup_refs = rewrite._ref_fingerprint(backup)
        prefix = "refs/sanitize-backup/"
        if any(ref.startswith(prefix) for ref in backup_refs):
            raise PipelineError("backup contains reserved local snapshot namespace")
        git_utils.git(
            backup,
            "-c",
            f"core.hooksPath={os.devnull}",
            "fetch",
            "--no-tags",
            "--no-write-fetch-head",
            "--no-recurse-submodules",
            "--",
            str(work),
            "+refs/*:refs/sanitize-backup/*",
        )
        saved = rewrite._ref_fingerprint(backup)
        if any(
            saved.get(prefix + ref.removeprefix("refs/"), ("", ""))[0] != info[0]
            for ref, info in backed_up_refs.items()
        ):
            raise PipelineError("local ref snapshot does not match backup; refusing rewrite")
        git_utils.git(backup, "--no-replace-objects", "fsck", "--full", "--no-reflogs")
        if plan.push or plan.nudge_cache:
            backup_source = publish.origin_url(backup)
            publish.verify_origin(work, backup_source)
            if (plan.nudge_cache or plan.check_contributors) and (
                github_target(backup_source) != github_target(plan.remote_url)
            ):
                raise PipelineError("backup source does not match the GitHub API target")
            branch_ref = f"refs/heads/{plan.branch}^{{commit}}"
            backup_tip = git_utils.git(
                backup, "--no-replace-objects", "rev-parse", "--verify", branch_ref, check=False
            )
            local_tip = git_utils.git(
                work, "--no-replace-objects", "rev-parse", "--verify", branch_ref, check=False
            )
            if backup_tip.returncode or local_tip.returncode or not backup_tip.stdout.strip():
                raise PipelineError("backup or local branch tip is unavailable")
            expected_remote = backup_tip.stdout.strip()
            if local_tip.stdout.strip() != expected_remote:
                raise PipelineError("local branch does not match the backed-up remote tip")

    _write_state(
        plan.backup_dir,
        phase="backup-ready",
        work_dir=str(work),
        branch=plan.branch,
        remote_url=plan.remote_url,
        before_tree=before,
        expected_remote=expected_remote,
    )

    # Step 1 - require preview and the raw object scan to agree.
    report.preview = git_utils.preview_matches(work)

    if {sha for sha, _ in report.preview} != snapshot.matches:
        raise PipelineError("preview differs from raw attribution scan; refusing rewrite")
    if rewrite._ref_fingerprint(work) != backed_up_refs:
        raise git_utils.GitError("local refs changed after backup; refusing rewrite")

    # Step 2 - filter only after consent and backup checks.
    rewrite._apply(work, backed_up_refs)
    _write_state(
        plan.backup_dir,
        phase="rewritten-unverified",
        work_dir=str(work),
        branch=plan.branch,
        remote_url=plan.remote_url,
        before_tree=before,
        expected_remote=expected_remote,
    )

    # Step 3 - verify every message and tree before allowing publication.
    verified_refs = rewrite._ref_fingerprint(work)
    snapshot.verify(history.capture(work, verified_refs, clean=False))
    after = git_utils.current_tree(work, plan.branch)
    report.after_tree = after
    if not verify.tree_unchanged(work, plan.branch, before):
        raise PipelineError(
            f"tree changed during rewrite ({before} -> {after}); refusing to continue"
        )
    branch_ref = f"refs/heads/{plan.branch}"
    tip_result = git_utils.git(
        work,
        "--no-replace-objects",
        "rev-parse",
        "--verify",
        f"{branch_ref}^{{commit}}",
        check=False,
    )
    if tip_result.returncode or not tip_result.stdout.strip():
        raise PipelineError("could not read rewritten branch tip")
    verified_tip = tip_result.stdout.strip()
    if verified_refs[branch_ref][0] != verified_tip:
        raise PipelineError("branch tip changed after history verification")
    tip_tree = git_utils.git(
        work,
        "--no-replace-objects",
        "rev-parse",
        "--verify",
        f"{verified_tip}^{{tree}}",
        check=False,
    )
    if tip_tree.returncode or tip_tree.stdout.strip() != before:
        raise PipelineError("rewritten branch tip tree changed; refusing to continue")
    report.changed_refs = tuple(
        ref
        for ref, (old, symref) in backed_up_refs.items()
        if not symref and verified_refs[ref][0] != old
    )
    report.target_changed = target_ref in report.changed_refs
    report.outside_target = tuple(
        ref
        for ref in report.changed_refs
        if ref not in (target_ref, f"refs/remotes/origin/{plan.branch}")
    )
    if plan.push and not report.target_changed:
        raise PipelineError("target tip unchanged; refusing to claim a push")
    report.residual = verify.residual_commits(work, required_commit=verified_tip)
    if report.residual:
        raise PipelineError(
            f"attribution still present in {len(report.residual)} commit(s); refusing to continue"
        )
    _write_state(
        plan.backup_dir,
        phase="verified",
        work_dir=str(work),
        branch=plan.branch,
        remote_url=plan.remote_url,
        before_tree=before,
        after_tree=after,
        verified_tip=verified_tip,
        expected_remote=expected_remote,
    )

    # Step 4 - publish only when asked, via --force-with-lease.
    if plan.push:
        if plan.remote_url is None:
            raise PipelineError("--push requires --remote-url")
        if expected_remote is None or backup_source is None:
            raise PipelineError("push requires a verified mirror backup")
        _write_state(
            plan.backup_dir,
            phase="publish-started",
            work_dir=str(work),
            branch=plan.branch,
            remote_url=plan.remote_url,
            before_tree=before,
            after_tree=after,
            verified_tip=verified_tip,
            expected_remote=expected_remote,
        )
        publish.publish(
            work,
            plan.remote_url,
            plan.branch,
            verified_tip=verified_tip,
            expected_remote=expected_remote,
            backup_source=backup_source,
        )
        report.pushed = True
        _write_state(
            plan.backup_dir,
            phase="pushed",
            work_dir=str(work),
            branch=plan.branch,
            remote_url=plan.remote_url,
            before_tree=before,
            after_tree=after,
            verified_tip=verified_tip,
            expected_remote=expected_remote,
        )

    # Step 5 - check the surfaces: contributors widget cache.
    pair = (
        split_remote(plan.remote_url or "") if report.pushed and plan.check_contributors else None
    )
    if pair is not None:
        owner, repo = pair
        try:
            report.contributors = contributors_via_api(owner, repo)
        except Exception as exc:  # network/rate-limit: informational only
            print(f"warning: contributors check skipped ({exc})")

    # Step 6 - last-resort sidebar-cache nudge, only when explicitly requested.
    if plan.nudge_cache:
        if not report.pushed or nudge_target is None or backup_source is None:
            raise PipelineError("cache nudge requires a verified mirror backup")
        publish.add_origin(work, plan.remote_url or "")
        publish.verify_origin(work, backup_source)
        published = git_utils.git(
            work, "ls-remote", "--refs", "--exit-code", "origin", target_ref, check=False
        )
        if published.returncode or published.stdout.strip() != f"{verified_tip}\t{target_ref}":
            raise PipelineError("remote tip changed after publication; refusing cache nudge")
        owner, repo = nudge_target
        _write_state(
            plan.backup_dir,
            phase="nudge-started",
            work_dir=str(work),
            branch=plan.branch,
            remote_url=plan.remote_url,
            before_tree=before,
            after_tree=report.after_tree,
            verified_tip=verified_tip,
            expected_remote=expected_remote,
            pushed=report.pushed,
        )
        # Toggle pushes the refresh branch itself and rolls back on Ctrl-C.
        toggle_default_branch(work, owner, repo, plan.branch, verified_tip=verified_tip)

    _write_state(
        plan.backup_dir,
        phase="completed",
        changed_refs=report.changed_refs,
        outside_target=report.outside_target,
        target_changed=report.target_changed,
        cache_nudged=plan.nudge_cache,
        work_dir=str(work),
        branch=plan.branch,
        remote_url=plan.remote_url,
        before_tree=before,
        after_tree=report.after_tree,
        verified_tip=verified_tip,
        expected_remote=expected_remote,
        pushed=report.pushed,
    )
    return report
