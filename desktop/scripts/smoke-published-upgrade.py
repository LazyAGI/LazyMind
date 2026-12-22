"""Drive a published A -> B through the installed Desktop UI's normal update bridge.

Only on a disposable GitHub-hosted native runner. With --provision-only, verify
and install A into a fresh account. Run again without that switch to open A, set
its requested components through its public API and drive its Settings update
actions. B is never installed or launched by this script. Use Python >=3.11
and websockets>=15.
"""

import argparse
from contextlib import contextmanager
from datetime import datetime
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import secrets
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
from urllib.error import URLError
from urllib.parse import quote, urlsplit
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener


delta_feed = runpy.run_path(str(Path(__file__).with_name('desktop_delta_feed.py')))


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def read_json(path):
    return json.loads(path.read_bytes())


@contextmanager
def progress(stage, details=None):
    started = time.monotonic()
    finished = threading.Event()

    def log(status):
        timestamp = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())
        detail = ''
        if details and status != 'completed':
            try:
                detail = ' | ' + json.dumps(details())
            except Exception as error:
                detail = ' | diagnostics unavailable: ' + type(error).__name__
        print(f'{timestamp} [installed-upgrade] {stage} | {status} | {time.monotonic() - started:.0f}s{detail}',
              file=sys.stderr, flush=True)

    def heartbeat():
        while not finished.wait(60):
            log('waiting')

    log('started')
    worker = threading.Thread(target=heartbeat, daemon=True)
    worker.start()
    status = 'failed'
    try:
        yield
        status = 'completed'
    finally:
        finished.set()
        worker.join()
        log(status)


def poll(description, operation, timeout=300, *, details=None):
    with progress(description, details):
        limit = time.monotonic() + timeout
        while time.monotonic() < limit:
            try:
                value = operation()
                if value:
                    return value
            except (OSError, URLError, json.JSONDecodeError):
                pass  # A stopped and B is bringing up its local gateway.
            time.sleep(1)
        raise RuntimeError('Timed out waiting for ' + description)


def local_json(url, *, data=None, token=None, timeout=10, content_type='application/json', raw=False):
    require(urlsplit(url).hostname == '127.0.0.1', 'Expected the locally installed application')
    headers = {'Content-Type': content_type}
    if token:
        headers['Authorization'] = 'Bearer ' + token
    body = data if data is None or isinstance(data, bytes) else json.dumps(data).encode()
    req = Request(url, data=body, headers=headers)
    # Send the local admin token only to the gateway itself, without a proxy or redirect.
    class NoRedirect(HTTPRedirectHandler):
        def redirect_request(self, *args):
            return None
    with build_opener(ProxyHandler({}), NoRedirect()).open(req, timeout=timeout) as response:
        return response.read() if raw else json.load(response)


def gateway_api(state):
    proxy = state['config']['localProxy']
    port = int(proxy.get('port') or proxy.get('Port'))
    require(0 < port <= 65535, 'Invalid local gateway port')
    base = f'http://127.0.0.1:{port}'
    session = local_json(base + '/_local/admin-session', data={})
    token = session.get('data', session)['token']
    def call(route, data=None, timeout=10, *, content_type='application/json', raw=False):
        result = local_json(base + '/api/core/' + route, data=data, token=token, timeout=timeout, content_type=content_type, raw=raw)
        return result if raw else result.get('data', result)
    return call


def check_components(api, expected):
    rows = api('system-dependencies/python')
    return {v['id'] for v in rows if v['installed']} == expected and {v['id'] for v in rows if v['active']} == expected


