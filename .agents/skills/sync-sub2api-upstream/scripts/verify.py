"""Compare the staged merge with an independent replay of the entire fork patch."""

import os
import subprocess
import tempfile
from pathlib import Path


def git(*args, env=None, data=None):
    result = subprocess.run(["git", *args], env=env, input=data, stdout=subprocess.PIPE)
    if result.returncode:
        raise SystemExit(result.returncode)
    return result.stdout


def main():
    if git("rev-parse", "--show-prefix").strip() or git("branch", "--show-current").strip() != b"tappo":
        raise SystemExit("Run at the repository root on branch tappo during a merge.")
    target = git("rev-parse", "--verify", "MERGE_HEAD").decode().strip()
    bases = git("merge-base", "--all", "HEAD", target).decode().splitlines()
    if len(bases) != 1 or git("ls-files", "-u") or git("diff", "--name-only"):
        raise SystemExit("Review merge bases, unresolved conflicts and unstaged changes first.")
    staged = git("write-tree")
    patch = git("diff", "--binary", "--full-index", "--no-renames", "--no-ext-diff",
                "--no-textconv", "--no-color", bases[0], "HEAD")
    # Reapply to a disposable index. Neither the user's files nor the merge index are touched.
    with tempfile.TemporaryDirectory(prefix="sub2api-verify-") as tmp:
        env = dict(os.environ, GIT_INDEX_FILE=str(Path(tmp) / "index"))
        git("read-tree", target, env=env)
        if patch:
            git("apply", "--cached", "--whitespace=nowarn", "-", data=patch, env=env)
        expected = git("write-tree", env=env)
    if staged != expected:
        print("Differences from replay (review before committing):", flush=True)
        subprocess.run(["git", "diff", "--stat", expected.decode().strip(), staged.decode().strip()])
        raise SystemExit(1)
    print("Exact match: upstream + previous fork patch = staged tree", staged.decode().strip())


if __name__ == "__main__":
    main()
