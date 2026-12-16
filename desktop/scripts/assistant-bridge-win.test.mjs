import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const windows = process.platform === 'win32';
// Execute the very same static Windows-side wrapper used by the WSL helper.
const wrapper = readFileSync(path.join(repo, 'local/scripts/assistant-bridge-wsl.sh'), 'utf8')
  .match(/-Command '([\s\S]*?)'\); then/)[1];

function fixture(t, binary) {
  const parent = mkdtempSync(path.join(os.tmpdir(), 'lazymind-win-'));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  const root = path.join(parent, "O'Brien & $cash `cache` [资料]");
  mkdirSync(root);
  const script = path.join(root, 'assistant-bridge-win.ps1');
  const source = path.join(root, 'lazymind.exe');
  copyFileSync(path.join(repo, 'local/scripts/assistant-bridge-win.ps1'), script);
  if (binary) copyFileSync(binary, source);
  const env = { ...process.env, LOCALAPPDATA: path.join(root, 'app-data'), USERPROFILE: root,
    LAZYMIND_HOME: '/invalid/wsl/home', LAZYMIND_LOCAL_BUILD_ROOT: '/invalid/wsl/build',
    LAZYMIND_WSL_BRIDGE_SCRIPT: script, LAZYMIND_WSL_BRIDGE_SOURCE: source,
    LAZYMIND_WSL_BRIDGE_ORIGIN: 'http://localhost:8090', LAZYMIND_WSL_BRIDGE_DEPLOYMENT: 'compose',
    LAZYMIND_WSL_BRIDGE_DEPLOYMENT_ID: `compose-${'a'.repeat(64)}`, LAZYMIND_WSL_BRIDGE_OWNER_ID: `compose-${'b'.repeat(64)}`,
    BRIDGE_PROBE_LOG: path.join(root, 'calls.jsonl'), BRIDGE_PROBE_MODE: 'success' };
  const digest = binary ? createHash('sha256').update(readFileSync(binary)).digest('hex') : '';
  const installed = path.join(env.LOCALAPPDATA, 'LazyMind/assistant-bridge', digest, 'lazymind.exe');
  const run = (action) => spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-Command', wrapper],
    { env: { ...env, LAZYMIND_WSL_BRIDGE_ACTION: action }, encoding: 'utf8', timeout: 30000 });
  const calls = () => readFileSync(env.BRIDGE_PROBE_LOG, 'utf8').trim().split('\n').map(JSON.parse);
  return { env, script, source, installed, run, calls };
}

function success(result, action) {
  assert.equal(result.status, 0, result.stderr || String(result.error));
  assert.equal(result.stdout.trim().split(/\r?\n/).at(-1), `LAZYMIND_ASSISTANT_BRIDGE_OK:${action}`);
}

