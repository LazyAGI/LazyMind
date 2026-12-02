"""Owner-scoped, crash-safe files for inspectable, replayable generation runs."""
from __future__ import annotations

import json
import os
from pathlib import Path
import re
import tempfile
from uuid import uuid4

from filelock import FileLock, Timeout
from pydantic import BaseModel


def _plain(value):
    if isinstance(value, BaseModel):
        return value.model_dump(mode='json')
    if isinstance(value, (list, tuple)):
        return [_plain(item) for item in value]
    if isinstance(value, dict):
        return {key: _plain(item) for key, item in value.items()}
    return value


def _atomic(path, content):
    with tempfile.NamedTemporaryFile('w', encoding='utf-8', dir=path.parent, delete=False) as stream:
        temp = Path(stream.name)
        try:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        except BaseException:
            temp.unlink(missing_ok=True)
            raise
    try:
        os.replace(temp, path)
    finally:
        temp.unlink(missing_ok=True)


def _json(path, value):
    _atomic(path, json.dumps(_plain(value), ensure_ascii=False, indent=2, allow_nan=False))


def affected_slides(deck, slide_id, evidence=()):
    slides = _plain(deck)['slides']
    first = next((slide for slide in slides if slide['id'] == slide_id), None)
    if first is None:
        raise KeyError(slide_id)
    affected = {slide_id}
    concepts = set(first.get('introduces', []))
    claims = set(first.get('claim_ids', []))
    while True:
        count = len(affected), len(claims)
        for item in _plain(list(evidence)):
            if claims.intersection(item.get('based_on', [])):
                claims.add(item['claim_id'])
        for slide in slides:
            if slide['id'] in affected:
                continue
            if concepts.intersection(slide.get('requires', [])) or claims.intersection(slide.get('claim_ids', [])):
                affected.add(slide['id'])
                concepts.update(slide.get('introduces', []))
                claims.update(slide.get('claim_ids', []))
        if count == (len(affected), len(claims)):
            return [slide['id'] for slide in slides if slide['id'] in affected]


