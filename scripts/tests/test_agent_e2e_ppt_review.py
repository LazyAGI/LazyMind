"""A published three-slide deck must match a real, successful review receipt."""
import base64
import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).parents[1]))
import agent_e2e as runner
import agent_e2e_ppt_review as review


def passed(digest):
    return {'quality_status': 'passed', 'final_sha256': digest, 'reviewed_pages': 3,
            'checks': [{'status': 'passed', 'reviewed_pages': 3, 'pptx_sha256': digest}],
            'cost': {'model_requests': 1}}


class FinalPptxReviewTests(unittest.TestCase):
    def test_review_sends_each_rendered_page_to_the_configured_model(self):
        with tempfile.TemporaryDirectory() as tmp:
            pages = [Path(tmp) / f'{n}.png' for n in range(3)]
            for n, p in enumerate(pages):
                p.write_bytes(b'page-' + bytes([n]))
            for api in ('openai-responses', 'openai-compatible'):
                with self.subTest(api=api), patch.object(review.providers, 'request_json') as call:
                    row = {'model': 'ci-model', 'api': api}
                    call.return_value = {'status': 'completed', 'output': [{'type': 'message',
                        'content': [{'type': 'output_text', 'text': 'review text'}]}],
                        'choices': [{'message': {'content': 'review text'}}]}
                    self.assertEqual(review.vision(row, 'system', 'inspect', pages), 'review text')
                    call.assert_called_once()
                    route, suffix, payload = call.call_args.args
                    self.assertIs(route, row)
                    self.assertEqual(payload['model'], row['model'])
                    if api == 'openai-responses':
                        self.assertEqual(suffix, '/responses')
                        self.assertEqual(payload['instructions'], 'system')
                        urls = [part['image_url'] for part in payload['input'][0]['content'][1:]]
                    else:
                        self.assertEqual(suffix, '/chat/completions')
                        urls = [p['image_url']['url'] for p in payload['messages'][1]['content'][1:]]
                    self.assertEqual(urls, ['data:image/png;base64,' + base64.b64encode(p.read_bytes()).decode()
                                            for p in pages])

    def test_review_worker_keeps_token_out_of_office_and_only_adopts_verified_repairs(self):
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / 'presentation.pptx'
            row = {'api_key': 'temporary-proxy-session'}
            digest = hashlib.sha256(b'repaired').hexdigest()
            original = hashlib.sha256(b'original').hexdigest()
            def worker(raw, timeout):
                self.assertEqual(json.loads(raw), row)
                root = tree.call_args.kwargs['cwd']
                self.assertEqual((root / 'input.pptx').read_bytes(), b'original')
                (root / 'receipt.json').write_text(json.dumps(receipt))
                (root / 'accepted.pptx').write_bytes(b'repaired')
            for changes, accepted in (({}, True), ({'quality_status': 'unavailable'}, False),
                    ({'source_sha256': 'different'}, False), ({'final_sha256': 'different'}, False),
                    ({'reviewed_pages': 2}, False), ({'cost': {'model_requests': 0}}, False)):
                with (self.subTest(changes=changes), patch.object(review.host_platform, 'ProcessTree') as tree,
                      patch.dict(os.environ, {'LAZYMIND_CI_PPT_PYTHON': sys.executable,
                                              'LAZYMIND_LIBREOFFICE_PATH': sys.executable})):
                    source.write_bytes(b'original')
                    receipt = {**passed(digest), 'source_sha256': original, **changes}
                    tree.return_value.process.communicate.side_effect = worker
                    tree.return_value.process.returncode = 0
                    result = review.review_export(source, {}, row)
                    self.assertEqual(review.verified(result, digest), accepted)
                    self.assertEqual(source.read_bytes(), b'repaired' if accepted else b'original')
                    self.assertNotIn(row['api_key'], str(tree.call_args))
                    tree.return_value.close.assert_called_once()

    def test_missing_renderer_does_not_report_success_or_start_process(self):
        with patch.dict(os.environ, {}, clear=True), patch.object(review.host_platform, 'ProcessTree') as tree:
            result = review.review_export(Path('fixture.pptx'), {}, {})
            self.assertEqual(result['error'], 'ppt_review_runtime_missing')
            self.assertFalse(review.verified(result, 'any'))
            tree.assert_not_called()

    def test_completed_workflow_checks_downloaded_pptx_against_controller_receipt(self):
        class Client:
            def call(self, name, **kwargs):
                return {'control': {'continuation': 'completed'}, 'projection': {'completed': True}}
        for receipts, expected in (([], 'failed'), ([passed('prior')], 'failed'), ([passed('final')], 'passed')):
            with self.subTest(receipts=receipts), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                (root / 'mcp.jsonl').write_text(json.dumps({'tool': 'workflow.start', 'session_id': 'session',
                                                            'revision_id': 'revision'}))
                result = {'case': 'ppt', 'revision_id': 'revision', 'ppt_review_required': True,
                          'turns': [{'seconds': 1, 'ppt_reviews': receipts}]}
                with patch.object(runner, 'collect_artifacts', return_value=(
                        [], [{'sha256': 'final', 'slides': 3}], {'native_pptx'})):
                    runner.finish_run(SimpleNamespace(timeout=10, max_turns=3), result, root, Client(), {})
                self.assertEqual(result['status'], expected)
                if expected == 'failed':
                    self.assertEqual(result['reason'], 'published_pptx_visual_review_not_verified')
                    self.assertFalse(result.get('business_artifacts_verified'))
                else:
                    self.assertTrue(result['business_artifacts_verified'])


if __name__ == '__main__':
    unittest.main()
