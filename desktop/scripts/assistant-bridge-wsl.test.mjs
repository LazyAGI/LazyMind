import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdtempSync, mkdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const launcher = path.join(repo, 'local/scripts/assistant-bridge-wsl.sh');
const posix = process.platform !== 'win32';

function fixture(t) {
  const parent = mkdtempSync(path.join(os.tmpdir(), 'lazymind-wsl-'));
  t.after(() => rmSync(parent, { recursive: true, force: true }));
  const root = path.join(parent, "O'Brien & $cash `cache` [资料]");
  const bin = path.join(root, 'probe-bin');
  mkdirSync(bin, { recursive: true });
  mkdirSync(path.join(root, 'local/scripts'), { recursive: true });
  mkdirSync(path.join(root, 'local/build/bin'), { recursive: true });
  copyFileSync(launcher, path.join(root, 'local/scripts/assistant-bridge-wsl.sh'));
  copyFileSync(path.join(repo, 'local/scripts/assistant-bridge-compose.sh'), path.join(root, 'local/scripts/assistant-bridge-compose.sh'));
  writeFileSync(path.join(root, 'local/scripts/assistant-bridge-win.ps1'), 'fixture');
  writeFileSync(path.join(root, 'local/build/bin/lazymind.exe'), 'fixture');
  writeFileSync(path.join(root, 'local/build/bin/lazymind'), 'stale Linux binary');
  const writeProbe = (name, body) => writeFileSync(path.join(bin, name), `#!${process.execPath}\n${body}`, { mode: 0o755 });
  writeProbe('docker', `
const fs = require('node:fs');
const args = process.argv.slice(2);
const at = args.indexOf('-p');
const project = at >= 0 ? args[at + 1] : (process.env.COMPOSE_PROJECT_NAME || 'fixture');
if (args.includes('config')) console.log('COMPOSE_PROJECT_NAME=' + project);
else if (args.includes('show')) console.log(process.env.FAKE_DOCKER_CONTEXT || 'desktop');
else if (args.includes('inspect')) console.log('unix:///var/run/docker.sock');
else if (args.includes('port')) {
  if (process.env.FAKE_DOCKER_OFFLINE) process.exit(1);
  console.log('0.0.0.0:' + (process.env.LAZYMIND_FRONTEND_PORT || '8090'));
} else if (args.includes('exec')) {
  if (process.env.FAKE_DOCKER_OFFLINE) process.exit(1);
  fs.writeFileSync(process.env.DEPLOYMENT_MARKER, args.at(-1));
} else if (args[0] === 'run' && process.env.DOCKER_ARGS_LOG) {
  fs.writeFileSync(process.env.DOCKER_ARGS_LOG, JSON.stringify(args));
} else process.exit(1);
`);
  writeProbe('curl', `
const fs = require('node:fs');
process.stdout.write(process.env.FAKE_MARKER || fs.readFileSync(process.env.DEPLOYMENT_MARKER, 'utf8'));
`);
  writeProbe('wslpath', `
const fs = require('node:fs');
const input = process.argv.at(-1);
if(process.env.CASE_MODE === 'conversion-failure') process.exit(7);
if(process.env.CASE_MODE === 'empty-conversion') process.exit(0);
fs.appendFileSync(process.env.PATH_LOG, JSON.stringify(process.argv.slice(2))+'\\n');
console.log(process.env.WINDOWS_ROOT + input.slice(input.lastIndexOf('/local/')).replaceAll('/', String.fromCharCode(92)));
`);
  writeProbe('powershell.exe', `
const fs = require('node:fs');
fs.writeFileSync(process.env.PROBE_LOG, JSON.stringify({args:process.argv.slice(2),script:process.env.LAZYMIND_WSL_BRIDGE_SCRIPT,source:process.env.LAZYMIND_WSL_BRIDGE_SOURCE,action:process.env.LAZYMIND_WSL_BRIDGE_ACTION,wslenv:process.env.WSLENV,deployment:process.env.LAZYMIND_ASSISTANT_DEPLOYMENT,origin:process.env.LAZYMIND_ASSISTANT_ORIGIN,id:process.env.LAZYMIND_ASSISTANT_DEPLOYMENT_ID,owner:process.env.LAZYMIND_ASSISTANT_OWNER_ID}));
if(process.env.CASE_MODE === 'native-failure') process.exit(1);
// Simulate a Windows failure whose low eight bits are zero. No success receipt.
if(process.env.CASE_MODE === 'truncated-failure') {console.error('Windows launcher failed');process.exit(0);}
if(process.env.CASE_MODE === 'wrong-receipt') {console.log('LAZYMIND_ASSISTANT_BRIDGE_OK:other');process.exit(0);}
const action = process.env.LAZYMIND_WSL_BRIDGE_ACTION;
if(action === 'stop' && process.env.CASE_MODE !== 'missing-stop-result') {
  console.log(JSON.stringify({ok:true,released:true,running:true,remaining_clients:1}));
}
if(action === 'stop' && process.env.CASE_MODE === 'missing-stop-result') console.log('');
if(action === 'status' || action === 'connect') process.stdout.write('{"fixture":true}\\r\\n');
process.stdout.write('LAZYMIND_ASSISTANT_BRIDGE_OK:'+action+'\\r\\n');
`);
  const log = path.join(root, 'probe.json');
  const env = { ...process.env, OS: '', PATH: `${bin}:${process.env.PATH}`, PROBE_LOG: log,
    DOCKER_HOST: '', DOCKER_CONTEXT: '', DEPLOYMENT_MARKER: path.join(root, 'deployment.json'),
    PATH_LOG: path.join(root, 'paths.jsonl'), WSLENV: 'EXISTING/p',
    WINDOWS_ROOT: "\\\\wsl.localhost\\Ubuntu\\home\\O'Brien & $cash `cache` [资料]", CASE_MODE: 'success' };
  return { root: realpathSync(root), log, env, writeProbe };
}

