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

from . import git_utils, history, publish, rewrite, verify
from .platform import (
    ContributorsSnapshot,
    contributors_via_api,
    gh_available,
    github_target,
    toggle_default_branch,
)

__all__ = [
    "PipelineError",
    "RewritePlan",
    "RewriteReport",
    "preview_commits",
    "run_check",
    "run_rewrite",
]


class PipelineError(RuntimeError):
    """Raised when a safety invariant fails or a precondition is missing."""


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


def _is_linked_worktree(work: Path) -> bool:
    git_dir = git_utils.git(work, "rev-parse", "--git-dir", check=False)
    if git_dir.returncode != 0:
        raise PipelineError(f"cannot determine git dir: {work}: {git_dir.stderr.strip()}")
    common_dir = git_utils.git(work, "rev-parse", "--git-common-dir", check=False)
    if common_dir.returncode != 0:
        raise PipelineError(
            f"cannot determine git common dir: {work}: {common_dir.stderr.strip()}"
        )
    git_dir_text = git_dir.stdout.strip()
    common_dir_text = common_dir.stdout.strip()
    if not git_dir_text or not common_dir_text:
        raise PipelineError(f"git dir metadata is empty: {work}")
    return (work / git_dir_text).resolve() != (work / common_dir_text).resolve()


def _has_object_alternates(work: Path) -> bool:
    """Return True when repository configures Git object alternates."""
    raw = git_utils.git(
        work, "rev-parse", "--git-path", "objects/info/alternates", check=False
    )
    if raw.returncode != 0:
        raise PipelineError(
            f"cannot determine alternates path: {work}: {raw.stderr.strip()}"
        )
    rel = raw.stdout.strip()
    if not rel:
        return False
    path = Path(rel)
    if not path.is_absolute():
        path = (work / path).resolve()
    try:
        content = path.read_text(encoding="utf-8", errors="replace")
    except OSError as err:
        if isinstance(err, FileNotFoundError):
            return False
        raise PipelineError(f"cannot read alternates file {path}: {err}") from err
    return any(line.strip() for line in content.splitlines())


def _has_env_object_alternates() -> bool:
    """Return True when the environment configures Git object alternates."""
    return bool(os.environ.get("GIT_ALTERNATE_OBJECT_DIRECTORIES", "").strip())


def _has_partial_clone(work: Path) -> bool:
    """Return True when local config indicates a partial clone/promisor remote."""
    checks = [
        (
            "config",
            "--local",
            "--get",
            "extensions.partialclone",
        ),
        (
            "config",
            "--local",
            "--get-regexp",
            r"^remote\..*\.promisor$",
        ),
        (
            "config",
            "--local",
            "--get-regexp",
            r"^remote\..*\.partialclonefilter$",
        ),
    ]
    for args in checks:
        result = git_utils.git(work, *args, check=False)
        if result.returncode == 0:
            if result.stdout.strip():
                return True
            continue
        if result.returncode == 1:
            continue  # key absent
        raise PipelineError(
            f"cannot determine partial-clone configuration: {work}: "
            f"git {' '.join(args)} failed ({result.returncode}): {result.stderr.strip()}"
        )
    return False


def _require_supported_object_format(work: Path) -> None:
    result = git_utils.git(work, "rev-parse", "--show-object-format", check=False)
    if result.returncode != 0:
        raise PipelineError(f"cannot determine repository object format: {work}")
    fmt = result.stdout.strip()
    if fmt != "sha1":
        raise PipelineError(f"unsupported repository object format {fmt!r}: {work}")


def _require_git_repo(work: Path) -> None:
    result = git_utils.git(work, "rev-parse", "--is-inside-work-tree", check=False)
    if result.returncode != 0 or result.stdout.strip() != "true":
        bare = git_utils.git(work, "rev-parse", "--is-bare-repository", check=False)
        if bare.returncode == 0 and bare.stdout.strip() == "true":
            raise PipelineError(f"bare repository is not supported: {work}")
        raise PipelineError(f"not a git repository: {work}")
    _require_supported_object_format(work)
    if _is_linked_worktree(work):
        raise PipelineError(f"linked worktree is not supported: {work}")
    if _has_env_object_alternates() or _has_object_alternates(work):
        raise PipelineError(
            f"repository with object alternates is not supported: {work}"
        )
    if _has_partial_clone(work):
        raise PipelineError(
            f"partial clone / promisor remote is not supported: {work}"
        )


