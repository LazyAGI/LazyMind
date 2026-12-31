import React, { useContext, useEffect, useLayoutEffect } from 'react';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { load } from 'js-yaml';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { message } from 'antd';
import { setupAntdStaticCleanup } from '@/test/antdStatic';
import i18n from '@/i18n';
import { hydrateWorkflowUI, type SlotRevision, type TabDef, type WorkflowSession, type WorkflowUI } from '@/modules/chat/store/workflowPanel';
import { taskStepProgress, workflowPlannedSteps } from '@/modules/taskCenter/useTaskSteps';
import { SlotEditingContext, WorkflowPanelTabActiveContext, type SlotEditingContextValue } from './slotEditingContext';
import { AcademicSummaryContext } from '@/modules/knowledge/components/PaperTasks/academicSummaryContext';
import { WorkflowPanel } from './index';
import './PaperExpansionArtifactView.scss';
import { controlActions, externalPanelAction, externalContinuationStep, type WorkflowActionIntent, type WorkflowPanelActionIntent, type WorkflowControlView } from '@/modules/chat/utils/workflowControl';
import { loadWorkflowRunSnapshot } from '@/modules/chat/utils/loadWorkflowRun';
import { applyWorkflowApprovalSettings } from '@/modules/chat/utils/workflowApprovalSettings';
import { flushWorkflowEdits } from '@/modules/chat/utils/workflowEditFlush';
import { ArtifactPreviewContext, useArtifactPreviewController } from '../ArtifactPreview/context';

const versionNavigation = vi.hoisted(() => vi.fn());
vi.mock('react-router-dom', () => ({ useNavigate: () => versionNavigation }));

setupAntdStaticCleanup();

// Use the same transport boundary as WorkflowRunPage; the panel never receives
// capabilities, reviews or delivery state.
function panelAdapter(control: WorkflowControlView, execute: (intent: WorkflowActionIntent) => Promise<void>) {
  const session = fixture.session;
  return {
    execute: (intent: WorkflowPanelActionIntent) => execute(externalPanelAction(intent, session, control)),
    continuationStep: () => externalContinuationStep(fixture.session, control),
  };
}

vi.mock('../ArtifactPreview', () => ({ PreviewContent: ({ target, close }: any) => <section aria-label={target.filename}>
  {target.content}<button onClick={close}>关闭预览</button>
</section> }));
import { useTaskCenterStore, type TaskArtifactStream } from '@/modules/chat/store/taskCenter';

const fixture = vi.hoisted(() => ({
  versions: vi.fn(),
  setAdaptive: vi.fn(),
  answerAdaptive: vi.fn(),
  session: {} as WorkflowSession,
  ui: {} as WorkflowUI,
  fetchWorkflowUI: vi.fn<(...args: [string, string?]) => Promise<WorkflowUI>>(),
  flush: vi.fn(async () => true),
  refresh: vi.fn(),
  pause: vi.fn(),
  setFocusedTab: vi.fn(),
  focusedTab: undefined as string | undefined,
  documentAction: vi.fn(),
  onSlotMount: vi.fn(),
  registerFooterAction: undefined as SlotEditingContextValue['registerFooterAction'] | undefined,
  getPaperProgress: vi.fn(),
  openPaperProgress: vi.fn(),
  closePaperProgress: vi.fn(),
}));
// The data-analysis tab has its own HTTP snapshot and SSE connection, separate
// from useWorkflowSession. Keep both transports inside this layout fixture.
vi.mock('@/components/request', async (original) => {
  const actual = await original<typeof import('@/components/request')>();
  return { ...actual, axiosInstance: { ...actual.axiosInstance, get: fixture.getPaperProgress } };
});
vi.mock('@/modules/chat/utils/sse', () => ({
  Method: { GET: 'GET' },
  SSE: class {
    constructor(url: string) { fixture.openPaperProgress(url); }
    close = fixture.closePaperProgress;
  },
}));
vi.mock('@/modules/chat/hooks/useWorkflow', () => ({
  useWorkflowSession: (id: string) => ({
    session: id === fixture.session.conversation_id ? fixture.session : null, loading: false, refresh: fixture.refresh,
  }),
}));
vi.mock('@/modules/chat/store/workflowPanel', async (original) => {
  const actual = await original<typeof import('@/modules/chat/store/workflowPanel')>();
  const state = {
    get sessionByConversation() { return { 'layout-test': fixture.session }; },
    bumpDismissedRefresh: vi.fn(), autoRunningByConversation: {}, setAutoRunning: vi.fn(),
    loadActiveSession: vi.fn(async () => {}),
    fetchWorkflowUI: fixture.fetchWorkflowUI, setFocusedTab: fixture.setFocusedTab,
    setFocusedSortOrder: vi.fn(),
    get focusedTabByConversation() { return { 'layout-test': fixture.focusedTab }; }, workflowUIByWorkflow: {},
  };
  return { ...actual, useWorkflowStore: Object.assign((selector?: (value: typeof state) => unknown) => selector ? selector(state) : state, { getState: () => state }) };
});
vi.mock('@/modules/chat/utils/request', () => ({ WorkflowSessionApi: () => ({ pauseSession: fixture.pause }) }));
vi.mock('@/modules/user/uiPreferencesApi', () => ({
  fetchUserUiPreferences: async () => ({ workflow_trust_notice_dismissed: false }),
  USER_UI_PREFERENCES_CHANGED_EVENT: 'test:preferences-changed',
}));
vi.mock('@/components/StateGraphModal', () => ({ WORKFLOW_GRAPH_REFRESH_EVENT: 'workflow:graph:refresh', default: ({ open, inline, onClose }: any) => open
  ? <div role={inline ? 'region' : 'dialog'} aria-label='测试执行图'>{inline ? '内嵌执行图' : <button onClick={onClose}>关闭执行图窗口</button>}</div> : null }));

vi.mock('@/modules/workflow/workflowAdaptiveApi', () => ({ getAdaptiveVersions: fixture.versions, setAdaptiveEnabled: fixture.setAdaptive, answerAdaptiveQuestion: fixture.answerAdaptive }));
vi.mock('./actions/WorkflowTabActions', () => ({ WorkflowTabActions: () => null }));
vi.mock('./ppt/SlideThumb', () => ({ SlideThumb: () => null }));
vi.mock('./SlotComponents', () => ({
  isWriterIrSource: () => false,
  SlotDownloadContext: React.createContext(true),
  SlotMarkdownStream: ({ stream }: { stream: TaskArtifactStream }) => <div data-testid='live-preview'>{stream.content}</div>,
  SlotRenderer: ({ slotId, slot, readOnly, widget }: { widget?: { widgetType?: string }; slotId: string; slot: SlotRevision; readOnly?: boolean }) => {
    useLayoutEffect(() => { fixture.onSlotMount(); }, []);
    const context = useContext(SlotEditingContext);
    fixture.registerFooterAction = context.registerFooterAction;
    const active = useContext(WorkflowPanelTabActiveContext);
    useEffect(() => {
      if (!active) return;
      if (slot.document) {
        const key = `${slotId}:${slot.list_index ?? -1}`;
        const kinds = slot.document.editable ? ['copy', 'download', 'publish'] : ['copy', 'download'];
        const unregister = kinds.map(kind => context.registerFooterAction(`${key}:${kind}`, {
          label: { copy: '复制内容', download: '下载', publish: '发布' }[kind]!,
          onClick: () => fixture.documentAction(key, kind, 'markdown'),
          ...(kind === 'download' ? { menuLabel: '选择下载格式', menu: [{ key: 'text', label: '纯文本',
            onClick: () => fixture.documentAction(key, kind, 'text') }] } : {}),
        }));
        return () => unregister.forEach(remove => remove());
      }
      const unregisterFlush = context.registerFlush(slotId, fixture.flush);
      const unregisterAction = context.registerFooterAction(slotId, {
        label: '发布', onClick: vi.fn(), statusText: '已写回云文档', statusTone: 'success',
        statusLink: { href: 'https://example.com/document', label: '打开云文档' },
      });
      return () => { unregisterFlush(); unregisterAction(); };
    }, [active, context.registerFlush, context.registerFooterAction, slotId, slot.document, slot.list_index]);
    return <article onDoubleClick={() => context.setEditing(slotId, true)} data-widget={widget?.widgetType} data-readonly={Boolean(readOnly)} data-value={(slot.artifact_value as { text?: string })?.text}>正文 {slotId}
      {slot.artifact_value?.url && <a href={String(slot.artifact_value.url)} download={String(slot.artifact_value.filename)}>下载原始文件</a>}
      <button onClick={() => context.onBrowse?.()}>查看历史</button></article>;
  },
}));

beforeEach(async () => {
  useTaskCenterStore.setState({ tasksByConversation: {} });
  await i18n.changeLanguage('zh-CN');
  vi.clearAllMocks();
  fixture.versions.mockReset().mockImplementation(async () => ({ sessionId: fixture.session.session_id, enabled: false, versions: [], currentVersionId: null }));
  fixture.setAdaptive.mockReset();
  fixture.answerAdaptive.mockReset();
  fixture.fetchWorkflowUI.mockReset().mockImplementation(async () => fixture.ui);
  fixture.flush.mockReset().mockResolvedValue(true);
  fixture.pause.mockReset().mockResolvedValue(undefined);
  fixture.onSlotMount.mockReset();
  fixture.getPaperProgress.mockReset().mockResolvedValue({ data: {
    task_id: 'owner', execution_id: 'current-attempt', revision: 1, status: 'running',
    process_steps: [{ step_id: 'f4-analysis', order: 1, title: '正在分析数据', status: 'running',
      started_at: null, finished_at: null, elapsed_ms: null }],
    timing: { started_at: null, finished_at: null, measured_at: '2026-09-16T00:00:00Z' },
  } });
  fixture.focusedTab = undefined;
  fixture.setFocusedTab.mockImplementation((_id: string, tab: string) => { fixture.focusedTab = tab; });
  localStorage.clear();
  fixture.ui = { name: '示例工作流', stepLabels: { prepare: '写作准备', write_document: '成稿' }, tabs: [
    { id: 'prepare', step_id: 'prepare', label: '写作准备', layout: 'list', slots: [] },
    { id: 'draft', step_id: 'write_document', label: '成稿', layout: 'list', slots: [
      { id: 'document', label: '成稿', type: 'text', widget: { widgetType: 'writer-document' } },
    ] },
  ] };
  fixture.session = {
    session_id: 'layout-test', conversation_id: 'layout-test', workflow_id: 'fixture', workflow_mode: 'auto',
    controller_host: 'lazymind',
    status: 'completed', current_step_id: 'write_document', created_at: '', updated_at: '',
    projection: { display: { status: 'completed', reason: 'completed', approval_step_id: '' }, past: ['prepare', 'write_document'] },
    steps: ['prepare', 'write_document', 'stale_step'].map(step_id => ({
      id: step_id, session_id: 'layout-test', step_id, attempt: 1, task_id: '', status: 'succeeded',
      validity: step_id === 'stale_step' ? 'stale' : 'effective', created_at: '2026-09-16T00:00:00Z', updated_at: '',
    })),
    slots: [{ slot_id: 'document', slot: 'document', step_id: 'write_document', selected: true, revision: 1, artifact_value: { text: '正文' } }] as WorkflowSession['slots'],
  };
});
afterEach(cleanup);

async function waitForCompletedContinueButton() {
  await screen.findByRole('tab', { name: '成稿', selected: true });
  return waitFor(() => {
    const button = screen.getByRole('button', { name: '继续' });
    expect(button).toBeEnabled();
    return button;
  });
}

