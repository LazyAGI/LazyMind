"""Explicit input-conflict evidence; never infer workflow state from prose."""
import ast
import json


CONFLICT_CODE = 'WORKFLOW_INPUT_CONFLICT'
CONFLICT_TOOL = 'report_workflow_input_conflict'

AUTHORING_CONSISTENCY = '''
## Cross-stage data consistency
When stages interpret the same source records, establish their interpretation once in the
first relevant stage's declared output: source facts, units, scope/completeness of records,
justified derivations, explicitly labelled assumptions, and genuinely unresolved inputs.
Every dependent stage must declare and read that output. Do not independently invent
different missing-value policies in different step prompts. Distinguish unreported, zero,
not applicable, and values derivable from the supplied constraints. Neither universally
replace omissions with zero nor require an explicit zero when the supplied records and
constraints determine it. An unresolved material ambiguity must remain unresolved for
all stages or be clarified; a verifier may not silently adopt a different assumption.
Keep task-specific values in runtime inputs, never in reusable instructions.
Independent verification must recompute from original evidence under the same disclosed
interpretation, then compare ALL user-visible upstream outputs. Independence means fresh
calculation, not a different factual basis. Do not author 'correct errors only in the final
report' as successful verification. If a persisted input needs correction, the verifier
must report_workflow_input_conflict with its exact input key, source evidence and required
correction, then stop. The main agent repairs the producing step through Runtime's existing
rewind/retry frontier and runs affected downstream stages and independent verification again.
Do not give a verifier write access to another step's outputs, create graph cycles, publish
competing corrected copies, or declare consistency before the selected upstream outputs agree.
'''

EXECUTION_CONSISTENCY = '''
Preserve the input record interpretation established upstream. Distinguish known facts,
derivations, assumptions, and genuinely missing evidence; do not add stricter missing-value
rules or silently resolve an upstream unknown with a new assumption. Independently recompute
when asked to verify, then compare the actual selected input artifacts. If an upstream artifact
is wrong or its interpretation must change, call report_workflow_input_conflict with the exact
declared input key, original-source evidence, and required correction, then stop. Do not save
a corrected downstream copy and claim the workflow is consistent. Only the producing step may
revise that artifact through the normal rewind/retry path. Do not report a conflict for harmless
formatting differences, or mere lack of evidence: preserve uncertainty and request essential
clarification using the existing input mechanism. Never invent missing facts to obtain a pass.
An own_prior_output_for_revision binding is a read-only snapshot of THIS step's earlier
output, not an upstream authority. Its known defects are the reason for the current revision.
Correct them into this step's declared outputs under the current authoritative inputs and
runtime instructions; do not report an upstream conflict against that snapshot itself.
'''


def input_conflict_failure(ctx):
    """Recover explicit reports from this attempt's durable tool results, including resume."""
    if ctx.agent_type != 'workflow_step':
        return ''
    reports = list(ctx.params.get('_reported_input_conflicts') or [])
    for step in ctx.db.load_steps(ctx.task_id) if ctx.db is not None else []:
        if step.get('role') != 'tool':
            continue
        for result in (step.get('content') or {}).get('tool_results') or []:
            if result.get('name') != CONFLICT_TOOL:
                continue
            payload = result.get('result')
            if isinstance(payload, str):
                try:
                    payload = json.loads(payload)
                except ValueError:
                    try:
                        payload = ast.literal_eval(payload)
                    except (SyntaxError, ValueError):
                        continue
            if isinstance(payload, dict) and payload.get('ok') is True:
                payload = payload.get('value')
            if not isinstance(payload, dict) or payload.get('status') != 'input_conflict':
                continue
            report = payload.get('conflict')
            if isinstance(report, dict) and report not in reports:
                reports.append(report)
    if not reports:
        return ''
    return CONFLICT_CODE + ': ' + json.dumps(reports, ensure_ascii=False)
