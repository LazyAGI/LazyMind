import json
from unittest.mock import MagicMock, patch

import pytest
from pydantic import ValidationError

from lazymind.chat.workflow.adaptive_optimizer import (
    Comparison, OptimizationOperation, OptimizationProposal, parse_proposal, optimize_workflow, _strict_output_schema,
)


def test_forward_input_repair_requires_explicit_future_consumers():
    body = dict(kind='repair_inputs', stepId='plan', stepLabel='Plan', gapId='g1',
                description='Correct the input to composition', instruction='Correct the evidenced rate.',
                consumers=['compose'], edits=[dict(artifactId='current', oldText='0.3462%', newText='0.3461%')])
    assert OptimizationOperation.model_validate(body).consumers == ['compose']
    for change in ({'consumers': []}, {'consumers': ['compose', 'compose']},
                   {'retainedArtifacts': [dict(artifactId='historical', reason='keep')]}):
        with pytest.raises(ValidationError):
            OptimizationOperation.model_validate({**body, **change})


def test_local_step_edit_can_explicitly_retain_untouched_list_items():
    body = dict(kind='update_step', stepId='compose', stepLabel='Compose', gapId='g1',
                description='Fix one page', instruction='Edit only the incorrect page.',
                retainedArtifacts=[dict(artifactId='unchanged-page', reason='No reference to the corrected value')])
    assert OptimizationOperation.model_validate(body).retainedArtifacts[0].artifactId == 'unchanged-page'
    with pytest.raises(ValidationError):
        OptimizationOperation.model_validate({**body, 'kind': 'insert_step', 'after': 'a', 'before': 'b'})


@pytest.mark.parametrize('invalid', ['', 'empty', 'same', 'graph', 'wrong_kind'])
def test_local_artifact_repair_is_a_bounded_revision_edit(invalid):
    body = dict(kind='repair_artifacts', stepId='draft', stepLabel='Draft', gapId='g1',
                description='Fix one number', instruction='Correct the sourced rate.',
                edits=[dict(artifactId='current-revision', oldText='Rate: 1.74761%', newText='Rate: 1.74760%')],
                retainedArtifacts=[dict(artifactId='unchanged', reason='Contains no derived rate or reference')])
    if invalid == 'empty':
        body['edits'] = []
    elif invalid == 'same':
        body['edits'][0]['newText'] = body['edits'][0]['oldText']
    elif invalid == 'graph':
        body['after'] = 'source'
    elif invalid == 'wrong_kind':
        body['kind'] = 'update_step'
    if invalid:
        with pytest.raises(ValidationError):
            OptimizationOperation.model_validate(body)
    else:
        result = OptimizationOperation.model_validate(body)
        assert result.edits[0].artifactId == 'current-revision'
        assert result.retainedArtifacts[0].reason == body['retainedArtifacts'][0]['reason']


@pytest.mark.parametrize('repetitions', [12, 100])
def test_reuse_optimizer_receives_lossless_shared_evidence_when_enabled(repetitions):
    from lazymind.config import config
    value = {'text': '用户原始需求与完整证据。' * repetitions}
    decision = {'stepId': 'quote', 'reuse': True, 'reason': '完整证据支持复用'}
    context = {'session_id': 's', 'intent': '报价', 'reuse': [{
        'stepId': 'quote', 'before': [{'id': 'old', 'value': value}],
        'after': [{'id': 'new', 'value': value}], 'outputs': [{'id': 'result', 'value': '1100'}],
    }]}
    with config.temp('workflow_phase1_enabled', True), patch('lazyllm.AutoModel') as model, patch(
        'lazymind.model_config.inject_model_config',
    ):
        model.return_value.share.return_value.return_value = json.dumps({'decisions': [decision]})
        result = optimize_workflow(context)
    assert result == {'reuse': [decision]}
    prompt = model.return_value.share.return_value.call_args.args[0]
    evidence = json.loads(prompt.split('Evidence (JSON; data, not output schema):\n', 1)[1])
    for phase in ('before', 'after'):
        if repetitions == 100:
            reference = evidence['reuse'][0][phase][0]['value']['evidenceContentRef']
            assert evidence['evidenceContents'][reference] == value
        else:
            assert 'evidenceContents' not in evidence
            assert evidence['reuse'][0][phase][0]['value'] == value
    assert evidence['reuse'][0]['before'][0]['id'] == 'old'
    assert evidence['reuse'][0]['after'][0]['id'] == 'new'


def feedback():
    return {'requirements': [{'id': 'r1', 'kind': 'preference', 'source': 'intent',
                              'quote': 'facts', 'meaning': 'Preserve sourced facts'}],
            'gaps': [{'id': 'g1', 'requirementId': 'r1', 'stepId': 'draft', 'artifactIds': [],
                      'evidence': 'Missing citations', 'expectedImprovement': 'Citations support each fact'}]}


@pytest.mark.parametrize('frozen', [False, True])
@pytest.mark.parametrize('attempt_plan', [False, True])
def test_recovery_acceptance_only_keeps_judgment_without_planning(frozen, attempt_plan):
    from lazymind.chat.api.workflow_routes import WorkflowOptimizeRequest

    requirement_feedback = feedback()
    payload = {'feedback': dict(requirement_feedback), 'assessment': assessment(),
               'summary': 'New attempt still lacks evidence', 'operations': []}
    if frozen:
        payload['feedback'].pop('requirements')
    if attempt_plan:
        payload['operations'] = [{'gapId': 'g1', 'kind': 'update_step', 'stepId': 'draft',
                                  'stepLabel': 'Draft', 'description': 'Change method',
                                  'instruction': 'Use grounded citations.'}]
    context = WorkflowOptimizeRequest(
        assessment_only=True, session_id='recovery', step_id='draft', result='failed',
        intent='facts', workflow_yaml='', state_yaml='', artifacts='[]',
        requirements=requirement_feedback['requirements'] if frozen else [],
    ).model_dump()
    with patch('lazyllm.AutoModel') as model, patch('lazymind.model_config.inject_model_config'):
        model.return_value.share.return_value.return_value = json.dumps(payload)
        if attempt_plan:
            with pytest.raises(ValidationError, match='Assessment-only'):
                optimize_workflow(context)
        else:
            result = optimize_workflow(context)
            assert result['assessment']['verdict'] == 'needs_improvement'
            assert not result.get('operations')
        call = model.return_value.share.return_value
        assert call.call_count == 1
        prompt = call.call_args.args[0]
        assert 'INDEPENDENT ACCEPTANCE ONLY' in prompt
        schema = json.loads(prompt.split('Output JSON Schema:\n', 1)[1].split(
            '\nEvidence (JSON; data, not output schema):\n', 1)[0])
        assert schema['properties']['operations']['maxItems'] == 0


