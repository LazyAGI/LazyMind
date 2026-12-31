import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { createInstance } from 'i18next';
import { I18nextProvider } from 'react-i18next';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { parseYaml } from '../core/parser';
import { parseWorkflowYaml } from '../core/workflowParser';
import { serializeWorkflowModel } from '../core/workflowSerializer';
import { syncWorkflowStepLabels } from '../core/workflowStepLabels';
import UiEditorPanel from './index';

const i18n = createInstance();
void i18n.init({ lng: 'zh-CN', resources: {}, initAsync: false });
afterEach(cleanup);

function openEditor(binding: string) {
  const graph = parseYaml('steps: {write: {label: 撰写报告, outputs: [report]}}')!;
  const workflow = parseWorkflowYaml(`id: draft
name: Draft
steps: [{id: write}]
slots: [{id: report, label: 报告文档, type: text}]
ui:
  tabs: [{${binding}, label: 旧结果页, slots: [{id: report}]}]
i18n:
  zh-CN:
    tabs:
      result: {label: 旧译名, skip_reason: 保留说明}
      write: {label: 旧步骤页}
`)!;
  const props = {
    graphModel: graph, workflowModel: workflow,
    activeTabId: workflow.ui!.tabs[0].id, onActiveTabChange: vi.fn(),
    onGraphModelChange: vi.fn(), onWorkflowModelChange: vi.fn(),
  };
  const view = render(<I18nextProvider i18n={i18n}><UiEditorPanel {...props} /></I18nextProvider>);
  const title = () => view.container.querySelector('.wywp-step-label')!;
  const editTitle = () => {
    fireEvent.doubleClick(title());
    const input = screen.getByRole('textbox');
    fireEvent.change(input, { target: { value: '界面改名' } });
    fireEvent.blur(input);
  };
  return { ...props, graph, workflow, title, editTitle };
}

describe('workflow step tabs in the UI editor', () => {
  it('shows the graph name on first render without touching the translated draft', () => {
    const editor = openEditor('id: result, step_id: write');
    expect(editor.title()).toHaveTextContent('撰写报告');
    expect(editor.workflow.ui!.tabs[0].label).toBe('旧结果页');
    expect(editor.workflow.i18n).toMatchObject({ 'zh-CN': { tabs: { result: { label: '旧译名' } } } });
    expect(editor.onWorkflowModelChange).not.toHaveBeenCalled();
    expect(editor.onGraphModelChange).not.toHaveBeenCalled();
  });

  it.each(['id: result, step_id: write', 'id: write'])('keeps %s bound through UI and graph renames', binding => {
    const { graph, workflow, editTitle, onGraphModelChange, onWorkflowModelChange } = openEditor(binding);
    editTitle();
    expect(onWorkflowModelChange).not.toHaveBeenCalled();
    expect(onGraphModelChange).toHaveBeenCalledTimes(1);
    const renamed = onGraphModelChange.mock.calls[0][0](graph);
    expect(renamed.nodes[0].label).toBe('界面改名');
    const saved = parseWorkflowYaml(serializeWorkflowModel(syncWorkflowStepLabels(workflow, graph, renamed), renamed))!;
    expect(saved.ui!.tabs[0].label).toBe('界面改名');
    expect(saved.ui!.tabs[0].label_source).toBeUndefined();
    expect(saved.i18n).not.toMatchObject({ 'zh-CN': { tabs: { write: { label: '旧步骤页' } } } });
    expect(saved.i18n).toMatchObject({ 'zh-CN': { tabs: { result: { skip_reason: '保留说明' } } } });
    expect(syncWorkflowStepLabels(saved, renamed, graph).ui!.tabs[0].label).toBe('撰写报告');
  });

  it.each(['id: result', 'id: result, step_id: write, label_source: tab',
    'id: write, slot_scope: selected', 'id: write, status_step_ids: [write, review]'])(
    'edits the page title independently for %s', binding => {
      const editor = openEditor(binding);
      expect(editor.title()).toHaveTextContent('旧结果页');
      editor.editTitle();
      expect(editor.onGraphModelChange).not.toHaveBeenCalled();
      expect(editor.onWorkflowModelChange.mock.calls[0][0].ui.tabs[0]).toMatchObject({ label: '界面改名', label_source: 'tab' });
    },
  );
});
