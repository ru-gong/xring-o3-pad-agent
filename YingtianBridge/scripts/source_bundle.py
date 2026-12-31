"""Pack explicit source inputs only, never Gradle state, signing keys or app data."""
import re
from pathlib import Path
from zipfile import ZipFile, ZIP_DEFLATED

inputs = [Path(n) for n in (".gitignore", "LICENSE", "go.mod", "go.sum", "README.md", "AGENTS.md",
          "pad/hermes/tool_catalog.json", "pad/native/build.gradle.kts", "pad/native/settings.gradle.kts",
          "pad/native/app/build.gradle.kts", "pad/native/build.sh",
          "mac/Package.swift","mac/README.md","mac/Info.plist","mac/build.sh")]
for root in ("docs","scripts","cmd","internal","mac/Sources","mac/Tests",
             "pad/hermes","pad/native/app/src"):
    inputs += [p for p in Path(root).rglob("*") if p.is_file() and
               (p.suffix in {".go",".swift",".kt",".md",".xml",".sh",".py"} or
                p.name in {"approval.json","config.example.yaml"})]
for p in inputs:
    if not p.is_file() or p.is_symlink() or p.resolve()!=p.absolute():
        raise SystemExit(f"invalid source {p}")
    if re.search(rb"-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----[\sA-Za-z0-9+/=]{40,}", p.read_bytes()):
        raise SystemExit(f"embedded private key {p}")
with ZipFile("build/YingtianBridge-source.zip","w",ZIP_DEFLATED) as z:
    for p in sorted(inputs):
        z.write(p,"YingtianBridge/"+str(p))
with ZipFile("build/yingtian-bridge-hermes.zip","w",ZIP_DEFLATED) as z:
    for p in sorted(inputs):
        if p.parent==Path("pad/hermes"):
            z.write(p,"yingtian-bridge/"+p.name)
for p in [*Path("build").glob("*.zip"),*Path("build").glob("*.apk")]:
    with ZipFile(p) as z:
        if z.testzip() is not None:
            raise SystemExit(f"corrupt archive {p}")
        for n in z.namelist():
            if Path(n).name in {"hermes_config.json","pad.json","client.pem","ca.pem",
                                 "client.key","debug.keystore","policy.enc","state.enc"}:
                raise SystemExit(f"unexpected secret {n}")
        print(f"{p.name}: {len(z.namelist())} entries")