test('Windows PowerShell preserves literal paths and normalizes native failures', { skip: !windows }, async t => {
  const build = mkdtempSync(path.join(os.tmpdir(), 'lazymind-probe-'));
  t.after(() => rmSync(build, { recursive: true, force: true }));
  const binary = path.join(build, 'probe.exe');
  const compiled = spawnSync('go', ['build', '-o', binary, path.join(repo, 'desktop/scripts/fixtures/assistant-bridge-probe.go')],
    { cwd: build, encoding: 'utf8', timeout: 120000 });
  assert.equal(compiled.status, 0, compiled.stderr || String(compiled.error));

  await t.test('start stages native executable, verifies health, replaces and stops it', t => {
    const f = fixture(t, binary);
    success(f.run('start'), 'start');
    assert.ok(existsSync(f.installed));
    const clientArguments = ['--client-id', f.env.LAZYMIND_WSL_BRIDGE_OWNER_ID, '--server-url', 'http://localhost:8090'];
    assert.deepEqual(f.calls().map(call => [call.executable, call.args]), [
      [f.installed, ['assistant', 'start', ...clientArguments]],
      [f.installed, ['assistant', 'status', ...clientArguments]],
    ]);
    assert.ok(f.calls().every(call => call.home === '' && call.buildRoot === '' && call.profile === 'compose-bridge'));
    success(f.run('start'), 'start');
    rmSync(f.source);
    f.env.LAZYMIND_WSL_BRIDGE_ORIGIN = '';
    success(f.run('stop'), 'stop');
    assert.equal(f.calls().at(-1).executable, f.installed);
    assert.deepEqual(f.calls().at(-1).args, ['assistant', 'stop', '--client-id', f.env.LAZYMIND_WSL_BRIDGE_OWNER_ID]);
  });
  await t.test('each sidecar is staged independently and repaired releases get a fresh launcher', t => {
    const f = fixture(t, binary);
    success(f.run('start'), 'start');
    const standalone = f.calls().at(-1).executable;
    const sidecars = path.join(path.dirname(f.source), 'workflow-connectors');
    const codex = path.join(sidecars, 'codex');
    const workbuddy = path.join(sidecars, 'workbuddy');
    const dsh = path.join(sidecars, 'dsh');
    mkdirSync(codex, { recursive: true });
    mkdirSync(workbuddy);
    mkdirSync(dsh);
    success(f.run('start'), 'start');
    const invalid = f.calls().at(-1).executable;
    assert.notEqual(invalid, standalone);
    assert.ok(existsSync(path.join(path.dirname(invalid), 'workflow-connectors')));
    writeFileSync(path.join(dsh, 'connector.json'), 'dsh-manifest');
    writeFileSync(path.join(dsh, 'dsh-workflow.tgz'), 'dsh-package-v1');
    writeFileSync(path.join(codex, 'connector.json'), 'codex-manifest');
    writeFileSync(path.join(codex, 'main.mjs'), 'codex-module');
    writeFileSync(path.join(workbuddy, 'main.mjs'), 'workbuddy-module');

    const partial = f.run('start');
    success(partial, 'start');
    assert.match(partial.stderr, /workbuddy.*connector\.json/i);
    const partialExecutable = f.calls().at(-1).executable;
    const partialSidecars = path.join(path.dirname(partialExecutable), 'workflow-connectors');
    assert.equal(readFileSync(path.join(partialSidecars, 'codex', 'main.mjs'), 'utf8'), 'codex-module');
    assert.ok(!existsSync(path.join(partialSidecars, 'workbuddy')));
    assert.equal(readFileSync(path.join(partialSidecars, 'dsh', 'dsh-workflow.tgz'), 'utf8'), 'dsh-package-v1');

    writeFileSync(path.join(workbuddy, 'connector.json'), 'workbuddy-manifest');
    success(f.run('start'), 'start');
    const fullExecutable = f.calls().at(-1).executable;
    assert.notEqual(fullExecutable, partialExecutable);
    assert.match(path.basename(path.dirname(fullExecutable)), /^[a-f0-9]{64}$/, 'staging key stays fixed with all sidecars');
    const fullSidecars = path.join(path.dirname(fullExecutable), 'workflow-connectors');
    assert.equal(readFileSync(path.join(fullSidecars, 'workbuddy', 'main.mjs'), 'utf8'), 'workbuddy-module');
    success(f.run('start'), 'start');
    assert.equal(f.calls().at(-1).executable, fullExecutable);

    writeFileSync(path.join(dsh, 'dsh-workflow.tgz'), 'dsh-package-v2');
    success(f.run('start'), 'start');
    const upgradedExecutable = f.calls().at(-1).executable;
    assert.notEqual(upgradedExecutable, fullExecutable);
    const upgradedSidecars = path.join(path.dirname(upgradedExecutable), 'workflow-connectors');
    assert.equal(readFileSync(path.join(upgradedSidecars, 'dsh', 'dsh-workflow.tgz'), 'utf8'), 'dsh-package-v2');
    assert.equal(readFileSync(path.join(upgradedSidecars, 'codex', 'main.mjs'), 'utf8'), 'codex-module');
    assert.equal(readFileSync(path.join(fullSidecars, 'dsh', 'dsh-workflow.tgz'), 'utf8'), 'dsh-package-v1');

    writeFileSync(path.join(workbuddy, 'main.mjs'), 'modified workbuddy module');
    success(f.run('start'), 'start');
    assert.notEqual(f.calls().at(-1).executable, upgradedExecutable);
  });
  await t.test('stop without a launcher reports an unverified shutdown', t => {
    const result = fixture(t).run('stop');
    assert.notEqual(result.status, 0);
    assert.match(result.stderr, /unable to verify shutdown/i);
    assert.doesNotMatch(result.stdout, /LAZYMIND_ASSISTANT_BRIDGE_OK:stop/);
  });
  await t.test('Local start, status, connect and stop use the runtime frontend origin', t => {
    const f = fixture(t, binary);
    f.env.LAZYMIND_WSL_BRIDGE_DEPLOYMENT = 'local';
    f.env.LAZYMIND_WSL_BRIDGE_ORIGIN = 'http://localhost:8097';
    f.env.LAZYMIND_WSL_BRIDGE_DEPLOYMENT_ID = `local-${'a'.repeat(64)}`;
    f.env.LAZYMIND_WSL_BRIDGE_OWNER_ID = `local-${'b'.repeat(64)}`;
    const clientArguments = ['--client-id', f.env.LAZYMIND_WSL_BRIDGE_OWNER_ID, '--server-url', 'http://localhost:8097'];
    success(f.run('start'), 'start');
    const status = f.run('status');
    assert.equal(status.status, 0, status.stderr);
    assert.match(status.stdout, /LAZYMIND_ASSISTANT_BRIDGE_OK:status/);
    const connect = f.run('connect');
    assert.equal(connect.status, 0, connect.stderr);
    assert.match(connect.stdout, /LAZYMIND_ASSISTANT_BRIDGE_OK:connect/);
    const stopped = f.run('stop');
    success(stopped, 'stop');
    assert.equal(stopped.stdout.trim().split(/\r?\n/)[0], 'native command completed');
    assert.deepEqual(f.calls().map(call => call.args), [
      ['assistant', 'start', ...clientArguments],
      ['assistant', 'status', ...clientArguments],
      ['assistant', 'status', ...clientArguments],
      ['assistant', 'status', ...clientArguments],
      ['internal', 'agent', 'codex', 'connect'],
      ['assistant', 'stop', ...clientArguments],
    ]);
    assert.ok(f.calls().every(call => call.profile === 'local-bridge' && call.origin === 'http://localhost:8097'));
  });
  for (const mode of ['missing-script', 'missing-source', 'fail-start', 'fail-status', 'invalid-json', 'not-running', 'wrong-platform', 'string-running']) {
    await t.test(`start fails truthfully for ${mode}`, t => {
      const f = fixture(t, binary);
      f.env.BRIDGE_PROBE_MODE = mode;
      if (mode === 'missing-script') rmSync(f.script);
      if (mode === 'missing-source') rmSync(f.source);
      const result = f.run('start');
      assert.equal(result.status, 1, result.stderr || String(result.error));
      assert.ok(!result.stdout.includes('LAZYMIND_ASSISTANT_BRIDGE_OK'));
    });
  }
  await t.test('stop normalizes the full native failure code', t => {
    const f = fixture(t, binary);
    f.env.BRIDGE_PROBE_MODE = 'fail-stop';
    const result = f.run('stop');
    assert.equal(result.status, 1, result.stderr);
    assert.ok(!result.stdout.includes('LAZYMIND_ASSISTANT_BRIDGE_OK'));
  });
});