describe('shared workflow compact layout', () => {
  it('keeps a single-step automatic expansion inline and replaces the empty body with its result summary', async () => {
    fixture.ui = { source_type: 'builtin', tabs: [fixture.ui.tabs![1]] };
    fixture.session.workflow_id = 'paper_expansion';
    fixture.session.slots = [];
    fixture.session.status = 'active';
    fixture.session.projection!.display!.status = 'running';
    const page = (completed: boolean) => <AcademicSummaryContext.Provider value={{
      kind: 'expansion', dataset_id: 'papers', status: completed ? 'completed' : 'running', version: 1, paper_count: 4, ready_count: 2,
    }}><WorkflowPanel conversationId='layout-test' /></AcademicSummaryContext.Provider>;
    const view = render(page(false));
    await waitFor(() => expect(fixture.fetchWorkflowUI).toHaveBeenCalled());
    await waitFor(() => expect(view.container.querySelector('.workflow-panel__body')).toBeNull());
    expect(screen.queryByRole('tablist')).toBeNull();
    expect(document.querySelector('.workflow-panel--expanded')).toBeNull();
    fixture.session = { ...fixture.session, status: 'completed', projection: { ...fixture.session.projection!,
      display: { status: 'completed', reason: 'completed', approval_step_id: '' } } };
    view.rerender(page(true));
    expect(await screen.findByText(i18n.t('paperTasks.paperCount', { count: 4 }))).toBeVisible();
    expect(screen.getByText(i18n.t('paperTasks.availableCount', { count: 2 }))).toBeVisible();
    expect(screen.queryByRole('group', { name: '回退到步骤：' })).toBeNull();
    expect(view.container.querySelector('.workflow-panel__body')).toBeNull();
  });

  it('keeps a saved paper list accessible next to the completed single-step summary', async () => {
    fixture.ui = { source_type: 'builtin', tabs: [{ id: 'write_document', step_id: 'write_document',
      label: '筛选与补充', layout: 'list', slots: [{ id: 'screened_candidates', type: 'text', label: '论文清单', widget: { widgetType: 'json-block' } }] }] };
    fixture.session.workflow_id = 'paper_expansion';
    fixture.session.slots = [{ ...fixture.session.slots![0], slot_id: 'screened_candidates', slot: 'screened_candidates' }];
    render(<AcademicSummaryContext.Provider value={{
      kind: 'expansion', dataset_id: 'papers', status: 'completed', version: 1, paper_count: 10, ready_count: 9,
    }}><WorkflowPanel conversationId='layout-test' /></AcademicSummaryContext.Provider>);
    const paper = await screen.findByText('正文 screened_candidates');
    expect(paper).toBeVisible();
    // A non-growing document wrapper reduces the inner result to zero height.
    const card = paper.closest('.workflow-panel__document-item')!;
    expect(getComputedStyle(card).flexGrow).toBe('1');
    expect(screen.getByText(i18n.t('paperTasks.paperCount', { count: 10 }))).toBeVisible();
  });

  it.each(['tabs', 'auto-grid'] as const)('preserves the body flex sizing chain for %s in compact and expanded modes', async layout => {
    if (layout === 'auto-grid') fixture.ui.tabs = [];
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByText('正文 document');

    const assertBodyLayout = () => {
      const body = document.querySelector('.workflow-panel__body')!;
      const content = body.querySelector(layout === 'tabs' ? '[role="tabpanel"]:not([hidden])' : '.workflow-panel__auto-grid');
      // The bounded scroll viewport selectors require a direct flex child.
      // An unstyled wrapper breaks height propagation and clips long documents.
      expect(content).not.toBeNull();
      expect(content!.parentElement).toBe(body);
    };
    assertBodyLayout();
    fireEvent.click(screen.getByRole('button', { name: '展开工作流面板' }));
    expect(document.querySelector('.workflow-panel--expanded')).not.toBeNull();
    assertBodyLayout();
  });

  it.each(['list', 'composite'] as const)('keeps an executed zero-artifact %s stage visible with an empty result message', async layout => {
    fixture.ui = { name: '示例工作流', slotDefinitions: [{ id: 'internal', label: '内部数据', type: 'text', user_visible: false }],
      tabs: [{ id: 'prepare', step_id: 'prepare', label: '写作准备', layout,
        slots: [{ id: 'internal', label: '内部数据', type: 'text', user_visible: false }] }] };
    fixture.session = { ...fixture.session, current_step_id: 'prepare', slots: [],
      projection: { display: { status: 'completed', reason: 'completed', approval_step_id: '' },
        past: ['prepare'], nodes: { prepare: { execution: 'succeeded', validity: 'effective',
          branch: 'active', readiness: 'not_applicable', reachability: 'reachable', requires_approval: false } } } };
    render(<WorkflowPanel conversationId='layout-test' />);
    expect(await screen.findByRole('tab', { name: '写作准备', selected: true })).toBeVisible();
    expect(await screen.findByText('步骤已完成，暂无可显示产物')).toBeVisible();
    expect(screen.queryByText('内部数据')).not.toBeInTheDocument();
    expect(screen.queryByText('正文 internal')).not.toBeInTheDocument();
  });

  it('shows a failed native image step instead of waiting for a result', async () => {
    fixture.ui = { name: 'AI 图片生成', tabs: [{ id: 'generate_image', step_id: 'generate_image', label: '生成',
      layout: 'composite', slots: [{ id: 'image', label: '图片', type: 'image' }] }] };
    fixture.session = { ...fixture.session, status: 'failed', current_step_id: 'generate_image', slots: [],
      steps: [{ id: 'attempt', session_id: 'layout-test', step_id: 'generate_image', task_id: 'image-task',
        attempt: 1, status: 'failed', created_at: '', updated_at: '' }],
      projection: { ...fixture.session.projection!, current: ['generate_image'], nodes: { generate_image: {
        execution: 'failed', validity: 'effective', branch: 'normal', requires_approval: false,
        reachability: 'reachable', readiness: 'not_applicable',
      } }, display: { status: 'failed', reason: 'execution_failed', approval_step_id: '' } },
    };
    render(<WorkflowPanel conversationId='layout-test' />);
    const panel = await screen.findByRole('tabpanel', { name: /生成/ });
    expect(within(panel).getByText('步骤执行失败')).toBeVisible();
    expect(within(panel).queryByText('正在等待步骤结果…')).not.toBeInTheDocument();
  });

  it.each([false, true])('reruns the real producer of a visible stage (grouped=%s)', async grouped => {
    const stepId = 'step_dfb9f0';
    const tab: TabDef = { id: 'auxiliary', label: '辅助文档', slots: [{ id: 'document', label: '文档', type: 'text' }],
      ...(grouped ? { status_step_ids: ['unexecuted_branch', stepId] } : { step_id: stepId }) };
    fixture.ui.tabs!.push(tab);
    fixture.ui = hydrateWorkflowUI({ steps: [{ id: stepId, label: '整理辅助文档' }], ui: fixture.ui });
    fixture.session.steps!.push({ ...fixture.session.steps![0], id: stepId, step_id: stepId });
    fixture.session.projection!.past!.push(stepId);
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    fireEvent.click(await screen.findByRole('tab', { name: /辅助文档/ }));
    expect(send).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith('从「整理辅助文档」开始重新执行，并继续执行后续步骤。', {
      session_id: 'layout-test', kind: 'rewind', step_id: stepId, expected_state_version: 0,
    }));
  });

  it.each([true, false])('restores a terminal stage after reload (explicit step binding: %s)', async explicit => {
    const snapshot = {
      source_type: 'user', steps: [explicit ? { id: 'write_document', label: 'write_document' } : { id: 'write_document' }],
      ui: { tabs: fixture.ui.tabs!.map((tab, index) => index === 1
        ? { ...tab, id: 'write_document', step_id: explicit ? 'write_document' : undefined, label: '风险登记册' } : tab) },
    };
    for (let load = 0; load < 2; load++) {
      fixture.ui = hydrateWorkflowUI(JSON.parse(JSON.stringify(snapshot)));
      const view = render(<WorkflowPanel conversationId='layout-test' />);
      expect(await screen.findByRole('tab', { name: 'write_document' })).toBeVisible();
      expect(screen.queryByRole('tab', { name: '风险登记册' })).not.toBeInTheDocument();
      view.unmount();
    }
  });

  it('uses the graph ID in a custom rerun while preserving the separate result page title', async () => {
    fixture.ui.source_type = 'ai';
    fixture.ui.stepLabels = { write_document: 'write_document' };
    fixture.ui.tabs![1].label_source = 'tab';
    fixture.ui.tabs![1].label = '独立结果页';
    fixture.ui = hydrateWorkflowUI({ source_type: 'ai', ui: fixture.ui });
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    expect(await screen.findByRole('tab', { name: '独立结果页' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith('从「write_document」开始重新执行，并继续执行后续步骤。',
      expect.objectContaining({ step_id: 'write_document' })));
  });

  it('reruns the current step of a workflow with no stage tabs', async () => {
    fixture.ui.tabs = [];
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    fireEvent.click(await screen.findByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith(i18n.t('chat.workflowRerunFromStage', { stage: '成稿' }), {
      session_id: 'layout-test', kind: 'rewind', step_id: 'write_document', expected_state_version: 0,
    }));
  });

  it.each([false, true])('can rerun an earlier step without a result tab even if the final step is hidden (partial tabs=%s)', async partial => {
    fixture.ui.tabs = partial ? [fixture.ui.tabs![1]] : [];
    fixture.ui.task_presentation = { hidden_steps: ['finish'] };
    fixture.session.current_step_id = 'finish';
    fixture.session.steps!.push({ ...fixture.session.steps![0], id: 'finish', step_id: 'finish' });
    fixture.session.projection!.past!.push('stale_step', 'finish');
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    fireEvent.click(await screen.findByRole('button', { name: '选择重跑阶段' }));
    const menu = within(await screen.findByRole('menu'));
    expect(menu.getAllByRole('menuitem')).toHaveLength(partial ? 1 : 2);
    fireEvent.click(menu.getByRole('menuitem', { name: '写作准备' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith(i18n.t('chat.workflowRerunFromStage', { stage: '写作准备' }), {
      session_id: 'layout-test', kind: 'rewind', step_id: 'prepare', expected_state_version: 0,
    }));
  });

  it('retries the failed producer in a grouped stage with an earlier completed step', async () => {
    fixture.ui.tabs = [{ ...fixture.ui.tabs![1], step_id: 'prepare', status_step_ids: ['prepare', 'write_document'] }];
    fixture.session.status = 'failed';
    fixture.session.projection!.display!.status = 'failed';
    fixture.session.projection!.past = ['prepare'];
    fixture.session.steps![1].status = 'failed';
    const execute = vi.fn(async () => {});
    render(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={{ execute }} />);
    fireEvent.click(await screen.findByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(execute).toHaveBeenCalledWith({ kind: 'retry', stepId: 'write_document' }));
  });

  it('keeps the running stage marker beside its label when switching tabs', async () => {
    fixture.session.status = 'active';
    fixture.session.steps![1].status = 'running';
    fixture.session.projection = {
      display: { status: 'running', reason: 'running', approval_step_id: '' },
      past: ['prepare'], current: ['write_document'],
    };
    render(<WorkflowPanel conversationId='layout-test' />);
    const draft = await screen.findByRole('tab', { name: /成稿/, selected: true });
    const label = within(draft).getByText('成稿').parentElement;
    expect(draft.querySelector('.workflow-panel__step-status--running')?.previousElementSibling).toBe(label);

    fireEvent.click(screen.getByRole('tab', { name: /写作准备/ }));
    await screen.findByRole('tab', { name: /写作准备/, selected: true });
    expect(within(draft).getByRole('img', { name: '当前' }).previousElementSibling).toBe(label);

    fireEvent.click(draft);
    await screen.findByRole('tab', { name: /成稿/, selected: true });
    expect(draft.querySelector('.workflow-panel__step-status--running')?.previousElementSibling).toBe(label);
  });

  it('preserves a tab selected before the initial follow effect runs', async () => {
    fixture.ui.tabs!.push({ id: 'optional', label: '可选步骤', slots: [] });
    // Select a visible future tab before passive effects synchronize runtime progress.
    fixture.onSlotMount.mockImplementationOnce(() => {
      screen.getByRole('tab', { name: /可选步骤/ }).click();
    });
    render(<WorkflowPanel conversationId='layout-test' />);

    expect(await screen.findByRole('tabpanel', { name: /可选步骤/ })).toBeVisible();
    expect(screen.getByRole('button', { name: '自由浏览' })).toHaveAttribute('aria-pressed', 'false');
  });

  it.each(['pruned', 'bypassed'])('hides an unexecuted %s branch even when the package opts out', async branch => {
    fixture.ui.hide_skipped_steps = false;
    fixture.ui.tabs!.push({ id: 'prompts', step_id: 'plan_prompts', label: '每页提示词', layout: 'composite', slots: [{ id: 'prompts', label: '每页提示词', type: 'text' }],
      skip_reason: '本次选择了快速生成，因此跳过提示词规划，直接生成幻灯片。' });
    fixture.session.projection!.nodes = { plan_prompts: {
      execution: 'none', branch, validity: 'effective', requires_approval: false, reachability: 'unreachable', readiness: 'not_applicable',
    } };
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿' });
    expect(screen.queryByRole('tab', { name: /每页提示词/ })).not.toBeInTheDocument();
    expect(screen.queryByText('已跳过')).not.toBeInTheDocument();
    expect(fixture.session.projection!.nodes!.plan_prompts.branch).toBe(branch);
    expect(fixture.pause).not.toHaveBeenCalled();
  });

  it('removes a selected branch when excluded and restores it when the runtime reopens it', async () => {
    fixture.ui.hide_skipped_steps = false;
    fixture.ui.tabs!.push({ id: 'optional', label: '可选步骤', slots: [] });
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(await screen.findByRole('tab', { name: /可选步骤/ }));
    expect(screen.getByRole('tabpanel', { name: /可选步骤/ })).toBeVisible();
    fixture.session = { ...fixture.session, projection: { ...fixture.session.projection, nodes: { optional: {
      execution: 'none', branch: 'pruned', validity: 'effective', requires_approval: false, reachability: 'unreachable', readiness: 'not_applicable',
    } } } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await waitFor(() => expect(screen.queryByRole('tab', { name: /可选步骤/ })).not.toBeInTheDocument());
    expect(screen.queryByRole('tabpanel', { name: /可选步骤/ })).not.toBeInTheDocument();
    expect(screen.getByRole('tab', { selected: true })).toBeVisible();
    fixture.session = { ...fixture.session, projection: { ...fixture.session.projection, nodes: {} } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(await screen.findByRole('tab', { name: /可选步骤/ })).toBeVisible();
    expect(fixture.pause).not.toHaveBeenCalled();
  });

  it.each(['research_topic', 'peer_review'])('matches the paper stage list and task progress from %s', async entry => {
    fixture.ui = hydrateWorkflowUI(load(readFileSync(resolve(process.cwd(), '../workflows/paper-writing/workflow.yaml'), 'utf8')));
    const directReview = entry === 'peer_review';
    const projection = {
      display: { status: 'running' as const, reason: 'running', approval_step_id: '' }, current: [entry],
      pruned: directReview ? ['research_topic', 'literature_review', 'experiment', 'write_outline', 'write_document', 'reading_reflection'] : [],
    };
    fixture.session = { ...fixture.session, workflow_id: 'paper-writing', status: 'active', current_step_id: entry,
      steps: [], slots: [], projection };
    const labels = directReview ? ['模拟审稿', '论文修订', '结束说明'] : [
      '研究选题', '文献综述', '调整选题', '实验数据准备', '数据分析', '论文大纲', '论文写作', '模拟审稿', '论文修订', '阅读心得', '结束说明',
    ];
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: labels[0], selected: true });
    const tabs = screen.getAllByRole('tab');
    expect(tabs.map(tab => tab.querySelector('.workflow-panel__tab-label')?.textContent)).toEqual(labels);
    const planned = workflowPlannedSteps(fixture.ui, fixture.session, { projection }, false)!;
    expect(planned.map(step => step.title)).toEqual(labels);
    expect(planned.filter(step => step.current).map(step => step.step_id)).toEqual([entry]);
    expect(taskStepProgress(planned)).toEqual({ done: 0, total: labels.length, percent: 0 });
  });

  it('browses a future paper stage without moving the outline approval', async () => {
    fixture.ui = hydrateWorkflowUI(load(readFileSync(resolve(process.cwd(), '../workflows/paper-writing/workflow.yaml'), 'utf8')));
    const node = { execution: 'none', branch: 'active', validity: 'effective', readiness: 'not_applicable',
      reachability: 'unreachable', requires_approval: false };
    fixture.session = { ...fixture.session, workflow_id: 'paper-writing', status: 'waiting',
      current_step_id: 'write_outline', steps: [], slots: [], projection: {
        display: { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_outline' },
        past: ['write_outline'], nodes: { write_outline: { ...node, execution: 'succeeded', requires_approval: true }, write_document: node },
      } };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const outline = await screen.findByRole('tab', { name: '论文大纲', selected: true });
    fireEvent.click(screen.getByRole('tab', { name: '论文写作' }));
    expect(within(screen.getByRole('tabpanel', { name: '论文写作' })).getByText('此步骤尚未开始')).toBeVisible();
    expect(within(outline).getByRole('img', { name: '当前' })).toBeVisible();
    fireEvent.click(outline);
    expect(send).not.toHaveBeenCalled();
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '继续执行' })));
    expect(send).toHaveBeenCalledWith(i18n.t('chat.workflowContinue'), expect.objectContaining({ kind: 'approve', step_id: 'write_outline' }));
  });

  it('reveals the full Writer path only after preparation has a committed route', async () => {
    const spec = load(readFileSync(resolve(process.cwd(), '../workflows/writer-workflow/workflow.yaml'), 'utf8')) as object;
    fixture.ui = hydrateWorkflowUI({ ...spec, source_type: 'builtin' });
    fixture.session = { ...fixture.session, workflow_id: 'writer-workflow', workflow_mode: 'dynamic',
      status: 'active', current_step_id: 'prepare', steps: [], slots: [], projection: {
        display: { status: 'running', reason: 'running', approval_step_id: '' }, current: ['prepare'],
      } };
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: /Preparation/ });
    expect(screen.getAllByRole('tab')).toHaveLength(1);
    const prepare = within(screen.getByRole('tabpanel', { name: /Preparation/ }));
    expect(prepare.getByRole('status')).toHaveTextContent('正在执行「Preparation」');
    const output = fixture.ui.tabs!.find(tab => tab.id === 'prepare')!.slots[0];
    fixture.session = { ...fixture.session, slots: [{ slot: output.id, slot_id: output.id, step_id: 'prepare',
      selected: true, revision: 1, artifact_value: { text: '写作要求' } }] as WorkflowSession['slots'] };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(prepare.queryByText('正在执行「Preparation」')).not.toBeInTheDocument();
    expect(prepare.getByText(output.label!)).toBeVisible();
    // Finishing preparation does not mean its outgoing choice is committed yet.
    fixture.session = { ...fixture.session, projection: { ...fixture.session.projection, current: [], past: ['prepare'] } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getAllByRole('tab')).toHaveLength(1);
    // Reveal the whole chosen path, including steps with no execution attempt.
    fixture.session = { ...fixture.session, projection: {
      ...fixture.session.projection, decided_routes: ['prepare'], pruned: ['write_flat_document'],
    } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getAllByRole('tab').map(tab => tab.textContent)).toEqual(['1Preparation', '2Outline', '3Final Document']);
    fixture.session = { ...fixture.session, projection: { ...fixture.session.projection, decided_routes: [], pruned: [] } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getAllByRole('tab')).toHaveLength(1);
  });

  it.each([
    ['write_document', 'write_flat_document', 'outline', 'draft_document'],
    ['write_flat_document', 'write_document', 'prepare', 'flat_draft_document'],
  ])('keeps the future Writer %s stage visible, hides the skipped branch, and shows its own output', async (stepId, otherId, previousId, slotId) => {
    const spec = load(readFileSync(resolve(process.cwd(), '../workflows/writer-workflow/workflow.yaml'), 'utf8')) as object;
    fixture.ui = hydrateWorkflowUI({ ...spec, source_type: 'builtin' });
    const resultTab = fixture.ui.tabs!.find(tab => tab.step_id === stepId)!;
    const otherTab = fixture.ui.tabs!.find(tab => tab.step_id === otherId)!;
    const base = { validity: 'effective', requires_approval: false, reachability: 'unreachable', readiness: 'not_applicable' };
    fixture.session = { ...fixture.session, workflow_id: 'writer-workflow', workflow_mode: 'dynamic',
      status: 'active', current_step_id: previousId, steps: [], slots: [], projection: {
        display: { status: 'running', reason: 'running', approval_step_id: '' },
        decided_routes: ['prepare'],
        current: [previousId], nodes: {
          [previousId]: { ...base, execution: 'running', branch: 'active' },
          [stepId]: { ...base, execution: 'none', branch: 'active' },
          [otherId]: { ...base, execution: 'none', branch: 'pruned' },
        },
      } };
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: new RegExp(fixture.ui.tabs!.find(tab => tab.step_id === previousId)!.label), selected: true });
    expect(screen.getByRole('tab', { name: new RegExp(resultTab.label) })).toBeVisible();
    expect(screen.queryByRole('tab', { name: new RegExp(otherTab.label) })).not.toBeInTheDocument();

    fixture.session = { ...fixture.session, current_step_id: stepId, projection: {
      ...fixture.session.projection, current: [stepId], past: [previousId], nodes: {
        ...fixture.session.projection!.nodes,
        [previousId]: { ...base, execution: 'succeeded', branch: 'active' },
        [stepId]: { ...base, execution: 'running', branch: 'active' },
      },
    } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: new RegExp(resultTab.label), selected: true });
    expect(screen.queryByRole('tab', { name: new RegExp(otherTab.label) })).not.toBeInTheDocument();
    expect(screen.queryByText('已跳过')).not.toBeInTheDocument();

    fixture.session = { ...fixture.session, status: 'completed', projection: {
      ...fixture.session.projection, completed: true, current: [], past: [previousId, stepId],
      display: { status: 'completed', reason: 'completed', approval_step_id: '' },
      nodes: { ...fixture.session.projection!.nodes, [stepId]: { ...base, execution: 'succeeded', branch: 'active' } },
    }, slots: [{ slot_id: slotId, slot: slotId, step_id: stepId, selected: true, revision: 1, artifact_value: { text: '正文' } }] as WorkflowSession['slots'] };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    const panel = screen.getByRole('tabpanel', { name: new RegExp(resultTab.label) });
    // The body sizes the active tab as a direct flex child so the editor has a viewport.
    expect(panel.parentElement).toHaveClass('workflow-panel__body');
    expect(within(panel).getByText(`正文 ${slotId}`)).toBeVisible();
    expect(screen.queryByRole('tab', { name: new RegExp(otherTab.label) })).not.toBeInTheDocument();
  });

  it('replaces the UI for a new pinned version of the same workflow without displaying the old tabs', async () => {
    fixture.session.pinned_revision_id = 'v1';
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿' });
    expect(fixture.fetchWorkflowUI).toHaveBeenLastCalledWith('fixture', 'v1');
    let resolve!: (ui: WorkflowUI) => void;
    fixture.fetchWorkflowUI.mockImplementationOnce(() => new Promise(done => { resolve = done; }));
    fixture.session = { ...fixture.session, pinned_revision_id: 'v2' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.queryByRole('tab', { name: '成稿' })).not.toBeInTheDocument();
    expect(fixture.fetchWorkflowUI).toHaveBeenLastCalledWith('fixture', 'v2');
    await act(async () => resolve({ tabs: [
      { id: 'prepare', label: '新版准备', slots: [] },
      { id: 'review', label: '新增审核', slots: [] },
      { id: 'draft', label: '新版结果', slots: [] },
    ] }));
    expect(screen.getAllByRole('tab').map(tab => tab.textContent)).toEqual(['1新版准备', '2新增审核', '3新版结果']);
  });

  it('ignores a late UI response after switching pinned versions', async () => {
    let resolveOld!: (ui: WorkflowUI) => void;
    fixture.fetchWorkflowUI.mockImplementationOnce(() => new Promise(done => { resolveOld = done; }));
    fixture.session.pinned_revision_id = 'v1';
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    fixture.session = { ...fixture.session, session_id: 'new-session', pinned_revision_id: 'v2' };
    fixture.ui = { tabs: [{ id: 'draft', label: '新版结果', slots: [] }] };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '新版结果' });
    await act(async () => resolveOld({ tabs: [{ id: 'draft', label: '过期结果', slots: [] }] }));
    expect(screen.queryByRole('tab', { name: '过期结果' })).not.toBeInTheDocument();
    expect(screen.getByRole('tab', { name: '新版结果' })).toBeVisible();
  });

  it('does not keep the previous locale visible while loading the same revision in another language', async () => {
    fixture.session.pinned_revision_id = 'v1';
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿' });
    let resolve!: (ui: WorkflowUI) => void;
    fixture.fetchWorkflowUI.mockImplementationOnce(() => new Promise(done => { resolve = done; }));
    await act(async () => { await i18n.changeLanguage('en-US'); });
    expect(screen.queryByRole('tab', { name: '成稿' })).not.toBeInTheDocument();
    await act(async () => resolve({ tabs: [{ id: 'draft', label: 'Result', slots: [] }] }));
    expect(screen.getByRole('tab', { name: 'Result' })).toBeVisible();
  });

  it('shows execution feedback and the next checkpoint on an external workbench before output arrives', async () => {
    fixture.session = { ...fixture.session, status: 'active', slots: [], current_step_id: 'prepare',
      projection: { ...fixture.session.projection, current: ['prepare'],
        nodes: { prepare: { requires_approval: true, execution: 'running', validity: 'effective', reachability: '', readiness: '', branch: '' } },
        display: { status: 'running', reason: '', approval_step_id: '' } } };
    const panel = <WorkflowPanel conversationId='layout-test' embedded resultsOnly externalPresentation={{ activities: {} }} />;
    const view = render(panel);
    await screen.findByRole('tab', { name: '写作准备' });
    const status = view.container.querySelector('.workflow-panel__header-left [role="status"]');
    expect(status).toHaveTextContent('执行中');
    expect(screen.getAllByText('执行中', { exact: true })).toHaveLength(1);
    expect(view.container.querySelector('.workflow-panel__execution-summary')).toHaveTextContent('下一停点');
    fixture.session = { ...fixture.session, projection: { ...fixture.session.projection,
      display: { status: 'failed', reason: '', approval_step_id: '' } } };
    view.rerender(React.cloneElement(panel));
    expect(status).toHaveTextContent('执行失败');
    expect(screen.queryByText('执行中', { exact: true })).not.toBeInTheDocument();
    expect(view.container.querySelector('.workflow-panel__execution-summary')).not.toHaveTextContent('下一停点');
  });

  it.each(['native', 'codex'] as const)('opens the actual completed result instead of the last tab on %s', async surface => {
    fixture.ui.tabs!.reverse();
    fixture.session.current_step_id = '';
    fixture.session.steps = fixture.session.steps!.map((step, i) => ({
      ...step, updated_at: `2026-09-16T00:0${i}:00Z`,
    }));
    const props = surface === 'codex' ? { embedded: true, externalPresentation: { activities: {}, compactEmptyStates: false } } : {};
    const view = render(<WorkflowPanel conversationId='layout-test' {...props} />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(screen.getByRole('tab', { name: '写作准备', selected: false })).toBeVisible();
    expect(fixture.setFocusedTab).not.toHaveBeenCalled();
    view.unmount();
    render(<WorkflowPanel conversationId='layout-test' {...props} />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
  });

  it('preserves a user-selected page when a workflow completes', async () => {
    fixture.session = { ...fixture.session, status: 'active', current_step_id: 'write_document' };
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    fireEvent.click(screen.getByRole('tab', { name: '写作准备' }));
    fixture.session = { ...fixture.session, status: 'completed', current_step_id: '' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('tab', { name: '写作准备', selected: true })).toBeVisible();
  });

  it('keeps automatic grids from reintroducing hidden output when every tab is hidden', async () => {
    fixture.ui.slotDefinitions = [{ id: 'document', label: '内部数据', type: 'text', user_visible: false }];
    fixture.ui.tabs = [{ id: 'internal', label: '内部数据', slots: fixture.ui.slotDefinitions }];
    const { setDeveloperModeActive } = await import('@/utils/developerMode');
    render(<WorkflowPanel conversationId='layout-test' />);
    await waitFor(() => expect(screen.getByText('示例工作流')).toBeInTheDocument());
    expect(screen.queryByText('正文 document')).not.toBeInTheDocument();
    expect(screen.queryByRole('tab', { name: '内部数据' })).not.toBeInTheDocument();
    act(() => setDeveloperModeActive(true));
    expect(await screen.findByText('正文 document')).toBeInTheDocument();
  });

  it('switches declared output visibility with developer mode without changing the workflow session', async () => {
    fixture.ui.tabs![0].slots = [{ id: 'internal_prompt', label: '生成提示词', type: 'text', user_visible: false }];
    fixture.session.slots!.push({ ...fixture.session.slots![0], slot_id: 'internal_prompt', slot: 'internal_prompt', step_id: 'prepare' });
    const { setDeveloperModeActive } = await import('@/utils/developerMode');
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿' });
    expect(screen.getByRole('tab', { name: '写作准备' })).toBeVisible();
    expect(screen.queryByText('正文 internal_prompt')).not.toBeInTheDocument();
    act(() => setDeveloperModeActive(true));
    fireEvent.click(await screen.findByRole('tab', { name: '写作准备' }));
    expect(screen.getByText('正文 internal_prompt')).toBeInTheDocument();
    act(() => setDeveloperModeActive(false));
    expect(screen.getByRole('tab', { name: '写作准备' })).toBeVisible();
    expect(screen.queryByText('正文 internal_prompt')).not.toBeInTheDocument();
    expect(fixture.session.slots!.some(slot => slot.slot_id === 'internal_prompt')).toBe(true);
  });

  it('leaves expanded workflow mode when previewing an ordinary reply in the same conversation', async () => {
    const controller = { target: null, open: vi.fn(), close: vi.fn(), onVersions: undefined };
    const view = render(<ArtifactPreviewContext.Provider value={controller}><WorkflowPanel conversationId="layout-test" /></ArtifactPreviewContext.Provider>);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    fireEvent.click(screen.getByRole('button', { name: '展开工作流面板' }));
    expect(document.querySelector('.workflow-panel--expanded')).not.toBeNull();
    view.rerender(<ArtifactPreviewContext.Provider value={{ ...controller, target: { key: 'ordinary', filename: 'report.md', content: 'report' } }}>
      <WorkflowPanel conversationId="layout-test" />
    </ArtifactPreviewContext.Provider>);
    await waitFor(() => expect(document.querySelector('.workflow-panel--expanded')).toBeNull());
    expect(screen.getByText('正文 document')).toBeInTheDocument();
    expect(fixture.refresh).not.toHaveBeenCalled();
  });

  it('opens an auxiliary output in a shared result tab through status_step_ids', async () => {
    fixture.ui.tabs![1].status_step_ids = ['write_document', 'write_flat_document'];
    const controller = { target: { key: 'visual:1', filename: 'visual.json', content: 'visual plan',
      workflow: { sessionId: 'layout-test', stepId: 'write_flat_document' } }, open: vi.fn(), close: vi.fn(), onVersions: undefined };
    render(<ArtifactPreviewContext.Provider value={controller}><WorkflowPanel conversationId="layout-test" /></ArtifactPreviewContext.Provider>);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(screen.getByRole('region', { name: 'visual.json' })).toHaveTextContent('visual plan');
    expect(controller.close).not.toHaveBeenCalled();
    fireEvent.keyDown(screen.getByRole('region', { name: 'visual.json' }).parentElement!, { key: 'Escape' });
    expect(controller.close).toHaveBeenCalledOnce();
  });

  it('locates a stage output inside its workflow step without unmounting the editor', async () => {
    function Host() {
      const controller = useArtifactPreviewController('layout-test');
      return <ArtifactPreviewContext.Provider value={controller}>
        <button onClick={() => controller.open({ key: 'plan:2', filename: 'plan.json', content: 'exact plan revision 2',
          workflow: { sessionId: 'layout-test', stepId: 'prepare' } })}>预览计划</button>
        <WorkflowPanel conversationId='layout-test' />
      </ArtifactPreviewContext.Provider>;
    }
    render(<Host />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    const editor = screen.getByText('正文 document');
    fireEvent.click(screen.getByRole('button', { name: '预览计划' }));
    await screen.findByRole('tab', { name: '写作准备', selected: true });
    expect(screen.getByRole('region', { name: 'plan.json' }).closest('.workflow-panel__body')).not.toBeNull();
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(editor).toBeInTheDocument();
    expect(editor).not.toBeVisible();
    expect(fixture.refresh).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('tab', { name: /^成稿/ }));
    expect(screen.queryByRole('region', { name: 'plan.json' })).not.toBeInTheDocument();
    expect(editor).toBeVisible();
  });

  it('switches to the published document as soon as the owning step completes, despite lagging task chunks', async () => {
    const step = fixture.session.steps!.find(item => item.step_id === 'write_document')!;
    step.task_id = 'draft-task';
    step.status = 'running';
    const stream: TaskArtifactStream = { task_id: 'draft-task', slot: 'document', stream_id: 'preview',
      chunk_index: 10, content_type: 'text/markdown', content: '待完成预览', deltas: ['待', '完成', '预览'], state: 'streaming' };
    useTaskCenterStore.getState().upsertTask('layout-test', { task_id: 'draft-task', status: 'running', artifact_streams: [stream] });
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await waitFor(() => expect(screen.getByTestId('live-preview')).toHaveTextContent('待完成预览'));
    step.status = 'succeeded';
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await waitFor(() => expect(screen.queryByTestId('live-preview')).not.toBeInTheDocument());
    expect(view.container.querySelector('article[data-value="正文"]')).toBeInTheDocument();
    act(() => useTaskCenterStore.getState().upsertTask('layout-test', { task_id: 'draft-task',
      artifact_streams: [{ ...stream, chunk_index: 11, content: '迟到内容' }] }));
    expect(screen.queryByTestId('live-preview')).not.toBeInTheDocument();
    expect(view.container.querySelector('article[data-value="正文"]')).toBeInTheDocument();
  });

  it('hides skipped stages, follows the current step, and restores them on rewind', async () => {
    fixture.ui.hide_skipped_steps = true;
    fixture.focusedTab = 'prepare';
    fixture.session = { ...fixture.session, status: 'active', current_step_id: 'write_document',
      projection: { current: ['write_document'], pruned: ['prepare'] } };
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(screen.queryByRole('tab', { name: '写作准备' })).not.toBeInTheDocument();
    expect(screen.getByRole('tab', { name: '成稿' }).querySelector('.workflow-panel__tab-badge')).toHaveTextContent('1');
    fixture.session = { ...fixture.session, current_step_id: 'prepare',
      projection: { current: ['prepare'], pruned: [] } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '写作准备', selected: true });
    expect(screen.getByRole('tab', { name: '成稿' }).querySelector('.workflow-panel__tab-badge')).toHaveTextContent('2');
  });

  it('excludes internal control steps from rewind without hiding business stages', async () => {
    fixture.ui.task_presentation = { hidden_steps: ['prepare'] };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(screen.getByRole('button', { name: '重新执行' })).toBeEnabled();
    fireEvent.click(screen.getByRole('tab', { name: '写作准备' }));
    const rerun = screen.getByRole('button', { name: '重新执行' });
    expect(rerun).toBeDisabled();
    fireEvent.click(rerun);
    expect(send).not.toHaveBeenCalled();
  });

  it('keeps a replacement document action when the previous registration cleans up', async () => {
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    let unregisterOld!: () => void;
    let unregisterNew!: () => void;
    const onClick = vi.fn();
    act(() => { unregisterOld = fixture.registerFooterAction!('copy', { label: '旧复制', onClick: vi.fn() }); });
    act(() => { unregisterNew = fixture.registerFooterAction!('copy', { label: '新复制', onClick }); });
    act(() => unregisterOld());

    fireEvent.click(screen.getByRole('button', { name: '新复制' }));
    expect(onClick).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('button', { name: '旧复制' })).not.toBeInTheDocument();
    act(() => unregisterNew());
    expect(screen.queryByRole('button', { name: '新复制' })).not.toBeInTheDocument();
  });

  it('shows chapter progress until the full document exists, then folds process materials without losing their actions', async () => {
    fixture.ui.tabs![1].generation_process = { result_slot: 'document', slots: ['chapters', 'report'] };
    fixture.ui.tabs![1].slots = [
      { id: 'document', label: '全文', type: 'file' },
      { id: 'chapters', label: '分章稿', type: 'file', cardinality: 'list' },
      { id: 'report', label: '检查报告', type: 'text' },
    ];
    const doc = (slot: string, editable = false): SlotRevision => ({
      slot_id: slot, slot, list_index: -1, step_id: 'write_document', selected: true, revision: 1,
      artifact_id: slot, artifact_value: { text: slot },
      document: { representation: 'markdown', editable, capabilities: ['convert_document'] },
    } as SlotRevision);
    fixture.session.slots = [doc('chapters'), doc('report')];
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(screen.getByText('正文 chapters')).toBeVisible();
    expect(screen.queryByRole('button', { name: '生成过程' })).not.toBeInTheDocument();

    fixture.session = { ...fixture.session, slots: [doc('document', true), ...fixture.session.slots!] };
    view.rerender(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    expect(screen.getByText('正文 document')).toBeVisible();
    const toggle = screen.getByRole('button', { name: '生成过程' });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('正文 chapters')).not.toBeInTheDocument();
    expect(screen.queryByText('正文 report')).not.toBeInTheDocument();
    const footer = within(screen.getByRole('group', { name: '工作流会话操作' }));
    expect(footer.queryByRole('button', { name: '复制内容' })).not.toBeInTheDocument();
    expect(within(screen.getByRole('group', { name: '全文' })).getByRole('button', { name: '复制内容' })).toBeVisible();
    fireEvent.click(toggle);
    await waitFor(() => expect(screen.getByText('正文 chapters')).toBeVisible());
    expect(screen.getByText('正文 report')).toBeVisible();
    fireEvent.click(within(screen.getByRole('group', { name: '检查报告' }))
      .getByRole('button', { name: '下载' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('report:-1', 'download', 'markdown');
    expect(footer.queryByRole('button', { name: '复制内容' })).not.toBeInTheDocument();

    // A normal refresh preserves the user's expanded view.
    fixture.session = { ...fixture.session, slots: [...fixture.session.slots!] };
    view.rerender(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    // If the full result is invalidated, progress is visible again.
    fixture.session = { ...fixture.session, slots: [doc('chapters'), doc('report')] };
    view.rerender(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    expect(screen.queryByRole('button', { name: '生成过程' })).not.toBeInTheDocument();
    expect(screen.getByText('正文 chapters')).toBeVisible();
  });

  it.each(['running', 'pending'])('keeps process material visible while the producer is %s even with an older result', async status => {
    fixture.ui.tabs![1].generation_process = { result_slot: 'document', slots: ['report'] };
    fixture.ui.tabs![1].slots.push({ id: 'report', label: '检查报告', type: 'text' });
    fixture.session.slots!.push({ ...fixture.session.slots![0], slot_id: 'report', slot: 'report' });
    fixture.session.steps = fixture.session.steps!.map(step => step.step_id === 'write_document' ? { ...step, status } : step);
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: /^成稿/, selected: true });
    expect(screen.getByText('正文 report')).toBeVisible();
    expect(screen.queryByRole('button', { name: '生成过程' })).not.toBeInTheDocument();
  });

  it('keeps every document action beside its content across refreshes and tab switches', async () => {
    fixture.ui.tabs![1].slots = [
      { id: 'document', label: '论文初稿', type: 'file' },
      { id: 'chapters', label: '分章稿', type: 'file', cardinality: 'list' },
      { id: 'report', label: '检查报告', type: 'text' },
    ];
    const doc = (slot: string, list_index: number, editable = false): SlotRevision => ({
      slot_id: slot, slot, list_index, step_id: 'write_document', selected: true, revision: 1,
      artifact_id: `${slot}-${list_index}`, artifact_value: { text: slot },
      document: { representation: 'markdown', editable, capabilities: ['convert_document'] },
    } as SlotRevision);
    fixture.session.slots = [doc('document', -1, true), ...Array.from({ length: 7 }, (_, i) => doc('chapters', i)), doc('report', -1)];
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    const footer = within(screen.getByRole('group', { name: '工作流会话操作' }));
    const main = within(await screen.findByRole('group', { name: '论文初稿' }));
    expect(main.getByRole('button', { name: '复制内容' })).toBeVisible();
    expect(main.getByRole('button', { name: '下载' })).toBeVisible();
    fireEvent.click(main.getByRole('button', { name: '发布' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('document:-1', 'publish', 'markdown');
    expect(footer.queryByRole('button', { name: '复制内容' })).not.toBeInTheDocument();
    expect(footer.queryByRole('button', { name: '下载' })).not.toBeInTheDocument();
    expect(footer.queryByRole('button', { name: '发布' })).not.toBeInTheDocument();
    const chapter = within(screen.getByRole('group', { name: '分章稿 · 4' }));
    fireEvent.click(chapter.getByRole('button', { name: '复制内容' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('chapters:3', 'copy', 'markdown');
    fireEvent.click(chapter.getByRole('button', { name: '选择下载格式' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: '纯文本' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('chapters:3', 'download', 'text');
    fireEvent.click(within(screen.getByRole('group', { name: '检查报告' })).getByRole('button', { name: '下载' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('report:-1', 'download', 'markdown');
    fireEvent.click(main.getByRole('button', { name: '复制内容' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('document:-1', 'copy', 'markdown');
    fireEvent.click(screen.getByRole('tab', { name: '写作准备' }));
    expect(screen.queryByRole('button', { name: '复制内容' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('tab', { name: /^成稿/ }));
    expect(within(await screen.findByRole('group', { name: '论文初稿' })).getByRole('button', { name: '下载' })).toBeVisible();
    // Revisions of the same document update without accumulating old actions.
    fixture.session = { ...fixture.session, slots: fixture.session.slots!.map(slot => ({ ...slot, revision: 2 })) };
    view.rerender(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    expect(screen.getAllByRole('button', { name: '复制内容' })).toHaveLength(9);
  });

  it('scopes side-by-side outline and report actions to their own composite cells', async () => {
    fixture.ui.tabs![1] = {
      ...fixture.ui.tabs![1], layout: 'composite',
      slots: [{ id: 'outline', label: '论文大纲', type: 'file' }, { id: 'report', label: '大纲检查报告', type: 'text' }],
      composite_layout: { direction: 'row', children: [{ slot: 'outline', weight: 2 }, { slot: 'report', weight: 1 }] },
    };
    fixture.session.slots = ['outline', 'report'].map(slot => ({
      slot_id: slot, slot, sort_order: 0, step_id: 'write_document', selected: true, revision: 1,
      artifact_id: slot, artifact_value: { text: slot },
      document: { representation: 'markdown', editable: slot === 'outline', capabilities: ['convert_document'] },
    } as SlotRevision));
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    const outline = within(await screen.findByRole('group', { name: '论文大纲' }));
    const report = within(screen.getByRole('group', { name: '大纲检查报告' }));
    fireEvent.click(outline.getByRole('button', { name: '下载' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('outline:-1', 'download', 'markdown');
    fireEvent.click(report.getByRole('button', { name: '复制内容' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('report:-1', 'copy', 'markdown');
    fireEvent.click(outline.getByRole('button', { name: '发布' }));
    expect(fixture.documentAction).toHaveBeenLastCalledWith('outline:-1', 'publish', 'markdown');
    expect(report.queryByRole('button', { name: '发布' })).not.toBeInTheDocument();
    const footer = within(screen.getByRole('group', { name: '工作流会话操作' }));
    expect(footer.queryByRole('button', { name: '下载' })).not.toBeInTheDocument();
    expect(footer.queryByRole('button', { name: '发布' })).not.toBeInTheDocument();
  });

  it.each(['native', 'codex'] as const)('follows steps until the user selects a tab on %s', async surface => {
    const props = surface === 'codex' ? { embedded: true, externalPresentation: { activities: {}, compactEmptyStates: false } } : {};
    fixture.session = { ...fixture.session, status: 'active', current_step_id: 'prepare' };
    const view = render(<WorkflowPanel conversationId='layout-test' {...props} />);
    await waitFor(() => expect(screen.getByRole('tab', { name: '写作准备' })).toHaveAttribute('aria-selected', 'true'));
    fixture.session = { ...fixture.session, current_step_id: 'write_document' };
    view.rerender(<WorkflowPanel conversationId='layout-test' {...props} />);
    await waitFor(() => expect(screen.getByRole('tab', { name: '成稿' })).toHaveAttribute('aria-selected', 'true'));
    fireEvent.click(screen.getByRole('tab', { name: '写作准备' }));
    fixture.session = { ...fixture.session, status: 'waiting', slots: [...fixture.session.slots!] };
    view.rerender(<WorkflowPanel conversationId='layout-test' {...props} />);
    expect(screen.getByRole('tab', { name: '写作准备' })).toHaveAttribute('aria-selected', 'true');
  });

  it('keeps Codex empty slots and default folding identical to native content', async () => {
    fixture.session.slots = [];
    fixture.ui.tabs![1].slots[0].widget = { widgetType: 'text-markdown' };
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    const nativeContent = view.container.querySelector('.workflow-panel__body')!.innerHTML;
    view.rerender(<WorkflowPanel conversationId='layout-test' embedded
      externalPresentation={{ activities: {}, compactEmptyStates: false }} />);
    expect(view.container.querySelector('.workflow-panel__body')!.innerHTML).toBe(nativeContent);
    expect(view.container.querySelector('.workflow-panel__slot-placeholder')).toBeNull();
    expect(view.container.querySelector('.workflow-panel__slot-collapse')).toBeNull();
  });

  it.each(['list', 'composite'] as const)('hides missing components in %s tabs and reveals arriving output', async layout => {
    fixture.ui.tabs![1].layout = layout;
    fixture.session.slots![0].sort_order = 1;
    fixture.ui.tabs![1].slots.push({ id: 'template_content_brief', label: '模板内容要求', type: 'text' });
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(screen.getByText('正文 document')).toBeVisible();
    expect(screen.queryByText('模板内容要求')).not.toBeInTheDocument();
    expect(view.container.querySelector('.workflow-panel__slot-placeholder')).toBeNull();
    fixture.session = { ...fixture.session, slots: [...fixture.session.slots!, {
      slot_id: 'template-brief', slot: 'template_content_brief', step_id: 'write_document',
      selected: true, revision: 1, sort_order: 1, artifact_value: { text: '模板内容' },
    }] } as WorkflowSession;
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByText('模板内容要求')).toBeVisible();
    expect(screen.getByText('正文 template_content_brief')).toBeVisible();
  });

  it.each(['active', 'waiting', 'failed', 'completed'] as const)(
    'keeps the full trust notice hidden for %s sessions and after remount', async (status) => {
      fixture.session.status = status;
      fixture.session.steps = [];
      const notice = '此工作流以完全信任模式运行，可在服务进程的系统权限范围内读取、修改文件和执行代码，不受 Workspace 权限限制，无需逐次审批。';
      const view = render(<WorkflowPanel conversationId='layout-test' />);
      await screen.findByRole('tab', { name: '成稿' });
      expect(screen.queryByText(notice)).not.toBeInTheDocument();
      view.unmount();
      render(<WorkflowPanel conversationId='layout-test' />);
      await screen.findByRole('tab', { name: '成稿' });
      expect(screen.queryByText(notice)).not.toBeInTheDocument();
    },
  );

  it('switches artifacts to an inline graph and opens its separate window without remounting artifacts', async () => {
    render(<WorkflowPanel conversationId='layout-test' />);
    const entry = await screen.findByRole('button', { name: /执行图/ });
    await screen.findByRole('tab', { name: '成稿' });
    const mounts = fixture.onSlotMount.mock.calls.length;
    const body = document.querySelector('.workflow-panel__body')!;
    fireEvent.click(entry);
    expect(body).not.toBeVisible();
    expect(screen.getByRole('region', { name: '测试执行图' })).toBeVisible();
    const back = screen.getByRole('button', { name: /返回产物/ });
    const popout = screen.getByRole('button', { name: '在独立窗口查看执行图' });
    expect(back.compareDocumentPosition(popout) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(popout);
    expect(screen.getByRole('dialog', { name: '测试执行图' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '关闭执行图窗口' }));
    expect(screen.getByRole('region', { name: '测试执行图' })).toBeVisible();
    fireEvent.click(back);
    expect(body).toBeVisible();
    expect(fixture.onSlotMount).toHaveBeenCalledTimes(mounts);
  });

  it.each(['completed', 'failed'] as const)('binds the %s rerun to Chat and still saves before rerunning', async (status) => {
    fixture.session.status = status;
    fixture.session.projection!.display!.status = status;
    fixture.ui.stepLabels = { prepare: '整理验收清单', write_document: 'write_document' };
    const send = vi.fn();
    // Let the asynchronous UI load and editor-action registration settle before
    // asserting the save-before-rerun contract.
    await act(async () => { render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />); });
    await screen.findByRole('button', { name: '发布' });
    expect(screen.queryByRole('group', { name: '回退到步骤：' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith('从「成稿」开始重新执行，并继续执行后续步骤。', {
      session_id: 'layout-test', kind: 'rewind', step_id: 'write_document', expected_state_version: 0,
    }));
    expect(fixture.flush).toHaveBeenCalledOnce();
  });

  it.each(['completed', 'failed'] as const)('lets users review a PPT stage before explicitly retrying it in a %s run', async status => {
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.session.status = status;
    fixture.session.projection!.display!.status = status;
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const stage = await screen.findByRole('tab', { name: '写作准备' });
    expect(screen.queryByRole('group', { name: '回退到步骤：' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /执行图/ })).toBeVisible();
    await act(async () => fireEvent.click(stage));
    expect(stage).toHaveAttribute('aria-selected', 'true');
    expect(send).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith('从「写作准备」开始重新执行，并继续执行后续步骤。', {
      session_id: 'layout-test', kind: 'rewind', step_id: 'prepare', expected_state_version: 0,
    }));
  });

  it.each(['ppt-workflow', 'writer-workflow'])('reruns a browsed %s step and its successors from a paused native session', async workflowId => {
    fixture.session.workflow_id = workflowId;
    fixture.session.status = 'waiting';
    fixture.session.projection!.display!.status = 'paused';
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    fireEvent.click(await screen.findByRole('tab', { name: '写作准备' }));
    expect(send).not.toHaveBeenCalled();
    fireEvent.click(within(screen.getByRole('group', { name: '工作流会话操作' })).getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith('从「写作准备」开始重新执行，并继续执行后续步骤。'));
  });

  it('routes a failed PPT stage retry to its external agent using the step label', async () => {
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.session.controller_host = 'external-agent';
    fixture.session.status = 'failed';
    fixture.session.projection!.display!.status = 'failed';
    fixture.session.projection!.past = ['prepare'];
    fixture.session.steps![1].status = 'failed';
    fixture.ui.stepLabels = { write_document: '生成演示文稿' };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    fireEvent.click(await screen.findByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith('从「生成演示文稿」开始重新执行，并继续执行后续步骤。'));
    expect(send).toHaveBeenCalledOnce();
  });

  it('lets PPT users browse, then retry the selected failed stage through the embedded host', async () => {
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.session.status = 'failed';
    fixture.session.projection!.display!.status = 'failed';
    fixture.session.projection!.past = ['prepare'];
    fixture.session.steps![1].status = 'failed';
    const execute = vi.fn(async () => {});
    render(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={{ execute }} />);
    await screen.findByRole('tab', { name: /^成稿/ });
    fireEvent.click(screen.getByRole('button', { name: '跟随进度' }));
    expect(screen.getByRole('button', { name: '自由浏览' })).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(screen.getByRole('tab', { name: /^成稿/ }));
    expect(execute).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(execute).toHaveBeenCalledWith({ kind: 'retry', stepId: 'write_document' }));
  });

  it('keeps the PPT run untouched when the active design cannot be saved', async () => {
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.flush.mockResolvedValue(false);
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const retry = await screen.findByRole('button', { name: '重新执行' });
    await screen.findByRole('button', { name: '发布' });
    await act(async () => fireEvent.click(retry));
    expect(fixture.flush).toHaveBeenCalledOnce();
    expect(send).not.toHaveBeenCalled();
  });

  it('does not rerun when saving the current edits fails', async () => {
    fixture.flush.mockResolvedValue(false);
    const send = vi.fn();
    await act(async () => { render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />); });
    await screen.findByRole('button', { name: '发布' });
    fireEvent.click(screen.getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(fixture.flush).toHaveBeenCalledOnce());
    expect(send).not.toHaveBeenCalled();
  });

  it('blocks approval from outside the panel when its editor cannot save and unregisters on unmount', async () => {
    fixture.flush.mockResolvedValue(false);
    const send = vi.fn();
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByRole('button', { name: '发布' });
    await expect(applyWorkflowApprovalSettings(fixture.session, 'auto', false, send)).rejects.toThrow('编辑内容尚未保存成功');
    expect(fixture.flush).toHaveBeenCalledOnce();
    expect(send).not.toHaveBeenCalled();
    view.unmount();
    expect(await flushWorkflowEdits(fixture.session.session_id)).toBe(true);
    expect(fixture.flush).toHaveBeenCalledOnce();
  });

  it('keeps rerun available for completed workflows without document footer actions', async () => {
    fixture.session.slots = [];
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    await screen.findByRole('tab', { name: '成稿' });
    const footer = screen.getByRole('group', { name: '工作流会话操作' });
    expect(within(footer).getByRole('button', { name: '重新执行' })).toBeEnabled();
  });

  it.each([
    ['生成四页\n\nClarification answers:\n输出格式？HTML', '\n\nConfirmed workflow parameters:\n{"slide_count":"4","format":"html"}\n\nConfirmed workflow parameters:\n{"format":"html","slide_count":"4"}'],
    ['按样例写作\n{"sections":["引言","正文"]}', '\n\nConfirmed workflow parameters:\n{"word_target":500}'],
    ['请保留以下 JSON：\n{"caption":"示例"}', ''],
    ['说明\n\nConfirmed workflow parameters:\n{"draft":true}\n还有补充', ''],
  ])('shows user intent without trailing execution parameters (%#)', async (visible, suffix) => {
    fixture.session.intent_context = JSON.stringify({ text: visible + suffix });
    render(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(screen.getByRole('button', { name: '工作流操作' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /用户意图/ }));
    const dialog = screen.getByRole('dialog', { name: '用户意图' });
    expect(within(dialog).getByText(visible, { normalizer: text => text })).toBeInTheDocument();
  });

  it('shows the PPT brief once and translates confirmed options without rendering execution text', async () => {
    const brief = '生成四页 赛博朋克风格的 ppt 介绍英雄联盟这款游戏';
    const answers = { slide_count: '4', presentation_output_format: 'html', generate_background_images: 'enabled' };
    const text = brief + '\n\nClarification answers:\n想要哪种格式？: HTML｜交互预览，可导出 PPTX\n是否使用 AI 底图？每页生成独立底图。: 启用｜为每页生成独立 AI 底图'
      + '\n\nConfirmed workflow parameters:\n' + JSON.stringify(answers)
      + '\n\nConfirmed workflow parameters:\n' + JSON.stringify(answers, Object.keys(answers).sort());
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.session.intent_context = JSON.stringify({ text, clarification_values: answers });
    fixture.session.steps![0].intent_context = JSON.stringify({ text: brief });
    fixture.session.steps![1].intent_context = JSON.stringify({ text: '补充英雄定位\n\nClarification answers:\n需要图片？: 是' });
    render(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(screen.getByRole('button', { name: '工作流操作' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /用户意图/ }));
    const dialog = screen.getByRole('dialog', { name: '用户意图' });
    expect(within(dialog).getAllByText(brief)).toHaveLength(1);
    expect(dialog).toHaveTextContent('补充英雄定位');
    expect(dialog).toHaveTextContent('HTML 交互预览，可导出 PPTX');
    expect(dialog).toHaveTextContent('每页生成独立 AI 底图');
    expect(dialog).not.toHaveTextContent(/Clarification answers|Confirmed workflow parameters|slide_count|？:|。:|｜/);
  });

  it.each(['ppt-workflow', 'writer-workflow'])('limits the PPT settings and brief cleanup to PPT (%s)', async workflowId => {
    const text = '请制作演示\n\nClarification answers:\n选择格式？: 原生 PPTX｜直接生成文件';
    fixture.session.workflow_id = workflowId;
    fixture.session.intent_context = JSON.stringify({
      text, clarification_values: { presentation_output_format: 'native_pptx', generate_background_images: 'disabled' },
    });
    render(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(screen.getByRole('button', { name: '工作流操作' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /用户意图/ }));
    const dialog = screen.getByRole('dialog', { name: '用户意图' });
    if (workflowId === 'ppt-workflow') {
      expect(dialog).toHaveTextContent('直接生成原生 PPTX 文件');
      expect(dialog).toHaveTextContent('未启用');
      expect(dialog).not.toHaveTextContent('Clarification answers');
    } else {
      expect(within(dialog).getByText(text, { normalizer: value => value })).toBeInTheDocument();
      expect(dialog).not.toHaveTextContent('已确认的配置');
    }
  });

  it('preserves user-provided parameter examples that differ from the confirmed PPT settings', async () => {
    const brief = '按下面的配置示例制作 PPT\n\nConfirmed workflow parameters:\n{"slide_count":"8"}';
    const answers = { slide_count: '4', presentation_output_format: 'html' };
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.session.intent_context = JSON.stringify({
      text: brief + '\n\nConfirmed workflow parameters:\n' + JSON.stringify(answers),
      clarification_values: answers,
    });
    render(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(screen.getByRole('button', { name: '工作流操作' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /用户意图/ }));
    const dialog = screen.getByRole('dialog', { name: '用户意图' });
    expect(within(dialog).getByText(brief, { normalizer: text => text })).toBeInTheDocument();
    expect(dialog).not.toHaveTextContent('"slide_count":"4"');
    expect(dialog).toHaveTextContent('HTML 交互预览，可导出 PPTX');
  });

  it('keeps user punctuation and JSON in a PPT summary while hiding the appended questionnaire', async () => {
    const brief = '主题 A｜B 怎么选？\n{"caption":"示例"}';
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.session.slots![0].slot = 'user_intent_summary';
    fixture.session.slots![0].artifact_value = { text: brief + '\n\nClarification answers:\n输出格式？: 原生 PPTX｜直接生成文件' };
    render(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(screen.getByRole('button', { name: '工作流操作' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /用户意图/ }));
    const dialog = screen.getByRole('dialog', { name: '用户意图' });
    expect(within(dialog).getByText(brief, { normalizer: text => text })).toBeInTheDocument();
    expect(dialog).not.toHaveTextContent(/已确认的配置|Clarification answers/);
  });

  it('requires opt-in to include conversation text in the log export', async () => {
    render(<WorkflowPanel conversationId='layout-test' embedded />);
    fireEvent.click(screen.getByRole('button', { name: '工作流操作' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: /导出日志/ }));
    const checkbox = await screen.findByRole('checkbox', { name: '包含对话内容' });
    expect(checkbox).not.toBeChecked();
    fireEvent.click(checkbox);
    expect(checkbox).toBeChecked();
    expect(screen.getByRole('dialog', { name: '导出日志' })).toHaveTextContent(/分享前请检查是否包含敏感信息/);
  });

  it('opens user intent from the menu and returns focus when dismissed with Escape', async () => {
    fixture.session.intent_context = JSON.stringify({ text: '保留原文和图片' });
    render(<WorkflowPanel conversationId='layout-test' />);
    const trigger = screen.getByRole('button', { name: '工作流操作' });
    fireEvent.click(trigger);
    const intentItem = await screen.findByRole('menuitem', { name: /用户意图/ });
    const exportItem = screen.getByRole('menuitem', { name: /导出日志$/ });
    expect(within(exportItem).getByRole('img', { name: 'download' })).toBeInTheDocument();
    expect(exportItem.compareDocumentPosition(intentItem) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.queryByRole('button', { name: '导出日志' })).not.toBeInTheDocument();
    fireEvent.click(intentItem);
    const dialog = screen.getByRole('dialog', { name: '用户意图' });
    expect(dialog).toHaveTextContent('保留原文和图片');
    // The panel clips its contents even when no artifacts have given it height.
    expect(trigger.closest('.workflow-panel')).not.toContainElement(dialog);
    expect(trigger).not.toHaveAttribute('title');
    fireEvent.keyDown(within(dialog).getByRole('button', { name: '关闭' }), { key: 'Escape' });
    // Ant Design waits for the exit motion (1s deadline without browser CSS events).
    await waitFor(() => expect(screen.queryByRole('dialog', { name: '用户意图' })).not.toBeInTheDocument(), { timeout: 2000 });
    expect(trigger).toHaveFocus();
  });

  it('preserves paged composite previews and auxiliary slots when switching pages', async () => {
    fixture.ui.tabs = [{
      id: 'slides', label: '幻灯片', layout: 'composite', slot_scope: 'selected', composite_tab_position: 'left',
      slots: [{ id: 'preview', label: '预览', type: 'file' }, { id: 'notes', label: '演讲备注', type: 'text' }],
      composite_layout: { direction: 'row', children: [{ slot: 'preview', weight: 2 }, { slot: 'notes', weight: 1 }] },
    }];
    fixture.session.slots = [0, 1].flatMap(sort_order => ['preview', 'notes'].map(slot => ({
      slot, slot_id: slot, list_index: sort_order, sort_order, selected: true, artifact_value: { text: `${slot}-${sort_order}` },
    }))) as WorkflowSession['slots'];
    render(<WorkflowPanel conversationId='layout-test' />);
    const first = await screen.findByRole('listitem', { name: '第 1 行' });
    expect(first).toHaveAttribute('aria-current', 'true');
    fireEvent.click(screen.getByRole('button', { name: '下一张幻灯片' }));
    expect(screen.getByRole('listitem', { name: '第 2 行' })).toHaveAttribute('aria-current', 'true');
    expect(screen.getByText('正文 preview')).toBeVisible();
    expect(screen.getByText('正文 notes')).toBeVisible();
  });

  function configureFileAndPreviews() {
    fixture.ui.tabs = [{
      id: 'slides', label: '幻灯片', layout: 'composite', slot_scope: 'selected', composite_tab_position: 'left',
      slots: [
        { id: 'native_file', label: '演示文件', type: 'file', cardinality: 'single' },
        { id: 'preview', label: '预览', type: 'text', cardinality: 'list', ordered: true, widget: { widgetType: 'html-slide' } },
        { id: 'notes', label: '备注', type: 'text', cardinality: 'list', ordered: true },
      ],
      composite_layout: { direction: 'column', children: [{ slot: 'native_file' }, { slot: 'preview', weight: 3 }, { slot: 'notes' }] },
    }];
    fixture.session.slots = [
      { slot: 'native_file', slot_id: 'native_file', sort_order: 0, selected: true,
        artifact_value: { url: '/artifacts/original-editable.pptx', filename: 'original-editable.pptx' } },
      ...[1, 2, 3, 4].flatMap(sort_order => ['preview', 'notes'].map(slot => ({
        slot, slot_id: slot, sort_order, list_index: sort_order - 1, selected: true,
        artifact_value: { text: `${slot}-${sort_order}` },
      }))),
    ] as WorkflowSession['slots'];
  }

  it.each(['native', 'external'])('separates the original file delivery from four actual preview pages on %s surfaces', async surface => {
    configureFileAndPreviews();
    const original = JSON.stringify(fixture.session.slots);
    render(<WorkflowPanel conversationId='layout-test' {...(surface === 'external' ? { embedded: true, resultsOnly: true, externalPresentation: { activities: {} } } : {})} />);
    const first = await screen.findByRole('listitem', { name: '第 1 行' });
    expect(screen.getAllByRole('listitem')).toHaveLength(4);
    expect(first).toHaveAttribute('aria-current', 'true');
    expect(screen.getByText('正文 preview')).toHaveAttribute('data-value', 'preview-1');
    expect(screen.getByText('正文 notes')).toHaveAttribute('data-value', 'notes-1');
    const delivery = screen.getByRole('region', { name: '演示文件' });
    expect(delivery.closest('.composite-grid--paged')).toBeNull();
    expect(within(delivery).getByRole('link', { name: '下载原始文件' })).toHaveAttribute('href', '/artifacts/original-editable.pptx');
    expect(within(delivery).getByRole('link', { name: '下载原始文件' })).toHaveAttribute('download', 'original-editable.pptx');
    fireEvent.click(screen.getByRole('button', { name: '下一张幻灯片' }));
    expect(screen.getByRole('listitem', { name: '第 2 行' })).toHaveAttribute('aria-current', 'true');
    expect(screen.getByText('正文 preview')).toHaveAttribute('data-value', 'preview-2');
    expect(within(delivery).getByRole('link', { name: '下载原始文件' })).toBeVisible();
    expect(JSON.stringify(fixture.session.slots)).toBe(original);
  });

  it.each([0, undefined])('keeps a file-only result downloadable without inventing a slide (file order=%s)', async sort_order => {
    configureFileAndPreviews();
    fixture.session.slots = [{ ...fixture.session.slots![0], sort_order }];
    render(<WorkflowPanel conversationId='layout-test' />);
    expect(await screen.findByRole('link', { name: '下载原始文件' })).toHaveAttribute('href', '/artifacts/original-editable.pptx');
    expect(screen.queryByRole('listitem')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '下一张幻灯片' })).not.toBeInTheDocument();
    expect(screen.queryByText('等待生成结果...')).not.toBeInTheDocument();
  });

  it('keeps preview selection stable when the original file is published later', async () => {
    configureFileAndPreviews();
    const file = fixture.session.slots!.shift()!;
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('listitem', { name: '第 1 行' });
    expect(screen.getAllByRole('listitem')).toHaveLength(4);
    expect(screen.queryByRole('region', { name: '演示文件' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '下一张幻灯片' }));
    fixture.session.slots!.unshift(file);
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(await screen.findByRole('link', { name: '下载原始文件' })).toBeVisible();
    expect(screen.getAllByRole('listitem')).toHaveLength(4);
    expect(screen.getByRole('listitem', { name: '第 2 行' })).toHaveAttribute('aria-current', 'true');
    expect(screen.getByText('正文 preview')).toHaveAttribute('data-value', 'preview-2');
  });

  it('keeps partially published notes pages and their original sort orders', async () => {
    configureFileAndPreviews();
    fixture.session.slots = fixture.session.slots!.filter(slot => slot.slot !== 'preview' || slot.sort_order === 1);
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('listitem', { name: '第 1 行' });
    expect(screen.getAllByRole('listitem')).toHaveLength(4);
    fireEvent.click(screen.getByRole('listitem', { name: '第 4 行' }));
    expect(screen.getByText('正文 notes')).toHaveAttribute('data-value', 'notes-4');
    expect(screen.queryByText('正文 preview')).not.toBeInTheDocument();
  });

  it('preserves files explicitly declared as repeated page material', async () => {
    configureFileAndPreviews();
    fixture.ui.tabs![0].composite_behavior = { repeat_single_slots: ['native_file'] };
    fixture.session.slots![0].sort_order = 1;
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('listitem', { name: '第 1 行' });
    expect(screen.queryByRole('region', { name: '演示文件' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '下一张幻灯片' }));
    expect(screen.getByRole('link', { name: '下载原始文件' }).closest('.composite-grid--paged')).not.toBeNull();
  });

  it('keeps a repeated status visible without giving it a separate media page', async () => {
    fixture.ui.tabs = [{
      id: 'enhance_image', label: '增强', layout: 'composite', slot_scope: 'selected',
      composite_tab_position: 'left',
      slots: [
        { id: 'enhancement_status', label: '后处理状态', type: 'json', cardinality: 'single' },
        { id: 'gif_output', label: '动态 GIF', type: 'image', cardinality: 'list', ordered: true },
      ],
      composite_behavior: { repeat_single_slots: ['enhancement_status'] },
    }];
    const status = {
      slot: 'enhancement_status', slot_id: 'enhancement_status', sort_order: 0, selected: true,
      artifact_value: { data: { status: 'completed' } },
    } as SlotRevision;
    fixture.session.slots = [status];
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    expect(await screen.findByText('正文 enhancement_status')).toBeVisible();

    fixture.session.slots = [status, ...[1, 2].map(sortOrder => ({
      ...status, slot: 'gif_output', slot_id: 'gif_output', sort_order: sortOrder,
      list_index: sortOrder - 1, artifact_value: { text: `sticker-${sortOrder}` },
    }))];
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getAllByRole('listitem')).toHaveLength(2);
    expect(screen.getByText('正文 gif_output')).toHaveAttribute('data-value', 'sticker-1');
    fireEvent.click(screen.getByRole('listitem', { name: '第 2 行' }));
    expect(screen.getByText('正文 gif_output')).toHaveAttribute('data-value', 'sticker-2');
    expect(screen.getByText('正文 enhancement_status')).toBeVisible();
  });

  it.each(['preview', 'slide_outline'])('keeps stale %s content visible after an upstream edit', async slot => {
    fixture.session.workflow_id = 'ppt-workflow';
    fixture.ui.tabs = [{
      id: 'slides', step_id: 'generate_ppt', label: '幻灯片', layout: 'composite',
      composite_tab_position: 'left', composite_behavior: { empty_column_scope: 'selected' },
      slots: [{ id: slot, label: '内容', type: 'text' }],
      composite_layout: { direction: 'row', children: [{ slot }] },
    }];
    fixture.session.slots = [0, 1].map(sort_order => ({
      ...fixture.session.slots![0], slot, slot_id: slot, step_id: 'generate_ppt',
      list_index: sort_order, sort_order, selected: false,
      artifact_value: { text: `saved-${sort_order}` },
    }));
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('listitem', { name: '第 1 行' });
    expect(screen.getByText(`正文 ${slot}`)).toBeVisible();
    expect(screen.getByText('上游内容已修改，当前显示旧版本；重新生成后才会反映最新修改。')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '下一张幻灯片' }));
    expect(screen.getByText(`正文 ${slot}`)).toHaveAttribute('data-value', 'saved-1');
  });

  it.each(['succeeded', 'failed'])('keeps saved slides visible while retrying a %s slide step', async status => {
    const generateStep = { ...fixture.session.steps![0], step_id: 'generate_ppt', status };
    const slots = [1, 2, 3].flatMap(sort_order => ['preview_html', 'preview_notes'].map(slot => ({
      slot, slot_id: slot, list_index: sort_order - 1, sort_order, step_id: 'generate_ppt',
      selected: true, revision: 1, created_at: '', artifact_value: { text: `${slot}-${sort_order}` },
    })));
    fixture.session = {
      ...fixture.session, workflow_id: 'ppt-workflow', status: status === 'succeeded' ? 'completed' : 'failed',
      current_step_id: 'generate_ppt', steps: [generateStep], slots,
    };
    fixture.ui.tabs = [{
      id: 'composite_preview', step_id: 'generate_ppt', label: '幻灯片', layout: 'composite',
      composite_tab_position: 'left', composite_behavior: { empty_column_scope: 'selected' },
      slots: [{ id: 'preview_html', label: '幻灯片', type: 'text' }, { id: 'preview_notes', label: '讲稿', type: 'text' }],
      composite_layout: { direction: 'column', children: [{ slot: 'preview_html' }, { slot: 'preview_notes' }] },
    }];
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('listitem', { name: '第 3 行' });
    fireEvent.click(screen.getByRole('button', { name: '下一张幻灯片' }));
    expect(screen.getByText('正文 preview_html')).toHaveAttribute('data-value', 'preview_html-2');

    const retry = { ...generateStep, attempt: 2, status: 'running' };
    fixture.session = {
      ...fixture.session, status: 'active',
      steps: [retry, { ...generateStep, validity: 'stale' }], slots: [],
    };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('listitem', { name: '第 2 行' })).toHaveAttribute('aria-current', 'true');
    expect(screen.getByRole('listitem', { name: '第 3 行' })).toBeVisible();
    expect(screen.getByText('正文 preview_html')).toHaveAttribute('data-readonly', 'true');
    expect(screen.getByText('正文 preview_notes')).toHaveAttribute('data-value', 'preview_notes-2');

    const updated = slots.map(slot => slot.sort_order === 2
      ? { ...slot, revision: 2, artifact_value: { text: `updated-${slot.slot}` } } : slot);
    fixture.session = { ...fixture.session, slots: updated.filter(slot => slot.sort_order === 2) };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByText('正文 preview_html')).toHaveAttribute('data-value', 'updated-preview_html');
    expect(screen.getByRole('listitem', { name: '第 3 行' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '下一张幻灯片' }));
    expect(screen.getByText('正文 preview_html')).toHaveAttribute('data-value', 'preview_html-3');

    fixture.session = {
      ...fixture.session, status: 'completed', steps: [{ ...retry, status: 'succeeded' }], slots: updated,
    };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByText('正文 preview_html')).toHaveAttribute('data-readonly', 'false');
  });

  it('keeps non-PPT selected-only composite visibility unchanged', async () => {
    fixture.ui.tabs = [{
      id: 'draft', step_id: 'write_document', label: '成稿', layout: 'composite',
      composite_tab_position: 'left', composite_behavior: { empty_column_scope: 'selected' },
      slots: [{ id: 'document', label: '内容', type: 'text' }],
      composite_layout: { direction: 'row', children: [{ slot: 'document' }] },
    }];
    fixture.session.slots = [{ ...fixture.session.slots![0], selected: false, sort_order: 0 }];
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿' });
    expect(screen.queryByText('正文 document')).toBeNull();
    expect(screen.queryByText('上游内容已修改，当前显示旧版本；重新生成后才会反映最新修改。')).toBeNull();
  });

  it('numbers ordinary workflow stages even with hidden control steps', async () => {
    fixture.ui.task_presentation = { hidden_steps: ['route'] };
    render(<WorkflowPanel conversationId='layout-test' />);
    const tabs = await screen.findByRole('tablist');
    expect(Array.from(tabs.querySelectorAll('.workflow-panel__tab-badge'), el => el.textContent)).toEqual(['1', '2']);
    expect(within(tabs).queryByText('产物')).not.toBeInTheDocument();
  });

  it('labels grouped artifact tabs without suggesting they count execution tasks', async () => {
    fixture.ui.task_presentation = { grouped: true, hidden_steps: ['route'] };
    fixture.session.steps!.unshift({ ...fixture.session.steps![0], id: 'route', step_id: 'route' });
    render(<WorkflowPanel conversationId='layout-test' />);
    const tabs = await screen.findByRole('tablist', { name: '产物' });
    expect(within(tabs).getAllByRole('tab')).toHaveLength(2);
    expect(tabs.querySelectorAll('.workflow-panel__tab-badge')).toHaveLength(0);
    fireEvent.click(within(tabs).getByRole('tab', { name: '写作准备' }));
    expect(fixture.setFocusedTab).toHaveBeenCalledWith('layout-test', 'prepare');
  });

  it('keeps long step navigation usable with the keyboard and preserves multiple slot headings', async () => {
    fixture.ui.tabs = Array.from({ length: 7 }, (_, i) => ({ id: `step${i}`, label: `阶段 ${i + 1}`, layout: 'list', slots: [] }));
    fixture.ui.tabs[6].slots = [
      { id: 'main', label: '主文档', type: 'text', widget: { widgetType: 'writer-document' } },
      { id: 'evidence', label: '证据清单', type: 'text' },
    ];
    fixture.session.slots = ['main', 'evidence'].map(slot => ({
      ...fixture.session.slots![0], slot_id: slot, slot, step_id: 'step6',
    }));
    render(<WorkflowPanel conversationId='layout-test' />);
    const first = await screen.findByRole('tab', { name: '阶段 1' });
    first.focus();
    fireEvent.keyDown(first, { key: 'End' });
    const last = screen.getByRole('tab', { name: '阶段 7' });
    expect(last).toHaveFocus();
    expect(last).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByText('主文档')).toBeVisible();
    expect(screen.getByText('证据清单')).toBeVisible();
    fireEvent.keyDown(last, { key: 'ArrowRight' });
    expect(first).toHaveFocus();
  });

  it('retains only the relevant running and failed workflow controls', async () => {
    fixture.session.status = 'active';
    fixture.session.projection!.display = { status: 'running', reason: 'executing', approval_step_id: '' };
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: /成稿/ });
    expect(screen.queryByRole('button', { name: '重试' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '停止' }));
    await waitFor(() => expect(fixture.pause).toHaveBeenCalledWith('layout-test'));
    expect(fixture.pause).toHaveBeenCalledOnce();
    expect(fixture.refresh).toHaveBeenCalledOnce();
    expect(fixture.flush).not.toHaveBeenCalled();
    fixture.session = { ...fixture.session, status: 'pausing' };
    fixture.session.projection!.display = { status: 'running', reason: 'pausing', approval_step_id: '' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('button', { name: '停止中…' })).toBeDisabled();
    fireEvent.click(screen.getByRole('button', { name: '停止中…' }));
    expect(fixture.pause).toHaveBeenCalledOnce();
    fixture.session = { ...fixture.session, status: 'failed' };
    fixture.session.projection!.display = { status: 'failed', reason: 'execution_failed', approval_step_id: '' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('button', { name: '重试' })).toBeEnabled();
  });

  it.each([false, true])('pauses only the workflow while Chat busy=%s', async chatBusy => {
    fixture.session.status = 'active';
    fixture.session.projection!.display = {
      status: 'running', reason: 'executing', approval_step_id: '',
    };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' chatBusy={chatBusy} onSendMessage={send} />);
    await act(async () => fireEvent.click(await screen.findByRole('button', { name: '停止' })));
    expect(fixture.pause).toHaveBeenCalledWith('layout-test');
    expect(fixture.pause).toHaveBeenCalledOnce();
    expect(send).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: '停止' })).toHaveAttribute('title', i18n.t('chat.workflowPauseScopeHint'));
  });

  it.each(['zh-CN', 'en-US'])('keeps stop labels distinct from confirmed pause through the lifecycle (%s)', async language => {
    await i18n.changeLanguage(language);
    const labels = language === 'zh-CN'
      ? { stop: '停止', stopping: '停止中…', running: '执行中', paused: '已暂停', resume: '继续' }
      : { stop: 'Stop', stopping: 'Stopping…', running: 'Running', paused: 'Paused', resume: 'Continue' };
    fixture.session.status = 'active';
    fixture.session.projection!.display = { status: 'running', reason: 'executing', approval_step_id: '' };
    let finishStop!: () => void;
    fixture.pause.mockImplementationOnce(() => new Promise<void>(resolve => { finishStop = resolve; }));
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(await screen.findByRole('button', { name: labels.stop }));
    const stopping = screen.getByRole('button', { name: labels.stopping });
    expect(stopping).toBeDisabled();
    fireEvent.click(stopping);
    expect(fixture.pause).toHaveBeenCalledOnce();
    expect(screen.getByLabelText(String(i18n.t('chat.workflowStatusAria', { status: labels.running })))).toBeVisible();
    expect(screen.getByText(new RegExp(String(i18n.t('chat.workflowStoppingHint'))))).toBeVisible();
    expect(screen.queryByRole('button', { name: labels.resume })).not.toBeInTheDocument();

    fixture.session = { ...fixture.session, status: 'pausing', projection: {
      ...fixture.session.projection, display: { status: 'running', reason: 'pausing', approval_step_id: '' },
    } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await act(async () => finishStop());
    expect(screen.getByRole('button', { name: labels.stopping })).toBeDisabled();
    // The confirmed state, not the HTTP response alone, enables Continue.
    fixture.session = { ...fixture.session, status: 'waiting', projection: {
      ...fixture.session.projection, current: [], ready: ['write_document'],
      display: { status: 'paused', reason: 'user_stopped', approval_step_id: '' },
    } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('button', { name: labels.resume })).toBeEnabled();
    expect(screen.getByLabelText(String(i18n.t('chat.workflowStatusAria', { status: labels.paused })))).toBeVisible();
    expect(screen.queryByRole('button', { name: labels.stopping })).not.toBeInTheDocument();

    fixture.session = { ...fixture.session, status: 'active', projection: {
      ...fixture.session.projection, display: { status: 'running', reason: 'executing', approval_step_id: '' },
    } };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('button', { name: labels.stop })).toBeEnabled();
    expect(screen.queryByRole('button', { name: labels.resume })).not.toBeInTheDocument();
  });

  it('releases a failed pause request for retry without inventing paused state', async () => {
    fixture.session.status = 'active';
    fixture.session.projection!.display = { status: 'running', reason: 'executing', approval_step_id: '' };
    fixture.pause.mockRejectedValueOnce(new Error('cancel notification failed'));
    render(<WorkflowPanel conversationId='layout-test' />);
    await act(async () => fireEvent.click(await screen.findByRole('button', { name: '停止' })));
    expect(screen.getByRole('button', { name: '停止' })).toBeEnabled();
    expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
    expect(fixture.refresh).not.toHaveBeenCalled();
  });

  it.each(['paused-before-dispatch', 'failed-with-ready-step', 'completed'] as const)(
    'offers Continue only for confirmed paused ready steps: %s', async (scenario) => {
      const status = scenario === 'paused-before-dispatch' ? 'paused' : scenario === 'completed' ? 'completed' : 'failed';
      fixture.session.status = status === 'paused' ? 'waiting' : status;
      fixture.session.projection!.display = { status, reason: '', approval_step_id: '' };
      fixture.session.projection!.ready = ['write_document'];
      fixture.session.projection!.current = [];
      const send = vi.fn();
      render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
      await screen.findByRole('tab', { name: '成稿' });
      if (status === 'paused') {
        await act(async () => fireEvent.click(screen.getByRole('button', { name: '继续' })));
        expect(send).toHaveBeenCalledWith('继续', { session_id: 'layout-test', kind: 'resume', expected_state_version: 0 });
        expect(send).toHaveBeenCalledOnce();
      } else {
        expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
        expect(send).not.toHaveBeenCalled();
      }
      if (status === 'failed') expect(screen.getByRole('button', { name: '重试' })).toBeEnabled();
    },
  );

  it('preserves the workflow-declared completed Continue action without treating it as resume', async () => {
    fixture.ui.tabs![1].completed_continue_step = 'write_document';
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const button = await waitForCompletedContinueButton();
    await act(async () => fireEvent.click(button));
    await waitFor(() => expect(send).toHaveBeenCalledOnce());
    expect(send).toHaveBeenCalledWith(`${i18n.t('chat.workflowRollbackPrefix')}成稿`, {
      session_id: 'layout-test', kind: 'rewind', step_id: 'write_document', expected_state_version: 0,
    });
  });

  it('does not change completed state when Chat refuses the continuation', async () => {
    fixture.ui.tabs![1].completed_continue_step = 'write_document';
    const send = vi.fn(async () => false);
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const button = await waitForCompletedContinueButton();
    fireEvent.click(button);
    await waitFor(() => expect(send).toHaveBeenCalledOnce());
    await waitFor(() => expect(screen.getByRole('button', { name: '继续' })).toBeEnabled());
    expect(fixture.session.projection!.display!.status).toBe('completed');
    expect(fixture.pause).not.toHaveBeenCalled();
  });

  it('keeps interrupted-step resume protected across Chat acceptance and panel remount', async () => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'paused', reason: 'user_stopped', approval_step_id: '' };
    fixture.session.projection!.current = ['write_document'];
    fixture.session.projection!.nodes = { write_document: {
      execution: 'interrupted', requires_approval: false, validity: 'effective', reachability: '', readiness: '', branch: '',
    } };
    let accept!: (accepted: boolean) => void;
    const send = vi.fn(() => new Promise<boolean>(resolve => { accept = resolve; }));
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByRole('tab', { name: '成稿' });
    const resume = screen.getByRole('button', { name: '继续' });
    fireEvent.click(resume);
    expect(resume).toBeDisabled();
    fireEvent.click(resume);
    await waitFor(() => expect(send).toHaveBeenCalledOnce());
    expect(send).toHaveBeenCalledWith('继续', { session_id: 'layout-test', kind: 'resume', expected_state_version: 0 });
    // Sending inserts a new assistant message: its panel has no local actionPending.
    view.rerender(<WorkflowPanel key='new-turn' conversationId='layout-test' onSendMessage={send} chatBusy />);
    await act(async () => accept(true));
    fireEvent.click(screen.getByRole('button', { name: '继续' }));
    expect(screen.getByRole('button', { name: '继续' })).toBeDisabled();
    expect(send).toHaveBeenCalledOnce();
    expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument();

    fixture.session = { ...fixture.session, status: 'active' };
    fixture.session.projection!.display = { status: 'running', reason: 'executing', approval_step_id: '' };
    view.rerender(<WorkflowPanel key='new-turn' conversationId='layout-test' onSendMessage={send} chatBusy />);
    expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '停止' })));
    expect(fixture.pause).toHaveBeenCalledWith('layout-test');
    expect(send).toHaveBeenCalledOnce();
    fixture.session = { ...fixture.session, status: 'waiting' };
    fixture.session.projection!.display = { status: 'paused', reason: 'user_stopped', approval_step_id: '' };
    view.rerender(<WorkflowPanel key='new-turn' conversationId='layout-test' onSendMessage={send} />);
    expect(screen.getByRole('button', { name: '继续' })).toBeEnabled();
    expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument();
  });

  it.each(['interrupted', 'canceled', 'cancelled'])('shows the %s current step as paused and offers resume', async status => {
    fixture.session.status = 'stopped';
    fixture.session.projection!.display = { status: 'paused', reason: 'user_stopped', approval_step_id: '' };
    fixture.session.steps = [{ id: 'stopped-attempt', session_id: 'layout-test', step_id: 'write_document',
      task_id: 'stopped-task', attempt: 1, status, validity: 'effective', created_at: '', updated_at: '' }];
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
    expect(await screen.findByRole('tab', { name: /^成稿/ })).toHaveAttribute('title', '已暂停');
    expect(screen.getByRole('button', { name: '继续' })).toBeEnabled();
    expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument();
  });

  it('releases resume when Chat rejects the request', async () => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'paused', reason: 'user_stopped', approval_step_id: '' };
    fixture.session.projection!.current = ['write_document'];
    fixture.session.projection!.nodes = { write_document: {
      execution: 'interrupted', requires_approval: false, validity: 'effective', reachability: '', readiness: '', branch: '',
    } };
    const send = vi.fn(async () => false);
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByRole('tab', { name: '成稿' });
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '继续' })));
    expect(send).toHaveBeenCalledOnce();
    expect(screen.getByRole('button', { name: '继续' })).toBeEnabled();
    expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument();
  });

  it.each(['next_step_required', 'inputs_changed'])('prioritizes a live question over a delayed %s snapshot', async reason => {
    fixture.session.status = 'waiting';
    fixture.session.projection = {
      display: { status: 'waiting', reason, approval_step_id: '' },
      current: [], ready: ['refine_topic'], nodes: {},
    };
    const view = render(<WorkflowPanel conversationId='layout-test' pendingChatQuestion />);
    expect(await screen.findByText('等待输入')).toBeVisible();
    expect(screen.queryByText('等待下一步')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(await screen.findByText('等待下一步')).toBeVisible();
  });

  it('shows a successful dynamic yield without failed or approval controls', async () => {
    fixture.session.workflow_mode = 'dynamic';
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'waiting', reason: 'next_step_required', approval_step_id: '' };
    fixture.session.projection!.current = [];
    fixture.session.projection!.ready = ['refine_topic'];
    fixture.session.projection!.nodes = { write_document: {
      execution: 'succeeded', requires_approval: false, validity: 'effective', reachability: '', readiness: '', branch: '',
    } };
    const send = vi.fn(async () => true);
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByRole('tab', { name: '成稿' });
    expect(screen.getByText('等待下一步')).toBeInTheDocument();
    const proceed = screen.getByRole('button', { name: '继续' });
    expect(proceed).toBeEnabled();
    await act(async () => fireEvent.click(proceed));
    expect(send).toHaveBeenCalledOnce();
    expect(send).toHaveBeenCalledWith('继续', undefined);
    expect(screen.queryByText('执行失败')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '继续执行' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '重试' })).not.toBeInTheDocument();
  });

  it('blocks approval while an ordinary Chat turn is active without treating it as approval', async () => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
    const send = vi.fn();
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} chatBusy />);
    const approve = await screen.findByRole('button', { name: '继续执行' });
    expect(approve).toBeDisabled();
    fireEvent.click(approve);
    expect(send).not.toHaveBeenCalled();
    expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument();
    view.rerender(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    expect(screen.getByRole('button', { name: '继续执行' })).toBeEnabled();
  });

  it('binds a failed workflow retry to the admitted Chat turn', async () => {
    fixture.session.status = 'failed';
    fixture.session.state_version = 7;
    fixture.session.projection!.display = { status: 'failed', reason: 'execution_failed', approval_step_id: '' };
    const send = vi.fn(async () => false);
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const retry = await screen.findByRole('button', { name: '重试' });
    await act(async () => fireEvent.click(retry));
    expect(send).toHaveBeenCalledWith('重试', { session_id: 'layout-test', kind: 'retry', expected_state_version: 7 });
    // A refused Chat request must not optimistically start the workflow.
    expect(retry).toBeEnabled();
    expect(screen.queryByRole('button', { name: '停止' })).not.toBeInTheDocument();
  });

  it.each(['paused', 'failed'] as const)('classifies step interruptions from the authoritative %s display state', async status => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status, reason: status === 'paused' ? 'user_stopped' : 'interrupted', approval_step_id: '' };
    fixture.session.steps![1].status = 'interrupted';
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    const tab = await screen.findByRole('tab', { name: /成稿/ });
    expect(tab.querySelector(`.workflow-panel__step-status--${status}`)).toHaveAttribute('title', status === 'paused' ? '已暂停' : '已失败');
    expect(view.container.querySelector('.workflow-panel__step-status--interrupted')).not.toBeInTheDocument();
  });

  it('explains an external startup failure and retries through the original Chat executor', async () => {
    fixture.session.status = 'active';
    fixture.session.controller_host = 'external-agent';
    fixture.session.steps = [];
    fixture.session.slots = [];
    fixture.session.projection!.display = { status: 'failed', reason: 'execution_not_started', approval_step_id: '' };
    const send = vi.fn(async () => false);
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const retry = await screen.findByRole('button', { name: '重试' });
    expect(screen.getByText('启动失败')).toBeVisible();
    expect(screen.getByRole('alert')).toHaveTextContent('本轮回复已结束，但工作流未能启动。可点击“重试”继续原工作流。');
    expect(screen.queryByText('等待下一步')).not.toBeInTheDocument();
    await act(async () => fireEvent.click(retry));
    // The external executor resumes this session; native control rejects it.
    expect(send).toHaveBeenCalledWith('重试');
    expect(retry).toBeEnabled();
  });

  it('keeps external retry disabled while another Chat turn is running', async () => {
    fixture.session.controller_host = 'external-agent';
    fixture.session.projection!.display = { status: 'failed', reason: 'external_driver_failed', approval_step_id: '' };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} chatBusy />);
    const retry = await screen.findByRole('button', { name: '重试' });
    expect(screen.getByRole('alert')).toHaveTextContent('执行未能继续，工作流尚未完成。已有内容已保留，可点击“重试”继续。');
    expect(retry).toBeDisabled();
    fireEvent.click(retry);
    expect(send).not.toHaveBeenCalled();
  });

  it('resumes a stopped external driver through Chat without a native control command', async () => {
    fixture.session.status = 'active';
    fixture.session.controller_host = 'external-agent';
    fixture.session.steps = [];
    fixture.session.slots = [];
    fixture.session.projection = {
      current: [], past: [], ready: ['prepare'],
      display: { status: 'paused', reason: 'user_stopped', approval_step_id: '' },
    };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    const resume = await screen.findByRole('button', { name: '继续' });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    await act(async () => fireEvent.click(resume));
    expect(send).toHaveBeenCalledWith('继续');
  });

  it('offers retry after pausing a parallel run with an already failed branch', async () => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'paused', reason: 'user_stopped', approval_step_id: '' };
    fixture.session.projection!.nodes = {
      failed: { execution: 'failed', requires_approval: false, validity: 'effective', reachability: '', readiness: '', branch: '' },
      interrupted: { execution: 'interrupted', requires_approval: false, validity: 'effective', reachability: '', readiness: '', branch: '' },
    };
    fixture.session.projection!.current = ['failed', 'interrupted'];
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    expect(await screen.findByRole('button', { name: '重试' })).toBeEnabled();
    expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '重试' })));
    expect(send).toHaveBeenCalledWith('重试', { session_id: 'layout-test', kind: 'resume', expected_state_version: 0 });
  });

  it.each([
    ['chat.workflowContinueExecution', undefined],
    ['chat.workflowSkipThisApproval', 'session'],
    ['chat.workflowSkipFollowingApprovals', 'following'],
  ] as const)('keeps shared approval choice %s on the native path', async (label, scope) => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
    // The approval resolver uses the latest effective attempt, not array order.
    fixture.session.steps!.find(step => step.step_id === 'write_document')!.created_at = '2026-09-16T00:01:00Z';
    fixture.session.projection!.nodes = { write_document: {
      execution: 'succeeded', requires_approval: true, validity: 'effective', reachability: '', readiness: '', branch: '',
    } };
    const send = vi.fn();
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByText('正文 document');
    const approval = within(view.container.querySelector('.workflow-panel') as HTMLElement).getByRole('group', { name: '工作流审批操作' });
    expect(within(approval).getByRole('button', { name: '继续执行' })).toBeEnabled();
    const scopeButton = within(approval).getByRole('button', { name: String(i18n.t(label)) });
    await act(async () => fireEvent.click(scopeButton));
    expect(send).toHaveBeenCalledWith(i18n.t('chat.workflowContinue'), {
      session_id: 'layout-test', kind: 'approve',
      step_id: 'write_document', expected_state_version: 0, ...(scope ? { preference_scope: scope } : {}),
    });
  });

  it.each([
    ['本次自动执行', 'session'],
    ['以后此工作流无需审批', 'following'],
  ] as const)('confirms paper writing approval changes from %s', async (label, scope) => {
    fixture.session.workflow_id = 'paper-writing';
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);

    const skip = await screen.findByRole('button', { name: label });
    const dialogName = '确认跳过论文写作审批？';
    fireEvent.click(skip);
    const dialog = await screen.findByRole('dialog', { name: dialogName });
    expect(within(dialog).getByText('跳过大纲审阅可能影响成稿质量。')).toBeInTheDocument();
    expect(within(dialog).getAllByRole('button', { name: /^(确认|取消)$/ }).map(button => button.textContent))
      .toEqual(['确认', '取消']);

    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }));
    await waitFor(() => {
      // jsdom does not complete the modal's CSS transition.
      fireEvent.transitionEnd(dialog);
      expect(screen.queryByRole('dialog', { name: dialogName })).not.toBeInTheDocument();
    });
    expect(send).not.toHaveBeenCalled();

    fireEvent.click(skip);
    const reopened = await screen.findByRole('dialog', { name: dialogName });
    fireEvent.click(within(reopened).getByRole('button', { name: '确认' }));
    await waitFor(() => expect(send).toHaveBeenCalledWith('继续', {
      session_id: 'layout-test', kind: 'approve', step_id: 'write_document',
      expected_state_version: 0, preference_scope: scope,
    }));
    expect(send).toHaveBeenCalledOnce();
  });

  it('saves edits and approves the same checkpoint at the new version', async () => {
    fixture.session.status = 'waiting';
    fixture.session.state_version = 4;
    fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
    fixture.flush.mockImplementationOnce(async () => {
      fixture.session = { ...fixture.session, state_version: 5 };
      return true;
    });
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    fireEvent.click(await screen.findByRole('tab', { name: '成稿' }));
    await screen.findByRole('button', { name: '发布' });
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '继续执行' })));
    expect(fixture.flush).toHaveBeenCalledOnce();
    expect(send).toHaveBeenCalledWith(i18n.t('chat.workflowContinue'), { session_id: 'layout-test', kind: 'approve', step_id: 'write_document', expected_state_version: 5 });
    expect(send).toHaveBeenCalledOnce();
  });

  it('keeps approval available when Chat refuses the control turn', async () => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
    const send = vi.fn(async () => false);
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByText('正文 document');
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '继续执行' })));
    expect(send).toHaveBeenCalledOnce();
    expect(fixture.session.projection!.display.status).toBe('waiting');
    expect(screen.getByRole('button', { name: '继续执行' })).toBeEnabled();
  });
});


