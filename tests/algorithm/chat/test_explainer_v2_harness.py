import asyncio
import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from lazymind.chat.service.explainer_v2 import harness, service
from lazymind.chat.service.explainer_v2.storage import RunStore


class Script:
    """Script stage outputs, preserving the real stage orchestration, checks, compiler and store."""
    def __init__(self, stop=None, broken_visual=False):
        self.stop = stop
        self.calls = []
        self.run_id = None
        self.broken_visual = broken_visual
        self.pages = [
            {'id': 's1', 'kind': 'point', 'title': 'A', 'message': 'A', 'requires': [], 'introduces': ['base'],
             'estimated_seconds': 20, 'claim_ids': ['one']},
            {'id': 's2', 'kind': 'point', 'title': 'B', 'message': 'B', 'requires': ['base'], 'introduces': [],
             'estimated_seconds': 20, 'claim_ids': ['two']},
            {'id': 's3', 'kind': 'point', 'title': 'C', 'message': 'C', 'requires': [], 'introduces': [],
             'estimated_seconds': 20, 'claim_ids': ['three']},
        ]

    def factory(self, request, store, run_id, notify):
        self.run_id = run_id
        return self

    def cancel(self, _):
        return None

    async def __call__(self, stage, task, schema):
        self.calls.append(stage)
        if self.stop and stage == self.stop[0]:
            raise self.stop[1]
        if stage == 'evidence':
            result = {'evidence': [{'claim_id': p['claim_ids'][0], 'statement': p['message'],
                                    'evidence_type': 'teaching_example'} for p in self.pages]}
        elif stage == 'outline':
            result = {'title': 'A three page talk', 'slides': self.pages}
        elif stage.startswith('review-'):
            context = json.loads(task[task.index('{'):])
            assert context['slide']['id'] not in {page['id'] for page in context['neighbors']}
            result = {'issues': []}
        else:
            sid = stage.split('-')[-1]
            page = next(p for p in self.pages if p['id'] == sid)
            result = dict(page, speaker_notes='speech ' * 50,
                          visual={'items': [] if self.broken_visual and sid == 's1' else [{'id': 'v', 'label': sid}]})
            if stage.startswith('revision-'):
                result['message'] = 'Requested revised message'
        return schema.model_validate(result)


def request(**context):
    return SimpleNamespace(document_context=context, conversation=SimpleNamespace(user_id='alice', conversation_id='reader'))


def generate(store, script, context, *, status='passed', calls=None):
    async def notify(msg):
        pass

    async def browser(path, reports):
        assert Path(path).read_text().startswith('<!doctype html>')
        if calls is not None:
            calls.append(path)
        return {'status': status, 'issues': []}

    return asyncio.run(harness.generate(request(**context), notify=notify, store=store,
                                        model_factory=script.factory, browser=browser))


BRIEF = {'explainer_brief': {'topic': 'A topic', 'duration_minutes': 1}}


def test_repair_rechecks_adjacent_narration_without_rewriting_neighbors(tmp_path):
    class BrokenLastPage(Script):
        async def __call__(self, stage, task, schema):
            result = await super().__call__(stage, task, schema)
            if stage == 'slide-s3':
                result.visual = {'items': []}
            return result
    script = BrokenLastPage()
    generate(RunStore(tmp_path), script, BRIEF)
    assert script.calls.count('review-s2') == 2
    assert script.calls.count('review-s1') == 1
    assert 'repair-s3' in script.calls
    assert 'repair-s2' not in script.calls


def test_author_review_and_repairs_receive_page_sequence_and_adjacent_narration(tmp_path):
    class NarrativeCheck(Script):
        async def __call__(self, stage, task, schema):
            if stage in ('slide-s2', 'review-s2', 'repair-s1', 'revision-s1'):
                payload, _ = json.JSONDecoder().raw_decode(task[task.index('{"brief":'):])
                context = payload['narrative_context']
                assert [p['id'] for p in context['plan']] == ['s1', 's2', 's3']
                if stage in ('slide-s2', 'review-s2'):
                    assert context['position'] == 2
                    assert context['previous']['id'] == 's1'
                    assert context['previous']['speaker_notes'].startswith('speech')
                    assert context['next']['id'] == 's3'
                else:
                    assert context['previous'] is None
                    assert context['next']['speaker_notes'].startswith('speech')
            result = await super().__call__(stage, task, schema)
            if stage == 'slide-s1':
                result.visual = {'items': []}
            return result
    store, script = RunStore(tmp_path), NarrativeCheck()
    generate(store, script, BRIEF)
    assert 'repair-s1' in script.calls
    generate(store, NarrativeCheck(), {'explainer_revision': {'run_id': script.run_id, 'slide_id': 's1', 'instruction': 'Clarify'}})


