#!/usr/bin/env python3
"""Owner-only Termux export for the isolated development sidecar. No network."""
import argparse
import json
import os
from pathlib import Path
import stat
import sys


def private(path, directory):
    info = path.lstat()
    kind = stat.S_ISDIR(info.st_mode) if directory else stat.S_ISREG(info.st_mode)
    if (not kind or info.st_uid != os.getuid() or info.st_mode & 0o077
            or path.resolve(strict=True) != path or not directory and info.st_nlink != 1):
        raise ValueError
    return info


def export(work):
    home = Path.home().resolve(strict=True)
    # Never fall back to the default profile's token or a shared storage path.
    profile = home / ".hermes/profiles/ytb-lab"
    secrets = profile / "secrets"
    token = secrets / "pad_chat_token"
    if not work.is_absolute() or work.parent != home or not work.name.startswith("ytb-lab."):
        raise ValueError
    private(work, True)
    private(secrets, True)
    info = private(token, False)
    if not 1 <= info.st_size <= 4098:
        raise ValueError
    with os.fdopen(os.open(token, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as source:
        if not os.path.samestat(info, os.fstat(source.fileno())):
            raise ValueError
        raw = source.read(4099).removesuffix(b"\n").removesuffix(b"\r")
    if not 1 <= len(raw) <= 4096 or not all(33 <= c <= 126 for c in raw):
        raise ValueError
    data = json.dumps(dict(sidecar="http://127.0.0.1:8788", token=raw.decode("ascii"),
                           client="hermes-pad-chat", version="0.4.2-bridge"))
    out = work / "hermes_config.json"
    with out.open("x", encoding="ascii") as f:
        try:
            f.write(data)
            f.flush()
        except OSError:
            out.unlink()
            raise


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    try:
        export(args.work)
    except (OSError, RuntimeError, ValueError):
        sys.exit("无法导出。请本人核对 ytb-lab 独立令牌、目录权限及是否已有同名文件。")
    print("已生成一次性 hermes_config.json，仅供本人在开发版导入。")