describe('external workflow surface boundary', () => {
  it('renders the embedded panel once its session is available', async () => {
    const view = render(<WorkflowPanel conversationId='pending' embedded />);
    expect(view.container).toBeEmptyDOMElement();
    view.rerender(<WorkflowPanel conversationId='layout-test' embedded />);
    expect(await screen.findByText('正文 document')).toBeVisible();
  });

  it.each(['pending', 'dispatching', 'accepted', 'unknown'])(
    'does not add a host delivery lock to native approval: %s', async status => {
      fixture.session.status = 'waiting';
      fixture.session.projection = {
        display: { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' },
        current: [], ready: ['next'], nodes: {
          next: { execution: 'none', validity: 'effective', requires_approval: false, reachability: 'reachable', readiness: 'ready', branch: 'active' },
        },
      };
      const review = { id: 'review', step_id: 'write_document', execution_id: 'attempt', status: 'pending' as const, version: 1, manifest_hash: 'hash' };
      const control: WorkflowControlView = {
        protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 8,
        continuation: 'awaiting_user', reviews: [review], active_executions: 0, active_execution_ids: [],
        binding: { bound: true }, admission: { can_begin: true },
        delivery: { id: 'previous-notification', kind: 'continue', status }, available_actions: [],
      };
      const execute = vi.fn(async () => {});
      const view = render(<WorkflowPanel conversationId='layout-test' />);
      await screen.findByRole('button', { name: '发布' });
      const buttons = () => ['成稿', '工作流审批操作'].flatMap(name => within(screen.getByRole('group', { name })).getAllByRole('button'))
        .map(button => ({ label: button.textContent, disabled: (button as HTMLButtonElement).disabled, title: button.title }));
      const native = buttons();
      view.rerender(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={panelAdapter(control, execute)} />);
      expect(buttons()).toEqual(native);
      expect(screen.getByRole('button', { name: '继续执行' })).toBeEnabled();
      fireEvent.click(screen.getByRole('button', { name: '继续执行' }));
      await waitFor(() => expect(execute).toHaveBeenCalledWith({ kind: 'confirm_and_continue', stepId: 'write_document', review }));
    },
  );

  it.each([false, true])('retries the failed execution while browsing another tab (paused=%s)', async paused => {
    fixture.session.status = paused ? 'stopped' : 'failed';
    fixture.session.steps![1].status = 'failed';
    fixture.session.projection = {
      display: { status: paused ? 'paused' : 'failed', reason: '', approval_step_id: '' },
      current: ['write_document'], nodes: {
        write_document: { execution: 'failed', validity: 'effective', requires_approval: false, reachability: 'reachable', readiness: 'not_applicable', branch: 'active' },
      },
    };
    const control: WorkflowControlView = {
      protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 8,
      continuation: paused ? 'stopped' : 'failed', reviews: [], active_executions: 0, active_execution_ids: [],
      binding: { bound: true }, admission: { can_begin: false }, delivery: null, available_actions: paused ? ['resume'] : ['retry'],
    };
    const send = vi.fn(async () => {});
    const execute = vi.fn(async () => {});
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    fireEvent.click(await screen.findByRole('tab', { name: '写作准备' }));
    if (!paused) {
      expect(screen.getByRole('button', { name: '重新执行' })).toBeDisabled();
      fireEvent.click(screen.getByRole('tab', { name: /^成稿/ }));
    }
    const name = paused ? '重试' : '重新执行';
    fireEvent.click(screen.getByRole('button', { name }));
    await waitFor(() => expect(send).toHaveBeenCalledWith(
      paused ? i18n.t('chat.workflowRetry') : i18n.t('chat.workflowRerunFromStage', { stage: '成稿' }), {
        session_id: 'layout-test', expected_state_version: 0,
        ...(paused ? { kind: 'resume' } : { kind: 'retry', step_id: 'write_document' }),
      }));
    view.rerender(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={panelAdapter(control, execute)} />);
    fireEvent.click(screen.getByRole('button', { name }));
    await waitFor(() => expect(execute).toHaveBeenCalledWith(paused
      ? { kind: 'resume' } : { kind: 'retry', stepId: 'write_document' }));
  });

  it('does not approve a new attempt that appeared while saving external edits', async () => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
    const execute = vi.fn(async () => {});
    fixture.flush.mockImplementationOnce(async () => {
      fixture.session = { ...fixture.session, steps: fixture.session.steps!.map(step => ({ ...step, attempt: step.attempt + 1 })) };
      return true;
    });
    render(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={{ execute }} />);
    await screen.findByRole('button', { name: '发布' });
    await act(async () => fireEvent.click(screen.getByRole('button', { name: '继续执行' })));
    expect(fixture.flush).toHaveBeenCalledOnce();
    expect(execute).not.toHaveBeenCalled();
  });

  it.each(['automatic-gap', 'delivery-pending', 'review-without-checkpoint', 'interrupted', 'completed-follow-on'] as const)(
    'mirrors every native footer button: %s', async scenario => {
      const completed = scenario === 'completed-follow-on';
      const interrupted = scenario === 'interrupted';
      fixture.session.status = completed ? 'completed' : 'waiting';
      fixture.session.projection = {
        display: { status: completed ? 'completed' : interrupted ? 'paused' : 'running', reason: '', approval_step_id: '' },
        past: ['prepare'], current: interrupted ? ['write_document'] : [], completed,
        nodes: { write_document: {
          execution: interrupted ? 'interrupted' : 'succeeded', requires_approval: false,
          validity: 'effective', reachability: 'reachable', readiness: 'not_applicable', branch: 'active',
        } },
      };
      fixture.session.steps![1].status = interrupted ? 'interrupted' : 'succeeded';
      if (completed) fixture.ui.tabs![1].completed_continue_step = 'write_document';
      const control = {
        protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 64,
        continuation: completed ? 'completed' : scenario === 'review-without-checkpoint' ? 'awaiting_user' : 'continue',
        reviews: scenario === 'review-without-checkpoint' ? [{
          id: 'review', step_id: 'prepare', execution_id: 'old-attempt', status: 'pending', version: 1, manifest_hash: 'hash',
        }] : [],
        active_executions: 0, active_execution_ids: [], admission: { can_begin: false },
        binding: { bound: true },
        delivery: scenario === 'delivery-pending' ? { kind: 'continue', status: 'accepted' } : null,
        available_actions: ['save', 'continue', 'resume', 'rewind', 'retry', 'confirm', 'confirm_and_continue'],
      } as WorkflowControlView;
      const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={vi.fn()} />);
      await screen.findByRole('button', { name: '发布' });
      if (interrupted) {
        expect(view.container.querySelector('.workflow-panel__step-status--paused')).toHaveAttribute('title', '已暂停');
        expect(view.container.querySelector('.workflow-panel__step-status--interrupted')).not.toBeInTheDocument();
      }
      const footerButtons = () => within(screen.getByRole('group', { name: '工作流会话操作' }))
        .getAllByRole('button').map(button => ({ label: button.textContent, disabled: (button as HTMLButtonElement).disabled }));
      const native = footerButtons();
      view.rerender(<WorkflowPanel conversationId='layout-test' embedded
        externalPresentation={{ activities: {}, compactEmptyStates: false }}
        controlAdapter={panelAdapter(control, vi.fn(async () => {}))} />);
      const external = footerButtons();
      expect(external).toEqual(native);
      // A running/preparing projection blocks continuation and approval on both
      // surfaces, even before an attempt exists or while capabilities refresh.
      expect(screen.queryByRole('group', { name: '工作流审批操作' })).not.toBeInTheDocument();
      expect(screen.queryByRole('button', { name: '保存并继续' })).not.toBeInTheDocument();
      if (interrupted || completed) expect(screen.getByRole('button', { name: '继续' })).toBeEnabled();
    },
  );

  it.each(['preparing', 'executing', 'pausing'] as const)(
    'shares the native running controls during hosted %s, including before dispatch', async reason => {
      fixture.session.status = reason === 'pausing' ? 'pausing' : 'active';
      fixture.session.projection = { display: { status: 'running', reason, approval_step_id: '' } };
      fixture.session.steps = [];
      let finishStop!: () => void;
      const execute = vi.fn(() => new Promise<void>(resolve => { finishStop = resolve; }));
      const control: WorkflowControlView = {
        protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 8,
        continuation: 'continue', reviews: [], active_executions: reason === 'executing' ? 1 : 0,
        active_execution_ids: reason === 'executing' ? ['attempt'] : [],
        binding: { bound: true }, admission: { can_begin: reason === 'preparing' },
        delivery: reason === 'preparing' ? { id: 'start', kind: 'continue', status: 'pending' } : null,
        available_actions: ['stop', 'save', 'continue'],
      };
      const view = render(<WorkflowPanel conversationId='layout-test' />);
      await screen.findByText('正文 document');
      // Footer actions register in an effect after the document appears. Compare
      // both surfaces only once the native footer has finished registering.
      await screen.findByRole('button', { name: '发布' });
      const controls = () => within(screen.getByRole('group', { name: '工作流会话操作' }))
        .getAllByRole('button').map(button => ({ label: button.textContent, disabled: (button as HTMLButtonElement).disabled }));
      const native = controls();
      view.rerender(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={panelAdapter(control, execute)} />);
      expect(controls()).toEqual(native);
      expect(screen.queryByRole('button', { name: '保存并继续' })).not.toBeInTheDocument();
      if (reason === 'pausing') {
        expect(screen.getByRole('button', { name: String(i18n.t('chat.workflowStopping')) })).toBeDisabled();
        return;
      }
      const stop = screen.getByRole('button', { name: '停止' });
      expect(stop).toBeEnabled();
      fireEvent.click(stop);
      await waitFor(() => expect(execute).toHaveBeenCalledWith({ kind: 'stop' }));
      fireEvent.click(screen.getByRole('button', { name: String(i18n.t('chat.workflowStopping')) }));
      expect(execute).toHaveBeenCalledOnce();
      expect(fixture.flush).not.toHaveBeenCalled();
      expect(fixture.pause).not.toHaveBeenCalled();
      await act(async () => finishStop());
    },
  );

  it.each([false, true])('offers idle external continuation and rechecks execution before sending with advanced=%s', async advanced => {
    fixture.session.status = 'active';
    fixture.session.steps?.forEach(step => Reflect.deleteProperty(step, 'id'));
    fixture.session.projection = { display: { status: 'running', reason: 'preparing', approval_step_id: '' },
      past: ['prepare', 'write_document'], current: [], ready: ['finish'], nodes: {
        write_document: { execution: 'succeeded', validity: 'effective', requires_approval: false,
          reachability: 'reachable', readiness: 'not_applicable', branch: 'active' },
      } };
    const control: WorkflowControlView = {
      protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 8,
      continuation: 'continue', reviews: [], active_executions: 0, active_execution_ids: [],
      binding: { bound: true }, admission: { can_begin: true }, available_actions: ['continue'],
      delivery: { id: 'finished', kind: 'continue', status: 'accepted', execution_id: 'pss-completed' },
    };
    const execute = vi.fn(async () => {});
    render(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={panelAdapter(control, execute)} />);
    await screen.findByText('正文 document');
    const button = await screen.findByRole('button', { name: '继续' });
    expect(button).toBeEnabled();
    expect(button).toHaveAttribute('title', '继续');
    if (advanced) fixture.refresh.mockImplementationOnce(async () => { control.active_executions = 1; });
    await act(async () => fireEvent.click(button));
    expect(fixture.flush).toHaveBeenCalledOnce();
    if (advanced) expect(execute).not.toHaveBeenCalled();
    else expect(execute).toHaveBeenCalledWith({ kind: 'continue' });
  });

  it('uses the native running footer and routes stop without saving editors', async () => {
    fixture.session.status = 'active';
    fixture.session.projection!.display = { status: 'running', reason: 'executing', approval_step_id: '' };
    fixture.session.steps![1].status = 'running';
    fixture.session.projection!.current = ['write_document'];
    const control = {
      protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 2,
      continuation: 'awaiting_executor', reviews: [], active_executions: 1, active_execution_ids: ['attempt-1'],
      admission: { can_begin: false }, binding: { bound: true }, delivery: null,
      available_actions: ['stop'],
    } as WorkflowControlView;
    const execute = vi.fn(async () => {});
    render(<WorkflowPanel conversationId='layout-test' controlAdapter={panelAdapter(control, execute)} />);
    fireEvent.click(await screen.findByRole('button', { name: '停止' }));
    await waitFor(() => expect(execute).toHaveBeenCalledWith({ kind: 'stop' }));
    expect(fixture.flush).not.toHaveBeenCalled();
    expect(screen.queryByRole('button', { name: '重试' })).not.toBeInTheDocument();
  });

  it('renders the same approval bar as native and does not expose rollback while awaiting review', async () => {
    fixture.session.status = 'waiting';
    fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
    fixture.session.current_step_id = 'write_document';
    fixture.session.steps!.find(step => step.step_id === 'write_document')!.created_at = '2026-09-16T00:01:00Z';
    fixture.session.projection!.nodes = { write_document: {
      execution: 'succeeded', requires_approval: true, validity: 'effective', reachability: '', readiness: '', branch: '',
    } };
    const review = { id: 'review-1', step_id: 'write_document', execution_id: 'attempt-1',
      status: 'pending' as const, version: 1, manifest_hash: 'hash-1' };
    const control = {
      protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 2,
      continuation: 'awaiting_user', reviews: [review], active_executions: 0, active_execution_ids: [],
      admission: { can_begin: false }, binding: { bound: true }, delivery: null,
      available_actions: ['confirm', 'confirm_and_continue', 'rewind'],
    } as WorkflowControlView;
    const execute = vi.fn(async () => {});
    render(<WorkflowPanel conversationId='layout-test' controlAdapter={panelAdapter(control, execute)} />);
    const approval = await screen.findByRole('group', { name: '工作流审批操作' });
    expect(within(approval).getAllByRole('button').map(button => button.textContent)).toEqual([
      '继续执行', '本次自动执行', '以后此工作流无需审批',
    ]);
    expect(screen.queryByRole('group', { name: '回退到步骤：' })).not.toBeInTheDocument();
    fireEvent.click(within(approval).getByRole('button', { name: '本次自动执行' }));
    await waitFor(() => expect(execute).toHaveBeenCalledWith({
      kind: 'confirm_and_continue', stepId: 'write_document', review, preferenceScope: 'session',
    }));
  });

  it('uses the native footer while routing its actions through external control', async () => {
    const execute = vi.fn(async () => {});
    const control = {
      protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 1,
      continuation: 'completed', reviews: [], active_executions: 0, active_execution_ids: [],
      admission: { can_begin: false }, binding: { bound: true }, delivery: null,
      available_actions: ['rewind'],
    } as WorkflowControlView;
    render(<WorkflowPanel conversationId='layout-test' embedded onRefresh={vi.fn(async () => {})}
      controlAdapter={panelAdapter(control, execute)} />);
    await screen.findByRole('button', { name: '发布' });
    const rerun = screen.getByRole('button', { name: '重新执行' });
    expect(rerun).toBeVisible();
    expect(screen.queryByRole('button', { name: '展开工作流面板' })).not.toBeInTheDocument();
    // Author styles such as display:flex can override the HTML hidden attribute.
    // A host without expansion support must not mount an inert button at all.
    expect(document.querySelector('.workflow-panel__expand-btn')).toBeNull();
    fireEvent.click(rerun);
    await waitFor(() => expect(execute).toHaveBeenCalledWith({ kind: 'rewind', stepId: 'write_document' }));
    expect(fixture.flush).toHaveBeenCalledOnce();
    expect(fixture.flush.mock.invocationCallOrder[0]).toBeLessThan(execute.mock.invocationCallOrder[0]);
  });

  it('preserves native expansion and delegates embedded expansion only to a capable host', async () => {
    const toggle = vi.fn();
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('button', { name: '发布' });
    expect(view.container.querySelector('.workflow-panel__expand-btn')).not.toBeNull();
    view.rerender(<WorkflowPanel conversationId='layout-test' embedded
      externalPresentation={{ activities: {}, expanded: false, onToggleExpand: toggle }} />);
    fireEvent.click(view.container.querySelector<HTMLButtonElement>('.workflow-panel__expand-btn')!);
    expect(toggle).toHaveBeenCalledOnce();
    view.rerender(<WorkflowPanel conversationId='layout-test' embedded
      externalPresentation={{ activities: {} }} />);
    expect(view.container.querySelector('.workflow-panel__expand-btn')).toBeNull();
  });

  it('shows the host-backed collapse action for an embedded external panel', async () => {
    const onToggleCollapse = vi.fn();
    const view = render(<WorkflowPanel conversationId='layout-test' embedded onRefresh={vi.fn(async () => {})}
      externalPresentation={{ activities: {}, collapsed: false, onToggleCollapse }} />);
    await screen.findByRole('button', { name: '发布' });
    const button = view.container.querySelector<HTMLButtonElement>('.workflow-panel__collapse-btn')!;
    expect(button).toHaveAccessibleName('收起工作流面板');
    fireEvent.click(button);
    expect(onToggleCollapse).toHaveBeenCalledOnce();
  });

  it('blocks external continuation when the shared editor cannot save', async () => {
    fixture.flush.mockResolvedValue(false);
    const execute = vi.fn(async () => {});
    const control = {
      protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 1,
      continuation: 'completed', reviews: [], active_executions: 0, active_execution_ids: [],
      admission: { can_begin: false }, binding: { bound: true }, delivery: null,
      available_actions: ['rewind'],
    } as WorkflowControlView;
    render(<WorkflowPanel conversationId='layout-test'
      controlAdapter={panelAdapter(control, execute)} />);
    await screen.findByRole('button', { name: '发布' });
    fireEvent.click(screen.getByRole('button', { name: '重新执行' }));
    await waitFor(() => expect(fixture.flush).toHaveBeenCalledOnce());
    expect(execute).not.toHaveBeenCalled();
  });
});