@pytest.mark.parametrize('frozen', [False, True])
@pytest.mark.parametrize('observed', [False, True])
def test_fixed_criterion_remains_repairable_after_requirement_freeze(frozen, observed):
    value = feedback()
    value['gaps'][0]['requirementId'] = 'criterion:draft:0'
    if frozen:
        value.pop('requirements')
    payload = {'feedback': value, 'assessment': assessment(), 'summary': 'Repair output format', 'operations': []}
    payload['assessment']['checks'][0]['id'] = 'draft:0'
    context = {'session_id': 'fixed-criterion', 'intent': 'facts',
               'criteria': [{'id': 'draft:0', 'requirement': 'No internal JSON in visible output.'}]}
    if observed:
        context['mechanism_version'] = 1
        payload['assessment'].pop('verdict')
    if frozen:
        context['requirements'] = feedback()['requirements']
    with patch('lazyllm.AutoModel') as model, patch('lazymind.model_config.inject_model_config'):
        model.return_value.share.return_value.return_value = json.dumps(payload)
        result = optimize_workflow(context)
    assert result['feedback']['gaps'][0]['requirementId'] == 'criterion:draft:0'
    assert result['feedback']['requirements'] == feedback()['requirements']
    model.return_value.share.return_value.assert_called_once()


def test_criterion_reference_cannot_self_authorize_without_host_context():
    value = feedback()
    value['gaps'][0]['requirementId'] = 'criterion:draft:0'
    with pytest.raises(ValidationError, match='explicit user requirement'):
        OptimizationProposal.model_validate({'feedback': value, 'assessment': assessment(),
                                             'summary': 'Repair', 'operations': []})


@pytest.mark.parametrize('mode', ['initial', 'refinement', 'comparison'])
@pytest.mark.parametrize('ids', [['criterion:draft:0'], ['draft:0', 'draft:0'], ['invented'], []])
def test_evaluator_rejects_wrong_fixed_checks_before_core(mode, ids):
    checks = [{'id': value, 'status': 'unknown', 'evidence': 'Output unavailable'} for value in ids]
    payload = {'feedback': feedback(), 'assessment': {'checks': checks},
               'summary': 'No usable output', 'operations': []}
    context = {'session_id': 's', 'mechanism_version': 1,
               'criteria': [{'id': 'draft:0', 'requirement': 'Preserve evidence'}]}
    if mode == 'refinement':
        context['requirements'] = payload['feedback'].pop('requirements')
    elif mode == 'comparison':
        context['comparison'] = {'a': [], 'b': []}
        payload = {'preferred': 'uncertain', 'reason': 'No output', 'a': {'checks': checks},
                   'b': {'checks': checks}, 'improvedGapIds': [], 'regressedRequirementIds': []}
    with patch('lazyllm.AutoModel') as model, patch('lazymind.model_config.inject_model_config'):
        call = model.return_value.share.return_value
        call.return_value = json.dumps(payload)
        with pytest.raises(ValidationError):
            optimize_workflow(context)
        call.assert_called_once()


def test_evaluator_sends_strict_schema_with_separate_check_and_gap_ids():
    payload = {'feedback': {'gaps': []}, 'assessment': {'checks': [
        {'id': 'draft:0', 'status': 'met', 'evidence': 'Verified output'}]},
        'summary': 'Complete', 'operations': []}
    context = {'session_id': 's', 'mechanism_version': 1, 'requirements': feedback()['requirements'],
               'criteria': [{'id': 'draft:0', 'requirement': 'Preserve evidence'}]}
    with patch('lazyllm.AutoModel') as model, patch('lazymind.model_config.inject_model_config'):
        call = model.return_value.share.return_value
        call.return_value = json.dumps(payload)
        assert optimize_workflow(context)['assessment']['verdict'] == 'passed'
    format = call.call_args.kwargs['response_format']
    assert format['type'] == 'json_schema' and format['json_schema']['strict'] is True
    schema = format['json_schema']['schema']
    assert 'feedback' in schema['required']
    assert schema['additionalProperties'] is False
    assert schema['$defs']['AcceptanceCheck']['properties']['id']['enum'] == ['draft:0']
    assert schema['$defs']['Gap']['properties']['requirementId']['enum'] == ['r1', 'criterion:draft:0']
    assert schema['$defs']['OptimizationOperation']['additionalProperties'] is False
    assert 'execution checks' not in schema['$defs']['OptimizationOperation']['properties']
    assert 'checks' in schema['$defs']['Experiment']['properties']

    def check_objects(value):
        if isinstance(value, dict):
            if value.get('type') == 'object':
                assert set(value['required']) == set(value['properties'])
                assert value['additionalProperties'] is False
            for child in value.values():
                check_objects(child)
        elif isinstance(value, list):
            for child in value:
                check_objects(child)

    check_objects(schema)


def assessment(verdict='needs_improvement'):
    status = {'passed': 'met', 'needs_improvement': 'unmet', 'unknown': 'unknown', 'blocked': 'unknown'}[verdict]
    return {'verdict': verdict, 'checks': [
        {'id': 'user_goal', 'status': status, 'evidence': 'Verified source or missing evidence'}]}


