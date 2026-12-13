import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


SPEC = importlib.util.spec_from_file_location(
    "workflow_source_metadata",
    Path(__file__).resolve().parents[1] / "generate_workflow_source_metadata.py",
)
metadata = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(metadata)


class WorkflowSourceMetadataTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.output = self.root / "metadata.json"
        self.source = self.root / "workflows/example"
        (self.source / "scenario").mkdir(parents=True)
        (self.source / "workflow.yaml").write_text("id: example\n")
        (self.source / "scenario/state.yml").write_text("steps: {}\n")
        self.git("init", "-q")
        self.commit("2026-11-01T12:00:00+08:00")
        root_patch = patch.object(metadata, "ROOT", self.root)
        output_patch = patch.object(metadata, "OUTPUT", self.output)
        root_patch.start()
        output_patch.start()
        self.addCleanup(root_patch.stop)
        self.addCleanup(output_patch.stop)

    def git(self, *args, **kwargs):
        return subprocess.check_output(
            ["git", "-C", str(self.root), "-c", "user.name=Test", "-c", "user.email=test@example.invalid", *args],
            **kwargs,
        ).decode().strip()

    def commit(self, date, amend=False):
        self.git("add", ".")
        self.git("commit", "-qm", "source", *(["--amend"] if amend else []),
                 env={**os.environ, "GIT_AUTHOR_DATE": date, "GIT_COMMITTER_DATE": date})

    def record(self):
        result = metadata.generate()
        self.output.write_text(result)
        return result

    def test_changed_source_requires_new_provenance_and_uses_its_commit_date(self):
        before = self.record()
        self.assertEqual(next(iter(json.loads(before).values()))["updated_at"], "2026-11-01T12:00:00+08:00")
        (self.source / "scenario/state.yml").write_text("steps: {new: {}}\n")
        self.commit("2026-11-02T13:00:00+08:00")
        with self.assertRaisesRegex(SystemExit, "provenance missing"):
            metadata.generate(check=True)
        after = self.record()
        self.assertNotEqual(before, after)
        source = next(iter(json.loads(after).values()))
        self.assertEqual(source["updated_at"], "2026-11-02T13:00:00+08:00")
        self.assertEqual(source["commit"], self.git("rev-parse", "HEAD"))
        self.assertEqual(metadata.generate(check=True), after)

    def test_unchanged_bytes_keep_provenance_across_squash_or_rebase(self):
        before = self.record()
        self.commit("2026-11-05T14:00:00+08:00", amend=True)
        self.assertEqual(metadata.generate(check=True), before)
        self.assertEqual(metadata.generate(), before)

    def test_uncommitted_source_cannot_receive_a_committed_timestamp(self):
        (self.source / "workflow.yaml").write_text("id: changed\n")
        with self.assertRaisesRegex(SystemExit, "Commit Workflow source changes"):
            metadata.generate()


if __name__ == "__main__":
    unittest.main()