function runMake(f, action, shell = '/bin/sh', ...options) {
  return spawnSync('make', ['--no-print-directory', '-f', path.join(repo, 'Makefile'),
    '-o', 'lazymind-cli-build', `SHELL=${shell}`, 'HOST_IS_WSL=1', ...options, `assistant-bridge-${action}`],
  { cwd: f.root, env: f.env, encoding: 'utf8', timeout: 30000 });
}

function runNativeMake(f, deployment, target, ...options) {
  const make = process.platform === 'darwin' ? '/usr/bin/make' : 'make';
  return spawnSync(make, ['--no-print-directory', '-f', path.join(repo, 'Makefile'),
    'SHELL=/bin/sh', 'HOST_IS_WSL=0', `LAZYMIND_ASSISTANT_DEPLOYMENT=${deployment}`, ...options,
    target], { cwd: f.root, env: f.env, encoding: 'utf8', timeout: 30000 });
}

test('native Make exports the Local Runtime Assistant Bridge launcher path intact', { skip: !posix }, t => {
  const f = fixture(t);
  const manager = path.join(f.root, 'local/build/bin/local-runtime-manager');
  writeFileSync(manager, `#!${process.execPath}\nconsole.log(JSON.stringify({
    args: process.argv.slice(2), manager: process.env.LOCAL_RUNTIME_MANAGER_BIN,
    buildRoot: process.env.LAZYMIND_LOCAL_BUILD_ROOT, wsl: process.env.LAZYMIND_ASSISTANT_WSL,
  }));\n`, { mode: 0o755 });
  const result = runNativeMake(f, 'local', 'assistant-bridge-status');
  assert.equal(result.status, 0, result.stderr || String(result.error));
  assert.deepEqual(JSON.parse(result.stdout), {
    args: ['assistant-bridge', 'status'], manager, buildRoot: path.join(f.root, 'local/build'), wsl: '0',
  });
});

test('native Make builds Connectors and starts Compose using literal checkout paths', { skip: !posix }, t => {
  const f = fixture(t);
  const buildRoot = path.join(f.root, 'local/build');
  const cli = path.join(buildRoot, 'bin/lazymind');
  mkdirSync(path.join(f.root, 'local/lazymind-cli'));
  f.env.STAGE_LOG = path.join(f.root, 'stage-path');
  f.writeProbe('node', 'process.exit(0)');
  f.writeProbe('pnpm-probe', `
if (process.argv.includes('stage-connectors')) require('node:fs').writeFileSync(process.env.STAGE_LOG, process.argv.at(-1));
`);
  f.writeProbe('go-probe', `
const fs = require('node:fs');
const output = process.argv[process.argv.indexOf('-o') + 1];
fs.writeFileSync(output, '#!${process.execPath}\\nrequire("node:fs").writeFileSync(process.env.PROBE_LOG, JSON.stringify({args: process.argv.slice(2), cli: process.env.LAZYMIND_CLI_BIN, buildRoot: process.env.LAZYMIND_LOCAL_BUILD_ROOT, origin: process.env.LAZYMIND_ASSISTANT_ORIGIN, owner: process.env.LAZYMIND_ASSISTANT_OWNER_ID}));\\n');
fs.chmodSync(output, 0o755);
`);
  const result = runNativeMake(f, 'compose', 'assistant-bridge-start', 'PNPM=pnpm-probe', 'GO=go-probe');
  assert.equal(result.status, 0, result.stderr || String(result.error));
  assert.equal(readFileSync(f.env.STAGE_LOG, 'utf8'), path.join(buildRoot, 'bin'));
  const called = JSON.parse(readFileSync(f.log, 'utf8'));
  assert.equal(called.cli, cli);
  assert.equal(called.buildRoot, buildRoot);
  assert.deepEqual(called.args, ['assistant', 'start']);
  assert.equal(called.origin, 'http://localhost:8090');
  assert.match(called.owner, /^compose-[a-f0-9]{64}$/);

  f.env.DOCKER_ARGS_LOG = path.join(f.root, 'docker-args.json');
  f.writeProbe('node', 'process.exit(1)');
  const fallback = runNativeMake(f, 'compose', 'workflow-connectors-build', 'PNPM=pnpm-probe');
  assert.equal(fallback.status, 0, fallback.stderr || String(fallback.error));
  const args = JSON.parse(readFileSync(f.env.DOCKER_ARGS_LOG, 'utf8'));
  assert.equal(args[args.indexOf('-v') + 1], `${f.root}:/src`);
});