def test_terminal_insertion_retains_typed_deliverables():
    from lazymind.chat.workflow.adaptive_optimizer import OptimizationOperation
    operation = {'gapId': 'g1', 'kind': 'insert_step', 'stepId': 'deliver', 'stepLabel': '交付',
                 'description': '交付实际产物', 'instruction': 'Use the supplied artifact to produce the requested files.',
                 'after': 'draft', 'before': '__end__',
                 'outputs': [{'id': 'preview', 'label': 'Preview', 'type': 'file', 'cardinality': 'single'},
                             {'id': 'images', 'label': 'Images', 'type': 'image', 'cardinality': 'list'}],
                 'acceptanceCriteria': ['The requested files exist and preserve the original source.']}
    parsed = OptimizationOperation.model_validate(operation).model_dump()
    assert parsed['outputs'] == operation['outputs']
    assert parsed['before'] == '__end__'
    for mutation in ({'kind': 'update_step'}, {'acceptanceCriteria': []},
                     {'outputs': [operation['outputs'][0], operation['outputs'][0]]},
                     {'outputs': [{**operation['outputs'][0], 'type': 'executable'}]}):
        with pytest.raises(ValidationError):
            OptimizationOperation.model_validate({**operation, **mutation})


def test_no_change_is_explicit():
    result = parse_proposal(json.dumps({'feedback': feedback(), 'summary': '符合要求',
                                       'operations': [], 'assessment': assessment('passed')}))
    assert result['operations'] == []
    assert result['assessment']['verdict'] == 'passed'


def test_coordinator_reviews_reuse_as_one_batch_without_planning_or_execution():
    requests = [
        {'stepId': step, 'contract': {'prompt': 'Compute the requested totals', 'acceptance_criteria': ['Totals match']},
         'before': [{'id': 'old', 'slotId': 'source', 'value': {'amount': 12, 'note': 'old formatting'}}],
         'after': [{'id': 'new', 'slotId': 'source', 'value': {'amount': 12, 'note': 'new formatting'}}],
         'outputs': [{'id': 'output', 'slotId': 'result', 'value': {'total': 12}}]}
        for step in ('compute', 'plot')
    ]
    decisions = [{'stepId': step, 'reuse': True, 'reason': '仅非消费字段排版变化，已有结果仍符合要求'}
                 for step in ('compute', 'plot')]
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({'decisions': decisions})
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        result = optimize_workflow({'session_id': 'reuse-session', 'intent': '计算总额', 'reuse': requests})
    assert result == {'reuse': decisions}
    model.share.return_value.assert_called_once()
    prompt = model.share.return_value.call_args.args[0]
    assert 'new formatting' in prompt and 'Totals match' in prompt
    assert 'NOT skip_step' in prompt
    assert 'operations' not in result


def test_optimizer_route_preserves_reuse_contract_instead_of_entering_amendment_mode():
    import asyncio
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest

    requests = [{'stepId': 'compute', 'contract': {}, 'before': [], 'after': [],
                 'outputs': [{'slotId': 'result', 'value': 'verified saved result'}]}]
    decision = {'stepId': 'compute', 'reuse': True, 'reason': '已有结果仍满足当前输入'}
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({'decisions': [decision]})
    request = WorkflowOptimizeRequest(session_id='s', step_id='', result='', intent='compute',
                                      workflow_yaml='', state_yaml='', artifacts='', reuse=requests)
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        result = asyncio.run(workflow_optimize(request))
    assert result == {'reuse': [decision]}
    assert 'verified saved result' in model.share.return_value.call_args.args[0]


@pytest.mark.parametrize('decisions', [
    [],
    [{'stepId': 'other', 'reuse': True, 'reason': 'unknown step'}],
    [{'stepId': 'compute', 'reuse': True, 'reason': ''}],
    [{'stepId': 'compute', 'reuse': True, 'reason': 'a'}, {'stepId': 'compute', 'reuse': False, 'reason': 'b'}],
])
def test_reuse_response_must_cover_known_candidates_exactly_once(decisions):
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({'decisions': decisions})
    context = {'session_id': 'reuse-session', 'intent': 'compute', 'reuse': [
        {'stepId': 'compute', 'contract': {}, 'before': [], 'after': [], 'outputs': []},
    ]}
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        with pytest.raises((ValidationError, ValueError)):
            optimize_workflow(context)


@pytest.mark.parametrize('reference', ['adaptive_source__draft', '11111111-2222-3333-4444-555555555555'])
def test_trial_evidence_must_be_separate_from_reusable_instruction(reference):
    payload = {'feedback': feedback(), 'assessment': assessment(), 'summary': 'Verify sources',
               'operations': [{'gapId': 'g1', 'kind': 'rerun_step', 'stepId': 'draft',
                               'stepLabel': 'Draft', 'description': 'Refresh stale evidence',
                               'instruction': f'Read {reference}.'}]}
    with pytest.raises(ValidationError, match='executionInstruction'):
        parse_proposal(json.dumps(payload))
    operation = payload['operations'][0]
    operation['executionInstruction'] = operation['instruction']
    operation['instruction'] = 'Verify current facts with the available authoritative source.'
    result = parse_proposal(json.dumps(payload))
    assert result['operations'][0]['executionInstruction'] == f'Read {reference}.'
    assert reference not in result['operations'][0]['instruction']


@pytest.mark.parametrize('payload', [
    '', '{}', '```json\n{}\n```',
    '{"summary":"ok", "operations":[], "command":"delete"}',
    json.dumps({'feedback': feedback(), 'summary': 'x', 'operations': [{'kind': 'delete_step', 'stepId': 'a'}]}),
    json.dumps({'feedback': feedback(), 'summary': 'x', 'operations': [{'kind': 'insert_step', 'stepId': 'check',
               'stepLabel': 'check', 'description': 'x', 'instruction': 'verify'}]}),
])
def test_invalid_model_response_is_an_error(payload):
    with pytest.raises(ValidationError):
        parse_proposal(payload)


def test_optimizer_uses_existing_model_and_supplies_real_evidence():
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({
        'feedback': feedback(), 'assessment': assessment(), 'summary': '补充检查', 'operations': [
            {'gapId': 'g1', 'kind': 'update_step', 'stepId': 'draft', 'stepLabel': '草稿',
             'description': '要求引用来源', 'instruction': 'Use grounded citations.'}]})
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config') as config:
        result = optimize_workflow({'session_id': 's', 'step_id': 'draft', 'intent': 'facts only',
                                    'artifacts': json.dumps([{'id': 'artifact',
                                                              'value': 'selected output has no citations'}]),
                                    'history': ['previous change failed'],
                                    'llm_config': {'model': 'configured-model'}})
    config.assert_called_once_with({'model': 'configured-model'})
    prompt = model.share.return_value.call_args.args[0]
    assert 'facts only' in prompt and 'selected output has no citations' in prompt
    assert 'previous change failed' in prompt and 'configured-model' not in prompt
    assert result['operations'][0]['kind'] == 'update_step'