def create_upgrade_document(api, dataset, marker):
    boundary = 'lazymind-smoke-' + secrets.token_hex(16)
    name = marker + '.txt'
    contents = ('Persisted knowledge document ' + marker + '\n').encode()
    body = (f'--{boundary}\r\nContent-Disposition: form-data; name="files"; filename="{name}"\r\n'
            'Content-Type: text/plain\r\n\r\n').encode() + contents + f'\r\n--{boundary}--\r\n'.encode()
    route = f'datasets/{quote(dataset, safe="")}'
    tasks = api(route + '/tasks:batchUpload', body, timeout=60,
                content_type='multipart/form-data; boundary=' + boundary)['tasks']
    require(len(tasks) == 1 and tasks[0].get('task_id') and tasks[0].get('document_id'), 'Source document upload did not create one task')
    api(route + '/tasks:start', {'task_ids': [tasks[0]['task_id']]}, timeout=60)
    return tasks[0]['document_id'], contents


def find_upgrade_document(api, dataset, marker, document, contents):
    route = f'datasets/{quote(dataset, safe="")}/documents'
    found = api(route + ':search', {'keyword': marker})['documents']
    if not any(row.get('document_id') == document and row.get('display_name') == marker + '.txt' for row in found):
        return False
    require(api(route + '/' + quote(document, safe='') + ':download', raw=True) == contents,
            'The original knowledge document bytes changed during the upgrade')
    return True


def query_upgrade_index(probe, app, runtime_root, api, fixture, action):
    windows = sys.platform == 'win32'
    runtime = app.parent / 'resources/runtime' if windows else app / 'Contents/Resources/runtime'
    entry = read_json(runtime / 'config/python-components.json')['components']['rag']
    revision = entry['revision']
    require(len(revision) == 64 and all(c in '0123456789abcdef' for c in revision), 'Invalid RAG revision')
    status = next((row for row in api('system-dependencies/python') if row['id'] == 'rag'), None)
    require(status and status['active'] and status['installedRevision'] == revision, 'The release RAG pin is not active')
    overlay = runtime_root / 'deps/python-components/rag' / revision / 'site-packages'
    python = runtime / ('deps/python/algorithm/Scripts/python.exe' if windows else 'deps/python/algorithm/bin/python')
    require(overlay.is_dir() and overlay.resolve().is_relative_to(runtime_root.resolve()), 'RAG overlay leaves the original runtime root')
    require(probe['index_worker'](python, action, fixture, overlay, runtime, entry['pythonAbi']),
            'The active RAG runtime cannot retrieve the persisted index row')


def evaluate(ws, expression, timeout=60):
    request_id = secrets.randbelow(1 << 30)
    ws.send(json.dumps({'id': request_id, 'method': 'Runtime.evaluate', 'params': {
        'expression': expression, 'awaitPromise': True, 'returnByValue': True}}))
    limit = time.monotonic() + timeout
    while True:
        reply = json.loads(ws.recv(timeout=max(0, limit - time.monotonic())))
        if reply.get('id') != request_id:
            continue
        exception = reply.get('result', {}).get('exceptionDetails')
        if exception or 'error' in reply:
            description = (exception or {}).get('exception', {}).get('description', '')
            # Electron IPC errors end the first line with the product's reason code.
            reason = re.search(r'\b([a-z]+(?:_[a-z0-9]+)+)$', description.partition('\n')[0])
            raise RuntimeError('Renderer rejected the product update action: ' + (reason[1] if reason else 'unknown'))
        return reply['result']['result'].get('value')


def read_active_record(path):
    if os.name != 'nt':
        return read_json(path)
    # The updater replaces this file using MoveFileEx. A normal Python open
    # on Windows would briefly deny deletion on every observer poll.
    import _winapi
    share_read_write_delete = 1 | 2 | 4
    handle = _winapi.CreateFile(str(path), _winapi.GENERIC_READ, share_read_write_delete, 0, _winapi.OPEN_EXISTING, 0, 0)
    try:
        raw, _ = _winapi.ReadFile(handle, 512 * 1024 + 1)
        require(len(raw) <= 512 * 1024, 'Native transaction exceeds its size limit')
        return json.loads(raw)
    finally:
        _winapi.CloseHandle(handle)


