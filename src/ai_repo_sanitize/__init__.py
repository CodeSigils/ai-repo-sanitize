"""Review and remove recognized AI credit lines in Git commit messages.

- check scans reachable history or one message file.
- preview lists matching commits and review-required lines.
- rewrite filters locally and verifies the result. Publication requires
  a mirror backup and an explicit push of one selected branch.
"""

__version__ = "0.3.0"
