import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { once } from 'node:events';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const source = readFileSync(new URL('../electron/src/main.js', import.meta.url), 'utf8');
const start = source.indexOf('function runAgentConnector(');
const end = source.indexOf('\nasync function runExecutorConnector(', start);
// Execute the production timeout declarations with the extracted function so
// the harness cannot hide a changed budget behind its own stale constants.
const timeoutDeclarations = [
  'agentConnectorActionTimeoutMs',
  'agentConnectorStatusTimeoutMs',
  'agentConnectorDisconnectTimeoutMs',
  'agentConnectorInstallTimeoutMs',
  'agentConnectorWorkBuddyInstallTimeoutMs',
  'agentConnectorCodexInstallTimeoutMs',
].map((name) => {
  const declaration = source.match(new RegExp(`^const ${name} = .+;$`, 'm'));
  assert.ok(declaration, `missing Desktop timeout declaration: ${name}`);
  return declaration[0];
}).join('\n');

test('desktop uses production budgets for installation, status and disconnection', async () => {
  const commands = [];
  let serviceStarts = 0;
  const run = vm.runInNewContext(`${timeoutDeclarations}\n${source.slice(start, end)}\nrunAgentConnector`, {
    agentLogins: new Map(),
    agentRecovery: { start() {} },
    startAgentHost: () => { serviceStarts++; },
    URL, process: { env: { LAZYMIND_ASSISTANT_BRIDGE_URL: 'file:///stale-invalid' } },
    runConnectorJSON: async (args, timeout, _input, options) => {
      commands.push([Array.from(args), timeout, options.hardTimeout]);
      return { state: 'enabled' };
    },
  });
  // Settings status succeeds before the local HTTP service has started.
  assert.equal((await run('all', 'status')).state, 'enabled');
  assert.equal(serviceStarts, 0);
  assert.equal((await run('deepseek-harness', 'connect')).state, 'enabled');
  await run('workbuddy', 'connect');
  await run('codex', 'connect');
  await run('deepseek-harness', 'status');
  await run('deepseek-harness', 'disconnect');
  await run('cursor', 'connect');
  await run('cursor', 'disconnect');
  assert.equal(serviceStarts, 3);
  assert.deepEqual(commands, [
    [['internal', 'agent', 'all', 'status'], 30000, true],
    [['internal', 'agent', 'deepseek-harness', 'connect'], 660000, false],
    [['internal', 'agent', 'workbuddy', 'connect'], 120000, false],
    [['internal', 'agent', 'codex', 'connect'], 120000, false],
    [['internal', 'agent', 'deepseek-harness', 'status'], 30000, true],
    [['internal', 'agent', 'deepseek-harness', 'disconnect'], 60000, false],
    [['internal', 'agent', 'cursor', 'connect'], 15000, false],
    [['internal', 'agent', 'cursor', 'disconnect'], 15000, false],
  ]);
});

test('desktop cancels recovery before disconnecting Codex', async () => {
  const operations = [];
  let finishStop;
  const run = vm.runInNewContext(`${timeoutDeclarations}\n${source.slice(start, end)}\nrunAgentConnector`, {
    agentLogins: new Map(),
    startAgentHost: () => operations.push('ensure owned service'),
    URL, process: { env: {} },
    agentRecovery: {
      start: () => operations.push('listen'),
      stop: () => new Promise(resolve => { operations.push('stop'); finishStop = resolve; }),
    },
    runConnectorJSON: async args => { operations.push(Array.from(args).join(' ')); return { state: 'enabled' }; },
  });
  await run('codex', 'connect');
  assert.deepEqual(operations, ['ensure owned service', 'internal agent codex connect', 'listen']);
  operations.length = 0;
  const pending = run('codex', 'disconnect');
  assert.deepEqual(operations, ['stop']);
  finishStop(); await pending;
  assert.deepEqual(operations, ['stop', 'internal agent codex disconnect']);
});

test('status deadline settles the Electron request and kills the blocked connector', { timeout: 5000 }, async (t) => {
  const connectorStart = source.indexOf('function runConnectorJSON(');
  const connectorEnd = source.indexOf('\nconst agentRecovery', connectorStart);
  const controller = new AbortController();
  let child;
  const run = vm.runInNewContext(`${timeoutDeclarations}
    ${source.slice(start, end)}
    ${source.slice(connectorStart, connectorEnd)}
    runAgentConnector`, {
    agentLogins: new Map(),
    agentConnectorPath: process.execPath,
    isWindows: process.platform === 'win32',
    sidecarEnv: () => process.env,
    AbortSignal: { timeout(ms) {
      assert.equal(ms, 30_000);
      return controller.signal;
    } },
    execFile(file, args, options, callback) {
      assert.deepEqual(Array.from(args), ['internal', 'agent', 'all', 'status', '--refresh-installations']);
      child = execFile(file, ['-e', 'process.on("SIGTERM", () => {}); console.log("ready"); setInterval(() => {}, 1000)'], options, callback);
      return child;
    },
  });
  const result = run('all', 'status', true);
  t.after(() => child.kill('SIGKILL'));
  let childClosed = false;
  const closed = new Promise(resolve => child.once('close', (code, signal) => {
    childClosed = true;
    resolve({ code, signal });
  }));
  assert.match(String((await once(child.stdout, 'data'))[0]), /ready/);
  const deadline = AbortSignal.timeout(10);
  deadline.addEventListener('abort', () => controller.abort(deadline.reason), { once: true });
  assert.equal((await result).reason, 'agent_status_timeout');
  assert.equal(childClosed, false);
  const { code, signal } = await closed;
  assert.ok(code !== null || signal !== null, 'the connector must exit after the deadline');
});
