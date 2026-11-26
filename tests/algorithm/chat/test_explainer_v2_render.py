import asyncio
import importlib.util
import os
import re
import struct
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[3] / 'algorithm/lazymind/chat/service/explainer_v2'


def load(name):
    spec = importlib.util.spec_from_file_location('explainer_test_' + name, ROOT / (name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


compile_deck = load('compiler').compile_deck
verify_html = load('browser').verify_html
PAYLOAD = '</script><img src="https://invalid.example/image" onerror="window.injected=true">'


def deck():
    pair = [{'id': 'in', 'label': '缓存已有 A、B、C', 'detail': '预测 D 之后仍是三个位置。'},
            {'id': 'out', 'label': '计算 D 的 K/V', 'detail': '下一次前向才写入 D。'}]
    visuals = {
        'point': {'items': pair}, 'comparison': {'columns': pair}, 'process': {'nodes': pair, 'edges': [['in','out']]},
        'case': {'items': pair}, 'code': {'language': 'Python', 'lines': [
            {'id': 'in', 'text': 'prefix = cached(A, B, C)'}, {'id': 'out', 'text': 'append(k, v)'}]},
        'chart': {'unit': '位置', 'items': [{'id': 'in', 'label': '减少', 'value': -3},
                                          {'id': 'out', 'label': '新增', 'value': 1}]},
        'summary': {'items': pair},
    }
    slides = [
        {'id': kind + '-1', 'kind': kind, 'title': 'D 在哪次前向进入缓存？',
         'message': '预测一个 token 和计算它的键值发生在两次前向中。', 'visual': visual,
         'steps': [{'text': '先确认已有的前缀。', 'highlight_ids': ['in']},
                   {'text': '再看这次新增的内容。', 'highlight_ids': ['out']}],
         'claim_ids': ['mechanism'], 'speaker_notes': '在三位置的前向中读出下一词，再把它送入下一次前向。'}
        for kind, visual in visuals.items()
    ]
    return {'title': '逐字生成与缓存', 'slides': slides, 'appendix': PAYLOAD,
            'run_id': 'test-run', 'sources': [{'source_id': 'a', 'title': '分享定稿'}],
            'evidence': [{'claim_id': 'mechanism', 'statement': '算例逐步追加缓存', 'evidence_type': 'source_fact',
                          'source_id': 'a', 'locator': '第 2 段', 'quote': PAYLOAD}]}


class CompilerTest(unittest.TestCase):
    def test_all_components_are_deterministic_and_inert(self):
        data = deck()
        data['slides'][0]['id'] = PAYLOAD
        data['slides'][1]['visual']['columns'][0]['label'] = PAYLOAD
        result = compile_deck(data)
        self.assertEqual(result, compile_deck(data))
        self.assertNotIn(PAYLOAD, result)
        self.assertIn('&lt;/script&gt;&lt;img', result)
        self.assertIn('test-run', result)
        self.assertIn('第 2 段', result)
        self.assertEqual(result.count(' data-slide-id='), 7)
        self.assertEqual(result.count('<script>'), 1)
        self.assertEqual(result.count('<style>'), 1)
        self.assertIn("connect-src 'none'", result)

    def test_invalid_link_and_chart_value_are_rejected(self):
        data = deck()
        data['slides'][0]['steps'][0]['highlight_ids'] = ['elsewhere']
        with self.assertRaisesRegex(ValueError, 'unknown visual'):
            compile_deck(data)
        data = deck()
        data['slides'][5]['visual']['items'][0]['value'] = float('nan')
        with self.assertRaisesRegex(ValueError, 'finite'):
            compile_deck(data)

    def test_process_preserves_directed_branches(self):
        data = deck()
        visual = data['slides'][2]['visual']
        visual['nodes'].append({'id': 'branch', 'label': '另一个出口'})
        visual['edges'] = [['in','out'], ['in','branch']]
        html = compile_deck(data)
        self.assertEqual(html.count('class="edge"'), 2)
        self.assertIn('→ </span>另一个出口', html)
        visual['edges'].append(['unknown', 'out'])
        with self.assertRaisesRegex(ValueError, 'directed edge'):
            compile_deck(data)

    def test_unavailable_browser_is_not_success(self):
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / 'deck.html'
            source.write_text(compile_deck(deck()), encoding='utf-8')
            with patch.dict(os.environ, {'LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE': str(Path(tmp) / 'missing')}):
                report = asyncio.run(verify_html(source, Path(tmp) / 'views'))
            self.assertEqual(report['status'], 'unavailable')
            self.assertEqual(report['issues'][0]['severity'], 'error')

    def test_closed_delivery_options_remove_private_text_from_the_file(self):
        data = deck()
        data['slides'] = data['slides'][:2]
        data['delivery'] = {'notes': False, 'appendix': False}
        data['slides'][0]['speaker_notes'] = 'PRIVATE-NOTES'
        data['appendix'] = 'PRIVATE-APPENDIX'
        html = compile_deck(data)
        for private in ('PRIVATE-NOTES', 'PRIVATE-APPENDIX', 'test-run', '分享定稿', '<details'):
            self.assertNotIn(private, html)
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / 'public.html'
            source.write_text(html)
            report = asyncio.run(verify_html(source, Path(tmp) / 'views'))
            if report['status'] == 'unavailable' and not os.environ.get('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE'):
                self.skipTest(report['issues'][0]['observation'])
            self.assertEqual(report['status'], 'passed', report['issues'])

    def test_real_chromium_every_viewport_step_and_controls(self):
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / 'deck.html'
            source.write_text(compile_deck(deck()), encoding='utf-8')
            report = asyncio.run(verify_html(source, Path(tmp) / 'views'))
            if report['status'] == 'unavailable' and not os.environ.get('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE'):
                self.skipTest(report['issues'][0]['observation'])
            self.assertEqual(report['status'], 'passed', report['issues'])
            self.assertEqual(len([p for p in report['screenshots'] if 'state' not in p]), 28)
            self.assertEqual({p['state'] for p in report['screenshots'] if 'state' in p},
                             {'notes', 'reading', 'appendix'})
            for item in report['screenshots']:
                self.assertTrue(Path(item['path']).read_bytes().startswith(b'\x89PNG'))

    def test_six_node_fork_and_nine_node_chain_fit_on_projector_without_shrinking_text(self):
        base = deck()['slides'][2]
        labels = ['已有 A、B、C 的缓存', '第一次前向', '选择 D，尚未写入 D', '第二次输入 D',
                  '本次查询看四个位置', '产生下一枚 token E']
        nodes = [{'id': str(i), 'label': label} for i, label in enumerate(labels)]
        chain = [[str(i), str(i + 1)] for i in range(5)]
        branch = [['0','1'], ['1','2'], ['2','3'], ['2','4'], ['3','5'], ['4','5']]
        slides = [dict(base, id=key, visual={'nodes': nodes,'edges': edges}, steps=[
            {'text': '当前查询已经能看到哪些位置？', 'highlight_ids': ['2']},
            {'text': '比较新缓存与输出。', 'highlight_ids': ['4','5']}])
            for key, edges in [('linear',chain),('branch',branch)]]
        extra = [{'id': str(i), 'label': label} for i, label in enumerate(['输入 E', '写入 E', '采样 F'], 6)]
        slides.append(dict(slides[0], id='long-chain', visual={
            'nodes': nodes + extra, 'edges': [[str(i), str(i + 1)] for i in range(8)],
        }))
        slides.append(dict(slides[0], id='skip-layer', visual={
            'nodes': nodes + extra[:1],
            'edges': [['0','1'], ['1','2'], ['1','4'], ['3','4'], ['4','5'],
                      ['2','5'], ['3','5'], ['5','6']],
        }))
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / 'deck.html'
            html = compile_deck({'title':'读取历史 KV', 'slides':slides})
            self.assertIn('process-chain', html)
            self.assertIn('role="list" data-graph', html)
            self.assertIn('process-adjacency" role="list"', html)
            self.assertIn('process-wrap" role="list"', html)
            path.write_text(html)
            report = asyncio.run(verify_html(path, Path(tmp) / 'views'))
            if report['status'] == 'unavailable' and not os.environ.get('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE'):
                self.skipTest(report['issues'][0]['observation'])
            self.assertEqual('passed', report['status'], report['issues'])
            desktop = [p for p in report['screenshots'] if p['viewport']=='1440x900' and 'state' not in p]
            self.assertEqual(len(desktop), 8)
            for shot in desktop:
                self.assertEqual((1440,900), struct.unpack('>II', Path(shot['path']).read_bytes()[16:24]))

    def test_browser_rejects_real_overflow_occlusion_and_tiny_text(self):
        data = deck()
        data['slides'] = data['slides'][:1]
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / 'regression.html'
            markup = compile_deck(data)
            old_style = re.search(r'<style>(.*?)</style>', markup, re.S).group(1)
            new_style = old_style + '''
            .composition{min-width:1700px;min-height:1200px}
            .message{font-size:8px;position:relative}
            .explanation{position:relative}
            .mask{position:absolute;inset:0 0 auto;height:36px;z-index:1;background:white}
            '''
            digest = load('compiler')._hash
            masked = markup.replace('<p class="message">','<span class="mask"></span><p class="message">')
            masked = masked.replace('<main>', '<main><img src="https://invalid.example/blocked.svg">')
            source.write_text(masked.replace(old_style, new_style).replace(digest(old_style), digest(new_style)))
            report = asyncio.run(verify_html(source, Path(tmp) / 'views'))
            if report['status'] == 'unavailable' and not os.environ.get('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE'):
                self.skipTest(report['issues'][0]['observation'])
            self.assertEqual(report['status'], 'failed')
            ids = '\n'.join(i['issue_id'] for i in report['issues'])
            for code in ('horizontal-overflow', 'vertical-overflow', 'small-text', 'occluded-content'):
                self.assertIn(code, ids)
            self.assertTrue('console-error' in ids or 'external-resource' in ids)
            self.assertTrue(any(i['evidence'].endswith('.png') for i in report['issues']))


if __name__ == '__main__':
    unittest.main()