test('real Windows Bridge starts, reports native staged identity and stops', {
  skip: !windows || !process.env.LAZYMIND_TEST_BRIDGE_EXE,
}, async t => {
  // Refuse to interfere with an existing local Bridge; CI owns this port.
  const listener = net.createServer();
  await new Promise((resolve, reject) => listener.once('error', reject).listen(19091, '127.0.0.1', resolve));
  await new Promise(resolve => listener.close(resolve));
  const f = fixture(t, process.env.LAZYMIND_TEST_BRIDGE_EXE);
  try {
    const started = f.run('start');
    const bridgeLog = path.join(f.env.USERPROFILE, '.lazymind', 'compose-bridge', f.env.LAZYMIND_WSL_BRIDGE_DEPLOYMENT_ID, 'logs', 'assistant-bridge.log');
    if (started.status !== 0 && existsSync(bridgeLog)) {
      const recentLog = readFileSync(bridgeLog, 'utf8').slice(-4096).trim();
      if (recentLog) started.stderr = `${started.stderr || ''}\nBridge log tail:\n${recentLog}`;
    }
    success(started, 'start');
    const env = { ...f.env, LAZYMIND_RUNTIME_PROFILE: 'compose-bridge', LAZYMIND_ASSISTANT_DEPLOYMENT_ID: f.env.LAZYMIND_WSL_BRIDGE_DEPLOYMENT_ID };
    delete env.LAZYMIND_HOME;
    const statusArgs = ['assistant', 'status', '--client-id', f.env.LAZYMIND_WSL_BRIDGE_OWNER_ID,
      '--server-url', 'http://localhost:8090'];
    const result = spawnSync(f.installed, statusArgs, { env, encoding: 'utf8', timeout: 10000 });
    assert.equal(result.status, 0, result.stderr);
    const health = JSON.parse(result.stdout);
    assert.equal(health.running, true);
    assert.equal(health.platform, 'windows');
    assert.equal(health.scope, 'compose');
    assert.ok(health.executable.toLowerCase().includes('bridge\\bin\\'), 'daemon uses immutable staging outside the launcher');
    success(f.run('stop'), 'stop');
    const stopped = spawnSync(f.installed, statusArgs, { env, encoding: 'utf8', timeout: 10000 });
    assert.notEqual(stopped.status, 0, 'Bridge listener must be closed after stop');
  } finally {
    f.run('stop');
  }
});
