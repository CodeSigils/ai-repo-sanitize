"""Command-line interface: ``check``, ``preview`` and ``rewrite``.

Exit codes: 0 = clean success, 1 = attribution found or operation failed,
2 = usage error (argparse default).
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

from . import __version__, patterns, pipeline
from .git_utils import GitError, preview_rows

__all__ = ["build_parser", "main"]


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="ai-repo-sanitize",
        description=(
            "Safely strip AI attribution trailers from git history: preview, "
            "rewrite, verify, publish; plus a read-only check mode for CI."
        ),
    )
    parser.add_argument("--version", action="version", version=f"%(prog)s {__version__}")
    sub = parser.add_subparsers(dest="command", required=True)

    check = sub.add_parser("check", help="scan a repo for AI attribution without changing anything")
    target = check.add_mutually_exclusive_group()
    target.add_argument(
        "--message-file", type=Path, help="check a proposed commit message (text only)"
    )
    target.add_argument("--path", type=Path, default=Path("."), help="work tree (default: .)")
    check.add_argument(
        "--format",
        choices=("text", "json"),
        default="text",
        help="output format (default: text)",
    )

    preview = sub.add_parser("preview", help="list commits with attribution matches")
    preview.add_argument("--path", type=Path, default=Path("."), help="work tree (default: .)")
    preview.add_argument(
        "--format",
        choices=("text", "json"),
        default="text",
        help="output format (default: text)",
    )

    rewrite = sub.add_parser(
        "rewrite",
        allow_abbrev=False,
        help="strip AI attribution from history with mandatory safety gates",
    )
    rewrite.add_argument("--path", type=Path, default=Path("."), help="work tree (default: .)")
    rewrite.add_argument(
        "--branch",
        default="master",
        help="branch to verify and optionally publish (filtering spans all refs)",
    )
    rewrite.add_argument(
        "--remote-url", help="remote for mirror backup and push (absolute path or full URL)"
    )
    rewrite.add_argument("--backup-dir", type=Path, help="mirror backup path (required for --push)")
    rewrite.add_argument(
        "--approve-removal",
        action="append",
        default=[],
        metavar="FULL_SHA:LINE",
        help="approve one ambiguous credit identified by preview; repeat for each reviewed line",
    )
    rewrite.add_argument(
        "--check-contributors",
        action="store_true",
        help="query GitHub contributors after a successful GitHub push",
    )
    rewrite.add_argument(
        "--allow-signature-loss",
        action="store_true",
        help="accept loss of existing commit and tag signatures across all local refs",
    )
    rewrite.add_argument(
        "--push",
        action="store_true",
        help="publish only the changed target branch with an explicit lease after verification",
    )
    rewrite.add_argument(
        "--nudge-cache",
        action="store_true",
        help="after --push, create a scratch branch, switch GitHub defaults and restore them",
    )
    return parser


def _print_commits(header: str, commits: list[tuple[str, str]]) -> None:
    print(header)
    for full_sha, subject in commits:
        print(f"  {full_sha[:12]} {subject}")


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        if args.command == "check":
            if args.message_file is not None:
                if args.format != "text":
                    parser.error("--message-file does not support --format json")
                try:
                    message = args.message_file.read_bytes()
                except OSError as error:
                    print(f"cannot read commit message: {error}", file=sys.stderr)
                    return 1
                if b"\0" in message or patterns.has_attribution(message):
                    print("commit message contains AI attribution or NUL bytes", file=sys.stderr)
                    return 1
                return 0
            result = pipeline.run_check(args.path)
            if args.format == "json":
                print(
                    json.dumps(
                        {
                            "command": "check",
                            "offending_commits": [
                                {
                                    "sha": full_sha,
                                    "subject": message.splitlines()[0].decode("utf-8", "replace")
                                    if message.splitlines()
                                    else "",
                                }
                                for full_sha, message in result.offending
                            ],
                            "scanned_commit_count": result.total,
                            "schema_version": 1,
                            "scope": "all_refs",
                        },
                        sort_keys=True,
                    )
                )
            else:
                print(
                    f"{result.total} commit(s) scanned across all refs, "
                    f"{len(result.offending)} with AI attribution"
                )
                for full_sha, message in result.offending:
                    first = message.splitlines()[0] if message.splitlines() else b""
                    print(f"  {full_sha[:12]} {first.decode('utf-8', 'replace')}")
            return 1 if result.offending else 0

        if args.command == "preview":
            matches = pipeline.run_check(args.path).offending
            commits = preview_rows(matches)
            review = [
                {"id": f"{oid}:{line}", "reason": reason}
                for oid, message in matches
                for line, reason in patterns.review_lines(message).items()
            ]
            if args.format == "json":
                print(
                    json.dumps(
                        {
                            "command": "preview",
                            "review_required": review,
                            "matching_commits": [
                                {"sha": full_sha, "subject": subject}
                                for full_sha, subject in commits
                            ],
                            "schema_version": 1,
                            "scope": "all_refs",
                        },
                        sort_keys=True,
                    )
                )
            else:
                _print_commits(
                    f"{len(commits)} commit(s) with attribution across all refs:", commits
                )
                for item in review:
                    print(f"review required: {item['id']} ({item['reason']})")
            return 0

        if args.command == "rewrite":
            plan = pipeline.RewritePlan(
                work_dir=args.path,
                branch=args.branch,
                remote_url=args.remote_url,
                backup_dir=args.backup_dir,
                push=args.push,
                nudge_cache=args.nudge_cache,
                allow_signature_loss=args.allow_signature_loss,
                approve_removal=tuple(args.approve_removal),
                check_contributors=args.check_contributors,
            )
            report = pipeline.run_rewrite(plan)
            if report.skipped:
                print("clean: no matches; no rewrite or push performed")
                return 0
            print(f"preview: {len(report.preview)} commit(s) flagged")
            if report.before_tree and report.after_tree == report.before_tree:
                print(f"verify: tree unchanged ({report.before_tree[:12]}...), verified")
            if report.residual:
                print(f"verify: FAILED - {len(report.residual)} commit(s) still match")
            else:
                print("verify: no attribution found in local refs")
            change = "changed" if report.target_changed else "unchanged"
            print(f"target: {plan.branch} {change}; {len(report.changed_refs)} local refs changed")
            if report.outside_target:
                print("outside publication target: " + ", ".join(report.outside_target))
            if report.pushed:
                print(f"pushed: {plan.branch} only via --force-with-lease")
                print("Other remote refs were not updated. Check a fresh full clone for all refs.")
            if report.contributors is not None:
                logins = ", ".join(report.contributors.logins[:10])
                print(f"contributors snapshot: {logins or '(empty)'}")
            return 1 if report.residual else 0

    except (pipeline.PipelineError, GitError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    return 2


if __name__ == "__main__":
    sys.exit(main())
