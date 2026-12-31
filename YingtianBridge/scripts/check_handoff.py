"""Static handoff checks plus synthetic file checks. No device actions or credentials."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

root = Path(__file__).resolve().parents[1]
docs = sorted((root / "docs").glob("*.md")) + [root / path for path in
        ("AGENTS.md", "README.md", "mac/README.md", "pad/hermes/README.md")]
links = blocks = 0


def check(ok, message):
    if not ok:
        raise SystemExit(message)


for doc in docs:
    text = doc.read_text(encoding="utf-8")
    for link in re.findall(r"\]\(([^()\n]+)\)", text):
        if "://" in link or link.startswith("#"):
            continue
        target = (doc.parent / link.partition("#")[0]).resolve()
        check(root in target.parents and target.is_file(), f"unresolved link in {doc.name}: {link}")
        for part in target.relative_to(root).parts[::-1]:
            check(part in {p.name for p in target.parent.iterdir()}, f"case mismatch in {doc.name}: {link}")
            target = target.parent
        links += 1
    for code in re.findall(r"^```(?:sh|bash)\n(.*?)^```", text, re.M | re.S):
        subprocess.run(["bash", "-n"], input=code, text=True, check=True)
        blocks += 1

for rel in ("scripts/check.sh", "scripts/pad-build-check.sh", "scripts/package.sh",
            "pad/native/build.sh", "mac/build.sh"):
    subprocess.run(["bash", "-n", str(root / rel)], check=True)
    for body in re.findall(r"<<'PY'\n(.*?)^PY$", (root / rel).read_text(), re.M | re.S):
        compile(body, rel, "exec")

with tempfile.TemporaryDirectory() as scratch:
    lab = Path(scratch) / "test"
    public = lab / "YTB-Lab/public"
    expected = (root / "docs/acceptance.md").read_text(encoding="utf-8")

    def fixture(action, success):
        c = subprocess.run([sys.executable, "-I", "-B", str(root / "scripts/lab.py"), action, str(lab)],
                           capture_output=True)
        check(c.returncode == (0 if success else 1), f"lab state did not match {action}")

    def verify(name):
        check(hashlib.sha256((public / name).read_bytes()).hexdigest() in expected,
              "fixture digest differs from acceptance guide")

    fixture("init", True)
    fixture("init", False)
    fixture("check", True)
    fixture("applied", False)
    verify("probe.txt")
    verify("change.txt")
    (public / "change.txt").write_bytes(b"YTB_AFTER_V1\n")
    fixture("check", False)
    fixture("applied", True)
    verify("change.txt")
    (public / "extra").symlink_to("change.txt")
    fixture("applied", False)

    # P07 must not reuse the default profile, print a token, or overwrite an export.
    home = Path(scratch).resolve()
    work = home / "ytb-lab.example"
    work.mkdir(mode=0o700)
    output = work / "hermes_config.json"
    original = home / ".hermes/secrets/pad_chat_token"
    isolated = home / ".hermes/profiles/ytb-lab/secrets/pad_chat_token"
    for token in (original, isolated):
        token.parent.mkdir(mode=0o700, parents=True)
    original.write_text("default-fixture")
    original.chmod(0o600)

    def generate(success):
        cmd = [sys.executable, "-I", "-B", str(root / "pad/hermes/make_hermes_config.py"), "--work", str(work)]
        c = subprocess.run(cmd, capture_output=True, env=dict(os.environ, HOME=str(home)))
        check(c.returncode == (0 if success else 1), "unexpected sidecar export result")
        check(b"-fixture" not in c.stdout + c.stderr, "sidecar export disclosed a token")

    generate(False)
    isolated.symlink_to(original)
    generate(False)
    isolated.unlink()
    isolated.write_text("lab-fixture\n")
    isolated.chmod(0o644)
    generate(False)
    check(not output.exists(), "failed export left a file")
    isolated.chmod(0o600)
    generate(True)
    generate(False)
    data = json.loads(output.read_bytes())
    check(data["sidecar"] == "http://127.0.0.1:8788" and data["token"] == "lab-fixture"
          and output.stat().st_mode & 0o777 == 0o600, "invalid isolated sidecar config")

print(f"Handoff OK: {links} local links, {blocks} shell examples, fixture states and digests")
