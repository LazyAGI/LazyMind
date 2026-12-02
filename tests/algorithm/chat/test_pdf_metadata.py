from lazymind.chat.service.pdf_metadata import extract_front_matter


def test_rechecks_missing_fields_on_relevant_pages_and_discards_unsupported_values():
    title = '从边界危机到霸权重构:科恩与霍尔的道德恐慌与媒体研究范式转换'
    pages = [title + '\n黄典林\n内容提要\n科恩和霍尔等人的研究。\n关键词\n'
             '道德恐慌\n引言\n研究者出版于\n1964\n年的《理解媒介》\nCNKI',
             '新闻与传播研究\n2020\n年第\n6\n期', '无关的实验和结果。', '参考文献\n其他作者']
    calls = []

    def recognize(text, missing):
        calls.append((text, missing))
        if not missing:
            return dict(kind='paper', title=title, authors=['CNKI'], abstract='', year=1964, venue='未知期刊')
        return dict(kind='paper', title='改写', authors=['黄典林'], abstract='科恩和霍尔等人的研究。',
                    year=2020, venue='新闻与传播研究')

    result = extract_front_matter('\f'.join(pages), recognize)
    assert result == dict(kind='paper', title=title, authors=['黄典林'], abstract='科恩和霍尔等人的研究。',
                          year=2020, venue='新闻与传播研究', doi='', arxiv_id='')
    assert len(calls) == 2
    assert calls[1] == ('\f'.join(pages[:2]), ('authors', 'abstract', 'year', 'venue'))
    assert '其他作者' not in calls[0][0]


def test_rejects_mixed_title_and_keeps_uncertain_fields_empty():
    pages = 'Journal of Evidence 4 (2024)\nPrinted Paper\nAda Example\nAbstract\nVerified result.'
    calls = []

    def recognize(text, missing):
        calls.append(missing)
        return dict(kind='paper', title='Printed Paper Ada Example', authors=['Ada Example'],
                    abstract='Invented result.', year=2024, venue='Journal of Evidence')

    result = extract_front_matter(pages, recognize)
    assert result['title'] == result['abstract'] == ''
    assert result['authors'] == ['Ada Example'] and result['year'] == 2024
    assert calls == [(), ('title', 'abstract')]


def test_complete_printed_fields_need_one_pass_and_support_spaced_chinese_byline():
    title = '“黄金时代”的另类叙事：英国媒介社会学的越轨研究与跨洋对话'
    text = ('《示例期刊》2025 年第 7 期\n［本文提要］媒介社会学思想史。\n［关键词］媒介社会学\n'
            '“黄金时代” 的另类叙事：\n英国媒介社会学的越轨研究与跨洋对话\n白红义　王　越')
    calls = []

    def recognize(text, missing):
        calls.append(missing)
        return dict(kind='paper', title=title, authors=['白红义', '王越'], abstract='媒介社会学思想史。',
                    year=2025, venue='示例期刊')

    result = extract_front_matter(text, recognize)
    assert result['title'] == title and result['authors'] == ['白红义', '王越']
    assert calls == [()]


def test_image_masthead_uses_configured_vision_and_drops_unprinted_fields(monkeypatch):
    import base64
    import json
    from io import BytesIO
    from pathlib import Path
    from PIL import Image, ImageDraw
    from lazymind.chat.engine import attachment_reader
    from lazymind.chat.service.pdf_metadata import recognize_page_images

    image = Image.new('RGB', (512, 80), 'white')
    ImageDraw.Draw(image).text((10, 10), 'Journal of Alpine Studies', fill='black')
    encoded = BytesIO()
    image.save(encoded, format='JPEG')
    paths = []

    def recognize(path, instruction):
        assert 'masthead' in instruction
        assert Path(path).read_bytes() == encoded.getvalue()
        paths.append(path)
        return json.dumps(dict(kind='paper', evidence='Journal of Alpine Studies', venue='Journal of Alpine Studies',
                               authors=['CNKI'], title='Guessed title', doi='10.1234/cited'))

    monkeypatch.setattr(attachment_reader, 'extract_image_description', recognize)
    monkeypatch.setattr('lazymind.model_config.inject_model_config', lambda config: None)
    result = recognize_page_images([base64.b64encode(encoded.getvalue()).decode()],
                                   '2025 年第 7 期\nReferences:\n10.1234/cited', {})
    assert result == {'kind': 'paper', 'venue': 'Journal of Alpine Studies'}
    assert paths and not Path(paths[0]).exists()


def test_recognition_retry_uses_previously_verified_venue_to_check_publication_year():
    def recognize(text, missing):
        if not missing:
            return dict(kind='paper', title='Early Results', authors=['Ada Example'],
                        abstract='Preliminary results.', venue='Nature')
        return dict(kind='paper', year=2024)

    result = extract_front_matter('Nature 12 (2024)\nEarly Results\nAda Example\nAbstract\nPreliminary results.',
                                  recognize)
    assert result['year'] == 2024


def test_retry_byline_cannot_leave_the_first_pass_title_contaminated_with_the_author():
    def recognize(text, missing):
        if missing:
            return dict(kind='paper', authors=['Ada Example'])
        return dict(kind='paper', title='Early Results Ada Example')

    result = extract_front_matter('Early Results\nAda Example', recognize)
    assert result['title'] == ''
    assert result['authors'] == ['Ada Example']


def test_text_route_accepts_prompted_json_without_native_protocol_options(monkeypatch):
    import asyncio
    from types import SimpleNamespace

    from lazymind.chat.api import academic_routes
    from lazymind.chat.service import llm_task

    config = {'llm': {'source': 'claude', 'model': 'user-selected'}}

    def run(request):
        assert request.llm_config == config
        assert not request.response_format
        assert request.options['stream_output'] is False
        return SimpleNamespace(status='succeeded', text='<think>reasoning</think>\n```json\n{"kind":"other"}\n```')

    monkeypatch.setattr(academic_routes, 'require_internal_token', lambda token: None)
    monkeypatch.setattr(llm_task, 'run_llm_task', run)
    payload = academic_routes.MetadataRequest(text='Contents of an invoice', llm_config=config)
    assert asyncio.run(academic_routes.extract_metadata(payload)) == {'kind': 'other'}
