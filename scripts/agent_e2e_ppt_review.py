"""Review the hosted fixture's actual PPTX with the product's final-file policy."""
from __future__ import annotations

import base64
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

if __name__ == '__main__':
    # Isolated algorithm interpreter. Never import code from the Agent's deck.
    sys.path.insert(0, str(Path(__file__).resolve().parent))

import agent_e2e_platform as host_platform
import agent_e2e_providers as providers


def vision(row, system, prompt, images):
    """Send only rendered evidence to the same per-turn LLM route as the Agent."""
    urls = ['data:image/png;base64,' + base64.b64encode(Path(p).read_bytes()).decode('ascii') for p in images]
    if row['api'] == 'openai-responses':
        content = [{'type': 'input_text', 'text': prompt}]
        content.extend({'type': 'input_image', 'image_url': url} for url in urls)
        result = providers.request_json(row, '/responses', {
            'model': row['model'], 'instructions': system, 'stream': False,
            'input': [{'role': 'user', 'content': content}]}, timeout=180)
        if result.get('status') != 'completed':
            raise ValueError('Vision response was not completed')
        return ''.join(part['text'] for item in result['output'] if item.get('type') == 'message'
                       for part in item['content'] if part.get('type') == 'output_text')
    content = [{'type': 'text', 'text': prompt}]
    content.extend({'type': 'image_url', 'image_url': {'url': url}} for url in urls)
    result = providers.request_json(row, '/chat/completions', {
        'model': row['model'], 'stream': False, 'messages': [
            {'role': 'system', 'content': system}, {'role': 'user', 'content': content}]}, timeout=180)
    return result['choices'][0]['message']['content']


def worker():
    root = Path(__file__).resolve().parents[1]
    sys.path[:0] = [str(root / 'algorithm'), str(root)]
    from lazymind.chat.engine.tools.file_resources.pptx_delivery_review import DeliveryReview

    row = json.load(sys.stdin)
    session = DeliveryReview(Path('input.pptx'), Path('review'))
    receipt = session.run(lambda *args: vision(row, *args))
    # The full receipt contains model output, paths and potentially private
    # upstream errors. Only keep the bounded evidence for the test report.
    evidence = {key: receipt.get(key) for key in (
        'quality_status', 'source_sha256', 'final_sha256', 'reviewed_pages', 'repairs', 'cost', 'checks')}
    if session.status == 'passed':
        shutil.copyfile(session.selected, 'accepted.pptx')
    Path('receipt.json').write_text(json.dumps(evidence), encoding='utf-8')


def verified(receipt, sha256):
    return (receipt.get('quality_status') == 'passed' and receipt.get('reviewed_pages') == 3
            and receipt.get('final_sha256') == sha256 and receipt.get('cost', {}).get('model_requests', 0) > 0
            and receipt.get('checks', [])[-1:] == [{'pptx_sha256': sha256, 'status': 'passed', 'reviewed_pages': 3}])


def runtime_available():
    return all(Path(os.environ.get(name, '')).is_file()
               for name in ('LAZYMIND_CI_PPT_PYTHON', 'LAZYMIND_LIBREOFFICE_PATH'))


def review_export(source, env, row):
    """Run the review outside the Agent workspace with no upstream credentials."""
    if not runtime_available():
        return {'quality_status': 'unavailable', 'error': 'ppt_review_runtime_missing'}
    interpreter = os.environ['LAZYMIND_CI_PPT_PYTHON']
    renderer = os.environ['LAZYMIND_LIBREOFFICE_PATH']
    with tempfile.TemporaryDirectory(prefix='ci-ppt-review-') as tmp:
        root = Path(tmp)
        snapshot = root / 'input.pptx'
        shutil.copyfile(source, snapshot)
        digest = hashlib.sha256(snapshot.read_bytes()).hexdigest()
        # Only the short-lived loopback capability crosses stdin. The Office
        # process cannot inherit either the capability or a provider key.
        tree = host_platform.ProcessTree(
            [interpreter, '-I', str(Path(__file__).resolve())], cwd=root,
            env={**env, 'LAZYMIND_LIBREOFFICE_PATH': renderer, 'PYTHONUTF8': '1',
                 'LAZYLLM_HOME': str(root / 'lazyllm'), 'LAZYMIND_HOME': str(root / 'lazymind')},
            stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            tree.process.communicate(json.dumps(row).encode(), timeout=900)
        except subprocess.TimeoutExpired:
            tree.stop(force=True)
            tree.process.wait(timeout=15)
            return {'quality_status': 'unavailable', 'error': 'ppt_review_timeout'}
        finally:
            tree.close()
        if tree.process.returncode or not (root / 'receipt.json').is_file():
            return {'quality_status': 'unavailable', 'error': 'ppt_review_worker_failed'}
        receipt = json.loads((root / 'receipt.json').read_text(encoding='utf-8'))
        if receipt['quality_status'] != 'passed':
            return receipt
        accepted = (root / 'accepted.pptx').read_bytes()
        if (receipt['source_sha256'] != digest or hashlib.sha256(source.read_bytes()).hexdigest() != digest
                or not verified(receipt, hashlib.sha256(accepted).hexdigest())):
            return {'quality_status': 'unavailable', 'error': 'ppt_review_evidence_mismatch'}
        if receipt['final_sha256'] != digest:
            # A successful local geometry repair must be the version published.
            with tempfile.NamedTemporaryFile(dir=source.parent, delete=False) as target:
                target.write(accepted)
            os.replace(target.name, source)
        return receipt


if __name__ == '__main__':
    worker()