describe('external presentation opt-in', () => {
  it('keeps conversation results on persisted artifacts even when execution and developer activity are available', async () => {
    fixture.session.status = 'active';
    fixture.session.steps![1] = { ...fixture.session.steps![1], status: 'running', task_id: 'task' };
    fixture.ui.tabs![0].slots = [{ id: 'internal_prompt', label: '生成提示词', type: 'text', user_visible: false }];
    fixture.session.slots!.push({ ...fixture.session.slots![0], slot_id: 'internal_prompt', slot: 'internal_prompt', step_id: 'prepare' });
    const { setDeveloperModeActive } = await import('@/utils/developerMode');
    setDeveloperModeActive(true);
    render(<WorkflowPanel conversationId='layout-test' resultsOnly externalPresentation={{ activities: {
      task: { kind: 'tool', tool: 'search', artifacts: [{ slot: 'document', content_type: 'text', seq: 2, value: { text: 'provisional' } }] },
    } }} />);
    expect(await screen.findByText('正文 document')).toHaveAttribute('data-value', '正文');
    expect(screen.queryByText('正文 internal_prompt')).not.toBeInTheDocument();
    expect(screen.queryByText('正在调用工具：search')).not.toBeInTheDocument();
    expect(screen.queryByText('生成中预览')).not.toBeInTheDocument();
  });
  it('shows activity and readonly previews only for the external surface, without changing stored artifacts', async () => {
    fixture.session.status = 'active';
    fixture.session.steps![1] = { ...fixture.session.steps![1], status: 'running', task_id: 'task' };
    const original = JSON.stringify(fixture.session);
    const activities = { task: { kind: 'tool' as const, tool: 'search', progress: 45,
      artifacts: [{ slot: 'document', content_type: 'text', seq: 2, value: { text: 'provisional' } }] } };
    const view = render(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities }} />);
    const activity = await screen.findByText('正在调用工具：search');
    expect(activity).toBeVisible();
    expect(activity.closest('.workflow-panel__topbar')).toBeNull();
    expect(activity.closest('.workflow-external-activity')).not.toBeNull();
    expect(await screen.findByText('生成中预览')).toBeVisible();
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '45');
    expect(screen.getByText('正文 document')).toHaveAttribute('data-readonly', 'true');
    expect(screen.getByText('正文 document')).toHaveAttribute('data-value', 'provisional');
    expect(screen.getByText('正文 document')).toHaveAttribute('data-widget', 'text-markdown');
    expect(JSON.stringify(fixture.session)).toBe(original);
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.queryByText('正在调用工具：search')).not.toBeInTheDocument();
    expect(screen.queryByText('生成中预览')).not.toBeInTheDocument();
    expect(screen.queryByRole('progressbar')).not.toBeInTheDocument();
    expect(screen.getByText('正文 document')).toHaveAttribute('data-readonly', 'false');
    expect(screen.getByText('正文 document')).toHaveAttribute('data-value', '正文');
  });

  it('describes the displayed step rather than another running step, only on external panels', async () => {
    fixture.session.slots = [];
    fixture.session.projection = { nodes: {
      write_document: { execution: 'failed', validity: 'effective', requires_approval: false, reachability: 'reachable', readiness: 'blocked', branch: '' },
      prepare: { execution: 'running', validity: 'effective', requires_approval: false, reachability: 'reachable', readiness: 'blocked', branch: '' },
    } } as WorkflowSession['projection'];
    const view = render(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities: {}, compactEmptyStates: true }} />);
    await screen.findByRole('tab', { name: /成稿/ });
    await waitFor(() => expect(screen.getByText('步骤执行失败')).toBeVisible());
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.queryByText('步骤执行失败')).not.toBeInTheDocument();
    expect(view.container.querySelector('.workflow-panel__slot-placeholder')).toBeNull();
  });

  it('auto-expands an empty external slot when content arrives and respects an explicit collapse', async () => {
    fixture.session.slots = [];
    fixture.ui.tabs![1].composite_behavior = { hide_empty_columns: false };
    fixture.ui.tabs![1].slots[0].widget = { widgetType: 'text-markdown', collapseWhenEmpty: true };
    const view = render(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities: {}, compactEmptyStates: true }} />);
    await screen.findByRole('tab', { name: /成稿/, selected: true });
    const button = () => view.container.querySelector<HTMLButtonElement>('.workflow-panel__slot-collapse')!;
    expect(button()).toHaveAttribute('aria-expanded', 'false');
    fixture.session.slots = [{ slot_id: 'document', slot: 'document', step_id: 'write_document', selected: true, revision: 1, artifact_value: { text: 'arrived' } }] as WorkflowSession['slots'];
    view.rerender(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities: {}, compactEmptyStates: true }} />);
    expect(button()).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('正文 document')).toBeVisible();
    fireEvent.click(button());
    view.rerender(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities: {}, compactEmptyStates: true }} />);
    expect(button()).toHaveAttribute('aria-expanded', 'false');
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(button()).toBeNull();
    expect(screen.getByText('正文 document')).toBeVisible();
  });
});