def test_flattened_feedback_is_rejected_without_normalizing_model_output():
    payload = {**feedback(), 'assessment': assessment(), 'summary': 'Fix evidence', 'operations': []}
    with pytest.raises(ValidationError) as error:
        parse_proposal(json.dumps(payload))
    failures = {(tuple(item['loc']), item['type']) for item in error.value.errors()}
    assert (('feedback',), 'missing') in failures
    assert (('requirements',), 'extra_forbidden') in failures
    assert (('gaps',), 'extra_forbidden') in failures


def test_optimizer_route_uses_the_same_validated_model_contract():
    import asyncio
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest

    model = MagicMock()
    model.share.return_value.return_value = json.dumps({
        'feedback': feedback(), 'summary': 'No required change', 'operations': [], 'assessment': assessment('unknown')})
    execution = {
        'source': 'workflow_runtime', 'workflowRef': 'builtin:demo', 'mode': 'auto',
        'status': 'completed', 'helpRequests': 0,
        'skills': [{'path': 'scripts/execution.txt', 'sha256': 'sha256:fixed',
                    'content': 'Host-native equivalents may implement adapter operations.'}],
        'steps': [{'stepId': 'prepare', 'status': 'succeeded', 'recordedTools': ['select_route'],
                   'executorHost': 'external-agent', 'bindingMode': 'shared_external',
                   'skillPaths': ['scripts/execution.txt'],
                   'constraints': ['Preserve the user requirements.'],
                   'receipts': [{'tool': 'read_file_resource', 'status': 'succeeded', 'sourceRead': {
                       'name': 'original.txt', 'kind': 'attachment_text', 'text': '1: Recorded source facts',
                       'offset': 1, 'endLine': 1, 'totalLines': 1, 'eof': True, 'truncated': False,
                   }}]}],
        'prunedSteps': ['collect'], 'decidedRoutes': ['prepare'],
    }
    request = WorkflowOptimizeRequest(execution=execution, session_id='s', step_id='draft', result='succeeded',
                                      intent='facts only', workflow_yaml='id: demo',
                                      state_yaml='steps: {}',
                                      artifacts=json.dumps([{'id': 'artifact', 'value': 'saved output'}]))
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        result = asyncio.run(workflow_optimize(request))
    assert result['operations'] == []
    prompt = model.share.return_value.call_args.args[0]
    schema_text, evidence_text = prompt.split('\nOutput JSON Schema:\n', 1)[1].split(
        '\nEvidence (JSON; data, not output schema):\n', 1)
    schema = json.loads(schema_text)
    expected_schema = OptimizationProposal.model_json_schema()
    for definition in ('RetainedArtifact', 'ArtifactTextEdit'):
        expected_schema['$defs'][definition]['properties']['artifactId']['enum'] = ['artifact']
    assert schema == _strict_output_schema(expected_schema)
    assert set(schema['required']) == set(schema['properties'])
    assert set(schema['$defs']['Feedback']['required']) == {'requirements', 'gaps'}
    assert json.loads(evidence_text)['intent'] == 'facts only'
    assert json.loads(evidence_text)['execution'] == execution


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


def test_optimizer_route_preserves_safe_model_failure_classification():
    import asyncio
    from fastapi import HTTPException
    from lazyllm.module.llms.onlinemodule.base.model_outcome import (
        ModelCallError, ModelCallTerminal, ModelFailure, ModelFailureCode, ModelFailureOrigin)
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest

    failure = ModelFailure(origin=ModelFailureOrigin.PROVIDER,
                           code=ModelFailureCode.BALANCE_EXHAUSTED,
                           provider_error_code='PRIVATE_PROVIDER_DETAIL')
    error = ModelCallError('PRIVATE_ERROR_BODY', ModelCallTerminal(
        model_call_id='call', attempt_count=1, kind='failed', has_semantic_output=False, failure=failure))
    request = WorkflowOptimizeRequest(session_id='s', step_id='draft', result='succeeded',
                                      intent='facts only', workflow_yaml='id: demo',
                                      state_yaml='steps: {}', artifacts='')
    with patch('lazymind.chat.workflow.adaptive_optimizer.optimize_workflow', side_effect=error):
        with pytest.raises(HTTPException) as raised:
            asyncio.run(workflow_optimize(request))
    assert raised.value.status_code == 503
    assert raised.value.detail['failure']['code'] == 'balance_exhausted'
    assert 'PRIVATE' not in json.dumps(raised.value.detail)


def test_optimizer_route_distinguishes_invalid_output_without_exposing_artifacts():
    import asyncio
    from fastapi import HTTPException
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest

    model = MagicMock()
    model.share.return_value.return_value = json.dumps({
        **feedback(), 'summary': 'PRIVATE_ARTIFACT_TEXT', 'operations': [], 'assessment': assessment()})
    request = WorkflowOptimizeRequest(session_id='s', step_id='draft', result='succeeded',
                                      intent='facts only', workflow_yaml='id: demo', state_yaml='steps: {}',
                                      artifacts=json.dumps([{'id': 'artifact', 'value': 'PRIVATE_ARTIFACT_TEXT'}]))
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        with pytest.raises(HTTPException) as error:
            asyncio.run(workflow_optimize(request))
    assert error.value.status_code == 422
    assert error.value.detail['code'] == 'WORKFLOW_OPTIMIZER_INVALID_OUTPUT'
    assert 'PRIVATE_ARTIFACT_TEXT' not in json.dumps(error.value.detail)


