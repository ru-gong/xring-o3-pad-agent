#!/usr/bin/env bash
# Termux / macOS. Keep the Python helper inline and off disk, even in dry-run.
set +x
set -eu
umask 077
exec python3 -I -B -c '
import argparse
import ast
from contextlib import ExitStack
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import stat
import sys


RUNTIME = ("bridge_stdio.py", "SKILL.md", "tool_catalog.json",
           "smoke.py", "lab_flow.py", "make_hermes_config.py")
FIELDS = {"ca.pem": "ca", "client.pem": "clientCert", "client.key": "clientKey"}
BUNDLE = (*FIELDS, "pad.json")
LAUNCHER = "start_lab.py"
DIR = os.O_DIRECTORY | os.O_NOFOLLOW
UID = os.getuid()


class Invalid(Exception):
    """Only fixed, non-sensitive messages may be displayed."""


def require(condition, message):
    if not condition:
        raise Invalid(message)


class Parser(argparse.ArgumentParser):
    def error(self, message):
        raise Invalid("参数错误，请查看 --help")


def arguments():
    p = Parser(prog="pad-deploy.sh", allow_abbrev=False,
               description="默认只预演。部署需指定 --release-id，回滚执行 --rollback --apply。")
    mode = p.add_mutually_exclusive_group()
    mode.add_argument("--dry-run", action="store_true", help="预演，不写入")
    mode.add_argument("--apply", action="store_true", help="执行部署或回滚")
    action = p.add_mutually_exclusive_group()
    action.add_argument("--rollback", action="store_true", help="切回 previous，重复回滚保持该版本")
    action.add_argument("--verify", action="store_true", help="只读校验 current 和配对")
    p.add_argument("--target-home", default=os.environ.get("HOME"), help="已有的用户主目录，默认 HOME")
    p.add_argument("--source-dir", help="部署默认使用脚本所在仓库，校验时显式指定可逐文件比对")
    p.add_argument("--release-id", help="显式版本号，建议使用已核对的完整提交 SHA")
    p.add_argument("--pair-src", help="首次迁移或补齐配对的私有目录")
    p.add_argument("--sidecar-src", help="仅迁移 start_lab.py，传文件或其所在目录")
    args = p.parse_args(sys.argv[2:])
    if args.verify or args.rollback:
        require(args.pair_src is None and args.sidecar_src is None and args.release_id is None,
                "校验或回滚不接受迁移参数和版本号")
        require(not (args.verify and args.apply), "校验不能写入")
        require(not (args.rollback and args.source_dir is not None), "回滚仅使用本机已有版本")
    else:
        check_id(args.release_id)
    return args


def check_id(value):
    require(value and value not in (".", "..") and re.fullmatch(r"[A-Za-z0-9._-]+", value)
            and len(value) <= 255, "需要安全的 --release-id")
    return value


def checked_path(value):
    require(value and ".." not in Path(value).parts and value.isprintable(), "路径无效")
    path = Path(value).absolute()
    # macOS system aliases used by TMPDIR. Do not resolve any user-controlled link.
    if sys.platform == "darwin" and path.parts[1:2] in (("var",), ("tmp",)):
        path = Path("/private").joinpath(*path.parts[1:])
    require(path.anchor == "/" and path.name, "需要有效的本地路径")
    return path


def keep(fd):
    handles.callback(os.close, fd)
    return fd


def open_path(path):
    # Walk from / with openat. Android may only grant search access to ancestors.
    parent_flags = DIR | getattr(os, "O_PATH", os.O_RDONLY)
    fd = os.open("/", parent_flags)
    try:
        for part in path.parts[1:-1]:
            child = os.open(part, parent_flags, dir_fd=fd)
            os.close(fd)
            fd = child
        return keep(os.open(path.name, DIR | os.O_RDONLY, dir_fd=fd))
    finally:
        os.close(fd)


def private_dir(fd):
    s = os.fstat(fd)
    require(s.st_uid == UID and stat.S_IMODE(s.st_mode) == 0o700,
            "私有目录须归本人所有且权限为 0700")
    return fd


def directory(parent, name, create=False):
    """Return None for a missing managed directory during preflight."""
    if parent is None:
        return None
    try:
        fd = os.open(name, DIR | os.O_RDONLY, dir_fd=parent)
    except FileNotFoundError:
        if not create:
            return None
        os.mkdir(name, 0o700, dir_fd=parent)
        fd = os.open(name, DIR | os.O_RDONLY, dir_fd=parent)
    return private_dir(keep(fd))