for (const shell of ['/bin/sh', '/bin/bash']) {
  for (const kind of ['UNC', 'drive']) {
    for (const action of ['start', 'stop']) {
      test(`${shell} actual Make recipe preserves ${kind} paths for ${action}`, { skip: !posix }, t => {
        const f = fixture(t);
        if(kind === 'drive') f.env.WINDOWS_ROOT = "C:\\Users\\O'Brien & $cash `cache` [资料]";
        const result = runMake(f, action, shell);
        assert.equal(result.status, 0, result.stderr);
        const called = JSON.parse(readFileSync(f.log, 'utf8'));
        assert.equal(called.script, f.env.WINDOWS_ROOT + '\\local\\scripts\\assistant-bridge-win.ps1');
        assert.equal(called.source, f.env.WINDOWS_ROOT + '\\local\\build\\bin\\lazymind.exe');
        assert.equal(called.action, action);
        assert.equal(called.wslenv, 'EXISTING/p:LAZYMIND_WSL_BRIDGE_SCRIPT/w:LAZYMIND_WSL_BRIDGE_SOURCE/w:LAZYMIND_WSL_BRIDGE_ACTION/w:LAZYMIND_ASSISTANT_ORIGIN/w:LAZYMIND_ASSISTANT_DEPLOYMENT/w:LAZYMIND_ASSISTANT_DEPLOYMENT_ID/w:LAZYMIND_ASSISTANT_OWNER_ID/w');
        assert.equal(called.deployment, 'compose');
        assert.match(called.id, /^compose-[a-f0-9]{64}$/);
        assert.match(called.owner, /^compose-[a-f0-9]{64}$/);
        assert.ok(called.args.includes('-Command'));
        assert.ok(!called.args.includes('-File'));
        assert.ok(!called.args.at(-1).includes(f.env.WINDOWS_ROOT), 'paths must not become PowerShell source');
        const paths = readFileSync(f.env.PATH_LOG,'utf8').trim().split('\n').map(JSON.parse);
        assert.deepEqual(paths, [['-w', path.join(f.root,'local/scripts/assistant-bridge-win.ps1')], ['-w',path.join(f.root,'local/build/bin/lazymind.exe')]]);
        assert.equal(existsSync(path.join(f.root,'local/build/bin/lazymind')), action !== 'start');
        assert.equal(result.stdout.includes('已启动'), action === 'start');
        if (action === 'stop') {
          assert.deepEqual(JSON.parse(result.stdout), { ok: true, released: true, running: true, remaining_clients: 1 });
        }
      });
    }
  }
}

test('Local startup retains its deployment identity across WSL', { skip: !posix }, t => {
  const f = fixture(t);
  f.env.LAZYMIND_ASSISTANT_DEPLOYMENT = 'local';
  f.env.LAZYMIND_ASSISTANT_ORIGIN = 'http://localhost:8097';
  f.env.LAZYMIND_ASSISTANT_DEPLOYMENT_ID = `local-${'a'.repeat(64)}`;
  f.env.LAZYMIND_ASSISTANT_OWNER_ID = `local-${'b'.repeat(64)}`;
  const result = spawnSync('sh', ['local/scripts/assistant-bridge-wsl.sh', 'start'],
    { cwd: f.root, env: f.env, encoding: 'utf8', timeout: 10000 });
  assert.equal(result.status, 0, result.stderr);
  const called = JSON.parse(readFileSync(f.log, 'utf8'));
  assert.equal(called.deployment, 'local');
  assert.equal(called.origin, 'http://localhost:8097');
  assert.equal(called.id, f.env.LAZYMIND_ASSISTANT_DEPLOYMENT_ID);
});