it('keeps external streaming previews from replacing an editor with pending changes', async () => {
  fixture.session.status = 'active';
  fixture.session.steps![1] = { ...fixture.session.steps![1], status: 'running', task_id: 'task' };
  const view = render(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities: {} }} />);
  await screen.findByRole('tab', { name: /成稿/, selected: true });
  fireEvent.doubleClick(screen.getByText('正文 document'));
  view.rerender(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities: {
    task: { artifacts: [{ slot: 'document', content_type: 'text', seq: 2, value: { text: 'provisional' } }] },
  } }} />);
  expect(screen.queryByText('生成中预览')).not.toBeInTheDocument();
  expect(screen.getByText('正文 document')).toHaveAttribute('data-value', '正文');
  expect(screen.getByText('正文 document')).toHaveAttribute('data-readonly', 'false');
});

it('keeps the native status label on the external surface', async () => {
  render(<WorkflowPanel conversationId='layout-test' externalPresentation={{ activities: {} }} />);
  expect(await screen.findByText('已完成')).toBeVisible();
});

it('keeps saved output visible after execution fails and retries through external control', async () => {
  // API and slot renderer are test doubles. Snapshot normalization, shared panel,
  // previews, controls and command construction below are the real modules.
  const stored = structuredClone(fixture.session);
  stored.status = 'active';
  stored.steps = [{ ...stored.steps![1], status: 'running', task_id: 'task' }];
  const control: WorkflowControlView = {
    protocol: 'workflow.control.v1', session_id: stored.session_id, state_version: 4,
    continuation: 'awaiting_executor', active_executions: 1, active_execution_ids: ['attempt'],
    reviews: [], binding: { bound: true }, delivery: null,
    admission: { can_begin: false }, available_actions: ['stop'],
  };
  const getControl = vi.fn(async () => ({ data: { data: {
    session: structuredClone(stored), control: structuredClone(control),
    display: { status: control.continuation === 'failed' ? 'failed' as const : 'running' as const, reason: '', approval_step_id: '' },
    projection: { current: control.active_executions ? ['write_document'] : [] },
  } } }));
  const getSession = vi.fn(async () => { throw new Error('unexpected native fallback'); });
  const getProjection = vi.fn(async () => { throw new Error('unexpected native fallback'); });
  const read = () => loadWorkflowRunSnapshot(stored.session_id, { getControl, getSession, getProjection });
  const write = vi.fn(async () => {});
  const commands = controlActions(async () => (await read()).control!, write, () => 'retry-command');
  let snapshot = await read();
  fixture.session = snapshot.session;
  const activities = { task: { progress: 90, artifacts: [
    { slot: 'document', content_type: 'text', seq: 2, value: { text: 'unfinished preview' } },
  ] } };
  const panel = () => <WorkflowPanel conversationId='layout-test'
    externalPresentation={{ activities }}
    controlAdapter={panelAdapter(snapshot.control!, commands.execute)} />;
  const view = render(panel());
  expect(await screen.findByText('生成中预览')).toBeVisible();
  expect(screen.getByText('正文 document')).toHaveAttribute('data-value', 'unfinished preview');

  // The worker persisted a valid output before a post-step check failed.
  // A leftover streaming preview must neither hide that output nor imply success.
  stored.steps![0].status = 'failed';
  stored.slots![0].artifact_value = { text: 'saved before check failed' };
  control.state_version = 5;
  control.continuation = 'failed';
  control.active_executions = 0;
  control.active_execution_ids = [];
  control.available_actions = ['retry'];
  control.admission = { can_begin: false, reason: 'recovery_required' };
  snapshot = await read();
  fixture.session = snapshot.session;
  view.rerender(panel());

  expect(await screen.findByText(String(i18n.t('chat.workflowStatusFailed')))).toBeVisible();
  expect(screen.queryByText('生成中预览')).not.toBeInTheDocument();
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument();
  expect(screen.getByText('正文 document')).toHaveAttribute('data-value', 'saved before check failed');
  expect(screen.queryByRole('button', { name: String(i18n.t('chat.workflowContinueExecution')) })).not.toBeInTheDocument();
  expect(write).not.toHaveBeenCalled();

  fireEvent.click(screen.getByRole('button', { name: String(i18n.t('chat.workflowRerun')) }));
  await waitFor(() => expect(write).toHaveBeenCalledWith({
    command_id: 'retry-command', kind: 'retry', expected_state_version: 5, step_id: 'write_document',
  }));
  expect(write).toHaveBeenCalledOnce();
  expect(fixture.flush.mock.invocationCallOrder[0]).toBeLessThan(write.mock.invocationCallOrder[0]);
  expect(getSession).not.toHaveBeenCalled();
  expect(getProjection).not.toHaveBeenCalled();
});

