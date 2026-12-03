import runpy
import unittest
from pathlib import Path


reached = runpy.run_path(str(Path(__file__).with_name('wait-macos-release-job.py')))['reached']


class MacReleaseCoordination(unittest.TestCase):
    def test_evidence_can_pass_while_the_mac_is_still_running(self):
        build = dict(name='Build and test macOS installer / Build macOS arm64 DMG',
                     status='in_progress', conclusion=None, steps=[])
        for name, stage in [('Upload macOS installer handoff', 'installer'),
                            ('Upload verified macOS upgrade paths', 'evidence'),
                            ('Confirm installed upgrade report', 'smoke')]:
            self.assertFalse(reached([build], stage))
            step = dict(name=name, status='completed', conclusion='skipped')
            build['steps'].append(step)
            with self.assertRaises(RuntimeError):
                reached([build], stage)
            step['conclusion'] = 'success'
            self.assertTrue(reached([build], stage))

    def test_only_the_completed_publication_can_release_the_mac(self):
        publish = dict(name='Publish signed macOS update / publish', status='in_progress', conclusion=None)
        windows = dict(name='Publish signed Windows update / publish', status='completed', conclusion='success')
        self.assertFalse(reached([windows, publish], 'published'))
        publish.update(status='completed', conclusion='failure')
        with self.assertRaises(RuntimeError):
            reached([publish], 'published')
        publish['conclusion'] = 'success'
        self.assertTrue(reached([publish], 'published'))
        for skipped in ('Publish signed macOS update', 'Publish signed macOS update / publish'):
            with self.assertRaises(RuntimeError):
                reached([dict(name=skipped, status='completed', conclusion='skipped')], 'published')

    def test_runner_capacity_failure_stops_waiters(self):
        build = dict(name='Build macOS arm64 DMG', status='completed', conclusion='cancelled', steps=None)
        with self.assertRaisesRegex(RuntimeError, 'cancelled'):
            reached([build], 'installer')
