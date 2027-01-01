#!/usr/bin/env python3
"""Checks the Developer Certificate of Origin sign-off on the commits of a pull request.

Every commit in BASE..HEAD, merge commits aside, needs a `Signed-off-by: Name <email>` trailer with its author's
email (CONTRIBUTING.md, "Sign your commits").

Usage: python3 hack/check-dco.py BASE HEAD
"""
import re
import subprocess
import sys

signoff = re.compile(r"^Signed-off-by: .* <([^>]+)>\s*$", re.MULTILINE)


def git(*args):
    return subprocess.run(["git", *args], check=True, capture_output=True, text=True).stdout


def unsigned(base, head):
    """The commits in base..head without their author's sign-off, as "sha subject" lines."""
    missing = []
    for sha in git("rev-list", "--no-merges", f"{base}..{head}").split():
        email, subject, body = git("show", "-s", "--format=%ae%x00%s%x00%B", sha).split("\0", 2)
        if email.lower() not in (e.lower() for e in signoff.findall(body)):
            missing.append(f"{sha[:12]} {subject}")
    return missing


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    missing = unsigned(sys.argv[1], sys.argv[2])
    for line in missing:
        print(f"no sign-off by the author: {line}")
    if missing:
        print(f"\nSign them off: git rebase --signoff {sys.argv[1]}, then push again (CONTRIBUTING.md).")
        sys.exit(1)
    print("every commit is signed off")


if __name__ == "__main__":
    main()