def split_remote(url: str) -> tuple[str, str] | None:
    """Best-effort (owner, repo) from a remote URL; None when unparseable.

    Accepts https://host/owner/repo.git, ssh://git@host/owner/repo.git and
    scp-style git@host:owner/repo.git. Rejects local paths and anything
    without a scheme or scp-style host (a real owner never contains a "/"),
    so a local-path remote cannot trigger a doomed API call.
    """
    stripped = url.removesuffix(".git")
    if "://" in stripped:  # https://host/owner/repo or ssh://git@host/owner/repo
        rest = stripped.split("://", 1)[1]
        if "/" in rest:  # drop the host segment
            rest = rest.split("/", 1)[1]
    elif stripped.startswith("git@") and ":" in stripped:  # git@host:owner/repo
        rest = stripped.split(":", 1)[1]
    else:
        return None
    owner, sep, repo = rest.rpartition("/")
    if not sep or not owner or not repo or "/" in owner:
        return None
    return owner, repo


def preview_commits(work: Path) -> list[tuple[str, str]]:
    """Return ``(full_sha, subject)`` for commits a rewrite would change."""
    _require_git_repo(work)
    return git_utils.preview_matches(work)


def run_check(work: Path) -> verify.CheckResult:
    """Scan *work* for AI attribution; never modifies anything."""
    _require_git_repo(work)
    return verify.check_attribution(work)


def _require_rewrite_ready(work: Path) -> None:
    head = git_utils.git(work, "symbolic-ref", "-q", "HEAD", check=False)
    if head.returncode != 0:
        raise PipelineError(
            "cannot rewrite with detached HEAD; check out the target branch first"
        )
    unborn = git_utils.git(
        work,
        "--no-replace-objects",
        "rev-parse",
        "--verify",
        "--quiet",
        "HEAD^{commit}",
        check=False,
    )
    if unborn.returncode != 0:
        raise PipelineError(
            "cannot rewrite a repository with unborn HEAD; create an initial commit first"
        )
    shallow = git_utils.git(work, "rev-parse", "--is-shallow-repository", check=False)
    if shallow.returncode != 0:
        detail = (shallow.stderr or shallow.stdout).strip()
        suffix = f": {detail}" if detail else ""
        raise PipelineError("could not determine repository depth" + suffix)
    if shallow.stdout.strip() == "true":
        raise PipelineError(
            "cannot rewrite a shallow repository; obtain complete history first"
        )
    if shallow.stdout.strip() != "false":
        raise PipelineError("could not determine repository depth")
    status = git_utils.git(
        work, "status", "--porcelain=v1", "-z", "--untracked-files=normal", check=False,
    )
    if status.returncode != 0:
        detail = (status.stderr or status.stdout).strip()
        suffix = f": {detail}" if detail else ""
        raise PipelineError("could not check working tree status" + suffix)
    if status.stdout:
        raise PipelineError(
            "cannot rewrite with staged, unstaged, or untracked changes; "
            "preserve them outside the work tree first"
        )


def _require_target_branch(work: Path, branch: str) -> str:
    """Resolve the target branch tree before backup/mutation; fail closed."""
    tree = git_utils.current_tree(work, branch)
    if tree:
        return tree
    ref = git_utils.git(
        work,
        "--no-replace-objects",
        "rev-parse",
        "--verify",
        "--quiet",
        f"refs/heads/{branch}^{{commit}}",
        check=False,
    )
    if ref.returncode != 0:
        raise PipelineError(
            f"target branch {branch!r} does not exist in {work}; "
            "rewrite requires an existing local branch"
        )
    raise PipelineError(
        f"target branch {branch!r} cannot be resolved to a tree in {work}"
    )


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
            raise PipelineError(
                f"rewrite recovery state marker is not a regular file: {path}"
            )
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


