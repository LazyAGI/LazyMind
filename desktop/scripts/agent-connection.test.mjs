import assert from 'node:assert/strict';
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

for (const platform of ['darwin', 'win32']) {
  test(`desktop ${platform} uses production budgets for installation, status and disconnection`, async () => {
    const commands = [];
    let serviceStarts = 0;
    const run = vm.runInNewContext(`${timeoutDeclarations}\n${source.slice(start, end)}\nrunAgentConnector`, {
      agentLogins: new Map(),
      agentRecovery: { start() {} },
      startAgentHost: () => { serviceStarts++; },
      URL, process: { platform, env: { LAZYMIND_ASSISTANT_BRIDGE_URL: 'file:///stale-invalid' } },
      runConnectorJSON: async (args, timeout) => {
        commands.push([Array.from(args), timeout]);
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
      [['internal', 'agent', 'all', 'status'], 30000],
      [['internal', 'agent', 'deepseek-harness', 'connect'], 660000],
      [['internal', 'agent', 'workbuddy', 'connect'], 120000],
      [['internal', 'agent', 'codex', 'connect'], 120000],
      [['internal', 'agent', 'deepseek-harness', 'status'], 30000],
      [['internal', 'agent', 'deepseek-harness', 'disconnect'], 60000],
      [['internal', 'agent', 'cursor', 'connect'], 15000],
      [['internal', 'agent', 'cursor', 'disconnect'], 15000],
    ]);
  });
}

for (const platform of ['darwin', 'win32']) {
  test(`desktop ${platform} cancels recovery before disconnecting Codex`, async () => {
    const operations = [];
    let finishStop;
    const run = vm.runInNewContext(`${timeoutDeclarations}\n${source.slice(start, end)}\nrunAgentConnector`, {
      agentLogins: new Map(),
      startAgentHost: () => operations.push('ensure owned service'),
      URL, process: { platform, env: {} },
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
}