def test_author_repair_and_revision_reject_oversized_notes_at_submission(tmp_path):
    class BudgetCheck(Script):
        async def __call__(self, stage, task, schema):
            if stage.startswith(('slide-', 'repair-', 'revision-')):
                page = next(p for p in self.pages if p['id'] == stage.split('-')[-1])
                payload = dict(page, estimated_seconds=200, speaker_notes='speech ' * 100,
                               visual={'items': [{'id': 'v', 'label': 'test'}]})
                with pytest.raises(ValueError, match='Notes estimate'):
                    schema.model_validate(payload)
                payload['speaker_notes'] = 'speech ' * 50
                accepted = schema.model_validate(payload)
                assert accepted.estimated_seconds == 20
                assert payload['estimated_seconds'] == 200
            result = await super().__call__(stage, task, schema)
            if stage == 'slide-s1':
                result.visual = {'items': []}
            return result
    store = RunStore(tmp_path)
    first = BudgetCheck()
    generate(store, first, BRIEF)
    assert 'repair-s1' in first.calls
    revision = BudgetCheck()
    generate(store, revision, {'explainer_revision': {'run_id': first.run_id, 'slide_id': 's1', 'instruction': 'Clarify'}})
    assert 'revision-s1' in revision.calls


@pytest.mark.parametrize('wrong_slide', ['', 's2'])
def test_review_scope_is_rejected_at_tool_validation_for_local_correction(tmp_path, wrong_slide):
    class ScopeCheck(Script):
        async def __call__(self, stage, task, schema):
            if stage == 'review-s1':
                with pytest.raises(ValueError, match='slide_id=s1'):
                    schema.model_validate({'issues': [{'issue_id': 'global', 'slide_id': wrong_slide,
                        'target_kind': 'evidence', 'severity': 'warning', 'category': 'evidence',
                        'target': 'one', 'observation': 'Check this claim', 'suggested_action': 'Clarify'}]})
            return await super().__call__(stage, task, schema)
    generate(RunStore(tmp_path), ScopeCheck(), BRIEF)


def test_generated_repaired_and_revised_pages_cannot_expand_the_timed_outline(tmp_path):
    class Inflate(Script):
        async def __call__(self, stage, task, schema):
            result = await super().__call__(stage, task, schema)
            if stage.startswith(('slide-', 'repair-', 'revision-')):
                result.estimated_seconds = 200
            if stage == 'slide-s1':
                result.visual = {'items': []}
            return result
    store, first = RunStore(tmp_path), Inflate()
    generate(store, first, BRIEF)
    assert 'repair-s1' in first.calls
    assert [s['estimated_seconds'] for s in store.read('alice', first.run_id, 'deck')['slides']] == [20, 20, 20]
    revised = Inflate()
    generate(store, revised, {'explainer_revision': {'run_id': first.run_id, 'slide_id': 's1', 'instruction': 'Clarify'}})
    assert [s['estimated_seconds'] for s in store.read('alice', revised.run_id, 'deck')['slides']] == [20, 20, 20]


def test_resume_restores_authoritative_outline_timing_in_old_checkpoints(tmp_path):
    store, first = RunStore(tmp_path), Script(stop=('review-s1', ValueError('interrupted')))
    with pytest.raises(ValueError):
        generate(store, first, BRIEF)
    # Reproduce a checkpoint produced before authoring time allocations were locked.
    path = store.run_dir('alice', first.run_id) / 'deck.json'
    deck = json.loads(path.read_text())
    for slide in deck['slides']:
        slide['estimated_seconds'] = 200
    path.write_text(json.dumps(deck))
    retry = Script()
    generate(store, retry, {'explainer_resume_run_id': first.run_id})
    assert [s['estimated_seconds'] for s in store.read('alice', retry.run_id, 'deck')['slides']] == [20, 20, 20]


