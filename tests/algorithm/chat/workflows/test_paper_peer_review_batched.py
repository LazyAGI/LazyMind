from __future__ import annotations

import base64
import json

from lazymind.document_tools.paper import agent_tools as tools
from lazymind.document_tools.paper.review.batching import plan_review_batches


def test_review_reads_every_batch_without_truncation(monkeypatch, tmp_path):
    monkeypatch.setenv('LAZYLLM_HOME', str(tmp_path))
    monkeypatch.setattr(
        'lazymind.model_config.load_model_config',
        lambda: {'llm': {'source': 'openai', 'max_input_tokens': '80K'}},
    )
    sources = {'P1': 'First paper reports accuracy on a time split. ' * 1500,
               'P2': 'Second paper reports recall on held-out data. ' * 1500}
    paper_input = {
        'topic': 'Review evidence',
        'manuscript': '# Methods\n\nFirst baseline [文献:P1].\n\nSecond baseline [文献:P2].',
        'writing_materials': 'Use a fixed time split.',
        'papers': [{'id': key, 'title': f'Study {key}', 'text': text.strip()} for key, text in sources.items()],
    }
    ctx = tools.PaperContext('run', 'attempt', 'rev', 'peer_review', {}, {'paper_input': paper_input})

    with tools.paper_scope(ctx):
        plan = tools.paper_prepare_inputs()['review_batches']
        if 'material_id' in plan:
            plan = json.loads(tools.paper_read_material(plan['material_id'])['text'])
        core = tools.paper_read_material(plan['batches'][0]['read_id'])
        initial = tools.paper_read_material(core['next_batch'])
        assert paper_input['writing_materials'] in initial['text']

        first = tools.paper_read_material(initial['next_batch'], limit=8000)
        assert first['next_offset'] == 8000
        assert first['next_batch'] == initial['next_batch'] and first['completed_batches'].startswith('2/')
        last = tools.paper_read_material(first['next_batch'], offset=first['next_offset'])
        assert last['next_offset'] is None and last['next_batch'] != first['next_batch']

        final = tools.paper_read_material(json.dumps([last['next_batch']]), previous_notes='P1 reviewed.')
        assert final['all_batches_completed'] and final['next_offset'] is None
        assert 'P1 reviewed.' in final['saved_review_notes']
        batches = [json.loads(first['text'] + last['text']), json.loads(final['text'])]
        delivered = [(paper['id'], paper['text']) for batch in batches for paper in batch['papers']]
        assert sorted(delivered) == sorted((key, text.strip()) for key, text in sources.items())


def test_review_batches_use_more_available_space_for_a_short_manuscript():
    papers = [
        {'id': 'P1', 'text': 'First paper reports accuracy on a time split. ' * 1500},
        {'id': 'P2', 'text': 'Second paper reports recall on held-out data. ' * 1500},
    ]
    manuscript = '# Methods\n\nFirst baseline [文献:P1].\n\nSecond baseline [文献:P2].'
    short = plan_review_batches({'manuscript': manuscript, 'papers': papers}, prompt_token_limit=98_304)
    long = plan_review_batches(
        {'manuscript': manuscript + '\n\n' + 'The manuscript describes the experiment.\n' * 4000, 'papers': papers},
        prompt_token_limit=98_304,
    )

    assert short['include_full_manuscript'] and long['include_full_manuscript']
    assert [spec['paper_ids'] for spec, _ in short['batches'] if spec['batch_type'] == 'literature'] == [['P1', 'P2']]
    assert [spec['paper_ids'] for spec, _ in long['batches'] if spec['batch_type'] == 'literature'] == [['P1'], ['P2']]


def test_review_submission_locates_conflict_with_initial_data(monkeypatch, tmp_path):
    monkeypatch.setenv('LAZYLLM_HOME', str(tmp_path))
    monkeypatch.setenv('LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN', 'peer-review-test')
    sentence = 'proposed 方法的平均 F1 为 96.5%。'
    paper_input = {
        'topic': '初始结果核对',
        'manuscript': f'# 实验结果\n\n{sentence}',
        'source_data': {'tables': [{
            'id': 'metrics', 'description': '原始指标',
            'table': {'columns': ['method', 'F1'], 'column_types': ['string', 'number'],
                      'units': [None, '%'], 'rows': [['proposed', 88.2]]},
        }]},
    }
    ctx = tools.PaperContext('run', 'attempt', 'rev', 'peer_review', {}, {'paper_input': paper_input})
    with tools.paper_scope(ctx):
        output = {'review_result': {
            'summary': '报告的 F1 与原始指标不一致。',
            'issues': [],
            'limitations': [],
            'fact_claims': [{
                'category': 'numbers', 'location': '实验结果', 'quote': sentence,
                'asserted_text': '96.5%', 'operation': 'mean',
                'sources': [{'path': '/initial_materials/0/table', 'column': 'F1',
                             'where': {'method': 'proposed'}}],
            }],
        }, 'receipts': []}
        candidate = tools.paper_prepare_candidate(output, receipts=[])

    assert candidate['status'] == 'validated'
    review = next(item for item in candidate['artifacts'] if item['slot'] == 'peer_review_data')
    report = json.loads(base64.b64decode(review['value']['content_base64']))
    assert next(check for check in report['fact_checks'] if check['category'] == 'numbers')['status'] == 'conflict'
    assert any(issue['quote'] == sentence and '实验结果' in issue['location'] for issue in report['issues'])