def read_file(folder, name, *, private=False, limit=1 << 20):
    s = os.stat(name, dir_fd=folder, follow_symlinks=False)
    require(stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and 0 < s.st_size <= limit,
            "文件类型、链接数或大小异常")
    if private:
        require(s.st_uid == UID and stat.S_IMODE(s.st_mode) == 0o600,
                "私有文件须归本人所有且权限为 0600")
    flags = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK
    with os.fdopen(os.open(name, flags, dir_fd=folder), "rb") as stream:
        before = os.fstat(stream.fileno())
        require(os.path.samestat(s, before) and s.st_ctime_ns == before.st_ctime_ns,
                "读取前文件发生变化")
        data = stream.read(limit + 1)
        after = os.fstat(stream.fileno())
        require(len(data) == s.st_size and before.st_ctime_ns == after.st_ctime_ns,
                "读取时文件发生变化")
        return data


def write_new(folder, name, data):
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW
    # A failed write must not leave a truncated file that blocks a safe retry.
    stream = os.fdopen(os.open(name, flags, 0o600, dir_fd=folder), "wb")
    created = os.fstat(stream.fileno())
    try:
        with stream:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
    except OSError:
        if os.path.samestat(created, os.stat(name, dir_fd=folder, follow_symlinks=False)):
            os.unlink(name, dir_fd=folder)
        raise


def digest(data):
    return hashlib.sha256(data).hexdigest()


def runtime(folder, installed=True):
    require(folder is not None, "版本目录不存在")
    if installed:
        require(set(os.listdir(folder)) == set(RUNTIME), "版本文件与白名单不符")
    files = {n: read_file(folder, n, private=installed) for n in RUNTIME}
    # Never import or execute an adapter from the source or a past release.
    tree = ast.parse(files["bridge_stdio.py"])
    pins = [node.value.value for node in tree.body if isinstance(node, ast.Assign)
            and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name)
            and node.targets[0].id == "CATALOG_SHA256" and isinstance(node.value, ast.Constant)]
    catalog = files["tool_catalog.json"]
    require(pins == [digest(catalog)] and isinstance(json.loads(catalog), list),
            "工具目录与适配器声明的 SHA-256 不符")
    return files


def source_files(source_dir):
    source = (checked_path(source_dir) if source_dir is not None
              else checked_path(sys.argv[1]).parent.parent)
    return runtime(open_path(source / "pad" / "hermes"), installed=False)


def read_pair(folder, managed=True):
    if folder is None:
        return {}
    names = os.listdir(folder)
    if managed:
        require(set(names).issubset(BUNDLE), "配对目录含未知文件")
    return {n: read_file(folder, n, private=True, limit=65536) for n in BUNDLE if n in names}


def check_pair(files):
    require(len(files) == len(BUNDLE), "配对不完整，需本人提供 --pair-src")
    try:
        config = json.loads(files["pad.json"])
        consistent = all(files[n] == config[key].encode("ascii") for n, key in FIELDS.items())
    except (ValueError, KeyError, TypeError, AttributeError):
        consistent = False
    require(consistent, "配对批次不一致或格式有误")


def pair_plan(folder, source):
    current = read_pair(folder)
    src = private_dir(open_path(checked_path(source))) if source is not None else None
    if len(current) == len(BUNDLE):
        check_pair(current)
        return current, {}
    if not current and src is None:
        return {}, {}
    require(src is not None, "配对缺件，需本人提供 --pair-src")
    incoming = read_pair(src, managed=False)
    check_pair(incoming)
    require(all(incoming[n] == v for n, v in current.items()), "禁止混合不同批次的配对")
    return incoming, {n: v for n, v in incoming.items() if n not in current}


def sidecar_plan(folder, source):
    if source is None:
        return None
    path = checked_path(source)
    parent = open_path(path.parent if path.name == LAUNCHER else path)
    data = read_file(parent, LAUNCHER)
    if folder is not None and LAUNCHER in os.listdir(folder):
        require(read_file(folder, LAUNCHER, private=True) == data,
                "已有侧车脚本与来源不一致，拒绝覆盖")
        return None
    return data


def read_link(root, name):
    if root is None:
        return None
    try:
        target = os.readlink(name, dir_fd=root)
    except FileNotFoundError:
        return None
    prefix = "releases/"
    require(target.startswith(prefix), "版本链接必须指向本地 releases 目录")
    return check_id(target[len(prefix):])


def set_link(root, name, version):
    tmp = ".link-" + secrets.token_hex(12)
    os.symlink("releases/" + version, tmp, dir_fd=root)
    try:
        # renameat replaces the link itself on macOS and Termux, without a gap.
        os.replace(tmp, name, src_dir_fd=root, dst_dir_fd=root)
    except OSError:
        os.unlink(tmp, dir_fd=root)
        raise


