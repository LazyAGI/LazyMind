"""Exercise the production publication order with in-memory ModelScope transport."""
import gzip
import hashlib
import io
import json
from pathlib import Path
import runpy
import tempfile
import threading
import unittest
from unittest.mock import patch
import zlib

SCRIPTS = Path(__file__).resolve().parent
existing = runpy.run_path(str(SCRIPTS / "test_publish_desktop_update.py"))
delta = runpy.run_path(str(SCRIPTS / "desktop-update-delta.py"))
feeds = runpy.run_path(str(SCRIPTS / "desktop_delta_feed.py"))


def sha(data):
    return hashlib.sha256(data).hexdigest()


def pin(data):
    return {"size": len(data), "sha256": sha(data)}


def damaged(data):
    return data[:-1] + bytes([data[-1] ^ 1])


class CDCReadbackTests(unittest.TestCase):
    def verification_directory(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        return Path(temp.name)

    def fixture(self, fault="", extra=0):
        f = existing["PublicationTests"]()
        self.addCleanup(f.doCleanups)
        f.setUp()
        f.policy["edges"] = []
        release = f.policy["releases"][0]
        release.update(updaterProtocol=2, arch="arm64")
        release["package"]["unpackedBytes"] = 4096
        folder = f.root / "r2"
        (folder / "packs").mkdir()
        chunks, files, bodies, targets = {}, [], {}, []
        samples = [("old", b"historical"), ("new", b"new payload")]
        samples.extend((f"more{i}", str(i).encode()) for i in range(extra))
        for name, raw in samples:
            key = sha(raw)
            block = zlib.compress(raw)
            pack = sha(block)
            chunks[key] = {"pack": pack, "packSize": len(block), "offset": 0, "length": len(block), "size": len(raw)}
            files.append({"path": name, **pin(raw), "chunks": [key]})
            bodies[name] = raw
            targets.append("updates/packs/" + pack + ".pack")
            if name == "old":
                if fault != "missing historical pack":
                    f.remote[f.base + targets[-1]] = damaged(block) if fault == "damaged historical pack" else block
            else:
                local = folder / "packs" / (pack + ".pack")
                local.write_bytes(damaged(block) if fault == "bad local pack" else block)
                if fault == "linked pack":
                    other = f.root / "elsewhere"
                    local.rename(other)
                    local.symlink_to(other)
        if fault == "escaping pack":
            chunks[sha(b"new payload")]["pack"] = "../other"
        if fault == "span":
            chunks[sha(b"new payload")]["offset"] = 1
        manifest = {"version": 1, "targetReleaseId": "r1" if fault == "wrong release" else "r2",
                    "platform": "darwin", "arch": "arm64", "targetPackageSHA256": release["package"]["sha256"],
                    "chunks": chunks, "files": files}
        if fault == "wrong package":
            manifest["targetPackageSHA256"] = "a" * 64
        index = gzip.compress(json.dumps(manifest).encode())
        (folder / "cdc-manifest.json.gz").write_bytes(index)
        tree = {name: {"type": "file", "mode": 0o644, "sha256": sha(raw)} for name, raw in bodies.items()}
        recipe = delta["mac_install_recipe"](tree, lambda name: io.BytesIO(bodies[name]), {}, None, 0o755)
        layout = gzip.compress(json.dumps(recipe).encode())
        (folder / "cdc-mac-install.json.gz").write_bytes(layout)
        feed = {"cdc": {"version": 1, **pin(index)}, "macInstall": pin(layout)}
        if fault == "unbound index":
            feed["cdc"]["sha256"] = "0" * 64
        if fault == "unbound layout":
            feed["macInstall"]["sha256"] = "0" * 64
        if fault in ("mixed", "retired"):
            if fault == "retired":
                feed.clear()
            feed["fileDelta"] = {"version": 1, "targetReleaseId": "r2",
                                 "targetPackageSHA256": release["package"]["sha256"], "sources": {}}
        raw = json.dumps(feed).encode()
        (folder / "feed.json").write_bytes(raw)
        release["feed"].update(pin(raw))
        return f, targets

    def check_mac_publication(self, f, targets):
        old, new = targets
        f.publish()
        first = f.events.index(("upload", "updates/stable.json"))
        self.assertIn(("fetch", f.base + old), f.events[:first])
        self.assertNotIn(("upload", old), f.events)
        objects = [new, "updates/releases/r2/cdc-manifest.json.gz", "updates/releases/r2/cdc-mac-install.json.gz"]
        self.assertFalse(any(kind == "upload" and ("package-inventory" in key or "/deltas/" in key)
                             for kind, key in f.events))
        for target in objects:
            sent = f.events.index(("upload", target))
            self.assertIn(("fetch", f.base + target), f.events[sent + 1:first])
        f.events.clear()
        f.publish()
        self.assertFalse(any(kind == "upload" for kind, _ in f.events))

    def test_bounded_preflight_and_readback_with_one_writer(self):
        # Ten packs expose both a serial implementation and an unbounded pool.
        f, targets = self.fixture(extra=8)
        fetch, upload = f.fetch, f.upload_file
        verified = set()
        verify_pack = existing["module"].verify_pack

        def record_verification(data, spans):
            verify_pack(data, spans)
            verified.add("updates/packs/" + sha(data) + ".pack")

        checked, read_back, writing = set(), set(), threading.Lock()
        lock = threading.Lock()
        overlap = [threading.Event(), threading.Event()]
        overflow = threading.Event()
        active = [0, 0]
        peaks = [0, 0]

        def observe(url):
            if not url.endswith(".pack"):
                if url == f.config["policyURL"] and checked:
                    self.assertEqual(verified, set(targets[1:]))
                return fetch(url)
            name = url.removeprefix(f.base)
            with lock:
                stage = int(name in checked)
                active[stage] += 1
                peaks[stage] = max(peaks[stage], active[stage])
                if active[stage] > 1:
                    overlap[stage].set()
                if active[stage] > 8:
                    overflow.set()
            try:
                self.assertTrue(overlap[stage].wait(3), f"serial pack reads at stage {stage}")
                overflow.wait(0.1)
                return fetch(url)
            finally:
                with lock:
                    active[stage] -= 1
                    (read_back if stage else checked).add(name)

        def one_writer(**kwargs):
            self.assertTrue(writing.acquire(blocking=False))
            try:
                self.assertEqual(checked, set(targets))
                if not any(kind == "upload" for kind, _ in f.events):
                    self.assertIn(targets[0], verified)
                    verified.clear()
                if kwargs["path_in_repo"] == "updates/stable.json":
                    self.assertEqual(read_back, set(targets[1:]))
                    self.assertEqual(active, [0, 0])
                    self.assertEqual(verified, set(targets[1:]))
                if kwargs["path_in_repo"].endswith(".pack"):
                    overflow.wait(0.02)
                upload(**kwargs)
            finally:
                writing.release()

        f.fetch, f.upload_file = observe, one_writer
        with patch.object(existing["module"], "verify_pack", record_verification):
            f.publish(release_metadata=True, expected_policy_sha256="absent")
        self.assertTrue(all(2 <= peak <= 8 for peak in peaks), peaks)
        policy_write = ("upload", "updates/stable.json")
        policy_read = ("fetch", f.config["policyURL"])
        self.assertEqual(f.events.count(policy_write), 1)
        self.assertEqual(f.events[-3:], [policy_read, policy_write, policy_read])
        for index, name in enumerate(targets):
            self.assertEqual(f.events.count(("fetch", f.base + name)), 2 if index else 1)
            self.assertEqual(f.events.count(("upload", name)), int(index > 0))

    def test_shared_pack_checked_once_for_two_releases(self):
        for bad in (False, True):
            with self.subTest(bad=bad):
                self.check_shared_pack(bad)

    def check_shared_pack(self, bad):
        f, (old, new) = self.fixture()
        first = f.remote.pop(f.base + old)
        second = zlib.compress(b"mismatched" if bad else b"historical")
        shared = f.base + "updates/packs/" + sha(first + second) + ".pack"
        f.remote[shared] = first + second
        releases = f.policy["releases"]
        releases.append(json.loads(json.dumps(releases[0]).replace("r2", "r3")))
        source = f.root / "r2"
        template = json.loads(gzip.decompress((source / "cdc-manifest.json.gz").read_bytes()))
        for i, release in enumerate(releases):
            folder = f.root / release["releaseId"]
            if i:
                folder.mkdir()
                for name in ("package.zip", "components.json", "cdc-mac-install.json.gz"):
                    (folder / name).write_bytes((source / name).read_bytes())
            template["targetReleaseId"] = release["releaseId"]
            template["chunks"][sha(b"historical")].update(pack=sha(first + second), packSize=len(first + second),
                offset=len(first) if i else 0, length=len(second) if i else len(first))
            index = gzip.compress(json.dumps(template).encode())
            (folder / "cdc-manifest.json.gz").write_bytes(index)
            feed = json.loads((source / "feed.json").read_bytes())
            feed["cdc"].update(pin(index))
            raw = json.dumps(feed).encode()
            (folder / "feed.json").write_bytes(raw)
            release["feed"].update(pin(raw))
        if bad:
            with self.assertRaises(ValueError):
                f.publish(release_metadata=True, expected_policy_sha256="absent")
            self.assertFalse(any(kind == "upload" for kind, _ in f.events))
        else:
            f.publish(release_metadata=True, expected_policy_sha256="absent")
            self.assertEqual(f.events.count(("upload", new)), 1)
            self.assertEqual(f.events.count(("fetch", f.base + new)), 2)
            self.assertIn(("upload", "updates/stable.json"), f.events)
        self.assertEqual(f.events.count(("fetch", shared)), 1)

    def test_late_pack_failure_blocks_policy_even_when_other_reads_succeed(self):
        f, targets = self.fixture(extra=8)
        first = targets[1]
        fetch = f.fetch
        another = threading.Event()

        class DelayedDamage(io.BytesIO):
            def read(stream, size):
                self.assertTrue(another.wait(3))
                data = super().read(size)
                return damaged(data) if data else data

        def damage(url):
            if url == f.base + first and url in f.remote:
                with fetch(url) as stream:
                    return DelayedDamage(stream.read())
            elif url.endswith(".pack") and url in f.remote and url != f.base + targets[0]:
                another.set()
            return fetch(url)

        f.fetch = damage
        with self.assertRaises(ValueError):
            f.publish(release_metadata=True, expected_policy_sha256="absent")
        self.assertIn(("upload", first), f.events)
        self.assertTrue(another.is_set())
        self.assertNotIn(("upload", "updates/stable.json"), f.events)

    def test_read_back_all_packs_and_mac_metadata_before_policy(self):
        self.check_mac_publication(*self.fixture())

    def test_bad_inventory_and_missing_or_corrupt_immutable_content_block_policy(self):
        for fault in ("missing historical pack", "damaged historical pack", "bad local pack", "linked pack",
                      "escaping pack", "span", "wrong release", "wrong package", "unbound index", "unbound layout", "mixed", "retired"):
            with self.subTest(fault=fault):
                f, (old, _) = self.fixture(fault)
                with self.assertRaises(ValueError):
                    f.publish()
                if fault.endswith("historical pack"):
                    self.assertIn(("fetch", f.base + old), f.events)
                self.assertFalse(any(kind == "upload" for kind, _ in f.events))

    def test_corrupt_pack_readback_stops_before_policy(self):
        f, (_, new) = self.fixture()
        upload = f.upload_file

        def corrupt(**kwargs):
            upload(**kwargs)
            if kwargs["path_in_repo"] == new:
                f.remote[f.base + new] = damaged(f.remote[f.base + new])

        with patch.object(f, "upload_file", corrupt), self.assertRaises(ValueError):
            f.publish()
        sent = f.events.index(("upload", new))
        self.assertIn(("fetch", f.base + new), f.events[sent + 1:])
        self.assertNotIn(("upload", "updates/stable.json"), f.events)

    def test_windows_inventory_survives_native_verification_and_publication(self):
        f, (old, new) = self.fixture()
        folder = f.root / "r2"
        f.config.update(platform="windows", mode="windows-policy")
        f.config_path.write_text(json.dumps(f.config))
        release = f.policy["releases"][0]
        release.update(platform="windows", arch="amd64")
        (folder / "package.zip").rename(folder / "package.exe")
        base = f.base + "updates/releases/r2/"
        release["package"]["url"] = base + "package.exe"
        index_file = folder / "cdc-manifest.json.gz"
        index = json.loads(gzip.decompress(index_file.read_bytes()))
        index.update(platform="windows", arch="amd64")
        installed = b"fixture signed inventory"
        release["installedManifest"] = {"url": base + "installed-manifest.json", **pin(installed)}
        (folder / "installed-manifest.json").write_bytes(installed)
        block = zlib.compress(installed)
        (folder / "packs" / (sha(block) + ".pack")).write_bytes(block)
        index["chunks"][sha(installed)] = {"pack": sha(block), "packSize": len(block), "offset": 0,
                                            "length": len(block), "size": len(installed)}
        index["files"].append({"path": "resources/installed-manifest.json", **pin(installed), "chunks": [sha(installed)]})
        data = gzip.compress(json.dumps(index).encode())
        index_file.write_bytes(data)
        (folder / "cdc-mac-install.json.gz").unlink()
        directories = ["resources/empty"]
        uninstaller = pin(b"uninstaller")
        feed = {"cdc": {"version": 1, **pin(data)}, "windowsUninstaller": uninstaller,
                "windowsInventory": {"version": 1, "targetReleaseId": "r2",
                                     "targetPackageSHA256": release["package"]["sha256"], "emptyDirectories": directories}}
        raw = json.dumps(feed).encode()
        release["feed"].update(pin(raw))
        (folder / "feed.json").write_bytes(raw)
        (folder / "release.json").write_text(json.dumps({"release": release}))
        proof = {"releaseId": "r2", "packageSHA256": release["package"]["sha256"],
                 "installedManifestSHA256": sha(installed), "emptyDirectories": directories, "windowsUninstaller": uninstaller}
        (folder / "delta-build.json").write_text(json.dumps(proof))
        verify = self.verification_directory()
        verified = feeds["finalize"](f.root, verify, "windows", windows_trial_metadata=True)
        (verify / "windows-target.json").write_text(json.dumps(verified))
        feeds["overlay"](f.root, verify, "windows")
        self.assertEqual(json.loads((folder / "feed.json").read_bytes()), feed)
        f.policy["releases"] = [verified["release"]]
        f.publish()
        before = f.events[:f.events.index(("upload", "updates/stable.json"))]
        for name in [old, new, "updates/packs/" + sha(block) + ".pack", "updates/releases/r2/cdc-manifest.json.gz"]:
            self.assertIn(("fetch", f.base + name), before)
        self.assertIn(("upload", new), before)
        self.assertNotIn(("upload", old), before)

    def test_native_verification_preserves_cdc_and_does_not_reintroduce_pair_index(self):
        f, targets = self.fixture()
        folder = f.root / "r2"
        release = f.policy["releases"][0]
        original = json.loads((folder / "feed.json").read_bytes())
        record = {"release": release, "formatProfile": "fixture", "manifestSHA256": "c" * 64}
        (folder / "release.json").write_text(json.dumps(record))
        verification = self.verification_directory()
        metadata = {"formatProfile": "fixture", "manifestSHA256": "c" * 64}
        verified = feeds["finalize"](f.root, verification, "macos", mac_metadata=metadata)
        (verification / "macos-target.json").write_text(json.dumps(verified))
        feeds["overlay"](f.root, verification, "macos")
        raw = (folder / "feed.json").read_bytes()
        self.assertEqual(json.loads(raw), {**original, "releaseMetadata": metadata})
        self.assertEqual(verified["release"]["feed"]["sha256"], sha(raw))
        self.assertEqual(json.loads((folder / "release.json").read_bytes()), verified)
        self.assertFalse((folder / "package-inventory.json.gz").exists())
        f.policy["releases"] = [verified["release"]]
        self.check_mac_publication(f, targets)


if __name__ == "__main__":
    unittest.main()
