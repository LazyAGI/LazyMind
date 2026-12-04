#!/usr/bin/env python3
"""Record committed built-in Workflow provenance for Git-free deployments.

After committing changes under workflows/, run this script and commit its output.
CI uses --check to prevent stale source dates. The key is Core's package digest,
so a modified or historical package never borrows another version's timestamp.
"""

import argparse
import hashlib
import json
from pathlib import Path
import subprocess


ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / "backend/core/workflow/builtin_source_metadata.json"


def git(*args):
    return subprocess.check_output(["git", "-C", str(ROOT), *args]).decode().strip()


def generate(check=False):
    if git("status", "--porcelain", "--untracked-files=all", "--", "workflows"):
        raise SystemExit("Commit Workflow source changes before generating their provenance.")
    recorded = json.loads(OUTPUT.read_text()) if OUTPUT.exists() else {}
    metadata = {}
    for directory in sorted((ROOT / "workflows").iterdir()):
        if not (directory / "workflow.yaml").is_file() or not (directory / "scenario/state.yml").is_file():
            continue
        source_path = directory.relative_to(ROOT).as_posix()
        entries = []
        for name in git("ls-files", "-z", "--", source_path).split("\0"):
            if not name:
                continue
            file = ROOT / name
            relative = file.relative_to(directory)
            # Match readBuiltinPackageFiles: omit runtime caches and symlinks.
            if any(part.startswith(".") or part in {"node_modules", "__pycache__"} for part in relative.parts):
                continue
            if file.is_symlink() or file.suffix in {".pyc", ".pyo"}:
                continue
            digest = hashlib.sha256(file.read_bytes()).hexdigest()
            entries.append(f"{relative.as_posix()}\0{digest}\n")
        tree_hash = hashlib.sha256("".join(sorted(entries)).encode()).hexdigest()
        # Preserve the provenance of identical bytes across squash merges/rebases.
        # CI only checks content, so checking an unchanged manifest needs no history.
        if tree_hash in recorded and recorded[tree_hash]["path"] == source_path:
            metadata[tree_hash] = recorded[tree_hash]
            continue
        if check:
            raise SystemExit(f"Source provenance missing for {source_path}. Commit Workflow changes, then run python3 scripts/generate_workflow_source_metadata.py.")
        if git("rev-parse", "--is-shallow-repository") == "true":
            raise SystemExit("Full Git history is required to determine new Workflow source dates.")
        commit, updated_at = git("log", "-1", "--format=%H%n%cI", "--", source_path).splitlines()
        metadata[tree_hash] = {"path": source_path, "commit": commit, "updated_at": updated_at}
    return json.dumps(metadata, indent=2, sort_keys=True) + "\n"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    result = generate(check=args.check)
    if args.check:
        if OUTPUT.read_text() != result:
            raise SystemExit("Workflow provenance is stale. Run python3 scripts/generate_workflow_source_metadata.py after committing Workflow changes.")
    else:
        OUTPUT.write_text(result)
