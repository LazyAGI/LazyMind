"""Keep chat evidence prefixes within one shared character budget."""
from types import SimpleNamespace

import pytest

from lazymind.chat.engine.tools import kb


def block(text, group='block', **metadata):
    return SimpleNamespace(text=text, group=group, metadata=metadata, uid='node')


@pytest.fixture
def search(monkeypatch):
    monkeypatch.setattr(kb, 'is_model_role_available', lambda role: True)
    monkeypatch.setattr(kb, '_ensure_kb_search_runtime', lambda **kwargs: ([], None, None))
    monkeypatch.setattr(kb.lazyllm, 'globals', {'agentic_config': {}})

    def run(nodes):
        monkeypatch.setattr(kb, 'search_kb', lambda *args, **kwargs: nodes)
        return kb.KBToolkit(kb_scope=['inherited']).kb_search('evidence')

    return run


def test_short_hit_recovers_evidence_in_rank_order_without_changing_other_callers(search):
    first = 'a' * 1210 + 'text encoder' + 'b' * 100
    second = 'b' * 1660
    third = '短' * 1173
    nodes = [block(s) for s in (first, second, third)]
    legacy = kb._serialize_kb_result(nodes)
    assert legacy['items'][0]['text'] == first[:1200] + '...'
    expected = [first[:1227] + '...', second[:1200] + '...', third]
    actual = search(nodes)
    assert [item['text'] for item in actual['items']] == expected
    legacy['items'][0]['text'] = expected[0]
    assert actual == legacy
    assert nodes[0].text == first


def test_bounded_allocation_passes_unspent_characters_to_next_block(search):
    nodes = [block('甲' * 1201), block('乙' * 1800), block('丙' * 1400), block('丁' * 800)]
    assert [item['text'] for item in search(nodes)['items']] == [
        '甲' * 1201, '乙' * 1500 + '...', '丙' * 1299 + '...', '丁' * 800,
    ]


def test_images_never_donate_or_take_text_capacity(search, monkeypatch):
    monkeypatch.setattr(kb, 'static_file_url_from_any', lambda path: '/static-files/photo.jpg')
    raw = [block('x' * 1800), block('photo.jpg', 'image'), block('caption', source_path='/images/photo.jpg')]
    assert search(raw) == kb._serialize_kb_result(raw)


def test_single_and_hidden_results_do_not_change_visible_budget(search):
    long = block('a' * 1650)
    for nodes in ([long], [long] * 50 + [block('short')], [], [long, {'text': 'short'}, None]):
        assert search(nodes) == kb._serialize_kb_result(nodes)