class RunStore:
    def __init__(self, root=None):
        if root is None:
            from lazymind.config import config
            root = Path(config['shared_upload_dir']) / 'tmp' / 'users'
        self.root = Path(root)
        self._leases = {}

    def _owner(self, owner):
        if not isinstance(owner, str) or not re.fullmatch(r'[a-zA-Z0-9_@.-]+', owner) or owner in ('.', '..'):
            raise ValueError('An authenticated owner is required.')
        # Core's static signing path enforces ownership for this exact namespace.
        return self.root / owner / 'technical-explainer-v2'

    def run_dir(self, owner, run_id):
        parent = self._owner(owner)
        if not isinstance(run_id, str) or not re.fullmatch(r'[a-f0-9]{32}', run_id):
            raise FileNotFoundError('Run not found.')
        path = parent / run_id
        if not (path / 'run.json').is_file():
            raise FileNotFoundError('Run not found.')
        return path

    def create(self, owner, brief, sources, *, versions=None, parent_id=None):
        if parent_id is not None:
            self.run_dir(owner, parent_id)
        run_id = uuid4().hex
        path = self._owner(owner) / run_id
        path.mkdir(mode=0o700, parents=True)
        # Hold the lease before publishing the manifest. OS locks disappear on
        # process death regardless of whether the platform retains the lock file.
        lease = FileLock(str(path / '.execution.lock'), thread_local=False)
        lease.acquire(timeout=0)
        try:
            _json(path / 'brief.json', brief)
            _json(path / 'sources.json', sources)
            _json(path / 'versions.json', {'contract': 2, **(versions or {})})
            self._leases[(owner, run_id)] = lease
            _json(path / 'run.json', {'run_id': run_id, 'parent_id': parent_id,
                                      'status': 'running', 'lease_version': 1})
        except BaseException:
            self._leases.pop((owner, run_id), None)
            lease.release()
            raise
        return run_id

    @staticmethod
    def _name(name):
        if not isinstance(name, str) or not re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9_.-]*', name) or '..' in name:
            raise ValueError('Invalid artifact name.')
        return name if name.endswith(('.json', '.html', '.md', '.txt')) else name + '.json'

    def save(self, owner, run_id, name, value):
        path = self.run_dir(owner, run_id)
        name = self._name(name)
        if name in ('run.json', 'brief.json', 'sources.json', 'final.html', 'failure.json'):
            raise ValueError('Reserved artifact name.')
        with FileLock(str(path / '.lock')):
            self._running(path)
            if name.endswith('.json'):
                _json(path / name, value)
            else:
                _atomic(path / name, value)

    def read(self, owner, run_id, name):
        path = self.run_dir(owner, run_id) / self._name(name)
        content = path.read_text(encoding='utf-8')
        return json.loads(content) if path.suffix == '.json' else content

    @staticmethod
    def _running(path):
        manifest = json.loads((path / 'run.json').read_text(encoding='utf-8'))
        if manifest['status'] != 'running':
            raise ValueError('Run is already terminal.')
        return manifest

    def _end(self, owner, run_id, status, value):
        path = self.run_dir(owner, run_id)
        with FileLock(str(path / '.lock')):
            manifest = self._running(path)
            if status == 'completed':
                _atomic(path / 'final.html', value)
            else:
                _json(path / 'failure.json', {'status': status, 'reason': _plain(value)})
            _json(path / 'run.json', {**manifest, 'status': status})
            lease = self._leases.pop((owner, run_id), None)
            if lease is not None:
                lease.release()

    def finish(self, owner, run_id, html):
        self._end(owner, run_id, 'completed', html)

    def fail(self, owner, run_id, reason):
        self._end(owner, run_id, 'failed', reason)

    def cancel(self, owner, run_id, reason='cancelled'):
        self._end(owner, run_id, 'cancelled', reason)

    def derive(self, owner, run_id, slide_id):
        path = self.run_dir(owner, run_id)
        with FileLock(str(path / '.lock')):
            deck = self.read(owner, run_id, 'deck')
            evidence = self.read(owner, run_id, 'evidence') if (path / 'evidence.json').is_file() else []
            review = affected_slides(deck, slide_id, evidence)
            new_id = self.create(owner, self.read(owner, run_id, 'brief'), self.read(owner, run_id, 'sources'),
                                 parent_id=run_id, versions=self.read(owner, run_id, 'versions'))
            for artifact in ('outline', 'evidence', 'slides', 'deck'):
                if (path / (artifact + '.json')).is_file():
                    self.save(owner, new_id, artifact, self.read(owner, run_id, artifact))
            self.save(owner, new_id, 'revision', {'slide_id': slide_id, 'review_slide_ids': review})
        return new_id, review

    def resume(self, owner, run_id):
        """Start a new attempt with the same input and saved stage outputs; run QA again."""
        path = self.run_dir(owner, run_id)
        with FileLock(str(path / '.lock')):
            manifest = self.read(owner, run_id, 'run')
            if manifest['status'] == 'running' and manifest.get('lease_version') == 1:
                lease = FileLock(str(path / '.execution.lock'))
                try:
                    lease.acquire(timeout=0)
                except Timeout as exc:
                    raise ValueError('An active run cannot be resumed.') from exc
                try:
                    # Already holding the metadata lock: do not call _end,
                    # which would acquire another lock object on the same file.
                    _json(path / 'failure.json', {'status': 'failed',
                          'reason': 'Interrupted execution: the owning process released its execution lease.'})
                    manifest = {**manifest, 'status': 'failed'}
                    _json(path / 'run.json', manifest)
                finally:
                    lease.release()
            if manifest['status'] not in ('failed', 'cancelled'):
                raise ValueError('Only interrupted or failed runs can be resumed.')
            new_id = self.create(owner, self.read(owner, run_id, 'brief'), self.read(owner, run_id, 'sources'),
                                 parent_id=run_id, versions=self.read(owner, run_id, 'versions'))
            for artifact in ('outline', 'evidence', 'slides', 'deck', 'revised-page'):
                if (path / (artifact + '.json')).is_file():
                    self.save(owner, new_id, artifact, self.read(owner, run_id, artifact))
            return new_id
