"""Run area hooks for staged removals that pre-commit does not pass to files filters."""

import os
import re
import shlex
import subprocess
import sys


def main() -> int:
    # A move affects both the old component (D) and the new one (A).
    diff = subprocess.check_output(["git", "diff", "--cached", "--no-renames", "--name-status", "-z"])
    fields = iter(os.fsdecode(diff).split("\0")[:-1])
    removed, present = [], []
    for status, path in zip(fields, fields, strict=True):
        (removed if status == "D" else present).append(path)
    if not removed:
        return 0

    # A matching added or modified file already triggered the area hook.
    failed = False
    args = iter(sys.argv[1:])
    for pattern, entry in zip(args, args, strict=True):
        matches = re.compile(pattern).search
        if any(map(matches, removed)) and not any(map(matches, present)):
            print(entry, flush=True)
            if subprocess.run(shlex.split(entry), check=False).returncode:
                failed = True
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