describe('workflow follow and session presentation', () => {
  afterEach(() => vi.restoreAllMocks());

  function enableFollowing() {
    fixture.ui = { ...fixture.ui, source_type: 'builtin', follow_mode: { default: 'following' } };
    fixture.session = { ...fixture.session, status: 'active', current_step_id: 'prepare', steps: [], projection: undefined };
  }
  const following = () => screen.getByRole('button', { name: /^(跟随进度|自由浏览)$/ });
  const browsing = following;

  it('points the browse marker at the completed retry instead of an earlier step', async () => {
    fixture.ui.follow_mode = { default: 'following' };
    fixture.session.current_step_id = '';
    fixture.session.steps = [
      { ...fixture.session.steps![0], updated_at: '2026-11-06T09:52:38Z' },
      { ...fixture.session.steps![1], status: 'interrupted', validity: 'stale', updated_at: '2026-11-06T10:11:14Z' },
      { ...fixture.session.steps![1], id: 'retry', attempt: 2, updated_at: '2026-11-06T10:15:33Z' },
    ];
    fixture.session.projection = { completed: true, stale: ['write_document'], nodes: {
      prepare: { execution: 'succeeded', validity: 'effective', branch: 'active', requires_approval: false, reachability: 'unreachable', readiness: 'not_applicable' },
      write_document: { execution: 'succeeded', validity: 'effective', branch: 'active', requires_approval: false, reachability: 'unreachable', readiness: 'not_applicable' },
    } };
    render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    const earlier = screen.getByRole('tab', { name: '写作准备' });
    fireEvent.click(earlier);
    expect(within(screen.getByRole('tab', { name: /成稿.*当前/ })).getByLabelText('当前')).toBeVisible();
    expect(within(earlier).queryByLabelText('当前')).not.toBeInTheDocument();
  });

  it('follows and browses the academic research workflow without a viewing mode in its revision', async () => {
    const workflowId = 'academic_research_pipeline';
    const spec = load(readFileSync(resolve(process.cwd(), `../workflows/${workflowId}/workflow.yaml`), 'utf8')) as object;
    fixture.ui = hydrateWorkflowUI({ ...spec, source_type: 'builtin' });
    fixture.session = { ...fixture.session, workflow_id: workflowId, pinned_revision_id: 'published-revision',
      status: 'active', current_step_id: 'build_paper_outline', projection: undefined, steps: [], slots: [] };
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '大纲生成', selected: true });
    expect(following()).toHaveAttribute('aria-pressed', 'true');

    fireEvent.click(screen.getByRole('tab', { name: '研究设计' }));
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    fixture.session = { ...fixture.session, current_step_id: 'write_paper_draft' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('tab', { name: '研究设计', selected: true })).toBeVisible();

    fireEvent.click(following());
    await screen.findByRole('tab', { name: '全文生成', selected: true });
    expect(following()).toHaveAttribute('aria-pressed', 'true');
  });

  it('toggles the icon and accessible name without notifying on mount', async () => {
    enableFollowing();
    const notice = vi.spyOn(message, 'info');
    render(<WorkflowPanel conversationId='layout-test' />);
    const toggle = await screen.findByRole('button', { name: '跟随进度' });
    expect(toggle).toHaveTextContent('');
    expect(notice).not.toHaveBeenCalled();
    fireEvent.click(toggle);
    expect(screen.getByRole('button', { name: '自由浏览' })).toHaveAttribute('aria-pressed', 'false');
    expect(notice).toHaveBeenCalledTimes(1);
    fireEvent.click(toggle);
    await waitFor(() => expect(screen.getByRole('button', { name: '跟随进度' })).toHaveAttribute('aria-pressed', 'true'));
    expect(notice).toHaveBeenCalledTimes(2);
  });

  it('resumes following a failed retry even when its previous attempt is stale', async () => {
    enableFollowing();
    fixture.session = { ...fixture.session, status: 'failed', current_step_id: '', slots: [],
      steps: [
        { id: 'old', session_id: 'layout-test', step_id: 'write_document', attempt: 1, task_id: '',
          status: 'failed', validity: 'stale', created_at: '2026-09-16T00:00:00Z', updated_at: '' },
        { id: 'retry', session_id: 'layout-test', step_id: 'write_document', attempt: 2, task_id: '',
          status: 'failed', validity: 'effective', created_at: '2026-09-16T00:01:00Z', updated_at: '' },
      ],
      projection: { current: ['write_document'], stale: ['write_document'], nodes: {
        write_document: { execution: 'failed', validity: 'effective', branch: 'active',
          requires_approval: false, reachability: 'reachable', readiness: 'not_applicable' },
      } },
    };
    const send = vi.fn();
    render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByRole('button', { name: '跟随进度' });
    fireEvent.click(screen.getByRole('tab', { name: /写作准备/ }));
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(following());
    await waitFor(() => expect(screen.getByRole('tab', { name: /成稿/ })).toHaveAttribute('aria-selected', 'true'));
    expect(following()).toHaveAttribute('aria-pressed', 'true');
    expect(send).not.toHaveBeenCalled();
    expect(fixture.refresh).not.toHaveBeenCalled();
  });

  it('shows the retried step on the first render with the new runtime position', async () => {
    enableFollowing();
    fixture.ui.tabs!.splice(1, 0, { id: 'outline', step_id: 'write_outline', label: '大纲', slots: [] });
    const selectedTab = vi.fn();
    function Host({ retried }: { retried: boolean }) {
      useLayoutEffect(() => {
        if (retried) selectedTab(screen.getByRole('tab', { selected: true }).textContent);
      }, [retried]);
      return <WorkflowPanel conversationId='layout-test' />;
    }
    const view = render(<Host retried={false} />);
    await screen.findByRole('tab', { name: '写作准备', selected: true });
    fixture.session = { ...fixture.session, current_step_id: 'write_outline' };
    view.rerender(<Host retried />);
    expect(selectedTab).toHaveBeenCalledWith(expect.stringContaining('大纲'));
  });

  it('freezes the current tab before any manual tab selection and resumes without execution', async () => {
    enableFollowing();
    const send = vi.fn();
    const view = render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    await screen.findByRole('button', { name: '跟随进度' });
    fireEvent.click(browsing());
    fixture.session = { ...fixture.session, current_step_id: 'write_document' };
    view.rerender(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
    expect(screen.getByRole('tab', { name: '写作准备', selected: true })).toBeVisible();
    expect(screen.getByRole('tab', { name: /成稿.*当前/ })).toBeVisible();
    fireEvent.click(following());
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(following()).toHaveAttribute('aria-pressed', 'true');
    expect(send).not.toHaveBeenCalled();
    expect(fixture.refresh).not.toHaveBeenCalled();
  });

  it('restores free browse and stable tab identity after insertion and remount', async () => {
    enableFollowing();
    fixture.ui.tabs!.unshift({ id: 'new', label: '新增步骤', slots: [], hide_when_material: 'skip_new' });
    fixture.ui.tab_visibility_ready_material = 'plan_ready';
    let view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('button', { name: /^(跟随进度|自由浏览)$/ });
    fireEvent.click(screen.getByRole('tab', { name: '成稿' }));
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    fixture.session = { ...fixture.session, slots: [...fixture.session.slots!,
      { slot: 'plan_ready', slot_id: 'plan_ready', selected: true, revision: 1 } as SlotRevision,
    ] };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(screen.getByRole('tab', { name: '新增步骤' })).toBeVisible();
    expect(screen.getByRole('tab', { name: '成稿', selected: true })).toBeVisible();
    view.unmount();
    fixture.focusedTab = undefined;
    view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
  });

  it('enters browse for editing and history and protects edits when resume saving fails', async () => {
    const notice = vi.spyOn(message, 'info');
    enableFollowing();
    fixture.session.current_step_id = 'write_document';
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('button', { name: '跟随进度' });
    fireEvent.click(screen.getByRole('button', { name: '查看历史' }));
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(following());
    await waitFor(() => expect(following()).toHaveAttribute('aria-pressed', 'true'));
    fireEvent.doubleClick(screen.getByText('正文 document'));
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    fixture.session = { ...fixture.session, current_step_id: 'prepare' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    fixture.flush.mockResolvedValue(false);
    fixture.flush.mockClear();
    notice.mockClear();
    fireEvent.click(following());
    await waitFor(() => expect(fixture.flush).toHaveBeenCalledOnce());
    expect(await screen.findByText('保存未完成，请保存成功后再恢复跟随。')).toBeVisible();
    expect(notice).not.toHaveBeenCalled();
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByRole('tab', { name: '成稿', selected: true })).toBeVisible();
    fixture.flush.mockResolvedValue(true);
    fireEvent.click(following());
    await screen.findByRole('tab', { name: '写作准备', selected: true });
  });

  it('ignores a late save after the user browses elsewhere or changes workflow runs', async () => {
    const notice = vi.spyOn(message, 'info');
    enableFollowing();
    fixture.session.current_step_id = 'write_document';
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('button', { name: /^(跟随进度|自由浏览)$/ });
    fireEvent.click(browsing());
    notice.mockClear();
    let complete!: (saved: boolean) => void;
    fixture.flush.mockImplementationOnce(() => new Promise(resolve => { complete = resolve; }));
    fireEvent.click(following());
    expect(following()).toBeDisabled();
    fireEvent.click(screen.getByRole('tab', { name: '写作准备' }));
    await act(async () => complete(true));
    expect(notice).not.toHaveBeenCalled();
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByRole('tab', { name: '写作准备', selected: true })).toBeVisible();
    expect(following()).toBeEnabled();
    fireEvent.click(screen.getByRole('tab', { name: /成稿/ }));
    fixture.flush.mockImplementationOnce(() => new Promise(resolve => { complete = resolve; }));
    fireEvent.click(following());
    fixture.session = { ...fixture.session, session_id: 'next-run', current_step_id: 'prepare' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    fireEvent.click(await screen.findByRole('button', { name: /^(跟随进度|自由浏览)$/ }));
    notice.mockClear();
    await act(async () => complete(true));
    expect(notice).not.toHaveBeenCalled();
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByRole('tab', { name: '写作准备', selected: true })).toBeVisible();
    expect(following()).toBeEnabled();
  });

  it('enters browse for artifact preview, stays free after close and exits preview on explicit follow', async () => {
    enableFollowing();
    fixture.session.current_step_id = 'write_document';
    function Host() {
      const controller = useArtifactPreviewController('layout-test');
      return <ArtifactPreviewContext.Provider value={controller}>
        <button onClick={() => controller.open({ key: 'plan:1', filename: 'plan.json', content: 'plan',
          workflow: { sessionId: 'layout-test', stepId: 'prepare' } })}>预览计划</button>
        <WorkflowPanel conversationId='layout-test' />
      </ArtifactPreviewContext.Provider>;
    }
    render(<Host />);
    await screen.findByRole('button', { name: /^(跟随进度|自由浏览)$/ });
    fireEvent.click(screen.getByRole('button', { name: '预览计划' }));
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    expect(screen.getByRole('tab', { name: '写作准备', selected: true })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '关闭预览' }));
    expect(browsing()).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(screen.getByRole('button', { name: '预览计划' }));
    fireEvent.click(following());
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(screen.queryByRole('region', { name: 'plan.json' })).not.toBeInTheDocument();
  });

  it('expands any builtin and keeps shrinking only for the same session', async () => {
    fixture.ui.source_type = 'builtin';
    fixture.session.status = 'active';
    let view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('button', { name: '缩小工作流面板' });
    expect(following()).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(screen.getByRole('button', { name: '缩小工作流面板' }));
    fixture.session = { ...fixture.session, status: 'completed' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    expect(document.querySelector('.workflow-panel--expanded')).toBeNull();
    view.unmount();
    view = render(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('tab', { name: '成稿', selected: true });
    expect(document.querySelector('.workflow-panel--expanded')).toBeNull();
    fixture.session = { ...fixture.session, session_id: 'new-run', status: 'active' };
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await screen.findByRole('button', { name: '缩小工作流面板' });
  });
});