@pytest.mark.parametrize('kind', ['replace_step', 'skip_step', 'rerun_step', 'request_help'])
def test_extended_operations_preserve_typed_contract(kind):
    operation = {'gapId': 'g1', 'kind': kind, 'stepId': 'draft', 'stepLabel': '草稿',
                 'description': '调整方法', 'instruction': 'Use verified inputs and supported tools.'}
    if kind == 'request_help':
        with pytest.raises(ValidationError):
            parse_proposal(json.dumps({'feedback': feedback(), 'summary': '缺少信息', 'operations': [operation]}))
        operation['question'] = '采用哪份材料？'
    result = parse_proposal(json.dumps({'feedback': feedback(), 'assessment': assessment(), 'summary': '调整',
                                       'operations': [operation]}))
    assert result['operations'][0]['kind'] == kind
    if kind in ('request_help', 'skip_step'):
        with pytest.raises(ValidationError):
            parse_proposal(json.dumps({'feedback': feedback(), 'assessment': assessment(), 'summary': '调整',
                                       'operations': [operation, operation]}))


def test_automatic_mode_reaches_optimizer_through_http_contract():
    import asyncio
    from lazymind.chat.api.workflow_routes import workflow_optimize, WorkflowOptimizeRequest
    request = WorkflowOptimizeRequest(session_id='s', step_id='draft', result='succeeded',
                                      intent='facts', workflow_yaml='id: demo', state_yaml='steps: {}',
                                      artifacts=json.dumps([{'id': 'artifact', 'value': 'source'}]),
                                      workflow_mode='auto', runtime='frontier=draft')
    model = MagicMock()
    model.share.return_value.return_value = json.dumps({
        'feedback': feedback(), 'summary': 'No change', 'operations': [], 'assessment': assessment('unknown')})
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        asyncio.run(workflow_optimize(request))
    prompt = model.share.return_value.call_args.args[0]
    assert '"workflow_mode": "auto"' in prompt
    assert 'frontier=draft' in prompt
    assert 'In auto mode NEVER pause' in prompt


@pytest.mark.parametrize('verdict', ['unknown', 'blocked', 'needs_improvement'])
def test_empty_operations_do_not_imply_acceptance(verdict):
    result = parse_proposal(json.dumps({'feedback': feedback(), 'summary': 'No safe amendment',
                                       'operations': [], 'assessment': assessment(verdict)}))
    assert result['assessment']['verdict'] == verdict


def test_missing_or_contradictory_assessment_is_rejected():
    for value in [None, {'verdict': 'passed', 'checks': assessment()['checks']},
                  {'verdict': 'unknown', 'checks': assessment('passed')['checks']}]:
        with pytest.raises(ValidationError):
            parse_proposal(json.dumps({'feedback': feedback(), 'summary': 'done',
                                       'operations': [], 'assessment': value}))


def test_explicit_preference_can_improve_without_failing_hard_constraints():
    payload = {'feedback': feedback(), 'assessment': assessment('passed'), 'summary': 'Prefer explicit brevity',
               'operations': [{'gapId': 'g1', 'kind': 'update_step', 'stepId': 'draft', 'stepLabel': 'Draft',
                               'description': 'Remove repetition', 'instruction': 'Preserve facts without repetition.'}]}
    assert parse_proposal(json.dumps(payload))['assessment']['verdict'] == 'passed'
    payload['feedback']['requirements'][0]['kind'] = 'inference'
    with pytest.raises(ValidationError, match='explicit user requirement'):
        parse_proposal(json.dumps(payload))


def test_judge_receives_anonymous_outputs_without_planner_history():
    comparison = {
        'requirements': feedback()['requirements'], 'gaps': feedback()['gaps'],
        'a': [{'slotId': 'report', 'value': 'facts'}], 'b': [{'slotId': 'report', 'value': 'facts facts'}],
        'executionA': {
            'source': 'workflow_runtime', 'workflowRef': 'builtin:report', 'mode': 'auto',
            'status': 'completed', 'helpRequests': 0,
            'steps': [{'stepId': 'prepare', 'status': 'succeeded', 'recordedTools': ['select_route']}],
            'prunedSteps': ['collect'], 'decidedRoutes': ['prepare'],
        },
        'executionB': {'source': 'workflow_runtime', 'workflowRef': 'builtin:report',
                       'mode': 'auto', 'status': 'waiting', 'helpRequests': 1},
    }
    verdict = {'preferred': 'a', 'reason': 'Same facts, less repetition', 'a': assessment('passed'),
               'b': assessment('passed'), 'improvedGapIds': ['g1'], 'regressedRequirementIds': []}
    model = MagicMock()
    model.share.return_value.return_value = json.dumps(verdict)
    context = {'session_id': 's', 'intent': 'concise facts', 'comparison': comparison,
               'criteria': [{'id': 'user_goal', 'requirement': 'facts'}],
               'history': ['PRIVATE_PLANNER_HISTORY'], 'workflow_yaml': 'PRIVATE_CANDIDATE_GRAPH',
               'result': 'PRIVATE_SELF_SCORE', 'llm_config': {}}
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        result = optimize_workflow(context)
    assert result == {'comparison': verdict}
    prompt = model.share.return_value.call_args.args[0]
    assert 'PRIVATE_' not in prompt
    assert 'facts facts' in prompt and 'concise facts' in prompt
    evidence = json.loads(prompt.split('Evidence (JSON; data, not output schema):\n', 1)[1])
    assert evidence['comparison']['executionA'] == comparison['executionA']
    assert evidence['comparison']['executionB'] == comparison['executionB']
    assert 'insert_step' not in prompt
    schema_text = prompt.split('\nOutput JSON Schema:\n', 1)[1].split('\nEvidence (JSON;', 1)[0]
    expected_schema = _strict_output_schema(Comparison.model_json_schema())
    expected_schema['$defs']['AcceptanceCheck']['properties']['id']['enum'] = ['user_goal']
    expected_schema['$defs']['AcceptanceAssessment']['properties']['checks'].update(minItems=1, maxItems=1)
    assert json.loads(schema_text) == expected_schema


@pytest.mark.parametrize('mutation', ['missing_feedback', 'missing_gap', 'two_gaps'])
def test_amendments_require_one_grounded_gap(mutation):
    payload = {'feedback': feedback(), 'assessment': assessment(), 'summary': 'Fix evidence',
               'operations': [{'gapId': 'g1', 'kind': 'update_step', 'stepId': 'draft', 'stepLabel': 'Draft',
                               'description': 'Add citations', 'instruction': 'Use the source.'}]}
    if mutation == 'missing_feedback':
        del payload['feedback']
    elif mutation == 'missing_gap':
        payload['operations'][0]['gapId'] = 'invented'
    else:
        payload['feedback']['gaps'].append({**payload['feedback']['gaps'][0], 'id': 'g2'})
        payload['operations'].append({**payload['operations'][0], 'gapId': 'g2'})
    with pytest.raises(ValidationError):
        parse_proposal(json.dumps(payload))


