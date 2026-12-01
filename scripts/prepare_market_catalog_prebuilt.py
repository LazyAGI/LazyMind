#!/usr/bin/env python3
"""Prepare a prebuilt package from a local snapshot of a knowledge market item."""

import argparse
import json
import shutil
import stat
import subprocess
from pathlib import Path
from tempfile import TemporaryDirectory
from unicodedata import normalize
from zipfile import BadZipFile, ZipFile

from lazymind.parsing.service.prebuilt_catalog import build_catalog_package
from lazymind.parsing.service.prebuilt_upstream import _SNAPSHOT_LIMIT, _safe_parts


_MAX_ARCHIVE_MEMBERS = 10_000


def _archive_path_key(path):
    return normalize('NFD', normalize('NFD', path).casefold())


def extract_snapshot(archive: Path, destination: Path):
    """Expand a local archive without accepting links, overwrites or oversized snapshots."""
    if archive.stat().st_size > _SNAPSHOT_LIMIT:
        raise ValueError('The archive exceeds the source snapshot size limit')
    with ZipFile(archive) as bundle:
        members = bundle.infolist()
        if len(members) > _MAX_ARCHIVE_MEMBERS:
            raise ValueError('The archive exceeds the source snapshot member limit')
        remaining = _SNAPSHOT_LIMIT
        paths = set()
        logical_paths = {}
        validated = []
        for entry in members:
            name = entry.filename.rstrip('/')
            if len(name.encode('utf-8')) > 4096:
                raise ValueError('The archive contains an oversized member path')
            parts = _safe_parts(name)
            path = _archive_path_key(name)
            directory = entry.is_dir()
            mode = stat.S_IFMT(entry.external_attr >> 16)
            if path in paths or mode not in (0, stat.S_IFDIR if directory else stat.S_IFREG):
                raise ValueError('The archive contains duplicate paths or an unsupported entry type')
            if entry.file_size > remaining:
                raise ValueError('The archive exceeds the source snapshot size limit')
            paths.add(path)
            remaining -= entry.file_size
            prefix = ''
            for depth, part in enumerate(parts, start=1):
                prefix = f'{prefix}/{part}' if prefix else part
                path_type = (prefix, directory or depth < len(parts))
                if logical_paths.setdefault(_archive_path_key(prefix), path_type) != path_type:
                    raise ValueError('The archive contains path aliases or conflicting file and directory entries')
                if len(logical_paths) > _MAX_ARCHIVE_MEMBERS:
                    raise ValueError('The archive exceeds the source snapshot member limit')
            validated.append((entry, destination.joinpath(*parts)))
        destination.mkdir()
        for entry, target in validated:
            if entry.is_dir():
                target.mkdir(parents=True, exist_ok=True)
            else:
                target.parent.mkdir(parents=True, exist_ok=True)
                with bundle.open(entry) as source, target.open('xb') as output:
                    shutil.copyfileobj(source, output, length=1 << 20)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--catalog', type=Path, required=True)
    parser.add_argument('--item-id', required=True)
    parser.add_argument('--source-revision', required=True)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument('--source-dir', type=Path)
    source.add_argument('--source-zip', type=Path)
    parser.add_argument('--adapter-bin', type=Path, required=True)
    parser.add_argument('--output-dir', type=Path, required=True)
    parser.add_argument('--previous-manifest', type=Path)
    args = parser.parse_args(argv)
    try:
        with TemporaryDirectory(prefix='market-catalog-snapshot-') as temporary:
            scratch = Path(temporary)
            snapshot = args.source_dir
            if args.source_zip is not None:
                snapshot = scratch / 'source'
                extract_snapshot(args.source_zip, snapshot)
            adapted = scratch / 'adapted'
            command = [str(args.adapter_bin.resolve()), '--catalog', str(args.catalog), '--item-id', args.item_id,
                       '--source-dir', str(snapshot), '--output-dir', str(adapted)]
            result = subprocess.run(command, stdout=subprocess.PIPE, check=True)
            changed = build_catalog_package(adapted, json.loads(result.stdout), args.output_dir,
                                            item_id=args.item_id, source_revision=args.source_revision,
                                            previous_manifest=args.previous_manifest)
    except (BadZipFile, OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as exc:
        parser.exit(1, f'{exc}\n')
    print(f'Built {args.output_dir}' if changed else 'Source documents are unchanged')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