@pytest.mark.parametrize('error,terminal', [(ValueError('provider length'), 'failed'),
                                           (asyncio.CancelledError(), 'cancelled')])
def test_early_failure_or_cancellation_resumes_saved_stages_and_revalidates(tmp_path, error, terminal):
    store = RunStore(tmp_path)
    first = Script(stop=('slide-s2', error))
    with pytest.raises(type(error)):
        generate(store, first, BRIEF)
    assert store.read('alice', first.run_id, 'run')['status'] == terminal
    assert [s['id'] for s in store.read('alice', first.run_id, 'deck')['slides']] == ['s1']
    assert not (store.run_dir('alice', first.run_id) / 'final.html').exists()
    retry = Script()
    calls = []
    result = generate(store, retry, {'explainer_resume_run_id': first.run_id}, calls=calls)
    assert result['status'] == 'completed' and len(calls) == 1
    assert retry.calls == ['slide-s2', 'slide-s3', 'review-s1', 'review-s2', 'review-s3']
    assert store.read('alice', retry.run_id, 'run')['parent_id'] == first.run_id
    assert store.read('alice', retry.run_id, 'final.html') == result['html']
    with pytest.raises(ValueError, match='单独'):
        generate(store, Script(), {'explainer_resume_run_id': first.run_id, **BRIEF})


def test_browser_unavailable_retains_unpublished_candidate_and_resume_rechecks(tmp_path):
    store = RunStore(tmp_path)
    first = Script()
    with pytest.raises(ValueError, match='浏览器'):
        generate(store, first, BRIEF, status='unavailable')
    assert store.read('alice', first.run_id, 'checks-v0')['browser']['status'] == 'unavailable'
    assert not (store.run_dir('alice', first.run_id) / 'final.html').exists()
    retry = Script()
    generate(store, retry, {'explainer_resume_run_id': first.run_id})
    assert retry.calls == ['review-s1', 'review-s2', 'review-s3']


def test_repair_budget_is_capped_and_never_publishes_invalid_structure(tmp_path, monkeypatch):
    monkeypatch.setenv('LAZYMIND_EXPLAINER_REPAIR_ROUNDS', '99')
    store = RunStore(tmp_path)
    script = Script(broken_visual=True)
    calls = []
    with pytest.raises(ValueError, match='限定轮数'):
        generate(store, script, BRIEF, calls=calls)
    assert script.calls.count('repair-s1') == 2 and not calls
    assert not (store.run_dir('alice', script.run_id) / 'final.html').exists()
    assert store.read('alice', script.run_id, 'checks-v2')['issues'][0]['slide_id'] == 's1'


def test_single_page_revision_rechecks_dependents_and_resume_keeps_parent_immutable(tmp_path):
    store = RunStore(tmp_path)
    initial = Script()
    original = generate(store, initial, BRIEF)
    before = store.read('alice', initial.run_id, 'deck')
    script = Script()
    revision = {'explainer_revision': {'run_id': initial.run_id, 'slide_id': 's1', 'instruction': 'Clarify'}}
    with pytest.raises(ValueError, match='浏览器'):
        generate(store, script, revision, status='unavailable')
    assert script.calls == ['revision-s1', 'review-s1', 'review-s2', 'review-s3']
    retry = Script()
    result = generate(store, retry, {'explainer_resume_run_id': script.run_id})
    assert retry.calls == ['review-s1', 'review-s2', 'review-s3']
    assert result['status'] == 'completed'
    after = store.read('alice', retry.run_id, 'deck')
    assert after['slides'][0]['message'] == 'Requested revised message'
    assert after['slides'][1:] == before['slides'][1:]
    assert before == store.read('alice', initial.run_id, 'deck')
    assert original['html'] == store.read('alice', initial.run_id, 'final.html')


