import json
from unittest.mock import MagicMock, patch

import pytest
from pydantic import ValidationError

from lazymind.chat.workflow.adaptive_optimizer import parse_proposal, optimize_workflow


def assessment(verdict='needs_improvement'):
    status = {'passed': 'met', 'needs_improvement': 'unmet', 'unknown': 'unknown', 'blocked': 'unknown'}[verdict]
    return {'verdict': verdict, 'checks': [{'id': 'user_goal', 'status': status, 'evidence': 'Verified source or missing evidence'}]}


def test_no_change_is_explicit():
    result = parse_proposal(json.dumps({'summary': '符合要求', 'operations': [], 'assessment': assessment('passed')}))
    assert result['operations'] == []
    assert result['assessment']['verdict'] == 'passed'


@pytest.mark.parametrize('payload', [
    '', '{}', '```json\n{}\n```',
    '{"summary":"ok", "operations":[], "command":"delete"}',
    json.dumps({'summary': 'x', 'operations': [{'kind': 'delete_step', 'stepId': 'a'}]}),
    json.dumps({'summary': 'x', 'operations': [{'kind': 'insert_step', 'stepId': 'check',
               'stepLabel': 'check', 'description': 'x', 'instruction': 'verify'}]}),
])
def test_invalid_model_response_is_an_error(payload):
    with pytest.raises(ValidationError):
        parse_proposal(payload)


def test_optimizer_uses_existing_model_and_supplies_real_evidence():
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({'assessment': assessment(), 'summary': '补充检查', 'operations': [
        {'kind': 'update_step', 'stepId': 'draft', 'stepLabel': '草稿',
         'description': '要求引用来源', 'instruction': 'Use grounded citations.'}]})
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config') as config:
        result = optimize_workflow({'session_id': 's', 'step_id': 'draft', 'intent': 'facts only',
                                    'artifacts': 'selected output has no citations', 'history': ['previous change failed'],
                                    'llm_config': {'model': 'configured-model'}})
    config.assert_called_once_with({'model': 'configured-model'})
    prompt = model.share.return_value.call_args.args[0]
    assert 'facts only' in prompt and 'selected output has no citations' in prompt
    assert 'previous change failed' in prompt and 'configured-model' not in prompt
    assert result['operations'][0]['kind'] == 'update_step'


def test_optimizer_route_uses_the_same_validated_model_contract():
    import asyncio
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest

    model = MagicMock()
    model.share.return_value.return_value = json.dumps({'summary': 'No required change', 'operations': [], 'assessment': assessment('unknown')})
    request = WorkflowOptimizeRequest(session_id='s', step_id='draft', result='succeeded',
                                      intent='facts only', workflow_yaml='id: demo',
                                      state_yaml='steps: {}', artifacts='saved output')
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        result = asyncio.run(workflow_optimize(request))
    assert result['operations'] == []


def test_optimizer_route_exposes_model_failure():
    import asyncio
    from fastapi import HTTPException
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest

    model = MagicMock()
    model.share.return_value.side_effect = RuntimeError('model unavailable')
    request = WorkflowOptimizeRequest(session_id='s', step_id='draft', result='failed',
                                      intent='facts only', workflow_yaml='id: demo',
                                      state_yaml='steps: {}', artifacts='')
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        with pytest.raises(HTTPException) as error:
            asyncio.run(workflow_optimize(request))
    assert error.value.status_code == 503


@pytest.mark.parametrize('kind', ['replace_step', 'skip_step', 'rerun_step', 'request_help'])
def test_extended_operations_preserve_typed_contract(kind):
    operation = {'kind': kind, 'stepId': 'draft', 'stepLabel': '草稿',
                 'description': '调整方法', 'instruction': 'Use verified inputs and supported tools.'}
    if kind == 'request_help':
        with pytest.raises(ValidationError):
            parse_proposal(json.dumps({'summary': '缺少信息', 'operations': [operation]}))
        operation['question'] = '采用哪份材料？'
    result = parse_proposal(json.dumps({'assessment': assessment(), 'summary': '调整', 'operations': [operation]}))
    assert result['operations'][0]['kind'] == kind
    if kind in ('request_help', 'skip_step'):
        with pytest.raises(ValidationError):
            parse_proposal(json.dumps({'assessment': assessment(), 'summary': '调整', 'operations': [operation, operation]}))


def test_automatic_mode_reaches_optimizer_through_http_contract():
    import asyncio
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest
    request = WorkflowOptimizeRequest(session_id='s', step_id='draft', result='succeeded',
                                      intent='facts', workflow_yaml='id: demo', state_yaml='steps: {}',
                                      artifacts='source', workflow_mode='auto', runtime='frontier=draft')
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({'summary': 'No change', 'operations': [], 'assessment': assessment('unknown')})
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        asyncio.run(workflow_optimize(request))
    prompt = model.share.return_value.call_args.args[0]
    assert '"workflow_mode": "auto"' in prompt
    assert 'frontier=draft' in prompt
    assert 'In auto mode NEVER pause' in prompt


@pytest.mark.parametrize('verdict', ['unknown', 'blocked', 'needs_improvement'])
def test_empty_operations_do_not_imply_acceptance(verdict):
    result = parse_proposal(json.dumps({'summary': 'No safe amendment', 'operations': [], 'assessment': assessment(verdict)}))
    assert result['assessment']['verdict'] == verdict


def test_missing_or_contradictory_assessment_is_rejected():
    for value in [None, {'verdict': 'passed', 'checks': assessment()['checks']},
                  {'verdict': 'unknown', 'checks': assessment('passed')['checks']}]:
        with pytest.raises(ValidationError):
            parse_proposal(json.dumps({'summary': 'done', 'operations': [], 'assessment': value}))