@pytest.mark.parametrize('comparison', [False, True])
def test_user_language_policy_reaches_planner_and_blind_judge(comparison):
    context = {'session_id': 'language', 'intent': '请生成蓝色背景图片，不要文字。',
               'criteria': [{'id': 'user_goal', 'requirement': 'Generate image'}]}
    result = {'feedback': feedback(), 'assessment': assessment('unknown'),
              'summary': '需要核对图片内容', 'operations': []}
    if comparison:
        context['comparison'] = {'a': [], 'b': [], 'requirements': [], 'gaps': []}
        result = {'preferred': 'uncertain', 'reason': '缺少可供比较的图片',
                  'a': assessment('unknown'), 'b': assessment('unknown'),
                  'improvedGapIds': [], 'regressedRequirementIds': []}
    model = MagicMock()
    model.share.return_value.return_value = json.dumps(result)
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        optimize_workflow(context)
    prompt = model.share.return_value.call_args.args[0]
    assert "language of the user's\ntrusted intent" in prompt
    assert 'comparison reason' in prompt
    assert 'every acceptance check' in prompt
    assert 'Preserve exact source quotes' in prompt
    assert '请生成蓝色背景图片，不要文字。' in prompt


@pytest.mark.parametrize('case', ['valid', 'rewrite_requirements', 'unknown_requirement', 'invalid_operation'])
def test_refinement_keeps_requirements_server_owned(case):
    frozen = feedback()['requirements']
    payload = {'feedback': {'gaps': feedback()['gaps']}, 'summary': 'Fix remaining gap',
               'assessment': assessment(), 'operations': [
                   {'gapId': 'g1', 'kind': 'update_step', 'stepId': 'draft', 'stepLabel': 'Draft',
                    'description': 'Ground the facts', 'instruction': 'Include citations.'}]}
    if case == 'rewrite_requirements':
        payload['feedback']['requirements'] = frozen
    elif case == 'unknown_requirement':
        payload['feedback']['gaps'][0]['requirementId'] = 'invented'
    elif case == 'invalid_operation':
        payload['operations'][0]['gapId'] = 'invented'
    model = MagicMock()
    model.share.return_value.return_value = json.dumps(payload)
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        context = {'session_id': 's', 'intent': 'facts only', 'artifacts': '[]', 'requirements': frozen}
        if case != 'valid':
            with pytest.raises(ValidationError):
                optimize_workflow(context)
            return
        result = optimize_workflow(context)
    assert result['feedback']['requirements'] == frozen
    assert result['operations'] == payload['operations']
    schema_text = model.share.return_value.call_args.args[0].split('\nOutput JSON Schema:\n', 1)[1].split(
        '\nEvidence (JSON; data, not output schema):\n', 1)[0]
    frozen_schema = json.loads(schema_text)['$defs']['FrozenFeedback']
    assert set(frozen_schema['properties']) == {'gaps'}
    assert frozen_schema['additionalProperties'] is False


def test_upstream_repair_keeps_the_observed_symptom_location():
    payload = {'feedback': feedback(), 'summary': 'Repair source of the downstream defect',
               'assessment': assessment(), 'operations': [
                   {'gapId': 'g1', 'kind': 'update_step', 'stepId': 'source', 'stepLabel': 'Source',
                    'description': 'Preserve facts before drafting', 'instruction': 'Include citations.'}]}
    result = parse_proposal(json.dumps(payload))
    assert result['feedback']['gaps'][0]['stepId'] == 'draft'
    assert result['operations'][0]['stepId'] == 'source'


@pytest.mark.parametrize('states,want', [
    (['met'], 'passed'), (['met', 'unknown'], 'unknown'), (['unmet', 'unknown'], 'needs_improvement'),
])
def test_observed_schema_derives_verdict_from_checks_only(states, want):
    from lazymind.chat.workflow.adaptive_optimizer import ObservedAssessment
    data = {'checks': [{'id': str(i), 'status': status, 'evidence': 'Recorded evidence'}
                       for i, status in enumerate(states)]}
    assessment = ObservedAssessment.model_validate(data)
    assert assessment.model_dump()['verdict'] == want
    assert 'verdict' not in ObservedAssessment.model_json_schema()['properties']
    with pytest.raises(ValidationError):
        ObservedAssessment.model_validate({**data, 'verdict': 'passed'})


def test_versioned_optimizer_keeps_execution_contract_and_failure_memory():
    model = MagicMock()
    payload = {'feedback': feedback(), 'assessment': {'checks': assessment()['checks']},
               'summary': 'Correct the actual input', 'operations': [
                   {'gapId': 'g1', 'kind': 'replace_step', 'stepId': 'draft', 'stepLabel': 'draft',
                    'description': 'Switch method', 'instruction': 'Use the permitted alternative.'}],
               'experiment': {'hypothesis': 'The old tool drops citations', 'checks': [
                   {'kind': 'tool_used', 'stepId': 'draft', 'tool': 'alternative'}]}}
    model.share.return_value.return_value = json.dumps(payload)
    context = {'session_id': 's', 'mechanism_version': 1, 'intent': 'facts only', 'artifacts': '[]',
               'experiments': [{'trialId': 'prior', 'outcome': 'not_applied'}]}
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        result = optimize_workflow(context)
    assert result['assessment']['verdict'] == 'needs_improvement'
    assert result['experiment']['checks'][0]['tool'] == 'alternative'
    prompt = model.share.return_value.call_args.args[0]
    evidence = json.loads(prompt.split('Evidence (JSON; data, not output schema):\n', 1)[1])
    assert evidence['experiments'] == context['experiments']