def run_rewrite(plan: RewritePlan) -> RewriteReport:
    """Execute the full guarded sequence; pushes only when ``plan.push``."""
    work = plan.work_dir.resolve()
    _require_git_repo(work)
    _require_rewrite_ready(work)
    report = RewriteReport(plan=plan)
    if plan.push and not plan.remote_url:
        raise PipelineError("--push requires --remote-url")
    if (
        plan.push and plan.remote_url and not Path(plan.remote_url).is_absolute()
        and ":" not in plan.remote_url
    ):
        raise PipelineError("--push requires an absolute local path or a full remote URL")
    expected_remote: str | None = None
    backup_source: str | None = None
    nudge_target = github_target(plan.remote_url or "") if plan.nudge_cache else None
    if plan.nudge_cache and nudge_target is None:
        raise PipelineError("--nudge-cache requires a github.com HTTPS or SSH remote URL")
    if plan.nudge_cache and not gh_available():
        raise PipelineError("--nudge-cache requires the gh CLI")

    before = _require_target_branch(work, plan.branch)
    report.before_tree = before
    if (plan.push or plan.nudge_cache) and plan.backup_dir is None:
        raise PipelineError("rewrite with --push/--nudge-cache requires --backup-dir")
    backed_up_refs = rewrite._ref_fingerprint(work)
    snapshot = history.capture(work, backed_up_refs, clean=True)
    if rewrite._ref_fingerprint(work) != backed_up_refs:
        raise PipelineError("local refs changed during preflight; refusing rewrite")
    if not snapshot.matches:
        report.skipped = True
        report.after_tree = before
        return report
    snapshot.require_consent(plan.allow_signature_loss)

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
            backup, "-c", f"core.hooksPath={os.devnull}", "fetch", "--no-tags",
            "--no-write-fetch-head", "--no-recurse-submodules", "--", str(work),
            "+refs/*:refs/sanitize-backup/*",
        )
        saved = rewrite._ref_fingerprint(backup)
        if any(saved.get(prefix + ref.removeprefix("refs/"), ("", ""))[0] != info[0]
               for ref, info in backed_up_refs.items()):
            raise PipelineError("local ref snapshot does not match backup; refusing rewrite")
        git_utils.git(backup, "--no-replace-objects", "fsck", "--full", "--no-reflogs")
        if plan.push or plan.nudge_cache:
            backup_source = publish.origin_url(backup)
            publish.verify_origin(work, backup_source)
            if plan.nudge_cache and github_target(backup_source) != nudge_target:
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
        work, "--no-replace-objects", "rev-parse", "--verify", f"{branch_ref}^{{commit}}",
        check=False,
    )
    if tip_result.returncode or not tip_result.stdout.strip():
        raise PipelineError("could not read rewritten branch tip")
    verified_tip = tip_result.stdout.strip()
    if verified_refs[branch_ref][0] != verified_tip:
        raise PipelineError("branch tip changed after history verification")
    tip_tree = git_utils.git(
        work, "--no-replace-objects", "rev-parse", "--verify", f"{verified_tip}^{{tree}}",
        check=False,
    )
    if tip_tree.returncode or tip_tree.stdout.strip() != before:
        raise PipelineError("rewritten branch tip tree changed; refusing to continue")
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
            work, plan.remote_url, plan.branch, verified_tip=verified_tip,
            expected_remote=expected_remote, backup_source=backup_source,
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
    pair = split_remote(plan.remote_url) if plan.remote_url else None
    if pair is not None:
        owner, repo = pair
        try:
            report.contributors = contributors_via_api(owner, repo)
        except Exception as exc:  # network/rate-limit: informational only
            print(f"warning: contributors check skipped ({exc})")

    # Step 6 - last-resort sidebar-cache nudge, only when explicitly requested.
    if plan.nudge_cache:
        if nudge_target is None or backup_source is None:
            raise PipelineError("cache nudge requires a verified mirror backup")
        publish.add_origin(work, plan.remote_url or "")
        publish.verify_origin(work, backup_source)
        owner, repo = nudge_target
        _write_state(
            plan.backup_dir,
            phase="nudge-started",
            work_dir=str(work),
            branch=plan.branch,
            remote_url=plan.remote_url,
            before_tree=before,
            after_tree=report.after_tree,
            verified_tip=locals().get("verified_tip"),
            expected_remote=expected_remote,
            pushed=report.pushed,
        )
        # Toggle pushes the refresh branch itself and rolls back on Ctrl-C.
        toggle_default_branch(work, owner, repo, plan.branch, verified_tip=verified_tip)

    _write_state(
        plan.backup_dir,
        phase="completed",
        work_dir=str(work),
        branch=plan.branch,
        remote_url=plan.remote_url,
        before_tree=before,
        after_tree=report.after_tree,
        verified_tip=locals().get("verified_tip"),
        expected_remote=expected_remote,
        pushed=report.pushed,
    )
    return report
