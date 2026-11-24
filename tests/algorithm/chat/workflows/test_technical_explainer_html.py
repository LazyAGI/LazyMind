import importlib.util
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch


SCRIPT = Path(__file__).resolve().parents[4] / 'workflows/technical-explainer/scripts/explainer.py'
SPEC = importlib.util.spec_from_file_location('technical_explainer_workflow', SCRIPT)
workflow = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(workflow)


def segment(notes):
    return ('<section><h2>机制</h2><p>看输入 A 经过两步后的变化。</p>'
            '<small data-source>材料一，第 2 节</small><details data-speaker-notes>'
            '<summary>讲者备注</summary>' + notes + '</details></section>')


class WorkflowHtmlTest(unittest.TestCase):
    def test_repair_short_section_and_deliver_exact_bound_html(self):
        published = {}
        with tempfile.TemporaryDirectory() as tmp:
            context = SimpleNamespace(workspace_path=tmp, task_id='compose-A',
                                      params={'remote_inputs': {'duration_minutes': '1'}})
            def publish(key, value, kind):
                published[key] = Path(value).read_bytes() if kind == 'file' else value

            with patch.object(workflow, '_context', return_value=context), patch.object(workflow, '_publish', publish):
                workflow.write_talk_section(1, segment('短讲稿'))
                with self.assertRaisesRegex(ValueError, '估算'):
                    workflow.assemble_talk_html('机制', 1)
                self.assertNotIn('draft_html', published)
                workflow.write_talk_section(1, segment('甲' * 250))
                estimate = workflow.assemble_talk_html('机制', 1)
                self.assertEqual(1, estimate['estimated_minutes'])
                context.task_id = 'verify-B'
                bound_path = Path(tmp) / 'pinned.html'
                bound_path.write_bytes(published['draft_html'])
                context.params['remote_inputs']['draft_html'] = str(bound_path)
                workflow.deliver_talk_html()
                self.assertEqual(published['draft_html'], published['explainer_html'])
                self.assertEqual('text_estimate', published['duration_check']['method'])
                bound_path.write_text('<html><title>broken</title></html>')
                with self.assertRaises(ValueError):
                    workflow.deliver_talk_html()

    def test_estimates_use_only_spoken_text(self):
        markup = segment('one ' * 150).replace('讲者备注', '误计' * 300)
        self.assertEqual(workflow._estimated_minutes(workflow._section_notes(workflow._section_root(markup))), 1)
        self.assertTrue(workflow._section_notes(workflow._section_root(markup.replace('data-source', 'data-example'))))
        with self.assertRaisesRegex(ValueError, 'data-source'):
            workflow._section_notes(workflow._section_root(markup.replace('材料一，第 2 节', '')))
        with self.assertRaisesRegex(ValueError, '口述'):
            workflow._section_notes(workflow._section_root(segment('')))

    def test_approved_script_is_bound_and_checked_across_independent_steps(self):
        first, second = '甲' * 123 + '。', '乙' * 125 + '。'
        inputs = {'duration_minutes': '1'}
        with tempfile.TemporaryDirectory() as tmp:
            manuscript = Path(tmp) / 'script.md'
            manuscript.write_text(f'## 一\n{first}\n\n## 二\n{second}')
            inputs['approved_script'] = str(manuscript)
            ctx = SimpleNamespace(workspace_path=tmp, task_id='storyboard', params={'remote_inputs': inputs})
            outputs = {}
            def publish(k, v, kind):
                outputs[k] = Path(v).read_text() if kind == 'file' else v
            proposal = {'title': '工作标题', 'question': '键去了哪里', 'visual': '对照表', 'check': '手算键的位置'}
            with patch.object(workflow, '_context', return_value=ctx), patch.object(workflow, '_publish', publish):
                workflow.write_storyboard_scene(1, **proposal)
                with self.assertRaisesRegex(ValueError, '共'): workflow.publish_storyboard(1)
                workflow.write_storyboard_scene(2, **proposal)
                workflow.publish_storyboard(2)
                inputs['storyboard'] = outputs['storyboard']
                ctx.task_id = 'compose'
                workflow.write_talk_section(1, segment('模型误写的替代原稿'))
                with self.assertRaisesRegex(ValueError, '固定教学分镜'): workflow.assemble_talk_html('路由', 1)
                workflow.write_talk_section(2, segment('模型误写的替代原稿'))
                workflow.assemble_talk_html('路由', 2)
                self.assertNotIn('模型误写', outputs['draft_html'])
                self.assertLess(outputs['draft_html'].index(first), outputs['draft_html'].index(second))
                path = Path(tmp) / 'bound.html'
                path.write_text(outputs['draft_html'])
                inputs['draft_html'] = str(path)
                ctx.task_id = 'verify'
                self.assertEqual(workflow.deliver_talk_html()['verified_manuscript_sections'], 2)
                path.write_text(outputs['draft_html'].replace(second, first))
                with self.assertRaisesRegex(ValueError, '逐字讲稿'): workflow.deliver_talk_html()

    def test_rejects_unlabelled_and_remote_visuals(self):
        for markup in ('<img alt="讲图" src="https://example.com/lecture.png">',
                       '<svg viewBox="0 0 10 10"></svg>', '<input type="range">'):
            with self.subTest(markup=markup), self.assertRaises(ValueError):
                workflow._validate_visuals(workflow._section_root('<section>' + markup + '</section>'))

    def test_topic_only_and_pasted_reference_do_not_require_an_approved_file(self):
        inputs = {'duration_minutes': '1'}
        scene = {'title': '路由', 'question': '谁拥有键', 'visual': '手算', 'check': '边界'}
        published = {}
        with tempfile.TemporaryDirectory() as tmp:
            ctx = SimpleNamespace(workspace_path=tmp, task_id='create', params={'remote_inputs': inputs})
            with patch.object(workflow, '_context', return_value=ctx), patch.object(
                workflow, '_publish', lambda k, v, kind: published.update({k: v})
            ):
                workflow.write_storyboard_scene(1, **scene)
                workflow.publish_storyboard(1)
                inputs['storyboard'] = published['storyboard']
                workflow.write_talk_section(1, segment('自由创作' * 62))
                self.assertEqual(workflow.assemble_talk_html('路由', 1)['target_minutes'], 1)
                inputs['source_text'] = '## 定稿标题\n原文'
                workflow.publish_storyboard(1, preserve_source_sections=True)
                inputs['storyboard'] = published['storyboard']
                self.assertEqual(workflow.read_scene_manuscript(1)['narration'], '原文')
                self.assertEqual(published['storyboard']['scenes'][0]['title'], '定稿标题')

if __name__ == '__main__':
    unittest.main()