def switch(root, current, previous, version, rollback):
    if current == version:
        return
    # Pin previous on rollback so retrying cannot reactivate a withdrawn release.
    save_current = not rollback and current is not None and current != previous
    if save_current:
        set_link(root, "previous", current)
    try:
        set_link(root, "current", version)
    except OSError:
        if save_current:
            if previous is None:
                os.unlink("previous", dir_fd=root)
            else:
                set_link(root, "previous", previous)
        raise


def publish(releases, version, files):
    stage = ".stage-" + secrets.token_hex(12)
    os.mkdir(stage, 0o700, dir_fd=releases)
    folder = directory(releases, stage)
    try:
        for name, data in files.items():
            write_new(folder, name, data)
        require(runtime(folder) == files, "暂存版本回读不一致")
        os.rename(stage, version, src_dir_fd=releases, dst_dir_fd=releases)
    except Exception:
        for name in RUNTIME:
            try:
                os.unlink(name, dir_fd=folder)
            except FileNotFoundError:
                pass
        os.rmdir(stage, dir_fd=releases)
        raise


def main():
    args = arguments()
    home = checked_path(args.target_home)
    base = home / "yingtian-bridge"
    home_fd = open_path(home)
    s = os.fstat(home_fd)
    require(s.st_uid == UID and not s.st_mode & 0o022, "目标 HOME 所有者或写权限不安全")
    # Serialize cooperating processes without creating a lock file on a dry-run.
    fcntl.flock(home_fd, (fcntl.LOCK_EX if args.apply else fcntl.LOCK_SH) | fcntl.LOCK_NB)
    root = directory(home_fd, base.name)
    releases = directory(root, "releases")
    current = read_link(root, "current")
    previous = read_link(root, "previous")
    pair = directory(root, "pair")
    active = directory(releases, current) if current else None
    require(current is None or active is not None, "current 指向无效版本")
    if args.verify:
        files = runtime(active)
        if args.source_dir is not None:
            require(files == source_files(args.source_dir), "当前版本与指定源码不一致")
        check_pair(read_pair(pair))
        print("VERIFY OK", base / "current", "-> releases/" + current, "配对与工具目录校验通过")
        return

    prior = directory(releases, previous) if previous else None
    require(previous is None or (prior is not None and current),
            "previous 指向无效版本")
    if args.rollback:
        require(previous is not None, "没有可回滚的版本")
        version = previous
        files = runtime(prior)
    else:
        version = args.release_id
        files = source_files(args.source_dir)
        existing = directory(releases, version)
        if existing is not None:
            require(runtime(existing) == files, "同一版本号已有不同内容，请使用新版本号")
        if active is not None and version != current:
            runtime(active)
        sidecar = directory(root, "sidecar")
        launcher = sidecar_plan(sidecar, args.sidecar_src)
        bundle, missing = pair_plan(pair, args.pair_src)

    print("APPLY" if args.apply else "DRY-RUN", "rollback" if args.rollback else "deploy", base)
    for name in RUNTIME:
        print("SHA-256", digest(files[name]), base / "releases" / version / name)
    if not args.rollback:
        print(base / "pair", "仅补齐缺件" if missing else ("保留现有配对" if bundle else "尚未配对"))
        print(base / "sidecar", "迁移启动脚本" if launcher else "保持不变", "不操作进程")
    if not args.rollback and current and current != version:
        print(base / "previous", "-> releases/" + current)
    print(base / "current", "-> releases/" + version)
    print("保留所有 ~/ytb-lab.*，实机验证通过后再由本人归档或删除。")
    sys.stdout.flush()
    if not args.apply:
        return

    if not args.rollback:
        root = root if root is not None else directory(home_fd, base.name, create=True)
        releases = releases if releases is not None else directory(root, "releases", create=True)
        if existing is None:
            publish(releases, version, files)
        if pair is None:
            pair = directory(root, "pair", create=True)
        for name, data in missing.items():
            write_new(pair, name, data)
        require(read_pair(pair) == bundle, "配对回读不一致")
        if sidecar is None:
            sidecar = directory(root, "sidecar", create=True)
        if launcher is not None:
            write_new(sidecar, LAUNCHER, launcher)
            require(read_file(sidecar, LAUNCHER, private=True) == launcher, "侧车脚本回读不一致")
    require(runtime(directory(releases, version)) == files, "切换前版本校验失败")
    switch(root, current, previous, version, args.rollback)


try:
    with ExitStack() as handles:
        main()
except Invalid as error:
    sys.exit("ERROR " + str(error))
except BlockingIOError:
    sys.exit("ERROR 部署目录正被使用")
except Exception:
    # Do not echo filenames, JSON parsing errors, source lines or tracebacks.
    sys.exit("ERROR 请核对目录、链接、文件格式和读写权限")
' "$0" "$@"
