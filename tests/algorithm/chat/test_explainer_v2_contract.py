from concurrent.futures import ThreadPoolExecutor
from copy import deepcopy

import pytest
from pydantic import ValidationError

from lazymind.chat.service.explainer_v2.models import Brief, DEFAULT_AUDIENCE
from lazymind.chat.service.explainer_v2.storage import RunStore, affected_slides
from lazymind.chat.service.explainer_v2.validation import validate_deck


def source():
    return {'id': 's1', 'title': 'Source', 'text': '\n# Capacity\nCapacity is 512 MiB.\n# References\nAn unrelated section.'}


def fact():
    return {'claim_id': 'c1', 'statement': 'Capacity is 512 MiB.', 'source_id': 's1',
            'evidence_type': 'source_fact', 'locator': 'L3', 'quote': '512 MiB'}


def slide(sid='one', kind='point', **fields):
    return {'id': sid, 'kind': kind, 'title': 'How capacity changes', 'message': 'Capacity is 512 MiB.',
            'estimated_seconds': 60, 'speaker_notes': 'sample ' * 150, 'claim_ids': ['c1'],
            'visual': {'items': [{'id': 'a', 'label': 'Capacity'}]}, **fields}


def check(*slides, claims=None, sources=None, **brief):
    return validate_deck({'title': 'Example', 'slides': list(slides)}, brief={'topic': 'capacity', **brief},
                         sources=[source()] if sources is None else sources, evidence=[fact()] if claims is None else claims)


@pytest.mark.parametrize('audience', [None, {}, {'knowledge_level': None}, {'knowledge_level': '  '}, ' '])
def test_brief_defaults_and_preserves_frontend_preferences(audience):
    brief = Brief.model_validate({'topic': 'topic', 'audience': audience, 'purpose': 'explain',
                                 'takeaways': ['one'], 'sources': [source()], 'delivery': {'appendix': False}})
    assert brief.audience.knowledge_level == DEFAULT_AUDIENCE
    assert brief.purpose == 'explain' and brief.takeaways == ['one'] and not brief.delivery.appendix
    assert brief.sources[0].source_id == 's1' and brief.sources[0].text.startswith('\n')
    assert Brief.model_validate({'topic': 't'}).audience.knowledge_level == DEFAULT_AUDIENCE
    assert not check(slide(), duration_minutes=1)


def test_user_input_cannot_claim_paper_reference_identity():
    for forged in [{**source(), 'kind': 'paper'}, {**source(), 'id': 'current-paper'}]:
        with pytest.raises(ValidationError):
            Brief(topic='t', sources=[forged])


def test_dependency_checks_use_audience_and_earlier_explanations():
    deck = [slide('a', requires=['known', 'future'], introduces=['b']), slide('b', requires=['b', 'future']),
            slide('c', introduces=['future'])]
    issues = check(*deck, audience={'known': ['known']})
    assert [(i.slide_id, i.missing_link) for i in issues] == [('a', 'future')]


def test_citation_and_quantity_must_match_actual_passage():
    assert not check(slide(), claims=[{**fact(), 'locator': '# Capacity'}])
    for change, category in [({'source_id': 'fabricated'}, 'evidence'), ({'locator': 'L1-L99'}, 'evidence'),
                             ({'quote': 'unrelated section'}, 'evidence'),
                             ({'statement': '容量为512 GiB。'}, 'quantity')]:
        issues = check(slide(), claims=[{**fact(), **change}])
        assert len(issues) == 1 and issues[0].category == category
    assert not check(slide(), claims=[{'claim_id': 'c1', 'statement': 'Assume input A.', 'evidence_type': 'teaching_example'}], sources=[])
    bad = {**source(), 'locators': {'fabricated': 'not a source passage'}}
    assert check(slide(), claims=[{**fact(), 'locator': 'fabricated'}], sources=[bad])


def test_ids_steps_chart_quantity_and_explicit_process_edges():
    issues = check(slide(kind='chart', visual={'unit': 'GiB', 'items': [{'id': 'a', 'label': 'Observed', 'value': 512}]},
                         steps=[{'text': 'Look at the bar', 'highlight_ids': ['absent']}]))
    assert {i.category for i in issues} == {'quantity', 'visual'}
    v = {'nodes': [{'id': 'a', 'label': 'A'}, {'id': 'b', 'label': 'B'}], 'edges': [['a', 'b'], ['b', 'a']]}
    assert not check(slide(kind='process', visual=v))
    v['edges'] = [['a', 'x'], ['a', 'a'], ['a', 'a']]
    assert [i.target for i in check(slide(kind='process', visual=v))] == ['visual.edges[0]', 'visual.edges[2]']
    with pytest.raises(ValidationError):
        check(slide(kind='unregistered'))
    assert any(x.category == 'structure' for x in check(slide(), slide()))