test('Compose status resolves the requested project without a running Docker daemon', { skip: !posix }, t => {
  const f = fixture(t);
  f.env.FAKE_DOCKER_OFFLINE = '1';
  const result = runMake(f, 'status');
  assert.equal(result.status, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stdout), { fixture: true });
  const called = JSON.parse(readFileSync(f.log, 'utf8'));
  assert.equal(called.action, 'status');
  assert.equal(called.origin, '');
  assert.equal(called.deployment, 'compose');
});

test('Codex install uses the Windows launcher and the same Compose frontend port', { skip: !posix }, t => {
  const f = fixture(t);
  const result = spawnSync('make', ['--no-print-directory', '-f', path.join(repo, 'Makefile'),
    '-o', 'lazymind-cli-build', 'HOST_IS_WSL=1', 'LAZYMIND_FRONTEND_PORT=18097', 'codex-workflow-install'],
  { cwd: f.root, env: f.env, encoding: 'utf8', timeout: 10000 });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /"fixture":true/);
  const called = JSON.parse(readFileSync(f.log, 'utf8'));
  assert.equal(called.action, 'connect');
  assert.equal(called.origin, 'http://localhost:18097');
  assert.equal(called.deployment, 'compose');
});

test('Compose identity follows project and context, while its owner follows checkout', { skip: !posix }, t => {
  const f = fixture(t);
  const call = (action, project) => {
    const result = runMake(f, action, '/bin/sh', `COMPOSE_PROJECT=${project}`);
    assert.equal(result.status, 0, result.stderr);
    return JSON.parse(readFileSync(f.log, 'utf8'));
  };
  const first = call('start', 'ordinary');
  f.env.LAZYMIND_FRONTEND_PORT = '28090';
  const moved = call('start', 'ordinary');
  const otherProject = call('start', '123');
  assert.equal(first.id, moved.id);
  assert.notEqual(moved.origin, first.origin);
  assert.notEqual(otherProject.id, moved.id);
  assert.equal(otherProject.owner, first.owner);
  f.env.FAKE_DOCKER_CONTEXT = 'other-context';
  assert.notEqual(call('status', 'ordinary').id, first.id);
  const otherCheckout = fixture(t);
  const reply = runMake(otherCheckout, 'status', '/bin/sh', 'COMPOSE_PROJECT=ordinary');
  assert.equal(reply.status, 0, reply.stderr);
  const otherOwner = JSON.parse(readFileSync(otherCheckout.log, 'utf8'));
  assert.equal(otherOwner.id, first.id);
  assert.notEqual(otherOwner.owner, first.owner);
});

test('Compose refuses to start when the published port belongs to another deployment', { skip: !posix }, t => {
  const f = fixture(t);
  f.env.FAKE_MARKER = JSON.stringify({ deployment_id: 'another-project' });
  const result = runMake(f, 'start');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /does not serve the selected deployment identity/);
  assert.equal(existsSync(f.log), false);
});

test('Compose publishes its browser identity without invoking a native launcher', { skip: !posix }, t => {
  const f = fixture(t);
  const result = spawnSync('sh', ['local/scripts/assistant-bridge-compose.sh', 'publish', '-p', 'testing'], {
    cwd: f.root, env: f.env, encoding: 'utf8', timeout: 10000,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(JSON.parse(readFileSync(f.env.DEPLOYMENT_MARKER, 'utf8')).deployment_id, /^compose-[a-f0-9]{64}$/);
  assert.equal(existsSync(f.log), false);
});


test('stop rejects a Windows receipt without a stop result', { skip: !posix }, t => {
  const f = fixture(t);
  f.env.CASE_MODE = 'missing-stop-result';
  const result = runMake(f, 'stop');
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /did not acknowledge completion/);
  assert.equal(result.stdout, '');
});

for (const mode of ['native-failure', 'truncated-failure', 'wrong-receipt', 'conversion-failure', 'empty-conversion']) {
  for (const action of ['start','stop']) {
    test(`${action} propagates ${mode} without a success banner`, {skip:!posix}, t => {
      const f=fixture(t);f.env.CASE_MODE=mode;
      const result = runMake(f, action);
      assert.notEqual(result.status,0);
      assert.ok(!result.stdout.includes('已启动'));
      assert.ok(existsSync(path.join(f.root,'local/build/bin/lazymind')), 'failed start must not remove the old executable');
      if(mode.includes('conversion'))assert.ok(!existsSync(f.log),'invalid conversion must fail before invoking PowerShell');
    });
  }
}
