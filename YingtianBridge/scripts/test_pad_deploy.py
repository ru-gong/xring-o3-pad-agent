"""Offline integration tests for pad-deploy.sh. All inputs live under a fake HOME."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().with_name("pad-deploy.sh")
SECRET = "P4A_SYNTHETIC_PRIVATE_MARKER"
FORBIDDEN = (SECRET, "client.key", "pad.json", "10.0.0.1")


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def snapshot(root):
    """Include file identity and permissions so an identical rewrite is visible."""
    result = {}
    for path in [root, *root.rglob("*")]:
        info = path.lstat()
        value = None
        if stat.S_ISLNK(info.st_mode):
            value = os.readlink(path)
        elif stat.S_ISREG(info.st_mode):
            value = sha(path)
        result[path.relative_to(root)] = (info.st_mode, info.st_ino, info.st_mtime_ns, value)
    return result


def fake_pair(folder, batch):
    folder.mkdir(mode=0o700, parents=True)
    data = dict(url="https://10.0.0.1:8443/mcp", ca="FAKE CA " + batch,
                clientCert="FAKE CLIENT " + batch, clientKey=SECRET + batch)
    files = {"ca.pem": data["ca"], "client.pem": data["clientCert"],
             "client.key": data["clientKey"], "pad.json": json.dumps(data)}
    for name, content in files.items():
        path = folder / name
        path.write_text(content, encoding="ascii")
        path.chmod(0o600)
    return folder


class PadDeploy(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.home = Path(temp.name).resolve() / "fake home"
        self.home.mkdir(mode=0o700)
        self.base = self.home / "yingtian-bridge"
        self.current = self.base / "current"
        self.previous = self.base / "previous"
        self.pair = self.base / "pair"

        repo = self.home / "ytb-lab.src" / "source"
        self.src = repo / "pad" / "hermes"
        self.src.mkdir(parents=True)
        catalog = b'[{"name":"project_list","inputSchema":{"type":"object"}}]\n'
        self.files = {
            "tool_catalog.json": catalog,
            "bridge_stdio.py": f'CATALOG_SHA256 = "{hashlib.sha256(catalog).hexdigest()}"\n'.encode(),
            "SKILL.md": b"# Synthetic skill\n",
            "smoke.py": b"# synthetic probe\n",
            "lab_flow.py": b"# synthetic flow\n",
            "make_hermes_config.py": b"# synthetic exporter\n",
        }
        for name, data in self.files.items():
            (self.src / name).write_bytes(data)
        (self.src / "ignore.txt").write_text("not part of the release")
        self.origin = fake_pair(self.home / "ytb-lab.old" / "pair", "one")
        self.launcher = self.home / "ytb-lab.side" / "start_lab.py"
        self.launcher.parent.mkdir(mode=0o700)
        self.launcher.write_text("from pathlib import Path\n(Path.home() / 'STARTED').touch()\n")
        self.source = ("--source-dir", repo)
        self.install = (*self.source, "--release-id", "v1", "--pair-src", self.origin,
                        "--sidecar-src", self.launcher)

    def cli(self, *args, ok=True, script=SCRIPT):
        env = {k: os.environ[k] for k in ("PATH", "PREFIX", "LD_LIBRARY_PATH", "LD_PRELOAD")
               if k in os.environ}
        env.update(HOME=str(self.home), TMPDIR=str(self.home.parent))
        result = subprocess.run(["bash", script, *args], cwd=self.home, env=env,
                                stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        output = result.stdout + result.stderr
        for marker in FORBIDDEN:
            self.assertFalse(marker.encode() in output, "sensitive marker in deployment output")
        self.assertEqual(result.returncode == 0, ok, f"unexpected exit code {result.returncode}")
        self.assertFalse((self.home / "STARTED").exists(), "sidecar must not be started")
        return result.stdout.decode()

    def upgrade(self):
        self.cli(*self.install, "--apply")
        (self.src / "SKILL.md").write_text("# Second release\n")
        self.cli(*self.source, "--release-id", "v2", "--apply")

    def test_01_dry_run(self):
        before = snapshot(self.home)
        for flags in ((), ("--dry-run", "--target-home", self.home)):
            report = self.cli(*self.install, *flags)
            self.assertIn(str(self.base), report)
            self.assertIn(sha(self.src / "bridge_stdio.py"), report)
            self.assertEqual(snapshot(self.home), before)

    def test_02_apply_and_repeat(self):
        originals = {p: snapshot(p) for p in self.home.glob("ytb-lab.*")}
        self.cli(*self.install, "--apply")
        self.assertEqual(os.readlink(self.current), "releases/v1")
        self.assertEqual({p.name: p.read_bytes() for p in self.current.iterdir()}, self.files)
        self.assertEqual(sha(self.base / "sidecar/start_lab.py"), sha(self.launcher))
        self.assertEqual(stat.S_IMODE(self.pair.stat().st_mode), 0o700)
        self.assertEqual({p.name for p in self.pair.iterdir()}, {p.name for p in self.origin.iterdir()})
        for p in self.pair.iterdir():
            self.assertEqual(stat.S_IMODE(p.stat().st_mode), 0o600)
            self.assertEqual(p.stat().st_nlink, 1)
            self.assertEqual(sha(p), sha(self.origin / p.name))
        first = snapshot(self.pair)
        self.cli(*self.install, "--apply")
        self.assertEqual(snapshot(self.pair), first)
        self.assertFalse(os.path.lexists(self.previous))
        for p, before in originals.items():
            self.assertEqual(snapshot(p), before)

    def test_03_upgrade_preserves_pair(self):
        self.cli(*self.install, "--apply")
        before = snapshot(self.pair)
        other = fake_pair(self.home / "other", "two")
        self.cli(*self.source, "--release-id", "v2", "--pair-src", other, "--apply")
        self.assertEqual(os.readlink(self.current), "releases/v2")
        self.assertEqual(os.readlink(self.previous), "releases/v1")
        self.assertEqual(snapshot(self.pair), before)

    def test_04_rollback(self):
        self.upgrade()
        before = snapshot(self.base)
        self.cli("--rollback")
        self.assertEqual(snapshot(self.base), before)
        self.cli("--rollback", "--apply")
        self.assertEqual(os.readlink(self.current), "releases/v1")
        self.assertEqual((self.current / "SKILL.md").read_bytes(), self.files["SKILL.md"])
        restored = snapshot(self.base)
        self.cli("--rollback", "--apply")
        self.assertEqual(snapshot(self.base), restored)
        self.cli("--verify")

    def test_05_verify_catalog(self):
        self.cli(*self.install, "--apply")
        before = snapshot(self.base)
        self.cli("--verify")
        self.assertEqual(snapshot(self.base), before)
        (self.current / "tool_catalog.json").write_bytes(b"[]")
        self.cli("--verify", ok=False)
        self.assertEqual(os.readlink(self.current), "releases/v1")

    def test_06_invalid_release(self):
        for name in ("../x", ".", "..", "bad/id", "v1\n"):
            with self.subTest(name=name):
                self.cli(*self.source, "--release-id", name, "--apply", ok=False)
                self.assertFalse(os.path.lexists(self.current))

    def test_07_insecure_source(self):
        (self.origin / "client.key").chmod(0o644)
        before = snapshot(self.origin)
        self.cli(*self.install, "--apply", ok=False)
        self.assertEqual(snapshot(self.origin), before)
        self.assertFalse(os.path.lexists(self.current))

    def test_08_redacted_pair_errors(self):
        # cli() checks both output streams on every success and failure.
        (self.origin / "client.key").write_text(SECRET + "wrong-batch")
        self.cli(*self.install, "--apply", ok=False)
        (self.origin / "pad.json").write_text(SECRET + "invalid-json")
        self.cli(*self.install, ok=False)
        self.assertFalse(os.path.lexists(self.current))

    def test_09_unsafe_links(self):
        outside = self.home / "outside"
        outside.mkdir(mode=0o700)
        self.base.symlink_to(outside)
        self.cli(*self.install, "--apply", ok=False)
        self.assertEqual(list(outside.iterdir()), [])
        self.base.unlink()
        skill = self.src / "SKILL.md"
        skill.rename(outside / skill.name)
        skill.symlink_to(outside / skill.name)
        self.cli(*self.install, "--apply", ok=False)
        self.assertFalse(os.path.lexists(self.current))

    def test_10_failed_switch_keeps_current(self):
        self.upgrade()
        identity = self.current.lstat()
        (self.previous / "tool_catalog.json").write_bytes(b"[]")
        self.cli("--rollback", "--apply", ok=False)
        self.previous.unlink()
        self.previous.symlink_to("../ytb-lab.src/source/pad/hermes")
        self.cli("--rollback", "--apply", ok=False)
        self.assertTrue(os.path.samestat(identity, self.current.lstat()))
        self.assertEqual(os.readlink(self.current), "releases/v2")

    def test_11_verify_private_pair(self):
        self.cli(*self.install, "--apply")
        self.pair.chmod(0o755)
        self.cli("--verify", ok=False)
        self.pair.chmod(0o700)
        key = self.pair / "client.key"
        key.chmod(0o644)
        self.cli("--verify", ok=False)
        key.chmod(0o600)
        os.link(key, self.home / "duplicate")
        self.cli("--verify", ok=False)

    def test_12_repair_only_missing_from_same_batch(self):
        self.cli(*self.install, "--apply")
        missing = self.pair / "client.pem"
        missing.unlink()
        before = snapshot(self.base)
        other = fake_pair(self.home / "other", "two")
        self.cli(*self.source, "--release-id", "v2", "--pair-src", other, "--apply", ok=False)
        self.assertEqual(snapshot(self.base), before)
        self.cli(*self.install, "--apply")
        self.assertEqual(sha(missing), sha(self.origin / missing.name))
        after = snapshot(self.base)
        for path, attrs in before.items():
            if path != Path("pair"):
                self.assertEqual(after[path], attrs)
        self.cli("--verify")

    def test_13_release_conflict_and_source_comparison(self):
        self.cli(*self.install, "--apply")
        before = snapshot(self.base)
        self.cli("--verify", *self.source)
        (self.src / "smoke.py").write_text("# different probe\n")
        self.cli("--verify", *self.source, ok=False)
        self.cli(*self.install, "--apply", ok=False)
        (self.src / "tool_catalog.json").write_bytes(b"[]")
        self.cli(*self.source, "--release-id", "v2", "--apply", ok=False)
        self.assertEqual(snapshot(self.base), before)

    def test_14_parent_links_and_traversal(self):
        alias = self.home / "alias"
        alias.symlink_to(self.home)
        for option, path in (
            ("--source-dir", alias / "ytb-lab.src/source"),
            ("--pair-src", alias / "ytb-lab.old/pair"),
            ("--sidecar-src", alias / "ytb-lab.side/start_lab.py"),
            ("--target-home", alias),
            ("--target-home", self.origin / "../.."),
        ):
            with self.subTest(option=option):
                args = list(self.install)
                if option in args:
                    args[args.index(option) + 1] = path
                else:
                    args.extend((option, path))
                self.cli(*args, "--apply", ok=False)
                self.assertFalse(os.path.lexists(self.base))

    def test_15_default_source_and_no_pair(self):
        # Copy only this deployment helper. Even the default source is synthetic.
        script = self.src.parents[1] / "scripts/pad-deploy.sh"
        script.parent.mkdir()
        shutil.copyfile(SCRIPT, script)
        target = self.home / "alternate"
        target.mkdir(mode=0o700)
        self.cli("--target-home", target, "--apply", script=script, ok=False)
        self.cli("--target-home", target, "--release-id", "demo", "--apply", script=script)
        self.assertFalse(self.base.exists())
        installed = target / "yingtian-bridge"
        self.assertEqual(os.readlink(installed / "current"), "releases/demo")
        self.assertEqual(list((installed / "pair").iterdir()), [])
        self.cli("--target-home", target, "--verify", ok=False)
        self.cli("--target-home", target, "--rollback", "--apply", ok=False)

    def test_16_rollback_damaged_current(self):
        self.upgrade()
        (self.current / "tool_catalog.json").write_bytes(b"[]")
        self.cli("--verify", ok=False)
        self.cli("--rollback", "--apply")
        self.assertEqual(os.readlink(self.current), "releases/v1")
        self.cli("--verify")

    def test_17_reject_extra_pair_files_and_unsafe_destination(self):
        self.cli(*self.install, "--apply")
        extra = self.pair / "unmanaged"
        extra.symlink_to(self.launcher)
        self.cli("--verify", ok=False)
        extra.unlink()
        bad = self.base / "releases/v2"
        bad.symlink_to(self.src)
        before = snapshot(self.home)
        self.cli(*self.source, "--release-id", "v2", "--apply", ok=False)
        self.assertEqual(snapshot(self.home), before)

    def test_18_sidecar_conflict_and_mode_conflict(self):
        self.cli(*self.install, "--apply")
        self.launcher.write_text("# changed\n")
        before = snapshot(self.base)
        self.cli(*self.source, "--release-id", "v2", "--sidecar-src",
                 self.launcher.parent, "--apply", ok=False)
        self.cli(*self.install, "--dry-run", "--apply", ok=False)
        self.cli("--verify", "--apply", ok=False)
        self.assertEqual(snapshot(self.base), before)


if __name__ == "__main__":
    unittest.main(verbosity=2)