def upgrade_wait_state(state_file, active_file, target):
    """Report only the runtime and transaction fields used to diagnose handoff."""
    result = {'target': target}
    try:
        state = read_json(state_file)
        config = state.get('config', {})
        result.update(runtime=state.get('overallStatus'), profile=state.get('profile'),
                      maintenance=config.get('maintenanceMode'), committedRelease=config.get('nativeCommittedReleaseId'),
                      commitPresent=len(config.get('nativeCommittedTx', '')) == 32,
                      bootstrapRelease=(config.get('updateBootstrap') or {}).get('releaseId'))
    except (OSError, ValueError, AttributeError, TypeError) as error:
        result['runtimeReadError'] = type(error).__name__
    try:
        tx = read_active_record(active_file)
        result.update(transactionPhase=tx.get('phase'), transactionReason=tx.get('reason'))
    except FileNotFoundError:
        result['transactionPhase'] = 'no active transaction'
    except (OSError, ValueError, AttributeError) as error:
        result['transactionReadError'] = type(error).__name__
    return result


def renderer(port, source_version):
    from websockets.exceptions import WebSocketException
    from websockets.sync.client import connect
    for page in local_json(f'http://127.0.0.1:{port}/json/list'):
        if page.get('type') != 'page' or urlsplit(page['url']).hostname not in ('localhost', '127.0.0.1', '::1'):
            continue
        address = urlsplit(page['webSocketDebuggerUrl'])
        if address.hostname != '127.0.0.1' or address.port != port or address.scheme != 'ws':
            continue
        ws = connect(page['webSocketDebuggerUrl'], open_timeout=5, close_timeout=2, proxy=None)
        try:
            status = evaluate(ws, 'window.lazymindDesktop?.updateStatus()', timeout=5)
        except (RuntimeError, TimeoutError, WebSocketException):
            status = None
        if status and status.get('currentVersion') == source_version:
            return ws
        ws.close()
    return None


def pinned_feed(path, release):
    if not os.path.lexists(path):
        return None  # Historical clients can download a full package without fetching a feed.
    descriptor = release['feed']
    require(path.is_file() and not path.is_symlink() and type(descriptor['size']) is int
            and 0 < descriptor['size'] <= 1024 * 1024, 'Invalid published feed size')
    with path.open('rb') as stream:
        raw = stream.read(descriptor['size'] + 1)
    require(len(raw) == descriptor['size'] and hashlib.sha256(raw).hexdigest() == descriptor['sha256'], 'Published feed size or SHA-256 mismatch')
    return delta_feed['read_feed'](raw) if raw.lstrip().startswith(b'{') else None


@contextmanager
def capture_handoffs(active_file, observations=None):
    # Commit removes active.json. The source renderer can also exit before its
    # install promise returns, so start observing before invoking that promise.
    seen = {}
    stop = threading.Event()
    def observe():
        while not stop.is_set():
            try:
                record = read_active_record(active_file)
                if record.get('phase') in ('installing', 'activated'):
                    seen[record['transactionId']] = record
                    if observations is not None:
                        seen_tx = observations.setdefault(record['transactionId'], {})
                        if record['phase'] == 'installing':
                            seen_tx.setdefault('installing', time.time())
                        if record['phase'] == 'activated' and record.get('targetActor'):
                            seen_tx.setdefault('firstTargetActor', record['targetActor'])
            except (FileNotFoundError, PermissionError, json.JSONDecodeError):
                pass
            stop.wait(0.1)
    watcher = threading.Thread(target=observe, daemon=True)
    watcher.start()
    try:
        yield seen
    finally:
        stop.set()
        watcher.join()


