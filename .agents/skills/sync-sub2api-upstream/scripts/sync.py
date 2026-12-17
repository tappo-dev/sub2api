"""Preview an upstream pull, or start a reviewed local merge without committing."""

import argparse
import re
import subprocess
from datetime import datetime
from pathlib import Path


def git(*args):
    result = subprocess.run(["git", *args], stdout=subprocess.PIPE)
    if result.returncode:
        raise SystemExit(result.returncode)
    return result.stdout.decode("utf-8", errors="replace").strip()


def check_workspace():
    if git("rev-parse", "--show-prefix") or git("branch", "--show-current") != "tappo":
        raise SystemExit("Run at the repository root on branch tappo.")
    for remote, owner in (("upstream", "Wei-Shaw"), ("origin", "tappo-dev")):
        url = git("remote", "get-url", remote)
        pattern = rf"(?:https://|ssh://git@|git@)github\.com[:/]{owner}/sub2api(?:\.git)?/?"
        if not re.fullmatch(pattern, url, re.I):
            raise SystemExit(f"Check {remote}: expected github.com/{owner}/sub2api.")
    for marker in ("MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_START",
                   "rebase-apply", "rebase-merge", "sequencer"):
        if Path(git("rev-parse", "--git-path", marker)).exists():
            raise SystemExit(f"Another Git operation is active: {marker}")
    if git("status", "--porcelain=v1", "--untracked-files=normal"):
        raise SystemExit("Working tree not clean. Preserve local work before syncing.")


def fetch_target(name):
    version = r"v[0-9]+\.[0-9]+\.[0-9]+"
    if name == "stable":
        tags = git("ls-remote", "--refs", "--sort=-v:refname", "upstream", "refs/tags/v*")
        name = next(iter(re.findall(rf"refs/tags/({version})$", tags, re.M)), "")
    if name == "main":
        ref = "refs/remotes/upstream/main"
        git("fetch", "--no-tags", "upstream", f"refs/heads/main:{ref}")
    elif re.fullmatch(version, name):
        ref = f"refs/tags/{name}"
        git("fetch", "--no-tags", "upstream", f"{ref}:{ref}")
    else:
        raise SystemExit("Expected main, stable or a published vX.Y.Z tag.")
    return name, git("rev-parse", f"{ref}^{{commit}}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("target", nargs="?", default="main", help="main (default), stable or vX.Y.Z")
    parser.add_argument("--merge", metavar="HEAD..TARGET", help="exact range printed by the preview")
    args = parser.parse_args()
    check_workspace()
    head = git("rev-parse", "HEAD")
    name, target = fetch_target(args.target)
    span = f"{head}..{target}"
    if args.merge is not None and args.merge != span:
        raise SystemExit("The local or remote commit changed. Preview again.")
    bases = git("merge-base", "--all", head, target).splitlines()
    if len(bases) != 1:
        raise SystemExit("No unique merge base. Review history manually.")
    base = bases[0]
    print(f"HEAD: {head}\nBASE: {base}\nTARGET (upstream {name}): {target}")
    if base == target:
        print("Already integrated. No merge required.")
        return

    def files(rev):
        return set(git("diff", "--no-renames", "--name-only", base, rev).splitlines())

    overlap = sorted(files(head) & files(target))
    print(git("rev-list", "--count", span), "incoming commits;", git("diff", "--shortstat", base, target))
    print("Changed on both sides:", *overlap, sep="\n  ")
    if args.merge is None:
        print(f"After review, rerun with: --merge {span}")
        return

    check_workspace()
    if git("rev-parse", "HEAD") != head:
        raise SystemExit("HEAD changed. Preview again.")
    backup = f"backup/tappo-{datetime.now():%Y%m%d-%H%M%S}-{head[:9]}"
    git("branch", backup, head)
    print("Local backup:", backup, flush=True)
    result = subprocess.run(["git", "merge", "--no-ff", "--no-commit", "--no-autostash",
                             "--no-overwrite-ignore", "--no-rerere-autoupdate", target])
    if result.returncode:
        raise SystemExit(result.returncode)
    print("Merge staged only. Review and test before committing.")


if __name__ == "__main__":
    main()