def test_stream_failure_has_terminal_failure_and_no_html(monkeypatch):
    from lazymind.chat.service.chat_request import ChatRequest

    async def fail(request, *, notify):
        raise ValueError('Interrupted before publication')

    monkeypatch.setattr(service, 'generate', fail)
    monkeypatch.setattr(service, 'feature_is_enabled', lambda *args: True)
    monkeypatch.setattr(service, 'inject_model_config', lambda *args: None)
    req = ChatRequest.model_validate({'message': {'query': 'topic'}, 'runtime': {},
                                      'conversation': {'session_id': 'stream-failure', 'conversation_id': 'stream-failure',
                                                       'user_id': 'alice', 'surface': 'knowledge_document_preview'},
                                      'document_context': {'technical_explainer': 'harness_v2', **BRIEF}})
    async def collect():
        response = service.stream(req, 'topic', asyncio.Semaphore(1), {}, {}, lambda *args: None)
        return [json.loads(chunk.removeprefix('data:').strip())['data'] async for chunk in response.body_iterator]

    frames = asyncio.run(collect())
    assert frames[-1]['runtime_event']['data']['status'] == 'failed'
    assert not any('<html' in str(f.get('text', '')) for f in frames)


def test_incomplete_parent_cannot_publish_partial_outline_as_revision(tmp_path):
    store = RunStore(tmp_path)
    parent = Script(stop=('slide-s2', ValueError('length')))
    with pytest.raises(ValueError):
        generate(store, parent, BRIEF)
    child = Script()
    with pytest.raises(ValueError, match='恢复'):
        generate(store, child, {'explainer_revision': {'run_id': parent.run_id, 'slide_id': 's1', 'instruction': 'edit'}})
    assert not child.calls and not (store.run_dir('alice', parent.run_id) / 'final.html').exists()


def test_pending_cancellation_after_browser_prevents_publish(tmp_path):
    store = RunStore(tmp_path)
    script = Script()
    async def notify(_):
        pass
    async def browser(*_):
        def cancel(_):
            raise harness.UserCancelledError('Cancel arrived during browser checks.')
        script.cancel = cancel
        return {'status': 'passed', 'issues': []}
    with pytest.raises(harness.UserCancelledError):
        asyncio.run(harness.generate(request(**BRIEF), notify=notify, store=store, model_factory=script.factory, browser=browser))
    assert store.read('alice', script.run_id, 'run')['status'] == 'cancelled'
    assert not (store.run_dir('alice', script.run_id) / 'final.html').exists()


def test_revision_repairs_only_flagged_dependents_and_records_changes(tmp_path):
    store = RunStore(tmp_path)
    first = Script()
    generate(store, first, BRIEF)
    before = store.read('alice', first.run_id, 'deck')['slides']
    class DependentReview(Script):
        async def __call__(self, stage, task, schema):
            if stage == 'review-s2' and stage not in self.calls:
                self.calls.append(stage)
                return schema.model_validate({'issues': [{'issue_id': 'implication', 'target_kind':'slide', 'slide_id': 's2', 'severity':'error',
                    'category':'dependency','target':'message','observation':'Changed premise is insufficient.',
                    'suggested_action':'Clarify the prerequisite on the revised page.'}]})
            result = await super().__call__(stage, task, schema)
            if stage == 'repair-s2':
                result.message = 'Dependent conclusion aligned'
            return result
    child = DependentReview()
    generate(store, child, {'explainer_revision': {'run_id': first.run_id, 'slide_id':'s1','instruction':'revise'}})
    assert 'repair-s1' not in child.calls and 'repair-s2' in child.calls and child.calls.count('review-s2') == 2
    assert store.read('alice', child.run_id, 'deck')['slides'][2] == before[2]
    assert store.read('alice', child.run_id, 'revision-changes') == {
        'target_slide_id': 's1', 'affected_slide_ids': ['s1', 's2'], 'changed_slide_ids': ['s1', 's2']}


def test_stage_caps_respect_account_format_fallback_and_smaller_static_limits():
    account = {'llm': {'max_output_tokens': '4K', 'static_params': {'temperature': 0.3}}}
    primary = harness._stage_config(account)
    assert primary['llm']['max_output_tokens'] == primary['llm']['static_params']['max_tokens'] == 4096
    assert account['llm']['static_params'] == {'temperature': 0.3}
    fallback = {'llm': {'max_output_tokens': 64000, 'static_params': {'max_completion_tokens': 1000}}}
    config = harness._stage_config(fallback, primary['llm']['max_output_tokens'])
    assert config['llm']['static_params']['max_completion_tokens'] == config['llm']['max_output_tokens'] == 1000
    assert harness._stage_config({})['llm']['max_output_tokens'] == 8192
    assert harness._stage_config({'llm': {'max_output_tokens': '16K'}}, 1500)['llm']['max_output_tokens'] == 1500