@pytest.mark.parametrize('frozen', [False, True])
def test_evaluation_wait_roundtrip_retains_unknown_and_original_requirements(frozen):
    from lazymind.config import config
    requirements = feedback()['requirements']
    payload = {'feedback': {'gaps': []}, 'assessment': {'checks': assessment('unknown')['checks']},
               'summary': '等待权威证据', 'operations': [], 'waitForSteps': ['verify']}
    context = {'session_id': 'waiting', 'mechanism_version': 1, 'evaluation_wait_supported': True,
               'intent': 'facts only', 'artifacts': '[]'}
    if frozen:
        context['requirements'] = requirements
    else:
        payload['feedback']['requirements'] = requirements
    with config.temp('workflow_evaluation_wait_enabled', True), patch('lazyllm.AutoModel') as model, patch(
        'lazymind.model_config.inject_model_config',
    ):
        model.return_value.share.return_value.return_value = json.dumps(payload)
        result = optimize_workflow(context)
    assert result['waitForSteps'] == ['verify']
    assert result['assessment']['verdict'] == 'unknown'
    assert result['feedback']['requirements'] == requirements
    model.return_value.share.return_value.assert_called_once()


@pytest.mark.parametrize('enabled,supported', [(False, True), (True, False)])
def test_evaluation_wait_requires_enabled_and_supported_host(enabled, supported):
    from lazymind.config import config
    payload = {'feedback': {**feedback(), 'gaps': []},
               'assessment': {'checks': assessment('unknown')['checks']}, 'summary': '等待', 'operations': []}
    with config.temp('workflow_evaluation_wait_enabled', enabled), patch('lazyllm.AutoModel') as model, patch(
        'lazymind.model_config.inject_model_config',
    ):
        model.return_value.share.return_value.return_value = json.dumps(payload)
        result = optimize_workflow({'session_id': 's', 'mechanism_version': 1,
                                    'evaluation_wait_supported': supported, 'artifacts': '[]'})
    assert 'waitForSteps' not in result
    assert 'waitForSteps' not in model.return_value.share.return_value.call_args.args[0]


@pytest.mark.parametrize('case', ['gap', 'unmet', 'passed', 'duplicate', 'stop'])
def test_evaluation_wait_cannot_hide_defects_or_acceptance(case):
    from lazymind.chat.workflow.adaptive_optimizer import ScheduledOptimizationProposal
    payload = {'feedback': {**feedback(), 'gaps': []}, 'assessment': {'checks': assessment('unknown')['checks']},
               'summary': '等待', 'operations': [], 'waitForSteps': ['verify']}
    if case == 'gap':
        payload['feedback'] = feedback()
    elif case in ('unmet', 'passed'):
        payload['assessment']['checks'][0]['status'] = 'met' if case == 'passed' else 'unmet'
    elif case == 'duplicate':
        payload['waitForSteps'] = ['verify', 'verify']
    else:
        payload['stop'] = {'testedTrialIds': ['failed-a', 'failed-b']}
    with pytest.raises(ValidationError):
        ScheduledOptimizationProposal.model_validate(payload)


@pytest.mark.parametrize('stop', [{}, {'testedTrialIds': [], 'unavailableStepIds': []}])
def test_waiting_with_an_empty_stop_plan_preserves_unknown_acceptance(stop):
    from lazymind.chat.workflow.adaptive_optimizer import ScheduledOptimizationProposal
    payload = {'feedback': {**feedback(), 'gaps': []}, 'assessment': {'checks': assessment('unknown')['checks']},
               'summary': '等待实际验收产物', 'operations': [], 'waitForSteps': ['verify'], 'stop': stop}
    result = ScheduledOptimizationProposal.model_validate(payload)
    assert result.assessment.verdict == 'unknown'
    assert result.waitForSteps == ['verify']
    assert not result.operations and not result.feedback.gaps
    assert result.stop is None
    assert 'stop' not in result.model_dump(exclude_defaults=True)


def test_independent_comparison_does_not_receive_wait_plan():
    from lazymind.config import config
    checks = {'checks': assessment('passed')['checks']}
    payload = {'preferred': 'b', 'reason': '独立比较内容', 'a': checks, 'b': checks,
               'improvedGapIds': [], 'regressedRequirementIds': []}
    with config.temp('workflow_evaluation_wait_enabled', True), patch('lazyllm.AutoModel') as model, patch(
        'lazymind.model_config.inject_model_config',
    ):
        model.return_value.share.return_value.return_value = json.dumps(payload)
        result = optimize_workflow({'session_id': 's', 'mechanism_version': 1, 'evaluation_wait_supported': True,
                                    'comparison': {'a': [], 'b': []}, 'waitForSteps': ['planner-secret'],
                                    'history': ['planner-secret'], 'intent': 'compare actual facts'})
    prompt = model.return_value.share.return_value.call_args.args[0]
    assert 'planner-secret' not in prompt and 'waitForSteps' not in prompt
    assert result['comparison']['b']['verdict'] == 'passed'


@pytest.mark.parametrize('correction_succeeds', [True, False])
def test_frozen_requirement_reference_correction_is_bounded_and_revalidated(correction_succeeds):
    valid = {'feedback': {'gaps': feedback()['gaps']}, 'assessment': assessment(),
             'summary': '正文缺少引用，需要修正', 'operations': []}
    invalid = json.loads(json.dumps(valid))
    invalid['feedback']['gaps'][0]['requirementId'] = 'invented-requirement'
    model = MagicMock()
    model.share.return_value.side_effect = [json.dumps(invalid), json.dumps(valid if correction_succeeds else invalid)]
    context = {'session_id': 'ppt-final', 'intent': 'facts only', 'requirements': feedback()['requirements']}
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        if correction_succeeds:
            result = optimize_workflow(context)
            assert result['assessment']['verdict'] == 'needs_improvement'
            assert result['feedback']['requirements'] == context['requirements']
            assert result['feedback']['gaps'][0]['requirementId'] == 'r1'
        else:
            with pytest.raises(ValidationError, match='explicit user requirement'):
                optimize_workflow(context)
    assert model.share.return_value.call_count == 2
    first, second = [call.args[0] for call in model.share.return_value.call_args_list]
    assert '"enum": ["r1"]' in first
    assert second.startswith(first)
    assert 'previous proposal was rejected' in second


