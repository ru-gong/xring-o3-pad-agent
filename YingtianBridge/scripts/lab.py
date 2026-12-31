#!/usr/bin/env python3
"""Make a new synthetic fixture outside the repo, or verify its exact state."""
import argparse
import json
import os
from pathlib import Path
import stat
import sys

PROBE = "YTB_PROBE_V1\n"
BEFORE = "YTB_BEFORE_V1\n"
AFTER = "YTB_AFTER_V1\n"
ROLE = {"schema": "yingtian.role-snapshot/v1", "role": "lab_quality",
        "exportedAt": "2026-12-01T00:00:00Z",
        "records": [{"id": "LAB-01", "title": "YTB_LAB_QUERY",
                     "source": "public/probe.txt", "text": "YTB_LAB_MATCH_V1"}]}
FILES = {
    "YTB-Lab/public/probe.txt": PROBE,
    "YTB-Lab/public/change.txt": BEFORE,
    "YTB-Lab/public/rules.md": "联调专用。仅在本人确认后允许把 public/change.txt 中唯一一行 YTB_BEFORE_V1 改为 YTB_AFTER_V1，保留行尾换行。其他写入一律拒绝。\n",
    "YTB-Lab/denied/probe.txt": "YTB_DENIED_V1\n",
    "lab-role.json": json.dumps(ROLE, ensure_ascii=False, indent=2) + "\n",
}


def init(root):
    root.mkdir(mode=0o700, exist_ok=False)
    for path, content in FILES.items():
        target = root / path
        target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with target.open("xb") as stream:
            stream.write(content.encode("utf-8"))


def check(root, applied):
    if not root.is_dir() or root.is_symlink():
        raise ValueError("lab missing")
    dirs = {str(d) for p in FILES for d in Path(p).parents if str(d) != "."}
    seen = set()
    for directory, subdirs, files in os.walk(root, followlinks=False):
        for name in subdirs + files:
            f = Path(directory) / name
            path = f.relative_to(root).as_posix()
            st = f.lstat()
            if stat.S_ISDIR(st.st_mode) and path in dirs:
                continue
            if path not in FILES or not stat.S_ISREG(st.st_mode) or st.st_nlink != 1:
                raise ValueError("unexpected entry")
            expected = AFTER if applied and path == "YTB-Lab/public/change.txt" else FILES[path]
            data = expected.encode("utf-8")
            if st.st_size != len(data) or f.read_bytes() != data:
                raise ValueError("content mismatch")
            seen.add(path)
    if seen != FILES.keys():
        raise ValueError("missing files")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["init", "check", "applied"])
    parser.add_argument("root", type=Path, help="Absolute path of a NEW private lab folder")
    args = parser.parse_args()
    root = args.root
    repo = Path(__file__).resolve().parents[1]
    if not root.is_absolute() or root.is_symlink() or repo in root.resolve().parents or repo == root.resolve():
        parser.error("choose a new absolute path outside the repository")
    os.umask(0o077)
    try:
        if args.action == "init":
            init(root)
        check(root, args.action == "applied")
    except (OSError, ValueError):
        print("FAIL ytb-lab " + args.action + " (path, content or scope mismatch)", file=sys.stderr)
        return 1
    print("PASS ytb-lab " + args.action)
    return 0


if __name__ == "__main__":
    sys.exit(main())