it.each(['research_topic', 'refine_topic', 'literature_review', 'experiment', 'data_analysis',
  'write_outline', 'write_document', 'peer_review', 'revise_document', 'reading_reflection', 'finish'])(
  'automatically hands %s over to its published complete document', async (stepId) => {
    const slot = `${stepId}_document`;
    fixture.ui = { tabs: [{ id: stepId, step_id: stepId, label: '当前文档', layout: 'list',
      slots: [{ id: slot, label: '当前文档', type: 'file' }] }] };
    fixture.session = { ...fixture.session, workflow_id: 'paper-writing', status: 'active',
      current_step_id: stepId, projection: { current: [stepId] },
      steps: [{ id: 'current-attempt', session_id: 'layout-test', step_id: stepId, task_id: 'owner',
        attempt: 2, status: 'running', created_at: '', updated_at: '' }],
      slots: [{ slot_id: slot, slot, step_id: stepId, revision: 1, attempt: 1, selected: true,
        producer_attempt_id: 'old', artifact_value: { text: '旧文档' }, created_at: '' }],
    };
    const preview: TaskArtifactStream = { task_id: 'owner', slot, stream_id: 'live', chunk_index: 3,
      content_type: 'text/markdown', content: '已经返回的完整预览', state: 'ended' };
    useTaskCenterStore.getState().upsertTask('layout-test', { task_id: 'owner', status: 'running', artifact_streams: [preview] });
    const view = render(<WorkflowPanel conversationId='layout-test' />);
    await waitFor(() => expect(screen.getByTestId('live-preview')).toHaveTextContent('已经返回的完整预览'));
    if (stepId === 'data_analysis') {
      expect(await screen.findByText('正在分析数据', { selector: '[role="status"]' })).toBeVisible();
      expect(fixture.getPaperProgress).toHaveBeenCalledOnce();
      expect(fixture.getPaperProgress).toHaveBeenCalledWith(
        expect.stringContaining('/api/chat/paper-f4/tasks/owner/progress'), expect.any(Object));
      expect(fixture.openPaperProgress).toHaveBeenCalledOnce();
      expect(fixture.openPaperProgress).toHaveBeenCalledWith(
        expect.stringContaining('/api/chat/paper-f4/tasks/owner/progress?stream=1'));
    }
    fixture.session.steps![0].status = 'succeeded';
    fixture.session.slots = [{ ...fixture.session.slots![0], revision: 2, attempt: 2,
      producer_attempt_id: 'current-attempt', artifact_value: { text: '完整正式文档' } }];
    view.rerender(<WorkflowPanel conversationId='layout-test' />);
    await waitFor(() => expect(screen.queryByTestId('live-preview')).not.toBeInTheDocument());
    expect(view.container.querySelector('article[data-value="完整正式文档"]')).toBeInTheDocument();
    expect(fixture.refresh).not.toHaveBeenCalled();
    view.unmount();
    if (stepId === 'data_analysis') expect(fixture.closePaperProgress).toHaveBeenCalledOnce();
  },
);