def test_model_stage_never_starts_retry_past_call_budget(tmp_path, monkeypatch):
    from lazymind.chat.service.chat_request import ChatRequest
    req = ChatRequest.model_validate({'message': {'query': 'topic'}, 'conversation': {'user_id': 'alice', 'session_id': 'v2-retry'}, 'runtime': {}})
    store = RunStore(tmp_path)
    run = store.create('alice', {}, [])
    async def notify(_):
        pass
    stage = harness.StageModel(req, store, run, notify)
    stage.calls = 63
    stage.cancel = lambda _: None
    class Executor:
        def create_agent(self, *args): return object()
        def _find_model_terminal(self, *args): return None
    class Invocation:
        def __init__(self, *args): pass
        async def stream(self, **kwargs):
            if False:
                yield
            raise RuntimeError('simulated provider failure')
    monkeypatch.setattr(harness.lazyllm, 'AutoModel', lambda **kw: object())
    monkeypatch.setattr(harness, 'AgentExecutor', Executor)
    monkeypatch.setattr(harness, 'AgentInvocation', Invocation)
    with pytest.raises(ValueError, match='预算'):
        asyncio.run(stage('review', 'review', harness.Review))
    assert stage.calls == 64 and store.read('alice', run, 'call-064')['status'] == 'failed'


@pytest.mark.parametrize(('configured', 'bounded'), [('5', 60), ('1800', 1800), ('9000', 7200)])
def test_elapsed_stage_budget_is_configurable_bounded_and_enforced(tmp_path, monkeypatch, configured, bounded):
    from lazymind.chat.service.chat_request import ChatRequest
    monkeypatch.setenv('LAZYMIND_EXPLAINER_MODEL_TIMEOUT_SECONDS', configured)
    req = ChatRequest.model_validate({'message': {'query': 'topic'},
        'conversation': {'user_id': 'alice', 'session_id': 'v2-deadline'}, 'runtime': {}})
    store = RunStore(tmp_path)
    run = store.create('alice', {}, [])
    async def notify(_):
        pass
    stage = harness.StageModel(req, store, run, notify)
    stage.cancel = lambda _: None
    assert stage.budget_seconds == bounded
    stage.started -= bounded + 1
    with pytest.raises(ValueError, match='预算'):
        asyncio.run(stage('review', 'review', harness.Review))
    assert stage.calls == 0
    store.cancel('alice', run)


def test_interrupted_multi_page_repair_keeps_every_finished_replacement(tmp_path):
    store = RunStore(tmp_path)
    class TwoRepairs(Script):
        async def __call__(self, stage, task, schema):
            if stage in ('review-s1','review-s2'):
                sid = stage.split('-')[1]
                self.calls.append(stage)
                return schema.model_validate({'issues': [{'issue_id': sid, 'target_kind':'slide', 'slide_id': sid, 'severity':'error',
                    'category':'review','target':'message','observation':'Needs clarification',
                    'suggested_action':'Clarify the message'}]})
            result = await super().__call__(stage, task, schema)
            if stage == 'repair-s1':
                result.message = 'First repair saved'
            return result
    first = TwoRepairs(stop=('repair-s2', ValueError('length')))
    with pytest.raises(ValueError, match='length'):
        generate(store, first, BRIEF)
    first_deck = store.read('alice', first.run_id, 'deck')
    assert [s['message'] for s in first_deck['slides']] == ['First repair saved', 'B', 'C']
    retry = Script()
    generate(store, retry, {'explainer_resume_run_id': first.run_id})
    assert retry.calls == ['review-s1','review-s2','review-s3']
    assert store.read('alice', retry.run_id, 'deck') == first_deck


