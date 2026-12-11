import { describe, expect, it } from 'vitest';
import { parseYaml } from './parser';
import { parseWorkflowYaml } from './workflowParser';
import { serializeWorkflowModel } from './workflowSerializer';
import { syncWorkflowStepLabels } from './workflowStepLabels';
import { hydrateWorkflowUI, workflowStageLabels } from '@/modules/chat/store/workflowPanel';

const state = parseYaml(`steps:
  prepare: {label: Prepare, outputs: [brief]}
  write: {label: New step, outputs: [report]}
transitions:
  __start__: [{to: prepare}]
  prepare: [{to: write}]
  write: [{to: __end__}]
`)!;

function workflow(binding: string) {
  return parseWorkflowYaml(`id: custom
name: Custom
steps: [{id: prepare, label: Prepare}, {id: write, label: New step}]
slots: [{id: brief, type: text}, {id: report, type: text}]
ui:
  tabs:
    - {${binding}, label: New step, layout: vertical, slots: [{id: report}]}
    - {id: brief, step_id: prepare, label: Brief, layout: vertical, slots: [{id: brief}]}
i18n:
  zh-CN:
    name: 工作流
    steps:
      write: {label: 旧步骤}
      prepare: {label: 准备}
    tabs:
      result: {label: 旧结果, skip_reason: 保留说明}
      write: {label: 旧结果}
      brief: {label: 简报}
  en-US:
    steps:
      write: {label: Old step}
    tabs:
      result: {label: Old result}
      write: {label: Old result}
`)!;
}

describe('authored step display labels', () => {
  it.each(['id: result, step_id: write', 'id: write', 'id: result'])('saves the new step name for its %s tab and runtime graph', binding => {
    const model = workflow(binding);
    const original = structuredClone(model);
    const graph = { ...state, nodes: state.nodes.map(node => node.id === 'write' ? { ...node, label: '客户验收' } : node) };
    const synced = syncWorkflowStepLabels(model, state, graph);
    const saved = parseWorkflowYaml(serializeWorkflowModel(synced, graph))!;
    expect(saved.steps.find(step => step.id === 'write')?.label).toBe('客户验收');
    expect(saved.ui?.tabs[0]).toMatchObject({ label: '客户验收', layout: 'vertical', slots: [{ id: 'report' }] });
    expect(saved.ui?.tabs[1].label).toBe('Brief');
    const ui = hydrateWorkflowUI(saved);
    expect(workflowStageLabels(ui).write).toBe('客户验收');
    expect(ui.tabs?.[0].label).toBe('客户验收');
    const translations = saved.i18n as Record<string, { name?: string; steps: Record<string, { label?: string }>; tabs: Record<string, { label?: string; skip_reason?: string }> }>;
    for (const locale of Object.values(translations)) {
      expect(locale.steps.write.label).toBeUndefined();
      expect(locale.tabs[saved.ui!.tabs[0].id].label).toBeUndefined();
      expect(locale.tabs.write.label).toBeUndefined();
    }
    expect(translations['zh-CN']).toMatchObject({ name: '工作流', steps: { prepare: { label: '准备' } }, tabs: { brief: { label: '简报' }, result: { skip_reason: '保留说明' } } });
    expect(model).toEqual(original);
  });

  it('keeps presentation titles and translations when only execution details change', () => {
    const model = workflow('id: result, step_id: write');
    const graph = { ...state, nodes: state.nodes.map(node => ({ ...node, prompt: 'Updated instructions' })) };
    const synced = syncWorkflowStepLabels(model, state, graph);
    expect(synced.ui).toBe(model.ui);
    expect(synced.i18n).toBe(model.i18n);
  });

  it('honors explicit tab ownership and leaves ambiguous shared output pages alone', () => {
    const model = workflow('id: result, step_id: prepare');
    const graph = { ...state, nodes: state.nodes.map(node => node.id === 'write' ? { ...node, label: '客户验收' } : node) };
    expect(syncWorkflowStepLabels(model, state, graph).ui?.tabs[0].label).toBe('New step');
    const shared = { ...state, nodes: state.nodes.map(node => ({ ...node, outputs: [{ material: 'report' }] })) };
    expect(syncWorkflowStepLabels(workflow('id: result'), shared, graph).ui?.tabs[0].label).toBe('New step');
  });
});