def verified_downloads(cache, feed, source, target, windows_capability):
    # Verify cache candidates, then identify the one used by the native transaction.
    require(cache.is_dir() and cache.resolve() == cache, 'Unexpected download cache location')
    full = target['package']
    windows = target['platform'] == 'windows'
    candidates = {}

    def cached(descriptor, suffix):
        digest, size = descriptor['sha256'], descriptor['size']
        require(isinstance(digest, str) and re.fullmatch(r'[0-9a-f]{64}', digest)
                and type(size) is int and size > 0, 'Invalid release artifact descriptor')
        path = cache / (digest + suffix)
        if not os.path.lexists(path):
            return None
        entry = path.lstat()
        require(stat.S_ISREG(entry.st_mode) and not getattr(entry, 'st_file_attributes', 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT
                and entry.st_size == size, 'Invalid cached file or size: ' + path.name)
        with path.open('rb') as stream:
            require(hashlib.file_digest(stream, 'sha256').hexdigest() == digest, 'Invalid cached SHA-256: ' + path.name)
        return path

    def add(path, kind, transport, delivery):
        if path is not None:
            candidates[path] = {'deliveryKind': kind, 'downloadSha256': transport['sha256'], 'transportArtifactBytes': transport['size'],
                                'deliverySha256': delivery['sha256'], 'deliveryBytes': delivery['size'], 'targetPackageSha256': full['sha256']}

    if windows and windows_capability.get('windowsCDCGuard') == 1:
        require(isinstance(feed, dict) and feed, 'Missing verified target feed for Windows handoff')
    feed = feed or {}
    require('fileDelta' not in feed, 'Unsupported pair delta feed')
    try:
        pin = delta_feed['cdc_index'](feed, target['platform'])
    except ValueError as error:
        raise RuntimeError('Invalid CDC delivery') from error
    guarded_cdc = 'windowsCDC' in feed and windows_capability.get('windowsCDCGuard') == 1
    if guarded_cdc:
        require(windows_capability.get('windowsCDC') == 1 and windows_capability.get('windowsGuardedFull') == 1,
                'Inconsistent Windows handoff capability')
    elif not (windows and windows_capability.get('windowsGuardedFull') == 1):
        add(cached(full, '.exe' if windows else '.zip'), 'full', full, full)
    else:
        add(cached(full, '.guarded.exe'), 'guarded-full', full, full)

    def read_metadata(pin, suffix):
        require(isinstance(pin, dict) and type(pin.get('size')) is int and 0 < pin['size'] <= 32 << 20,
                'Invalid CDC metadata size')
        path = cached(pin, suffix)
        require(path is not None, 'Missing CDC metadata')
        with gzip.open(path, 'rb') as stream:
            raw = stream.read((128 << 20) + 1)
        require(len(raw) <= 128 << 20, 'CDC metadata exceeds size limit')
        return path, json.loads(raw)

    if guarded_cdc or ('cdc' in feed and (not windows or windows_capability.get('windowsCDC') == 1)):
        path, manifest = read_metadata(pin, '.cdc-manifest.json.gz')
        require(pin.get('version') == 1 and manifest.get('version') == 1
                and manifest.get('targetReleaseId') == target['releaseId']
                and manifest.get('targetPackageSHA256') == full['sha256']
                and all(manifest.get(k) == target[k] for k in ('platform', 'arch')), 'Foreign CDC target')
        delivery = pin
        if not windows:
            _, delivery = read_metadata(feed.get('macInstall'), '.cdc-mac-install.json.gz')
            require(type(delivery.get('size')) is int and delivery['size'] <= full['unpackedBytes'] + (128 << 20),
                    'Invalid Mac prepared size')
            path = cached(delivery, '.mac.zip')
        if path is not None:
            # The manifest size does not measure traffic for missing chunks.
            candidates[path] = {'deliveryKind': 'windows-cdc' if windows else 'mac-cdc',
                                'manifestSha256': pin['sha256'], 'manifestBytes': pin['size'],
                                'deliverySha256': delivery['sha256'], 'deliveryBytes': delivery['size'],
                                'targetPackageSha256': full['sha256']}
    require(candidates, 'A did not download an authorized fresh payload for B')
    return candidates


def committed_delivery(candidates, source, target, transaction):
    require(transaction and transaction.get('sourceReleaseId') == source['releaseId']
            and transaction.get('targetReleaseId') == target['releaseId']
            and transaction.get('packageSHA256') == target['package']['sha256'] and transaction.get('packageSize') == target['package']['size'],
            'Committed native handoff did not identify the published A -> B packages')
    path = Path(transaction['packagePath'])
    require(path in candidates, 'Committed handoff did not use a verified file in the selected update cache')
    return candidates[path]


def windows_startup_measurements(logs, config, requested, committed, tx, observation):
    metrics = read_json(logs / 'startup-metrics-latest.json')
    if metrics.get('appVersion') != config['version'] or metrics.get('outcome') != 'success':
        return None
    started = datetime.fromisoformat(metrics['startedAt'].replace('Z', '+00:00')).timestamp()
    milestones = metrics.get('milestones', {})
    actor = observation.get('firstTargetActor') or {}
    if not requested <= started <= committed or not actor.get('pid') or not actor.get('startId'):
        return None
    if 'mainWindowVisibleMs' not in milestones or 'rendererReadyMs' not in milestones:
        return None
    if 'updateTransactionId' in metrics or 'appPid' in metrics:
        if metrics.get('updateTransactionId') != tx or metrics.get('appPid') != actor['pid']:
            return None
    else:
        # Older B metrics do not identify their process. Require the original
        # activated process (PID and kernel creation time) to still own a window.
        env = dict(os.environ, LM_SMOKE_ACTOR_PID=str(actor['pid']), LM_SMOKE_ACTOR_START=str(actor['startId']))
        check = subprocess.run(['powershell.exe', '-NoProfile', '-NonInteractive', '-Command',
                                '$p = Get-Process -Id ([int]$env:LM_SMOKE_ACTOR_PID) -ErrorAction Stop; '
                                'if ($p.StartTime.ToFileTimeUtc() -ne [long]$env:LM_SMOKE_ACTOR_START -or '
                                '$p.MainWindowHandle -eq 0) { exit 1 }'], env=env, capture_output=True, timeout=15)
        if check.returncode:
            return None
    installing = observation.get('installing')
    timings = {'installRequestToTargetProcess': round((started - requested) * 1000),
               'targetProcessToCommitObserved': round((committed - started) * 1000),
               'targetProcessToMainWindowVisible': milestones['mainWindowVisibleMs']}
    if installing is not None and installing <= started:
        timings['installingObservedToTargetProcess'] = round((started - installing) * 1000)
    trace = logs / 'desktop-update-recovery.log'
    checks = 0
    if trace.is_file():
        for line in trace.read_text(encoding='utf-8').splitlines():
            event = json.loads(line)
            if event.get('action') == 'verify-installed-manifest' and event.get('releaseId') == config['releaseId']:
                ts = datetime.fromisoformat(event['time'].replace('Z', '+00:00')).timestamp()
                if started <= ts <= committed:
                    checks += 1
    # Older releases have no verifier markers. Absence is not evidence of zero scans.
    return {'timingsMs': timings, 'startupFullVerificationsObserved': checks or None}


def run(args):
    require(os.environ.get('RUNNER_ENVIRONMENT') == 'github-hosted' and os.environ.get('GITHUB_ACTIONS') == 'true',
            'Run only on a fresh disposable GitHub-hosted runner')
    require(sys.platform in ('darwin', 'win32'), 'Requires native macOS or Windows')
    a, b = (read_json(directory / 'release.json') for directory in (args.source, args.target))
    ca, cb = a['config'], b['config']
    expected_platform = 'darwin' if sys.platform == 'darwin' else 'windows'
    for cfg in (ca, cb):
        require(cfg['policyURL'] == args.policy_url and cfg['signingIdentity'] == args.signer and cfg['platform'] == expected_platform,
                'Published identity differs from the expected channel, signer or native runner')
        require(cfg['updaterProtocol'] == 2, 'Durable installation confirmation requires v2')
        if expected_platform == 'windows':
            require(cfg['mode'] == 'windows-policy', 'Windows upgrade smoke requires windows-policy')
    require(ca['releaseId'] != cb['releaseId'] and ca['version'] != cb['version'], 'A and B must be distinct')
    require(ca['mode'] == cb['mode'] and ca['trustDomain'] == cb['trustDomain'], 'A/B channel mismatch')
    require(urlsplit(args.policy_url).scheme == 'https' and urlsplit(args.policy_url).hostname == 'modelscope.cn', 'Expected the public ModelScope policy')
    expected = set() if args.selected == 'none' else set(args.selected.split(','))
    require(expected <= {'rag', 'cluster'}, 'Unknown optional component')
    require(args.report.parent.is_dir() and not args.report.exists(), 'Choose a new result file in an existing directory')
    root = Path.home() / 'Library/Application Support' if sys.platform == 'darwin' else Path(os.environ['LOCALAPPDATA'])
    default_runtime = root / 'LazyMind'
    if sys.platform == 'darwin':
        destinations = [Path.home() / 'Applications/LazyMind.app', Path('/Applications/LazyMind.app')]
    elif args.provision_only:
        destinations = [root / 'Programs/LazyMind/LazyMind.exe']
    else:
        probe = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
        install_dir, default_runtime = probe['windows_default_install_paths'](root)
        destinations = [install_dir / 'LazyMind.exe']
    runtime_root = (args.runtime_root or default_runtime).resolve()
    state_file = runtime_root / 'state/runtime-state.json'
    app = args.app.resolve()
    require(any(app == p.resolve() for p in destinations), 'Use the installed A in its normal destination')
    if args.provision_only:
        require(not args.app.is_symlink() and not any(os.path.lexists(p) for p in destinations) and
                not runtime_root.exists() and not (root / 'LazyMindUpdater').exists(), 'Refusing to provision over an existing install or user state')
        probe = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
        with progress('Verify and install A'):
            _, package, _, _ = probe['release_inputs'](args.source, ca['mode'] == 'unsigned-test')
            if sys.platform == 'darwin':
                app.parent.mkdir(parents=True, exist_ok=True)
                with tempfile.TemporaryDirectory() as temp, probe['materialized_app'](
                        package, a['release'], Path(temp) / 'source', ca['mode'] == 'unsigned-test') as resources:
                    subprocess.run(['/usr/bin/ditto', str(resources.parent.parent), str(app)], check=True, timeout=900)
            else:
                probe['install_windows_default'](package)
        return
    require(app.exists(), 'Provision A before starting the upgrade smoke')
    exe = app / 'Contents/MacOS/LazyMind' if sys.platform == 'darwin' else app
    helper = app / 'Contents/Resources/runtime/bin/lazymind-update-helper' if sys.platform == 'darwin' else app.parent / 'resources/runtime/bin/lazymind-update-helper.exe'
    def installed(record):
        cfg = record['config']
        if cfg['mode'] == 'windows-policy':
            verifier = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
            verifier['verified_installed_manifest'](app.parent / 'resources', record['release'])
        result = subprocess.run([str(helper), 'verify-identity'], capture_output=True, check=True, timeout=90)
        require(json.loads(result.stdout) == {'status': 'enabled', 'config': cfg}, 'Installed helper identity differs from its release record')
    def ready(release=None):
        state = read_json(state_file)
        if state.get('overallStatus') != 'ready' or state.get('profile') != 'desktop' or state['config'].get('maintenanceMode'):
            return None
        if release:
            committed = state['config'].get('nativeCommittedTx', '')
            if (state['config'].get('nativeCommittedReleaseId') != release or len(committed) != 32 or
                    (root / 'LazyMindUpdater/native-v2/active.json').exists()):
                return None
        require(Path(state['runtimeRoot']).resolve() == runtime_root, 'Application switched runtime roots')
        return state

    with progress('Verify installed A identity'):
        installed(a)
    partition = hashlib.sha256('\x00'.join(ca[key] for key in ('trustDomain', 'audience', 'channel')).encode()).hexdigest()
    cache = root / 'LazyMindUpdater/downloads' / partition
    require(not os.path.lexists(cache) or not any(cache.iterdir()), 'A fresh update download cache is required')
    windows_capability = {}
    if ca['mode'] == 'windows-policy':
        source_feed = pinned_feed(args.source / 'feed.json', a['release']) or {}
        advertised = 'cdc' in source_feed or 'windowsCDC' in source_feed
        capability = subprocess.run([str(helper), 'cdc-capability'], capture_output=True, timeout=30)
        result = json.loads(capability.stdout)
        if capability.returncode == 0:
            guard = result.get('windowsGuardedFull', 0)
            cdc_guard = result.get('windowsCDCGuard', 0)
            require(result.get('releaseId') == ca['releaseId'] and type(result.get('windowsCDC')) is int
                    and result['windowsCDC'] == 1 and type(guard) is int and guard in (0, 1)
                    and type(cdc_guard) is int and cdc_guard in (0, 1) and cdc_guard <= guard
                    and ('windowsCDC' not in source_feed or cdc_guard == 1),
                    'Unexpected installed Windows source capability')
            windows_capability = result
        else:
            require(not advertised and capability.returncode == 1 and result == {'status': 'check_failed', 'reason': 'check_failed'},
                    'Installed Windows helper did not return its capability or the legacy unknown-command response')
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
    # Start A only. Its own native installer is responsible for replacing and launching B.
    subprocess.Popen([str(exe), '--remote-debugging-address=127.0.0.1', '--remote-debugging-port=' + str(port)])
    state_a = poll('A ready', ready, 900)
    api = gateway_api(state_a)
    initial = {v['id'] for v in api('system-dependencies/python') if v['installed']}
    require(initial <= expected, 'A already has an unexpected component; prepare a fresh baseline for this selection')
    for component in sorted(expected - initial):
        with progress(f'Install A component {component}'):
            api('system-dependencies/python:install', {'id': component}, timeout=1200)
    if not check_components(api, expected):
        with poll('A renderer for component restart', lambda: renderer(port, ca['version'])) as ws:
            with progress('Restart A runtime for selected components'):
                evaluate(ws, 'window.lazymindDesktop.restartRuntime({reload:false})', 900)
        def source_selection():
            state = ready()
            if state:
                candidate = gateway_api(state)
                if check_components(candidate, expected):
                    return candidate
            return None
        api = poll('requested A components installed and active', source_selection, 900)
    document, contents = None, None
    with progress('Create and read back dataset in A'):
        name = 'Published-upgrade-smoke-' + secrets.token_hex(8)
        data = api('datasets', {'display_name': name, 'processing_level': 'stored'})
        dataset = data.get('id') or data.get('dataset_id') or data.get('name', '').removeprefix('datasets/')
        require(dataset and '/' not in dataset and api('datasets/' + dataset)['display_name'] == name, 'Source dataset was not created')
        if ca['mode'] == 'windows-policy':
            document, contents = create_upgrade_document(api, dataset, name)
            poll('A can find the original document', lambda: find_upgrade_document(api, dataset, name, document, contents))
    index_before = None
    if document is not None and 'rag' in expected:
        probe = runpy.run_path(str(Path(__file__).with_name('verify-update-format.py')))
        fixture = runtime_root / ('.upgrade-smoke-' + secrets.token_hex(8)) / 'index'
        fixture.parent.mkdir()
        with progress('Query a persisted index with the active RAG in A'):
            query_upgrade_index(probe, app, runtime_root, api, fixture, 'create-index')
            index_before = probe['fixture_fingerprint'](fixture)
    target_id = json.dumps(cb['releaseId'])
    with poll('trusted A renderer', lambda: renderer(port, ca['version'])) as ws:
        with progress('Check for B in A'):
            offered = evaluate(ws, 'window.lazymindDesktop.updateCheck()', 120)
            require(offered['currentVersion'] == ca['version'] and offered['phase'] == 'available' and offered['releaseId'] == cb['releaseId'],
                    'Installed A did not discover B as its next release')
        with progress('Download B through A'):
            download_started = time.monotonic()
            downloaded = evaluate(ws, f'window.lazymindDesktop.updateDownload({target_id})', 3600)
            download_ms = round((time.monotonic() - download_started) * 1000)
            require(downloaded['phase'] == 'downloaded' and downloaded['releaseId'] == cb['releaseId'], 'A did not finish downloading B')
        with progress('Measure fresh B delivery artifacts'):
            target_feed = pinned_feed(cache / (b['release']['feed']['sha256'] + '.feed.json'), b['release'])
            candidates = verified_downloads(cache, target_feed, a['release'], b['release'], windows_capability)
        # Dispatch the same renderer action as Install. A may exit before its promise settles.
        from websockets.exceptions import ConnectionClosed, WebSocketException
        observations = {}
        with capture_handoffs(root / 'LazyMindUpdater/native-v2/active.json', observations) as handoffs:
            with progress('Request installation of B'):
                install_requested = time.time()
                try:
                    response = evaluate(ws, f'window.lazymindDesktop.updateInstall({target_id})')
                    print('Install response:', json.dumps({k: response.get(k) for k in ('phase', 'reason')}),
                          file=sys.stderr, flush=True)
                except ConnectionClosed:
                    print('Source renderer disconnected during installation handoff', file=sys.stderr, flush=True)

            def handoff_details():
                result = upgrade_wait_state(state_file, root / 'LazyMindUpdater/native-v2/active.json', cb['releaseId'])
                try:
                    source_state = evaluate(ws, 'window.lazymindDesktop.updateStatus()', timeout=3)
                    result['sourceUpdater'] = {k: source_state.get(k) for k in ('phase', 'reason')}
                except (OSError, WebSocketException, RuntimeError, AttributeError) as error:
                    result['sourceRenderer'] = type(error).__name__
                return result

            state_b = poll('restarted B ready with its durable commit', lambda: ready(cb['releaseId']), 2400,
                           details=handoff_details)
            commit_observed = time.time()
        committed = state_b['config']['nativeCommittedTx']
        delivery = committed_delivery(candidates, a['release'], b['release'], handoffs.get(committed))
    if expected_platform == 'windows':
        logs = root / 'LazyMind/Logs/desktop'
        launch = poll('B renderer ready and main window visible', lambda: windows_startup_measurements(
            logs, cb, install_requested, commit_observed, committed, observations.get(committed, {})), 300)
        delivery.update(launch)
        delivery['timingsMs']['downloadAndStage'] = download_ms
    with progress('Verify installed B identity'):
        installed(b)
    def recovered():
        live = ready(cb['releaseId'])
        if not live:
            return False
        current = gateway_api(live)
        if (check_components(current, expected) and current('datasets/' + dataset)['display_name'] == name
                and (document is None or find_upgrade_document(current, dataset, name, document, contents))):
            return current
        return None
    api_b = poll('B serving the original knowledge document and selected components', recovered, 1800)
    if index_before is not None:
        with progress('Query the same persisted index with the active RAG in B'):
            query_upgrade_index(probe, app, runtime_root, api_b, fixture, 'read-index')
            require(probe['fixture_fingerprint'](fixture) == index_before, 'The upgrade or B modified the original index fixture')
    report = {'sourceReleaseId': ca['releaseId'], 'targetReleaseId': cb['releaseId'], **delivery,
              'committedTransaction': state_b['config']['nativeCommittedTx'], 'datasetId': dataset,
              'activeComponents': sorted(expected), 'passed': True}
    if document is not None:
        report.update(documentId=document, ragIndexRechecked=index_before is not None)
    with args.report.open('x') as out:
        json.dump(report, out)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for argument in ('source', 'target', 'app', 'report'):
        parser.add_argument('--' + argument, type=Path, required=True)
    parser.add_argument('--runtime-root', type=Path)
    parser.add_argument('--provision-only', action='store_true', help='Only install the verified A in a clean runner; do not launch B')
    parser.add_argument('--policy-url', required=True)
    parser.add_argument('--signer', required=True)
    parser.add_argument('--selected', required=True, help='Expected preinstalled A selection: none, rag, cluster or rag,cluster')
    run(parser.parse_args())