def test_duration_distinguishes_assigned_seconds_and_actual_note_estimate():
    issues = check(slide(speaker_notes='Too short.'), duration_minutes=5)
    assert sorted((i.target, i.severity) for i in issues) == [('estimated_seconds', 'error'), ('speaker_notes', 'error')]


def test_owner_isolation_atomic_terminal_states_and_revision_rechecks(tmp_path):
    store = RunStore(tmp_path)
    run = store.create('alice', {'topic': 'example'}, [source()])
    deck = {'title': 'Example', 'slides': [slide('a', introduces=['base']), slide('b', requires=['base'], introduces=['next']),
                                           slide('c', requires=['next']), slide('d')]}
    for n, sl in enumerate(deck['slides']):
        sl['claim_ids'] = [str(n)]
    store.save('alice', run, 'deck', deck)
    store.save('alice', run, 'evidence', [])
    store.save('alice', run, 'checks-v0', {'old': True})
    for owner, rid in [('bob', run), ('alice', '../../state')]:
        with pytest.raises(FileNotFoundError):
            store.read(owner, rid, 'deck')
    with pytest.raises(ValueError):
        store.save('alice', run, '../escape', {})
    with pytest.raises(KeyError):
        store.derive('alice', run, 'absent')

    def end(target):
        try:
            getattr(store, target)('alice', run, '<html></html>' if target == 'finish' else 'cancelled')
            return target
        except ValueError:
            return None

    with ThreadPoolExecutor(2) as pool:
        winners = [w for w in pool.map(end, ['finish', 'cancel']) if w]
    assert len(winners) == 1
    child, recheck = store.derive('alice', run, 'a')
    assert recheck == ['a', 'b', 'c']
    assert store.read('alice', child, 'run')['parent_id'] == run
    with pytest.raises(FileNotFoundError):
        store.read('alice', child, 'checks-v0')
    changed = deepcopy(deck)
    changed['slides'][0]['message'] = 'Revised'
    store.save('alice', child, 'deck', changed)
    assert store.read('alice', run, 'deck') == deck
    store.fail('alice', child, 'not published')
    retry = store.resume('alice', child)
    assert store.read('alice', retry, 'deck') == changed and store.read('alice', retry, 'brief') == {'topic': 'example'}
    assert store.read('alice', retry, 'run')['parent_id'] == child
    with pytest.raises(FileNotFoundError):
        store.read('alice', retry, 'final.html')


def test_revision_rechecks_transitively_derived_claims():
    deck = {'slides': [slide('a', claim_ids=['first']), slide('b', claim_ids=['middle']), slide('c', claim_ids=['last'])]}
    assert affected_slides(deck, 'a', [{'claim_id': 'last', 'based_on': ['middle']},
                                        {'claim_id': 'middle', 'based_on': ['first']}]) == ['a', 'b', 'c']

def test_visual_values_fail_before_renderer_without_coercion():
    issues = check(slide(kind='chart', visual={'unit': 12, 'items': [
        {'id': 'a', 'label': 'Size', 'detail': ['bad'], 'value': 10 ** 1000}]}))
    assert {i.target for i in issues} == {'visual.unit', 'visual.items[0].detail', 'visual.items[0].value'}


def test_audit_evidence_before_outline_and_on_first_referring_slide():
    from lazymind.chat.service.explainer_v2.validation import validate_evidence
    source_row = {'id': 's1', 'title': 'Report', 'text': 'One paragraph about protocol S22. Capacity is 512 MiB.'}
    bad = [{**fact(), 'locator': 'S2'}]
    [early] = validate_evidence([source_row], bad)
    assert early.slide_id == '' and early.missing_link == 'S2' and '1 line(s)' in early.suggested_action
    [located] = check(slide('a'), slide('b'), sources=[source_row], claims=bad)
    assert located.slide_id == 'a' and located.missing_link == early.missing_link
    assert not validate_evidence([source_row], [{**fact(), 'locator': 'L1'}])