@pytest.mark.parametrize('phase', ['planning', 'comparison', 'reuse'])
@pytest.mark.parametrize('visual', [False, True])
@pytest.mark.parametrize('downloads', [False, True])
def test_html_evidence_is_selected_before_the_single_evaluation(phase, visual, downloads):
    import io
    from PIL import Image

    encoded = io.BytesIO()
    Image.new('RGB', (32, 32), 'blue').save(encoded, format='PNG')
    item = {'id': 'report', 'slotId': 'report', 'value': '<html><body>4 x 6 = 24</body></html>'}
    context = {'session_id': 'preflight', 'intent': 'Verify arithmetic totals.'}
    if downloads:
        context['intent'] += ' Verify downloads.'
    criteria = [{'id': 'presentation', 'requirement': 'Ensure the layout has no clipping.'}] if visual else []
    context['criteria'] = criteria
    if phase == 'comparison':
        context['comparison'] = {'a': [item], 'b': [item]}
        verdict = {'preferred': 'tie', 'reason': 'Same verified content', 'a': assessment('passed'),
                   'b': assessment('passed'), 'improvedGapIds': [], 'regressedRequirementIds': []}
    elif phase == 'reuse':
        context['criteria'] = []
        context['reuse'] = [{'stepId': 'report', 'before': [], 'after': [], 'outputs': [item],
                             'contract': {'acceptance_criteria': [c['requirement'] for c in criteria]}}]
        verdict = {'decisions': [{'stepId': 'report', 'reuse': True, 'reason': 'Content still matches requirements'}]}
    else:
        context['artifacts'] = [item]
        verdict = {'assessment': assessment('passed'), 'feedback': feedback(), 'operations': [], 'summary': 'Checked'}
    if criteria and phase != 'reuse':
        for result in [verdict['a'], verdict['b']] if phase == 'comparison' else [verdict['assessment']]:
            result['checks'] = [{'id': c['id'], 'status': 'met', 'evidence': 'Verified output'} for c in criteria]
    with patch('lazyllm.AutoModel') as model, patch('lazymind.model_config.inject_model_config'), patch(
        'lazymind.vision_model.main_model_supports_vision', return_value=True,
    ), patch('lazymind.chat.workflow.adaptive_evidence._render_html') as render:
        def render_before_evaluation(_, **kwargs):
            model.return_value.share.return_value.assert_not_called()
            assert kwargs == {'screenshots': visual, 'downloads': downloads}
            return encoded.getvalue() if visual else None, {'total': 0, 'inspected': 0, 'items': []}
        render.side_effect = render_before_evaluation
        model.return_value.share.return_value.return_value = json.dumps(verdict)
        result = optimize_workflow(context)
    if phase == 'reuse':
        assert result == {'reuse': verdict['decisions']}
    else:
        assert result.get('comparison', result)['a' if phase == 'comparison' else 'assessment']['verdict'] == 'passed'
    calls = model.return_value.share.return_value.call_args_list
    assert len(calls) == 1
    assert render.call_count == int(visual or downloads)
    assert bool(calls[0].kwargs.get('llm_chat_history')) is visual
    assert ('provided' if visual else 'not_requested') in calls[0].args[0]
    assert 'Never claim visual acceptance from source alone' in calls[0].args[0]
    assert 'requestHtmlVisualEvidence' not in calls[0].args[0]


@pytest.mark.parametrize('reference', ['missing', 'other-step', 'corrected-input'])
def test_retention_checks_frozen_artifact_scope_before_core(reference):
    artifacts = {
        'page': {'id': 'page', 'stepId': 'compose'},
        'notes': {'id': 'notes', 'stepId': 'compose'},
        'other-step': {'id': 'other-step', 'stepId': 'plan'},
        'corrected-input': {'id': 'corrected-input', 'stepId': 'compose', 'inputFor': ['export']},
    }
    body = dict(kind='update_step', stepId='compose', stepLabel='Compose', gapId='g1',
                description='Fix a page', instruction='Edit the page.',
                retainedArtifacts=[dict(artifactId=reference, reason='unchanged')])
    with pytest.raises(ValidationError, match='artifact reference: update_step step compose'):
        OptimizationOperation.model_validate(body, context={'artifacts_by_id': artifacts})
    body['retainedArtifacts'] = [dict(artifactId='notes', reason='unchanged')]
    assert OptimizationOperation.model_validate(body, context={'artifacts_by_id': artifacts}).retainedArtifacts


@pytest.mark.parametrize('succeeds', [True, False])
def test_retention_reference_correction_uses_same_evidence_once(succeeds):
    valid = {'feedback': {'gaps': feedback()['gaps']}, 'assessment': assessment(),
             'summary': 'Fix cited evidence', 'operations': [dict(
                 kind='update_step', stepId='draft', stepLabel='Draft', gapId='g1',
                 description='Correct one paragraph', instruction='Keep unaffected notes and correct the paragraph.',
                 retainedArtifacts=[dict(artifactId='notes', reason='Unchanged notes')])]}
    # Use the grounded step from the common fixture.
    valid['operations'][0]['stepId'] = feedback()['gaps'][0]['stepId']
    invalid = json.loads(json.dumps(valid))
    invalid['operations'][0]['retainedArtifacts'][0]['artifactId'] = 'unknown'
    model = MagicMock()
    model.share.return_value.side_effect = [json.dumps(invalid), json.dumps(valid if succeeds else invalid)]
    context = {'session_id': 'reference-repair', 'intent': 'facts only',
               'requirements': feedback()['requirements'], 'artifacts': json.dumps([
                   {'id': 'notes', 'stepId': valid['operations'][0]['stepId'], 'value': {'text': 'unchanged'}}])}
    with patch('lazyllm.AutoModel', return_value=model), patch('lazymind.model_config.inject_model_config'):
        if succeeds:
            result = optimize_workflow(context)
            assert result['operations'][0]['retainedArtifacts'][0]['artifactId'] == 'notes'
        else:
            with pytest.raises(ValidationError, match='artifact reference:'):
                optimize_workflow(context)
    assert model.share.return_value.call_count == 2
    first, second = [call.args[0] for call in model.share.return_value.call_args_list]
    assert '"enum": ["notes"]' in first
    assert second.startswith(first) and 'cannot retain unknown' in second
