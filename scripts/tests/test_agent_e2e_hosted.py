"""Verify hosted Agent installation and sandbox setup."""
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import call, patch

sys.path.insert(0, str(Path(__file__).parents[1]))
import agent_e2e_hosted as hosted


class HostedCliBuildTests(unittest.TestCase):
    timeout = ('internal/adapters/codex/adapter.go:12:2: github.com/pelletier/go-toml/v2@v2.4.3: '
               'Get "https://proxy.example.invalid/v2.zip?signature=private-fixture": '
               'dial tcp 192.0.2.1:443: connect: operation timed out')

    def test_download_timeout_recovers_before_publishing_cli(self):
        def build(command, **kwargs):
            self.assertEqual(kwargs['stderr'], subprocess.PIPE)
            if run.call_count == 1:
                raise subprocess.CalledProcessError(1, command, stderr=self.timeout)
            Path(command[3]).write_bytes(b'fixture')

        with (
            tempfile.TemporaryDirectory() as tmp,
            patch.object(hosted.e2e, 'connector_source_hash', return_value='digest'),
            patch.object(hosted.e2e, 'provenance', return_value={}),
            patch.object(subprocess, 'run', side_effect=build) as run,
            patch.object(hosted.time, 'sleep') as sleep,
            contextlib.redirect_stdout(io.StringIO()) as output,
            contextlib.redirect_stderr(io.StringIO()) as errors,
        ):
            hosted.e2e.build_cli(SimpleNamespace(output=tmp), retry_downloads=True)
            self.assertEqual(run.call_count, 2)
            sleep.assert_called_once_with(2)
            self.assertNotIn('private-fixture', output.getvalue() + errors.getvalue())
            folder = Path(tmp) / 'bin'
            self.assertEqual((folder / hosted.platform.executable_name('lazymind')).read_bytes(), b'fixture')
            self.assertEqual(json.loads((folder / 'provenance.json').read_text())['connector_source_hash'], 'digest')

    def test_download_retries_are_bounded_and_hosted_only(self):
        for enabled, message, delays in (
            (True, self.timeout, [call(2), call(4)]),
            (True, 'go: downloading example.org/module v1.0.0\nmain.go:1: undefined: value', []),
            (True, 'Get "https://proxy.example.invalid/v2.zip": 403 Forbidden', []),
            (False, self.timeout, []),
        ):
            failure = subprocess.CalledProcessError(1, ['go', 'build'], stderr=message)
            with (
                self.subTest(enabled=enabled, message=message),
                tempfile.TemporaryDirectory() as tmp,
                patch.object(hosted.e2e, 'connector_source_hash', return_value='digest'),
                patch.object(subprocess, 'run', side_effect=failure) as run,
                patch.object(hosted.time, 'sleep') as sleep,
                contextlib.redirect_stdout(io.StringIO()) as output,
                contextlib.redirect_stderr(io.StringIO()) as errors,
            ):
                with self.assertRaises(subprocess.CalledProcessError):
                    hosted.e2e.build_cli(SimpleNamespace(output=tmp), retry_downloads=enabled)
                self.assertEqual(run.call_count, len(delays) + 1)
                self.assertEqual(sleep.call_args_list, delays)
                self.assertNotIn('private-fixture', output.getvalue() + errors.getvalue())
                self.assertFalse(list((Path(tmp) / 'bin').iterdir()))


class HostedAgentInstallTests(unittest.TestCase):
    def test_windows_install_only_prepares_selected_agents(self):
        for selected in (*hosted.e2e.AGENTS, 'all'):
            with (
                self.subTest(agent=selected),
                tempfile.TemporaryDirectory() as tmp,
                patch.object(hosted.platform, 'IS_WINDOWS', True),
                patch.object(hosted.shutil, 'which', return_value='node.exe'),
                patch.object(hosted, 'install_npm_agent', side_effect=lambda p, agent, node: [node, agent]) as npm,
                patch.object(hosted, 'install_workbuddy', return_value=(['node.exe', 'workbuddy'], 'digest')) as buddy,
                patch.object(hosted.subprocess, 'run') as init_profile,
                patch.object(hosted.e2e, 'version', return_value='test-version'),
                patch.object(hosted, 'setup_codex_windows_sandbox', return_value=Path(tmp) / 'codex-home') as sandbox,
            ):
                root = Path(tmp)
                p = SimpleNamespace(root=root, output=root / 'results')
                exported = root / 'github-env'
                with patch.dict(os.environ, {'GITHUB_ENV': str(exported)}):
                    hosted.install_agents(p, selected)

                expected = set(hosted.e2e.AGENTS) if selected == 'all' else {selected}
                commands = json.loads((root / 'agent-commands.json').read_text())
                versions = json.loads((p.output / 'installed-agents.json').read_text())
                self.assertEqual(set(commands), expected)
                self.assertEqual(set(versions['versions']), expected)
                self.assertEqual({call.args[1] for call in npm.call_args_list}, expected - {'workbuddy'})
                self.assertEqual(buddy.call_count, int('workbuddy' in expected))
                self.assertEqual(init_profile.call_count, int('deepseek-harness' in expected))
                self.assertEqual(sandbox.call_count, int('codex' in expected))
                self.assertEqual('LAZYMIND_CI_CODEX_HOME=' in exported.read_text(), 'codex' in expected)


class HostedSandboxSetupTests(unittest.TestCase):
    def test_setup_waits_for_completion_and_rejects_failure(self):
        for success in (True, False):
            with self.subTest(success=success), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                script = root / 'setup-fixture.py'
                script.write_text('''import json,sys
for line in sys.stdin:
 request=json.loads(line); method=request['method']; ident=request.get('id')
 if method=='initialized': continue
 if method=='initialize': result={}
 elif method=='windowsSandbox/readiness': result={'status':'updateRequired'}
 elif method=='windowsSandbox/setupStart':
  assert request['params']['mode']=='elevated'
  print(json.dumps({'id':ident,'result':{'started':True}}),flush=True)
  print(json.dumps({'method':'windowsSandbox/setupCompleted','params':{'success':SUCCESS,'error':None if SUCCESS else 'fixture failure'}}),flush=True)
  continue
 else: raise AssertionError(method)
 print(json.dumps({'id':ident,'result':result}),flush=True)
'''.replace('SUCCESS', repr(success)), encoding='utf-8')
                args = SimpleNamespace(root=root, home=root / 'connector', output=root)
                with patch.object(hosted.e2e, 'clean_env', return_value=os.environ.copy()), contextlib.redirect_stdout(io.StringIO()):
                    if success:
                        self.assertEqual(hosted.setup_codex_windows_sandbox(args, [sys.executable, str(script)]), root / 'codex-home')
                    else:
                        with self.assertRaisesRegex(RuntimeError, 'sandbox setup failed'):
                            hosted.setup_codex_windows_sandbox(args, [sys.executable, str(script)])


if __name__ == '__main__':
    unittest.main()