@pytest.mark.parametrize(('fields', 'location'), [
    ({'duration_minutes': 61}, ('duration_minutes',)),
    ({'topic': 'x' * 4001}, ('topic',)),
    ({'sources': [{**source(), 'id': str(i)} for i in range(9)]}, ('sources',)),
    ({'sources': [{**source(), 'text': 'a' * 200001}]}, ('sources', 0, 'text')),
])
def test_input_budgets_reject_instead_of_silently_truncating(fields, location):
    with pytest.raises(ValidationError) as error:
        Brief.model_validate({'topic': 'capacity', **fields})
    assert location in [entry['loc'] for entry in error.value.errors()]
    allowed = Brief.model_validate({'topic': 'x' * 4000, 'duration_minutes': 60,
                                    'sources': [{**source(), 'text': 'a' * 200000}]})
    assert len(allowed.sources[0].text) == 200000

@pytest.mark.parametrize(('words', 'severity'), [(50, 'error'), (105, 'error'), (130, 'warning'), (150, None),
                                                 (170, 'warning'), (195, 'error'), (250, 'error')])
def test_notes_duration_magnitude_controls_repair(words, severity):
    issues = check(slide(speaker_notes='example ' * words), duration_minutes=1)
    assert [i.severity for i in issues if i.target == 'speaker_notes'] == ([severity] if severity else [])


@pytest.mark.parametrize('termination', ['exit', 'kill'])
def test_crashed_process_run_can_resume_saved_checkpoint(tmp_path, termination):
    import os
    import signal
    import subprocess
    import sys
    child = subprocess.run([sys.executable, '-c', '''
import os, sys, signal
from lazymind.chat.service.explainer_v2.storage import RunStore
store = RunStore(sys.argv[1])
run = store.create('alice', {'topic': 'saved topic'}, [])
store.save('alice', run, 'deck', {'checkpoint': True})
print(run, flush=True)
if sys.argv[2] == 'kill':
    os.kill(os.getpid(), signal.SIGTERM)
os._exit(23)
''', str(tmp_path), termination], text=True, capture_output=True, timeout=30)
    killed = signal.SIGTERM if os.name == 'nt' else -signal.SIGTERM
    assert child.returncode == (23 if termination == 'exit' else killed), child.stderr
    run = child.stdout.strip()
    store = RunStore(tmp_path)
    retry = store.resume('alice', run)
    assert store.read('alice', run, 'run')['status'] == 'failed'
    assert 'execution' in store.read('alice', run, 'failure')['reason']
    assert store.read('alice', retry, 'deck') == {'checkpoint': True}
    assert store.read('alice', retry, 'run')['parent_id'] == run
    store.cancel('alice', retry)


def test_active_execution_cannot_be_resumed_and_terminal_releases_lease(tmp_path):
    from filelock import FileLock, Timeout
    store = RunStore(tmp_path)
    run = store.create('alice', {'topic': 'active'}, [])
    probe = FileLock(str(store.run_dir('alice', run) / '.execution.lock'))
    with pytest.raises(Timeout):
        probe.acquire(timeout=0)
    with pytest.raises(ValueError, match='active'):
        RunStore(tmp_path).resume('alice', run)
    assert store.read('alice', run, 'run')['status'] == 'running'
    store.cancel('alice', run)
    with probe.acquire(timeout=0):
        pass


def test_legacy_running_run_is_not_claimed(tmp_path):
    import json
    store = RunStore(tmp_path)
    run = store.create('alice', {'topic': 'legacy'}, [])
    path = store.run_dir('alice', run) / 'run.json'
    manifest = json.loads(path.read_text())
    manifest.pop('lease_version', None)
    path.write_text(json.dumps(manifest))
    with pytest.raises(ValueError):
        RunStore(tmp_path).resume('alice', run)
    assert store.read('alice', run, 'run')['status'] == 'running'
    store.cancel('alice', run)


def test_create_failure_releases_unpublished_execution_lease(tmp_path, monkeypatch):
    from filelock import FileLock
    from lazymind.chat.service.explainer_v2 import storage
    original = storage._json

    def fail_manifest(path, value):
        if path.name == 'run.json':
            raise OSError('simulated manifest write failure')
        original(path, value)

    monkeypatch.setattr(storage, '_json', fail_manifest)
    store = RunStore(tmp_path)
    with pytest.raises(OSError):
        store.create('alice', {'topic': 'test'}, [])
    assert not store._leases
    [brief] = list(tmp_path.rglob('brief.json'))
    assert not brief.with_name('run.json').exists()
    with FileLock(str(brief.with_name('.execution.lock'))).acquire(timeout=0):
        pass