@pytest.mark.parametrize('category', ['evidence', 'evidence_consistency', 'claim_boundary'])
def test_decorated_evidence_target_repairs_claim_and_rechecks_reporting_slide(tmp_path, category):
    class FixClaim(Script):
        async def __call__(self, stage, task, schema):
            if stage == 'evidence':
                result = await super().__call__(stage, task, schema)
                result.evidence[1].claim_id = 'C2'
                self.pages[1]['claim_ids'] = ['C2']
                return result
            if stage == 'review-s2' and stage not in self.calls:
                self.calls.append(stage)
                return schema.model_validate({'issues': [{'issue_id': 'bad-c2', 'target_kind':'evidence', 'slide_id': 's2',
                    'severity':'error','category':category,'target':'C2','observation':'Incorrect C2 wording',
                    'suggested_action':'Clarify the registered claim.'}]})
            if stage == 'repair-evidence-C2':
                self.calls.append(stage)
                return schema.model_validate({'claim_id': 'C2', 'statement': 'Corrected C2 wording.',
                                              'evidence_type': 'teaching_example'})
            return await super().__call__(stage, task, schema)
    store, script = RunStore(tmp_path), FixClaim()
    generate(store, script, BRIEF)
    assert script.calls.count('repair-evidence-C2') == 1 and script.calls.count('review-s2') == 2
    assert 'repair-s2' not in script.calls and store.read('alice', script.run_id, 'evidence')[1]['statement'] == 'Corrected C2 wording.'


@pytest.mark.parametrize(('target', 'expected'), [('C2','C2'),('evidence C20','C20'),('C2 and C20',None),
                                                 ('evidence C200',None),('claim_id', None)])
def test_target_does_not_guess_from_similar_ids_or_observation(target, expected):
    issue = {'category':'evidence','target':target,'observation':'C2 may be wrong'}
    assert harness._evidence_target(issue, {'C2','C20'}) == expected
    if not target.startswith('evidence '):
        assert harness._evidence_target({**issue, 'category':'structure'}, {'C2','C20'}) is None


def test_explicit_evidence_path_is_located_despite_free_form_review_category():
    assert harness._evidence_target({'category': 'claim_boundary', 'target': 'evidence.infer-merge-mechanism'},
                                    {'infer-merge-mechanism'}) == 'infer-merge-mechanism'

def test_explicit_page_target_never_alters_correct_evidence(tmp_path):
    class MisusedExample(Script):
        async def __call__(self, stage, task, schema):
            if stage == 'review-s1' and stage not in self.calls:
                self.calls.append(stage)
                return schema.model_validate({'issues': [{'issue_id':'misused-example','slide_id':'s1',
                    'severity':'error', 'category':'evidence_consistency','target':'one','target_kind':'slide',
                    'observation':'Page presents the correct teaching example one as an observation.',
                    'suggested_action':'Label the example in speaker_notes.'}]})
            result = await super().__call__(stage, task, schema)
            if stage == 'repair-s1':
                result.speaker_notes = 'Hypothetical example. ' + result.speaker_notes
            return result
    store, script = RunStore(tmp_path), MisusedExample()
    generate(store, script, BRIEF)
    assert 'repair-s1' in script.calls and 'repair-evidence-one' not in script.calls
    assert store.read('alice', script.run_id, 'evidence')[0]['evidence_type'] == 'teaching_example'
    assert store.read('alice', script.run_id, 'deck')['slides'][0]['speaker_notes'].startswith('Hypothetical')


def test_new_review_requires_explicit_target_kind_but_old_issues_still_resolve():
    from pydantic import ValidationError
    entry = {'issue_id':'id','slide_id':'s1','severity':'error','category':'evidence','target':'C2',
             'observation':'Review the example.', 'suggested_action':'Check source.'}
    with pytest.raises(ValidationError):
        harness.Review.model_validate({'issues':[entry]})
    assert harness._evidence_target(entry, {'C2'}) == 'C2'
    assert harness._evidence_target({**entry,'target_kind':'slide'}, {'C2'}) is None
    assert harness._evidence_target({**entry,'target_kind':'evidence','target':'unknown'}, {'C2'}) is None


@pytest.mark.parametrize('parent_status', ['failed', 'cancelled'])
def test_complete_unpublished_parent_allows_local_revision_and_reviews_every_page(tmp_path, parent_status):
    store = RunStore(tmp_path)
    parent = Script()
    if parent_status == 'failed':
        with pytest.raises(ValueError, match='浏览器'):
            generate(store, parent, BRIEF, status='unavailable')
    else:
        parent.stop = ('review-s2', asyncio.CancelledError())
        with pytest.raises(asyncio.CancelledError):
            generate(store, parent, BRIEF)
    orig = store.read('alice', parent.run_id, 'deck')
    rev = {'explainer_revision': {'run_id': parent.run_id,'slide_id':'s2','instruction':'Clarify second page'}}
    child = Script()
    assert generate(store, child, rev)['status'] == 'completed'
    assert child.calls == ['revision-s2','review-s1','review-s2','review-s3']
    assert store.read('alice', child.run_id, 'revision-changes')['changed_slide_ids'] == ['s2']
    assert store.read('alice', parent.run_id, 'run')['status'] == parent_status
    assert store.read('alice', parent.run_id, 'deck') == orig
    assert store.read('alice', child.run_id, 'outline') == store.read('alice', parent.run_id, 'outline')


