import { describe, expect, it } from 'vitest';
import { parseYaml } from './parser';
import { serializeModel } from './serializer';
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
  it.each(['id: register, step_id: publish_risk_register', 'id: publish_risk_register'])(
    'uses the graph ID through a save without a rename, even with an older terminal title (%s)', binding => {
      const graph = parseYaml(`steps:
  publish_risk_register: {outputs: [register]}
transitions:
  __start__: [{to: publish_risk_register}]
  publish_risk_register: [{to: __end__}]
`)!;
      const model = parseWorkflowYaml(`id: risk
name: Risk
steps: [{id: publish_risk_register, label: Publish Risk Register}]
slots: [{id: register, type: text}]
ui:
  tabs: [{${binding}, label: 风险登记册, slots: [{id: register}]}]
`)!;
      expect(graph.nodes[0].label).toBe('publish_risk_register');
      const saved = parseWorkflowYaml(serializeWorkflowModel(model, graph))!;
      expect(parseYaml(serializeModel(graph, false))!.nodes[0].label).toBe('publish_risk_register');
      expect(saved.steps[0].label).toBe('publish_risk_register');
      expect(saved.ui?.tabs[0].label).toBe('publish_risk_register');
      if (binding === 'id: publish_risk_register') expect(saved.ui?.tabs[0].step_id).toBeUndefined();
      const ui = hydrateWorkflowUI({ ...saved, source_type: 'user' });
      expect(workflowStageLabels(ui).publish_risk_register).toBe('publish_risk_register');
      expect(ui.tabs?.[0].label).toBe('publish_risk_register');
    });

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

  it.each(['label_source: tab', 'status_step_ids: [write, prepare]', 'slot_scope: selected'])(
    'preserves independent and shared titles over a graph rename and reload (%s)', binding => {
      const model = workflow('id: result, step_id: write, ' + binding);
      const graph = { ...state, nodes: state.nodes.map(node => node.id === 'write' ? { ...node, label: '测试' } : node) };
      const saved = parseWorkflowYaml(serializeWorkflowModel(syncWorkflowStepLabels(model, state, graph), graph))!;
      expect(saved.ui?.tabs[0]).toEqual(model.ui?.tabs[0]);
      expect(saved.ui?.tabs[0].label).toBe('New step');
      expect(workflowStageLabels(hydrateWorkflowUI({ ...saved, source_type: 'ai' })).write).toBe('测试');
    },
  );

  it('synchronizes a new producer when it receives its first output, then renames it without renaming its material', () => {
    const draft = parseWorkflowYaml(`id: smoke
name: Smoke
steps: [{id: write}]
slots: [{id: summary, type: text, label: Summary}]
ui:
  tabs: [{id: page, label: Summary, slots: [summary]}]
`)!;
    const empty = parseYaml('steps: {write: {label: Collect}}')!;
    const added = parseYaml('steps: {write: {label: Collect, outputs: [summary]}}')!;
    const renamed = parseYaml('steps: {write: {label: Review, outputs: [summary]}}')!;
    const first = syncWorkflowStepLabels(draft, empty, added);
    expect(first.ui?.tabs[0].label).toBe('Collect');
    const second = syncWorkflowStepLabels(first, added, renamed);
    const saved = parseWorkflowYaml(serializeWorkflowModel(second, {
      ...renamed, slots: { summary: { id: 'summary', label: 'Summary', type: 'text' } },
    }))!;
    expect(saved.ui?.tabs[0].label).toBe('Review');
    expect(saved.slots[0].label).toBe('Summary');
    expect(draft.ui?.tabs[0].label).toBe('Summary');
  });

  it('does not transfer an unbound page if a different step takes over its material', () => {
    const next = parseYaml('steps: {prepare: {label: Other, outputs: [report]}, write: {label: Changed, outputs: [brief]}}')!;
    const model = workflow('id: result');
    expect(syncWorkflowStepLabels(model, state, next).ui?.tabs[0].label).toBe('New step');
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
    const independent = workflow('id: result, label_source: tab');
    independent.ui!.tabs[0].label = '独立结果页';
    expect(syncWorkflowStepLabels(independent, state, graph).ui?.tabs[0].label).toBe('独立结果页');
    const shared = { ...state, nodes: state.nodes.map(node => ({ ...node, outputs: [{ material: 'report' }] })) };
    expect(syncWorkflowStepLabels(workflow('id: result'), shared, graph).ui?.tabs[0].label).toBe('New step');
  });
});
