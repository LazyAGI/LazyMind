"""Exercise elapsed-time budgets without wall-clock sleeps or live models."""
import asyncio
import hashlib
import json
from unittest.mock import MagicMock

import pytest
from fastapi import HTTPException

from lazymind.chat.workflow import evaluation_budget as budget


def test_model_transport_gets_remaining_shared_deadline(monkeypatch):
    now = [100.0]
    monkeypatch.setattr(budget, 'monotonic', lambda: now[0])
    with budget.evaluation_budget(295):
        now[0] += 15
        options = budget.model_call_options()
        assert options['timeout'] == 180
        assert options['call_control'].deadline == 295
        now[0] += 150
        # A subsequent correction cannot reset the outer evaluation budget.
        assert budget.model_call_options()['timeout'] == 130
        now[0] += 130
        with pytest.raises(budget.EvaluationTimeout):
            budget.model_call_options()
    assert budget.remaining_seconds(45) == 45


@pytest.mark.parametrize('elapsed,success', [(142, True), (296, False)])
def test_route_keeps_slow_valid_evaluation_and_rejects_late_result(monkeypatch, elapsed, success):
    from lazymind.chat.api.workflow_routes import WorkflowOptimizeRequest, workflow_optimize

    now = [0.0]
    monkeypatch.setattr(budget, 'monotonic', lambda: now[0])

    def evaluate(context):
        assert 'timeout_seconds' not in context
        assert budget.remaining_seconds(300) == 295
        now[0] += elapsed
        return {'summary': 'Verified'}

    monkeypatch.setattr('lazymind.chat.workflow.adaptive_optimizer.optimize_workflow', evaluate)
    req = WorkflowOptimizeRequest(session_id='s', step_id='final', result='completed',
                                  intent='Check results', workflow_yaml='', state_yaml='', artifacts='[]')
    if success:
        assert asyncio.run(workflow_optimize(req)) == {'summary': 'Verified'}
    else:
        with pytest.raises(HTTPException) as error:
            asyncio.run(workflow_optimize(req))
        assert error.value.status_code == 504
        assert error.value.detail['code'] == 'WORKFLOW_OPTIMIZER_TIMEOUT'


def test_expired_evidence_preparation_never_starts_model(monkeypatch):
    from lazymind.chat.workflow.adaptive_optimizer import optimize_workflow

    now = [0.0]
    monkeypatch.setattr(budget, 'monotonic', lambda: now[0])
    model = MagicMock()
    monkeypatch.setattr('lazyllm.AutoModel', model)
    monkeypatch.setattr('lazymind.model_config.inject_model_config', lambda _: None)

    def prepare(evidence, **kwargs):
        now[0] += 296
        return evidence, []

    monkeypatch.setattr('lazymind.chat.workflow.adaptive_evidence.prepare_adaptive_evidence', prepare)
    with budget.evaluation_budget(295), pytest.raises(budget.EvaluationTimeout):
        optimize_workflow({'session_id': 's', 'artifacts': json.dumps([])})
    model.return_value.share.return_value.assert_not_called()


def test_renderer_uses_remaining_budget_and_preserves_timeout_type(monkeypatch, tmp_path):
    from lazymind.chat.workflow.adaptive_evidence import prepare_adaptive_evidence
    from lazymind.chat.workflow.external_ppt_tools import ExternalToolError

    now = [0.0]
    monkeypatch.setattr(budget, 'monotonic', lambda: now[0])
    monkeypatch.setattr('lazymind.chat.workflow.external_ppt_tools._cli', lambda **_: ('node', tmp_path / 'render.mjs'))

    def render(command, timeout):
        assert timeout == 12
        now[0] += timeout
        raise ExternalToolError('RENDER_TIMEOUT', 'Renderer timed out')

    monkeypatch.setattr('lazymind.chat.workflow.external_ppt_tools._run', render)
    file = tmp_path / 'page.html'
    file.write_text('<html>Saved output</html>')
    artifact = {'value': {'path': str(file)},
                'content': {'path': str(file), 'sha256': hashlib.sha256(file.read_bytes()).hexdigest()}}
    with budget.evaluation_budget(12), pytest.raises(budget.EvaluationTimeout):
        prepare_adaptive_evidence({'artifacts': [artifact]}, workspace=str(tmp_path), render_html=True)
