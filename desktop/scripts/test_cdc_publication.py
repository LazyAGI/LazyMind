"""Exercise the production publication order with in-memory ModelScope transport."""
import gzip
import hashlib
import io
import json
from pathlib import Path
import runpy
import tempfile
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

    def fixture(self, fault=""):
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
        for name, raw in [("old", b"historical"), ("new", b"new payload")]:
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
