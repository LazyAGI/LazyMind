import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';
import { createHash } from 'node:crypto';
import path from 'node:path';
import { EventEmitter } from 'node:events';
const source = readFileSync(new URL('../electron/src/main.js', import.meta.url), 'utf8');
function fn(name, next) { return source.slice(source.indexOf(`function ${name}`), source.indexOf(`\n${next}`, source.indexOf(`function ${name}`))); }
for (const mode of ['managed', 'artifact-only', 'damaged-v2', 'stale', 'installed']) test(`first launch activates verified cluster when idle: ${mode}`, async () => {
  const status = { ownerMatched: true, runtimeRoot: '/fixture', config: { localProxy: { port: 8090 } } };
  const files = new Map();
  const request = path.join(status.runtimeRoot, 'state', 'cluster-install');
  const selection = path.join(status.runtimeRoot, 'deps', 'python-components', 'selected-update.json');
  let check, busy = false, updating = false;
  const events = [];
  const row = { id: 'cluster', installed: true, installedRevision: 'v1', restartRequired: true, active: mode === 'installed' };
  const catalog = '{"components":{}}';
  files.set(path.join('/resources/runtime', 'config', 'python-components.json'), catalog);
  if (mode === 'damaged-v2') files.set(path.join('/resources/runtime', 'config', 'update-format-v2.json'), '{}');
  const version = mode === 'stale' ? '1.0.0' : '1.1.0';
  const releaseId = mode === 'managed' ? 'current' : 'artifact-' + createHash('sha256').update(version + '\n' + catalog).digest('hex');
  const context = vm.createContext({
    path, createHash, fs: { existsSync: file => files.has(file), lstatSync: file => files.has(file) || undefined,
      promises: { readFile: async file => files.get(file) } },
    runtimeResourcesRoot: '/resources/runtime', currentVersion: '1.1.0',
    isPackaged: true, isInstallerWarmup: false, checkingComponentRefresh: false, isQuitting: false,
    componentRefreshLease: undefined, runtimeStopping: false, runtimeRestartPromise: undefined,
    desktopUpdateAdmission: true, currentStatus: status, AbortSignal,
    setTimeout(fn) { check = fn; return { unref() {} }; },
    invokeUpdateHelper: async () => mode === 'managed' ? { status: 'enabled', config: { releaseId: 'current' } }
      : { status: 'disabled', reason: 'not_configured' },
    desktopUpdater: { getState: () => ({ updating }) },
    updateRuntime: {
      status: async () => ({ active: busy }), nextEpoch: () => 1,
      pause: async () => { events.push('pause'); return { active: busy }; },
      resume: async () => events.push('resume'),
    },
    fetch: async url => {
      assert.ok(!url.endsWith(':install'), 'background recovery must not call the manual installer');
      return { ok: true, json: async () => ({ token: 'fixture', data: [{ id: 'rag' }, row] }) };
    },
    restartRuntimeAfterFolderAccessChange: async ({ reload }) => events.push(['restart', reload]),
    appendStartupLog: assert.fail,
  });
  vm.runInContext(fn('scheduleComponentRefresh', 'function logStartupContext'), context);
  context.scheduleComponentRefresh(status);
  assert.equal(check, undefined);
  files.set(request, version);
  context.scheduleComponentRefresh(status);
  await check();
  assert.ok(context.checkingComponentRefresh);
  files.set(selection, JSON.stringify({ releaseId, wanted: ['cluster'] }));
  files.delete(request);
  await check();
  if (['stale', 'damaged-v2', 'installed'].includes(mode)) {
    assert.deepEqual(events, []);
    assert.equal(context.checkingComponentRefresh, false);
    return;
  }
  files.set(selection, JSON.stringify({ releaseId, wanted: ['cluster'], verifiedComponents: { cluster: 'v1' } }));
  updating = true;
  await check();
  updating = false;
  busy = true;
  await check();
  assert.deepEqual(events, []);
  busy = false;
  await check();
  row.active = true;
  await check();
  assert.deepEqual(events, ['pause', ['restart', false], 'resume']);
  assert.equal(files.has(request), false);
  assert.equal(context.checkingComponentRefresh, false);
});
for (const reload of [true, false]) test(`restart stops before starting, coalesces clicks, and reload=${reload}`, async () => {
  let release;
  const events = [];
  const monitor = new EventEmitter();
  const down = new Promise(r => { release = r; });
  const context = vm.createContext({ runtimeRestartPromise: undefined, runtimeStopping: false,
    agentHostRestartTimer: undefined, agentHostStableTimer: undefined,
    runtimeProcess: monitor, runtimeOwnershipHandoffTimeoutMs: 1000, setTimeout, sidecarShutdownEnv: () => ({}), activeWindow: () => ({ isDestroyed: () => false, webContents: { reload() { events.push('reload'); } } }),
    agentHostProcess: { stdin: { end() { events.push('agent-stop'); } } }, clearTimeout,
    appendStartupLog() {}, serializeError: String,
    runSidecar: async () => { assert.equal(context.runtimeStopping, true); events.push('down'); await down; },
    detachRuntimeMonitor() { events.push('detach'); },
    startRuntime() { assert.equal(context.runtimeStopping, false); events.push('start'); },
    waitForRuntimeReady: async () => { events.push('ready'); return { config: { frontendPort: 8092 } }; },
    startAgentHost(frontendPort) { assert.equal(frontendPort, 8092); events.push('agent-start'); },
  });
  vm.runInContext(fn('restartRuntimeAfterFolderAccessChange', 'function logStartupContext'), context);
  const first = context.restartRuntimeAfterFolderAccessChange(reload ? undefined : { reload: false });
  assert.equal(first, context.restartRuntimeAfterFolderAccessChange());
  assert.deepEqual(events, ['agent-stop', 'down']);
  release();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(events, ['agent-stop', 'down']);
  monitor.emit('close');
  await first;
  assert.deepEqual(events, ['agent-stop', 'down', 'detach', 'start', 'ready', ...(reload ? ['reload'] : []), 'agent-start']);
  assert.equal(context.runtimeRestartPromise, undefined);
});
test('detached old monitor cannot publish a late close into the next generation', () => {
  const proc = new EventEmitter();
  let staleClose = false;
  proc.on('close', () => { staleClose = true; });
  proc.kill = () => {}; proc.unref = () => {};
  const context = vm.createContext({ runtimeProcess: proc, isWindows: false, appendStartupLog() {}, serializeError: String });
  vm.runInContext(fn('detachRuntimeMonitor', 'function spawnDetachedShutdownHelper'), context);
  context.detachRuntimeMonitor();
  proc.emit('close', 0, null);
  assert.equal(staleClose, false);
  assert.equal(context.runtimeProcess, null);
});