it.each([false, true])('preserves mainline no_advance controls without adding continuation (external=%s)', async external => {
  fixture.session.status = 'waiting';
  fixture.session.projection = {
    display: { status: 'failed', reason: 'no_advance', approval_step_id: '' },
    ready: ['next'], current: [], nodes: {
      write_document: { execution: 'succeeded', validity: 'effective', requires_approval: false, reachability: 'reachable', readiness: 'not_applicable', branch: 'active' },
      next: { execution: 'none', validity: 'effective', requires_approval: true, reachability: 'reachable', readiness: 'ready', branch: 'active' },
    },
  };
  const send = vi.fn(async (_message: string) => true);
  const execute = vi.fn(async () => {});
  render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} controlAdapter={external ? { execute } : undefined} />);
  expect(await screen.findByRole('button', { name: '重试' })).toBeEnabled();
  expect(screen.queryByRole('button', { name: '保存并继续' })).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
  expect(screen.queryByRole('group', { name: '工作流审批操作' })).not.toBeInTheDocument();
  expect(send).not.toHaveBeenCalled();
  expect(execute).not.toHaveBeenCalled();
});

it.each(['awaiting_user', 'stopped'] as const)('uses the shared approval step despite host continuation %s', async continuation => {
  fixture.session.status = 'waiting';
  fixture.session.projection!.display = { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' };
  const review = { id: 'review', step_id: 'write_document', execution_id: 'attempt', status: 'pending' as const, version: 3, manifest_hash: 'manifest' };
  const execute = vi.fn(async () => {});
  const control: WorkflowControlView = {
    protocol: 'workflow.control.v1', session_id: 'layout-test', state_version: 8,
    continuation, reviews: [{ ...review, id: 'other-review', step_id: 'prepare' }, review], active_executions: 0, active_execution_ids: [],
    binding: { bound: true }, admission: { can_begin: false }, delivery: null, available_actions: ['resume'],
  };
  render(<WorkflowPanel conversationId='layout-test' embedded controlAdapter={panelAdapter(control, execute)} />);
  fireEvent.click(await screen.findByRole('button', { name: '继续执行' }));
  await waitFor(() => expect(execute).toHaveBeenCalledOnce());
  expect(execute).toHaveBeenCalledWith({ kind: 'confirm_and_continue', stepId: 'write_document', review });
  expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument();
});


it.each([false, true])('labels the PPT input-change action by whether the next step has an invalidated result (result=%s)', async hasResult => {
  fixture.session.workflow_id = 'ppt-workflow';
  fixture.session.status = 'waiting';
  fixture.session.projection = {
    display: { status: 'waiting', reason: 'inputs_changed', approval_step_id: '' },
    current: [], ready: ['write_document'], nodes: { write_document: {
      execution: 'none', requires_approval: true, validity: 'stale',
      reachability: 'reachable', readiness: 'ready', branch: 'active',
    } },
  };
  fixture.session.steps = fixture.session.steps!
    .filter(step => hasResult || step.step_id !== 'write_document')
    .map(step => ({ ...step, validity: 'stale' }));
  if (!hasResult) {
    fixture.session.current_step_id = 'prepare';
    fixture.session.slots = [];
  }
  const label = hasResult ? '重新生成' : '继续';
  const status = hasResult ? '等待重新生成' : '等待下一步';
  const send = vi.fn();
  const native = render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
  expect(await screen.findByText(status)).toBeVisible();
  expect(screen.queryByRole('group', { name: '工作流审批操作' })).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: hasResult ? '继续' : '重新生成' })).not.toBeInTheDocument();
  await act(async () => fireEvent.click(screen.getByRole('button', { name: label })));
  expect(send).toHaveBeenCalledWith(label, { session_id: 'layout-test', kind: 'continue', expected_state_version: 0 });
  native.unmount();
  const execute = vi.fn(async () => {});
  render(<WorkflowPanel conversationId='layout-test' controlAdapter={{ execute }} />);
  expect(await screen.findByText(status)).toBeVisible();
  await act(async () => fireEvent.click(screen.getByRole('button', { name: label })));
  expect(execute).toHaveBeenCalledWith({ kind: 'continue' });
});


it('does not approve obsolete results when saving edits invalidates the checkpoint', async () => {
  fixture.session.status = 'waiting';
  fixture.session.projection = {
    display: { status: 'waiting', reason: 'approval_required', approval_step_id: 'write_document' },
    current: [], ready: [], nodes: { write_document: {
      execution: 'succeeded', requires_approval: true, validity: 'effective',
      reachability: '', readiness: '', branch: 'active',
    } },
  };
  fixture.flush.mockImplementationOnce(async () => {
    fixture.session = { ...fixture.session, state_version: 1,
      steps: fixture.session.steps!.map(step => ({ ...step, validity: 'stale' })),
      projection: { ...fixture.session.projection,
        display: { status: 'waiting', reason: 'inputs_changed', approval_step_id: '' },
        ready: ['write_document'], nodes: { write_document: {
          execution: 'none', requires_approval: true, validity: 'stale',
          reachability: 'reachable', readiness: 'ready', branch: 'active',
        } },
      },
    };
    return true;
  });
  const send = vi.fn();
  render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
  fireEvent.click(await screen.findByRole('tab', { name: '成稿' }));
  await screen.findByRole('button', { name: '发布' });
  const approve = await screen.findByRole('button', { name: '继续执行' });
  await act(async () => fireEvent.click(approve));
  expect(fixture.flush).toHaveBeenCalledOnce();
  expect(send).not.toHaveBeenCalled();
  expect(await screen.findByText('等待重新生成')).toBeVisible();
  await act(async () => fireEvent.click(screen.getByRole('button', { name: '重新生成' })));
  expect(send).toHaveBeenCalledWith('重新生成', { session_id: 'layout-test', kind: 'continue', expected_state_version: 1 });
});


it.each([false, true])('shows the scientific plan, code and error instead of tool rows (external=%s)', async external => {
  fixture.ui = { tabs: [{ id: 'data_analysis', step_id: 'data_analysis', label: '数据分析', layout: 'list', slots: [] }] };
  fixture.session = { ...fixture.session, workflow_id: 'paper-writing', status: 'active', current_step_id: 'data_analysis',
    projection: { current: ['data_analysis'] }, slots: [],
    steps: [{ id: 'analysis-attempt', session_id: 'layout-test', step_id: 'data_analysis', task_id: 'owner',
      attempt: 2, status: 'running', created_at: '', updated_at: '' }] };
  const base = { order: 1, started_at: null, finished_at: null, elapsed_ms: null };
  fixture.getPaperProgress.mockResolvedValue({ data: { task_id: 'owner', execution_id: 'agent-run', revision: 10,
    status: 'failed', process_steps: [
      { ...base, step_id: 'f4-agent-1', title: '分析方案 · 第 1 次', status: 'succeeded', summary: '比较真实样本的平均得分。' },
      { ...base, step_id: 'f4-agent-2', title: '统计代码 · 第 1 次', status: 'succeeded',
        output: { text: 'def analyze(tables, plan, rng): return missing_value', format: 'python', mode: 'complete', estimated_tokens: 12 } },
      { ...base, step_id: 'f4-agent-3', title: '统计执行与结果校验 · 第 1 次', status: 'failed', summary: 'NameError: missing_value' },
    ], timing: { started_at: null, finished_at: null, measured_at: '' } } });
  useTaskCenterStore.getState().upsertTask('layout-test', { task_id: 'owner', status: 'running', execution_log: [
    { type: 'tool_calls', content: '', tool_calls: [{ id: 'analysis', name: 'paper_analyze', args: {} }] }] });
  render(<WorkflowPanel conversationId='layout-test' controlAdapter={external ? { execute: vi.fn() } : undefined} />);
  expect(await screen.findByText('本次分析未完成', { selector: '[role="status"]' })).toBeVisible();
  fireEvent.click(screen.getByText('查看执行记录'));
  expect(screen.getByText('比较真实样本的平均得分。')).toBeVisible();
  expect(screen.getByRole('alert')).toHaveTextContent('NameError: missing_value');
  expect(screen.getByText('查看本轮代码')).toBeVisible();
  expect(screen.getByText('def analyze(tables, plan, rng): return missing_value')).toBeInTheDocument();
  expect(screen.queryByText('paper_analyze')).not.toBeInTheDocument();
  expect(screen.queryByText(/次工具调用/)).not.toBeInTheDocument();
});

it('resumes the analysis phase clock from the last result and ticks between snapshots', async () => {
  fixture.ui = { tabs: [{ id: 'data_analysis', step_id: 'data_analysis', label: '数据分析', layout: 'list', slots: [] }] };
  fixture.session = { ...fixture.session, workflow_id: 'paper-writing', status: 'active', current_step_id: 'data_analysis',
    projection: { current: ['data_analysis'] }, slots: [],
    steps: [{ id: 'analysis-attempt', session_id: 'layout-test', step_id: 'data_analysis', task_id: 'owner',
      attempt: 1, status: 'running', created_at: '2026-12-09T10:00:00Z', updated_at: '' }] };
  fixture.getPaperProgress.mockResolvedValue({ data: { task_id: 'owner', execution_id: 'run', revision: 4, status: 'running',
    process_steps: [{ step_id: 'f4-agent-4', order: 4, title: '准备下一阶段分析内容', status: 'running',
      started_at: '2026-12-09T10:01:30Z', finished_at: null, elapsed_ms: null }],
    timing: { started_at: '2026-12-09T10:00:00Z', measured_at: '2026-12-09T10:01:35Z', finished_at: null } } });
  vi.useFakeTimers();
  try {
    await act(async () => { render(<WorkflowPanel conversationId='layout-test' />); });
    expect(screen.getByText('本阶段已用时 5 秒')).toBeVisible();
    expect(screen.getByText('总耗时 1 分 35 秒')).toBeVisible();
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(screen.getByText('本阶段已用时 7 秒')).toBeVisible();
  } finally {
    vi.useRealTimers();
  }
});

it('places the analysis empty state outside the narrow timeline marker column', async () => {
  fixture.ui = { tabs: [{ id: 'data_analysis', step_id: 'data_analysis', label: '数据分析', layout: 'list', slots: [] }] };
  fixture.session = { ...fixture.session, workflow_id: 'paper-writing', status: 'active', current_step_id: 'data_analysis',
    projection: { current: ['data_analysis'] }, slots: [],
    steps: [{ id: 'analysis-attempt', session_id: 'layout-test', step_id: 'data_analysis', task_id: 'owner',
      attempt: 1, status: 'running', created_at: '', updated_at: '' }] };
  fixture.getPaperProgress.mockResolvedValue({ data: { task_id: 'owner', execution_id: 'pending', revision: 0,
    status: 'running', process_steps: [], timing: { started_at: null, finished_at: null, measured_at: '' } } });
  render(<WorkflowPanel conversationId='layout-test' />);
  const empty = await screen.findByText('当前任务尚无可展示的执行记录。');
  expect(empty.tagName).toBe('P');
  expect(empty.closest('li')).toBeNull();
});


it('opens the selected workflow definition directly without replacing the artifact area', async () => {
  fixture.versions.mockResolvedValue({ sessionId: 'layout-test', enabled: true, currentVersionId: 'current', versions: [
    { id: 'current', displayVersion: 'v0.9.1', summary: '增加版式检查', changes: [], outcome: 'passed', hasUnvalidatedEdits: false },
    { id: 'initial', displayVersion: 'v0.9', isBaseline: true, summary: '初始工作流版本', changes: [], outcome: 'passed', hasUnvalidatedEdits: false },
  ] });
  versionNavigation.mockClear();
  render(<WorkflowPanel conversationId='layout-test' />);
  const artifact = await screen.findByText('正文 document');
  fireEvent.click(screen.getByRole('button', { name: '工作流版本' }));
  fireEvent.click(await screen.findByRole('button', { name: 'v0.9' }));
  expect(versionNavigation).toHaveBeenCalledWith('/memory-management/workflows/conversations/layout-test/versions/initial');
  expect(screen.queryByRole('region', { name: '版本变更说明' })).not.toBeInTheDocument();
  expect(artifact).toBeVisible();
  expect(screen.getByLabelText('当前运行版本 v0.9.1')).toBeInTheDocument();
});


it.each(['dynamic', 'auto'])('handles adaptive clarification according to execution mode (%s)', async mode => {
  const version = { id: 'help-v', displayVersion: 'v0.5.1', summary: '需要确认来源', question: '应采用哪份数据？', questionStepId: 'write_document', changes: [], outcome: 'pending' };
  fixture.versions.mockResolvedValue({ sessionId: fixture.session.session_id, stateVersion: 8, workflowMode: mode,
    enabled: true, currentVersionId: version.id, versions: [version] });
  fixture.answerAdaptive.mockImplementation(async () => {
    const answered = { sessionId: fixture.session.session_id, stateVersion: 9, workflowMode: mode,
      enabled: true, currentVersionId: version.id, versions: [{ ...version, answer: '第二份' }],
      answerContinuation: { session_id: fixture.session.session_id, kind: 'adaptive_answer', question_version_id: version.id, expected_state_version: 9 } };
    fixture.versions.mockResolvedValue(answered);
    return answered;
  });
  const send = vi.fn(async () => {});
  render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
  await waitFor(() => expect(fixture.versions).toHaveBeenCalled());
  if (mode === 'auto') {
    await screen.findByRole('switch', { name: '动态' });
    expect(screen.queryByText('应采用哪份数据？')).not.toBeInTheDocument();
    expect(fixture.answerAdaptive).not.toHaveBeenCalled();
    return;
  }
  const question = await screen.findByText('应采用哪份数据？');
  expect(question.closest('.workflow-panel__topbar')).toBeNull();
  expect(question.closest('.workflow-panel__input-request')?.parentElement)
    .toBe(screen.getByLabelText('工作流面板'));
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '第二份' } });
  fireEvent.click(screen.getByRole('button', { name: /提\s*交/ }));
  await waitFor(() => expect(fixture.answerAdaptive).toHaveBeenCalledWith(fixture.session.session_id, 'help-v', 8, expect.stringContaining('第二份')));
  await waitFor(() => expect(send).toHaveBeenCalledOnce());
  expect(send).toHaveBeenCalledWith('已补充动态工作流所需信息，请读取最新状态继续执行。', {
    session_id: fixture.session.session_id, kind: 'adaptive_answer',
    question_version_id: 'help-v', expected_state_version: 9,
  });
  expect(screen.queryByText('应采用哪份数据？')).not.toBeInTheDocument();
});


it.each(['refused', 'throws', 'busy'])('retries saved adaptive answers without asking again after %s', async failure => {
  const version = { id: 'help-v', displayVersion: 'v0.5.1', summary: '确认来源', question: '应采用哪份数据？', changes: [], outcome: 'pending' };
  const command = { session_id: fixture.session.session_id, kind: 'adaptive_answer', question_version_id: version.id, expected_state_version: 9 };
  const answered = { sessionId: fixture.session.session_id, stateVersion: 9, workflowMode: 'dynamic',
    enabled: true, currentVersionId: version.id, versions: [{ ...version, answer: '第二份' }], answerContinuation: command };
  fixture.versions.mockResolvedValue({ ...answered, answerContinuation: undefined, stateVersion: 8, versions: [version] });
  fixture.answerAdaptive.mockImplementation(async () => { fixture.versions.mockResolvedValue(answered); return answered; });
  const send = vi.fn(async () => { if (failure === 'throws') throw new Error('Connection lost'); return false; });
  const view = render(<WorkflowPanel conversationId='layout-test' chatBusy={failure === 'busy'} onSendMessage={send} />);
  await screen.findByText('应采用哪份数据？');
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '第二份' } });
  fireEvent.click(screen.getByRole('button', { name: /提\s*交/ }));
  await waitFor(() => expect(fixture.answerAdaptive).toHaveBeenCalledOnce());
  await waitFor(() => expect(screen.queryByText('应采用哪份数据？')).not.toBeInTheDocument());
  if (failure !== 'busy') await waitFor(() => expect(send).toHaveBeenCalledOnce());
  else expect(send).not.toHaveBeenCalled();
  // A reload recovers the pending dispatch from the service, without a local retry cache.
  view.unmount();
  send.mockImplementation(async () => { fixture.versions.mockResolvedValue({ ...answered, answerContinuation: undefined }); return true; });
  render(<WorkflowPanel conversationId='layout-test' onSendMessage={send} />);
  const retry = await screen.findByRole('button', { name: '继续' });
  await waitFor(() => expect(retry).toBeEnabled());
  fireEvent.click(retry);
  await waitFor(() => expect(send).toHaveBeenLastCalledWith('已补充动态工作流所需信息，请读取最新状态继续执行。', command));
  await waitFor(() => expect(screen.queryByRole('button', { name: '继续' })).not.toBeInTheDocument());
  expect(fixture.answerAdaptive).toHaveBeenCalledOnce();
});

it.each(['same', 'different', 'no-source', 'other-step'])(
  'shows Writer resources once while retaining distinct material (%s)', async kind => {
    fixture.session.workflow_id = 'writer-workflow';
    fixture.session.current_step_id = 'prepare';
    fixture.ui.tabs = [{ id: 'prepare', step_id: 'prepare', label: '写作准备', layout: 'list', slots: [
      { id: 'writing_brief', label: '写作准备', type: 'file', widget: { widgetType: 'writer-document' } },
      { id: 'source_materials', label: '上传材料', type: 'file', cardinality: 'list', widget: { widgetType: 'writer-document', readOnly: true } },
      { id: 'source_document', label: '资源文档', type: 'file' },
    ] }];
    const document = (hash: string) => ({ representation: 'markdown', schema: 'text/markdown', editable: false,
      capabilities: [], render_context: { source_hash: hash, code_fences: [], images: [] } });
    const revision = (id: string, hash: string, index?: number): SlotRevision => ({
      slot_id: id, slot: id, artifact_id: `${id}-${index ?? -1}`, step_id: 'prepare', revision: 1, selected: true,
      created_at: '', artifact_value: { path: `/snapshot/${id}-${index ?? -1}.md` }, document: document(hash),
      ...(index === undefined ? {} : { list_index: index, sort_order: index + 1 }),
    });
    const source = revision('source_document', kind === 'different' ? 'different' : 'same');
    if (kind === 'other-step') source.step_id = 'write_document';
    fixture.session.slots = [revision('writing_brief', 'brief'), revision('source_materials', 'same', 0),
      revision('source_materials', 'additional', 1), ...(kind === 'no-source' ? [] : [source])];
    render(<WorkflowPanel conversationId='layout-test' />);
    const panel = await screen.findByRole('tabpanel', { name: '写作准备' });
    const articles = within(panel).getAllByRole('article');
    expect(articles.filter(item => item.textContent?.includes('source_materials'))).toHaveLength(kind === 'same' ? 1 : 2);
    expect(articles.filter(item => item.textContent?.includes('source_document'))).toHaveLength(
      kind === 'no-source' || kind === 'other-step' ? 0 : 1);
    expect(panel).not.toHaveTextContent('上传材料');
    expect(panel).toHaveTextContent('资源文档');
  },
);
