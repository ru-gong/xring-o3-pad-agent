#!/data/data/com.termux/files/usr/bin/bash
# Termux only. Build and inspect without installing or reading any real chat keys.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
python3 -I -B - <<'PY'
from pathlib import Path
import hashlib
import re
import shutil
import subprocess
import tempfile
import zipfile

root = Path.cwd()
home = Path.home()
helper = home / ".hermes/skills/software-development/apk-build-on-pad/scripts/build_apk.py"
package = "dev.rugong.hermeschat.bridge.dev"
key = home / ".hermes/secrets/yingtian-apk/debug.keystore"
if not helper.is_file() or "--application-id" not in helper.read_text():
    raise SystemExit("缺少兼容的 apk-build-on-pad，请核对已安装工具版本。")
if not (home / ".cache/apkbuild/android.jar").is_file():
    raise SystemExit("缺少平板构建依赖 android.jar")
if key.is_symlink() or key.parent.is_symlink():
    raise SystemExit("开发版签名目录异常")
key.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
if key.parent.stat().st_mode & 0o077 or (key.exists() and (not key.is_file() or key.stat().st_mode & 0o077)):
    raise SystemExit("开发版签名材料权限过宽")
sources = root / "app/src/main"
if any(f.is_symlink() or f.name in {"hermes_config.json", "pad.json"} or
       f.is_file() and f.suffix not in {".kt",".xml"} for f in sources.rglob("*")):
    raise SystemExit("构建范围出现意外文件，拒绝编译")
out = root / "build/on-pad"
out.mkdir(parents=True, exist_ok=True)
with tempfile.TemporaryDirectory(dir=out) as stage:
    # The existing builder keys its cache on the basename and resets that directory.
    # Keep it separate from the original Pad Chat project, also named native.
    work = Path(stage) / "yingtian-bridge-dev"
    shutil.copytree(sources, work / "app/src/main")
    shutil.copy2(root / "app/build.gradle.kts", work / "app/build.gradle.kts")
    subprocess.run(["python3", "-I", "-B", str(helper), str(work),
                    "--application-id", package, "--keystore", str(key)], check=True)
    apk, = (work / "build/on-pad").glob("*.apk")
    subprocess.run(["apksigner", "verify", str(apk)], check=True)
    info = subprocess.check_output(["aapt2", "dump", "badging", str(apk)], text=True)
    if not re.search("^package: name='" + re.escape(package) + "'", info, re.M):
        raise SystemExit("安装包身份不匹配")
    metadata = (root / "app/build.gradle.kts").read_text()
    version_code = re.search(r'^\s*versionCode\s*=\s*(\d+)\s*$', metadata, re.M)
    version_name = re.search(r'^\s*versionName\s*=\s*"([^"]+)"\s*$', metadata, re.M)
    header = next(line for line in info.splitlines() if line.startswith("package: "))
    if not (version_code and version_name and f"versionCode='{version_code[1]}'" in header
            and f"versionName='{version_name[1]}'" in header):
        raise SystemExit("安装包版本与项目声明不一致")
    if "launchable-activity: name='dev.rugong.hermeschat.MainActivity'" not in info:
        raise SystemExit("入口 Activity 异常")
    with zipfile.ZipFile(apk) as z:
        if any(n.startswith("assets/") and (Path(n).name in {"pad.json","hermes_config.json"}
               or Path(n).suffix in {".key",".pem",".jks",".keystore"}) for n in z.namelist()):
            raise SystemExit("疑似私密配置已打包，阻止交付")
    dest = out / "yingtian-bridge-dev.apk"
    apk.replace(dest)
    print(package, hashlib.sha256(dest.read_bytes()).hexdigest(), dest.name)
PY