def test_failed_parent_revision_never_rewrites_outside_page_to_pass_gate(tmp_path):
    store = RunStore(tmp_path)
    parent = Script()
    with pytest.raises(ValueError, match='浏览器'):
        generate(store, parent, BRIEF, status='unavailable')
    class OutsideIssue(Script):
        async def __call__(self, stage, task, schema):
            if stage == 'review-s3':
                self.calls.append(stage)
                return schema.model_validate({'issues': [{'issue_id':'outside','slide_id':'s3','severity':'error',
                      'target_kind':'slide','category':'review','target':'message','observation':'Unresolved limitation',
                      'suggested_action':'Correct this slide'}]})
            return await super().__call__(stage, task, schema)
    child = OutsideIssue()
    with pytest.raises(ValueError, match='s3 Unresolved limitation'):
        generate(store, child, {'explainer_revision': {'run_id':parent.run_id,'slide_id':'s2','instruction':'clarify'}})
    assert 'repair-s3' not in child.calls
    assert not (store.run_dir('alice', child.run_id) / 'final.html').exists()


def test_evidence_repair_tool_rejects_invalid_candidate_before_commit_and_allows_pending_others(tmp_path):
    from pydantic import ValidationError

    store = RunStore(tmp_path)
    snapshots = []

    class RepairScript(Script):
        async def __call__(self, stage, task, schema):
            if stage == 'review-s1' and stage not in self.calls:
                self.calls.append(stage)
                return schema.model_validate({'issues': [
                    {'issue_id':'fix-'+key, 'slide_id':'s1','severity':'error','category':'evidence',
                     'target':key,'target_kind':'evidence','observation':'Correct the citation.',
                     'suggested_action':'Use the supplied text.'} for key in ['one', 'two']]})
            if stage in ('repair-evidence-one','repair-evidence-two'):
                self.calls.append(stage)
                cid = stage.removeprefix('repair-evidence-')
                saved = store.read('alice', self.run_id, 'evidence')
                fields = {'claim_id':cid,'statement':'Only one line.','evidence_type':'source_fact',
                          'source_id':'source-1','locator':'L1','quote':'Only one line.'}
                for key, value in [('based_on',['source-1:L1-L4']),('based_on',[cid]),('claim_id','swapped'),
                                   ('source_id','invented'),('locator','L1-L4'),('quote','wrong quote')]:
                    with pytest.raises(ValidationError):
                        schema.model_validate({**fields,key:value})
                assert store.read('alice', self.run_id, 'evidence') == saved
                snapshots.append(saved)
                return schema.model_validate({**fields,'based_on':['three']})
            return await super().__call__(stage, task, schema)

    # A failed old run can contain multiple invalid entries: each can be repaired
    # on its own even though another bad entry remains in the persisted snapshot.
    parent = Script()
    with pytest.raises(ValueError):
        generate(store, parent, {**BRIEF, 'explainer_brief': {**BRIEF['explainer_brief'],
                 'sources':[{'id':'source-1','title':'Source','text':'Only one line.'}]}}, status='unavailable')
    parent_path = store.run_dir('alice', parent.run_id)
    records = store.read('alice', parent.run_id, 'evidence')
    for record in records[:2]:
        record['based_on'] = ['missing-old-claim']
    (parent_path/'evidence.json').write_text(json.dumps(records))
    script = RepairScript()
    result = generate(store, script, {'explainer_resume_run_id': parent.run_id})
    assert result['status'] == 'completed'
    assert snapshots[0] == records
    assert snapshots[1][0]['based_on'] == ['three'] and snapshots[1][1]['based_on'] == ['missing-old-claim']
    assert store.read('alice', parent.run_id, 'evidence') == records
