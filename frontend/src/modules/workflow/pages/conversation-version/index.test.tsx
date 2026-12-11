import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useImperativeHandle, type ComponentProps } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { RefSelectProps } from 'antd/es/select';
import type StateGraphEditor from '../../components/StateGraphEditor';
import type { AdaptiveVersionContent } from '../../workflowAdaptiveApi';
import WorkflowConversationVersionPage from './index';

const mocks = vi.hoisted(() => ({ navigate: vi.fn(), get: vi.fn(), save: vi.fn(), publish: vi.fn(), flush: vi.fn(), validate: vi.fn(), list: vi.fn(), historyList: vi.fn(), historyGet: vi.fn(), scrollTo: vi.fn(), editHistory: vi.fn(), repair: vi.fn(), props: {} as ComponentProps<typeof StateGraphEditor> }));
vi.mock('antd', async importOriginal => {
  const actual = await importOriginal<typeof import('antd')>();
  const { forwardRef, useRef, useImperativeHandle } = await import('react');
  const Select = forwardRef<RefSelectProps, ComponentProps<typeof actual.Select>>(function ObservedSelect(props, ref) {
    const inner = useRef<RefSelectProps>(null);
    useImperativeHandle(ref, () => ({
      focus: options => inner.current?.focus(options),
      blur: () => inner.current?.blur(),
      scrollTo: config => { mocks.scrollTo(config); inner.current?.scrollTo(config); },
      get nativeElement() { return inner.current!.nativeElement; },
    }));
    return <actual.Select {...props} ref={inner} />;
  });
  return { ...actual, Select };
});
vi.mock('react-router-dom', () => ({ useParams: () => ({ sessionId: 'session', versionId: 'version' }), useNavigate: () => mocks.navigate }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock('@/components/request', () => ({ getLocalizedErrorMessage: (error: Error) => error.message }));
vi.mock('../../workflowAdaptiveApi', () => ({ getAdaptiveVersion: mocks.get, saveAdaptiveVersion: mocks.save, publishAdaptiveVersion: mocks.publish, validateAdaptiveVersion: mocks.validate, getAdaptiveVersions: mocks.list, editAdaptiveHistory: mocks.editHistory, repairAdaptiveVersion: mocks.repair }));
vi.mock('../../workflowDraftApi', () => ({ listWorkflowVersions: mocks.historyList, getWorkflowVersion: mocks.historyGet }));
vi.mock('../../components/StateGraphEditor', () => ({ default: (props: ComponentProps<typeof StateGraphEditor>) => {
  mocks.props = props;
  useImperativeHandle(props.editorRef, () => ({ flushPendingChanges: mocks.flush }));
  return <div role='region' aria-label='Node editor' data-readonly={props.readonly}>{props.workflowName}{props.topbarExtra}{props.topbarActions}</div>;
} }));
const content: AdaptiveVersionContent = { canPublish: true, conversationId: 'original-chat', workflowName: 'Image workflow', baselineVersion: 'v0.5', baselineChanges: [], isBaseline: false, id: 'version', displayVersion: 'v0.5.2', summary: 'Improve prompts', changes: [], outcome: 'passed', hasUnvalidatedEdits: false, editVersion: 3,
  files: { 'workflow.yaml': 'id: demo', 'scenario/state.yml': 'steps: {}', 'scenario/scenario.md': 'User requirements', 'scenario/layout.json': '{}' } };
const payload = { workflowYaml: 'id: demo', stateYaml: 'steps: {check: {prompt: Verify}}', scenarioContent: 'User requirements', scriptsContent: '{}', stateLayoutContent: '{}' };
beforeEach(() => {
  mocks.navigate.mockReset(); mocks.scrollTo.mockReset();
  mocks.list.mockReset().mockResolvedValue({ versions: [] });
  mocks.historyList.mockReset().mockResolvedValue([]); mocks.historyGet.mockReset(); mocks.editHistory.mockReset(); mocks.repair.mockReset();
  mocks.get.mockReset().mockResolvedValue(content); mocks.save.mockReset(); mocks.publish.mockReset();
  mocks.flush.mockReset().mockResolvedValue(true); mocks.validate.mockReset().mockResolvedValue([]);
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

describe('conversation version editor', () => {
  it('edits and publishes a generated initial version directly', async () => {
    const initial = { ...content, isBaseline: true, editable: true, displayVersion: 'v0.1' };
    const saved = { ...initial, editVersion: 4, files: { ...content.files, 'scenario/state.yml': payload.stateYaml } };
    mocks.get.mockResolvedValue(initial);
    mocks.save.mockResolvedValue(saved);
    mocks.flush.mockImplementation(async () => { await mocks.props.onSave?.(payload); return true; });
    mocks.publish.mockResolvedValue({ ...saved, publishedVersion: 'v0.1', canPublish: false });
    render(<WorkflowConversationVersionPage />);
    await screen.findByRole('region', { name: 'Node editor' });
    expect(mocks.props.readonly).toBe(false);
    expect(screen.queryByRole('button', { name: '编辑此版本' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'chat.workflowPublishVersion' }));
    await waitFor(() => expect(mocks.publish).toHaveBeenCalledWith('session', 'version', 4));
    expect(mocks.save).toHaveBeenCalledWith('session', 'version', 3, payload, content.summary);
    expect(mocks.editHistory).not.toHaveBeenCalled();
    await waitFor(() => expect(mocks.props.initialStateYaml).toBe(payload.stateYaml));
    expect(mocks.props.readonly).toBe(false);
  });

  it.each([true, false])('uses the shared breadcrumb layout and saves before returning (baseline: %s)', async (isBaseline) => {
    mocks.get.mockResolvedValue({ ...content, isBaseline });
    render(<WorkflowConversationVersionPage />);
    await screen.findByText(content.workflowName);
    expect(mocks.props.showEmptyHint).toBe(false);
    expect(screen.queryByText('chat.workflowBaselineReadonly')).not.toBeInTheDocument();
    fireEvent.click(screen.getByText('chat.workflowReturnConversation'));
    await waitFor(() => expect(mocks.navigate).toHaveBeenCalledWith('/agent/chat/home/original-chat'));
    expect(mocks.flush).toHaveBeenCalledTimes(isBaseline ? 0 : 1);
  });

  it('saves changes from the version details dialog before publishing', async () => {
    const updatedSummary = 'Clarify the output requirements';
    mocks.save.mockResolvedValue({ ...content, summary: updatedSummary, editVersion: 4 });
    mocks.publish.mockResolvedValue({ ...content, summary: updatedSummary, editVersion: 4, publishedVersion: 'v0.5.3' });
    render(<WorkflowConversationVersionPage />);
    fireEvent.click(await screen.findByRole('button', { name: 'chat.workflowVersionChangesButton' }));
    fireEvent.change(screen.getByRole('textbox', { name: 'chat.workflowVersionDetails' }), { target: { value: updatedSummary } });
    fireEvent.click(screen.getByRole('button', { name: 'chat.workflowPublishVersion' }));
    await waitFor(() => expect(mocks.publish).toHaveBeenCalledWith('session', 'version', 4));
    expect(mocks.save).toHaveBeenCalledWith('session', 'version', 3, expect.anything(), updatedSummary);
    expect(mocks.save.mock.invocationCallOrder[0]).toBeLessThan(mocks.publish.mock.invocationCallOrder[0]);
  });

  it('keeps edits on the page when saving fails and allows retrying the return action', async () => {
    mocks.flush.mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    render(<WorkflowConversationVersionPage />);
    fireEvent.click(await screen.findByText('chat.workflowReturnConversation'));
    await waitFor(() => expect(mocks.flush).toHaveBeenCalledTimes(1));
    expect(mocks.navigate).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText('chat.workflowReturnConversation'));
    await waitFor(() => expect(mocks.navigate).toHaveBeenCalledWith('/agent/chat/home/original-chat'));
    expect(mocks.publish).not.toHaveBeenCalled();
  });

  it('flushes pending node edits before publishing the exact saved version, keeps the conversation copy editable', async () => {
    const saved = { ...content, editVersion: 4, hasUnvalidatedEdits: true, files: { ...content.files, 'scenario/state.yml': payload.stateYaml } };
    mocks.save.mockResolvedValue(saved);
    mocks.flush.mockImplementation(async () => { await mocks.props.onSave?.(payload); return true; });
    mocks.publish.mockResolvedValue({ ...saved, publishedVersion: 'v0.5.1' });
    render(<WorkflowConversationVersionPage />);
    await screen.findByRole('region', { name: 'Node editor' });
    fireEvent.click(screen.getByRole('button', { name: 'chat.workflowPublishVersion' }));
    await waitFor(() => expect(mocks.publish).toHaveBeenCalledWith('session', 'version', 4));
    expect(mocks.save).toHaveBeenCalledWith('session', 'version', 3, payload, content.summary);
    expect(mocks.save.mock.invocationCallOrder[0]).toBeLessThan(mocks.publish.mock.invocationCallOrder[0]);
    await waitFor(() => expect(mocks.props.initialStateYaml).toBe(payload.stateYaml));
    expect(screen.getByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'false');
    await waitFor(() => expect(mocks.props.initialStateYaml).toBe(payload.stateYaml));
  });
  it('freezes node editing while publication is in flight and restores it after a failure', async () => {
    let reject!: (cause: Error) => void;
    mocks.publish.mockImplementation(() => new Promise((_resolve, fail) => { reject = fail; }));
    render(<WorkflowConversationVersionPage />);
    fireEvent.click(await screen.findByRole('button', { name: 'chat.workflowVersionChangesButton' }));
    fireEvent.click(screen.getByRole('button', { name: 'chat.workflowPublishVersion' }));
    await waitFor(() => expect(mocks.publish).toHaveBeenCalled());
    expect(screen.getByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'true');
    expect(screen.getByRole('textbox', { name: 'chat.workflowVersionDetails' })).toBeDisabled();
    await act(async () => { mocks.props.onClose?.(); });
    expect(mocks.navigate).not.toHaveBeenCalled();
    await act(async () => reject(new Error('Publication failed')));
    await screen.findByText('Publication failed');
    expect(screen.getByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'false');
  });
  it('blocks publication when pending edits cannot be saved', async () => {
    mocks.flush.mockResolvedValue(false);
    render(<WorkflowConversationVersionPage />);
    fireEvent.click(await screen.findByRole('button', { name: 'chat.workflowPublishVersion' }));
    await waitFor(() => expect(mocks.flush).toHaveBeenCalled());
    expect(mocks.publish).not.toHaveBeenCalled();
  });
  it('autosaves summary-only changes and keeps conflict errors visible', async () => {
    mocks.save.mockRejectedValue(new Error('workflow changed; reload'));
    render(<WorkflowConversationVersionPage />);
    fireEvent.click(await screen.findByRole('button', { name: 'chat.workflowVersionChangesButton' }));
    const summary = await screen.findByRole('textbox', { name: 'chat.workflowVersionDetails' });
    fireEvent.change(summary, { target: { value: 'Updated node requirements' } });
    fireEvent.blur(summary);
    await screen.findByText('workflow changed; reload');
    expect(mocks.save).toHaveBeenCalledWith('session', 'version', 3, expect.anything(), 'Updated node requirements');
    expect(mocks.publish).not.toHaveBeenCalled();
  });
  it('serializes overlapping autosaves using server edit versions', async () => {
    let resolve!: (value: AdaptiveVersionContent) => void;
    mocks.save.mockImplementationOnce(() => new Promise<AdaptiveVersionContent>(done => { resolve = done; }))
      .mockResolvedValueOnce({ ...content, editVersion: 5 });
    render(<WorkflowConversationVersionPage />);
    await screen.findByRole('region', { name: 'Node editor' });
    await act(async () => {
      const first = mocks.props.onSave?.(payload);
      const second = mocks.props.onSave?.({ ...payload, stateYaml: 'steps: {check: {prompt: Verify again}}' });
      await Promise.resolve();
      resolve({ ...content, editVersion: 4 });
      await first; await second;
    });
    expect(mocks.save.mock.calls.map(call => call[2])).toEqual([3, 4]);
  });
});

it('opens the immutable baseline in the ordinary editor without save or publish', async () => {
  mocks.get.mockResolvedValue({ ...content, isBaseline: true });
  render(<WorkflowConversationVersionPage />);
  expect(await screen.findByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'true');
  expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
  expect(screen.queryByRole('button', { name: 'chat.workflowVersionChangesButton' })).not.toBeInTheDocument();
  expect(screen.getByRole('button', { name: '编辑此版本' })).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: 'chat.workflowPublishVersion' })).not.toBeInTheDocument();
  await act(async () => { mocks.props.onClose?.(); });
  expect(mocks.navigate).toHaveBeenCalledWith('/agent/chat/home/original-chat');
  expect(mocks.save).not.toHaveBeenCalled();
});
it('shows cumulative baseline changes and returns to the source conversation after saving', async () => {
  mocks.get.mockResolvedValue({ ...content, baselineChanges: [{ kind: 'added', target: 'Layout check' }] });
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  expect(screen.queryByText('chat.workflowBaselineChange_added：Layout check')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'chat.workflowVersionChangesButton' }));
  await screen.findByText('chat.workflowBaselineChange_added：Layout check');
  expect(screen.getByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'false');
  await act(async () => { mocks.props.onClose?.(); });
  expect(mocks.navigate).toHaveBeenCalledWith('/agent/chat/home/original-chat');
});

it('allows editing an already published non-baseline without changing the published snapshot', async () => {
  mocks.get.mockResolvedValue({ ...content, publishedVersion: 'v0.5.2', canPublish: false });
  mocks.save.mockResolvedValue({ ...content, editVersion: 4 });
  render(<WorkflowConversationVersionPage />);
  expect(await screen.findByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'false');
  expect(screen.getByRole('button', { name: 'chat.workflowPublishVersion' })).toBeDisabled();
  await act(async () => { await mocks.props.onSave?.(payload); });
  expect(mocks.save).toHaveBeenCalledWith('session', 'version', 3, payload, content.summary);
  expect(screen.getByRole('button', { name: 'chat.workflowPublishVersion' })).toBeEnabled();
});

it('keeps publication disabled for saved notes and reverted edits, and opens the new manual snapshot after publishing', async () => {
  const published = { ...content, canPublish: false, publishedVersion: 'v0.5.2' };
  mocks.get.mockResolvedValue(published);
  render(<WorkflowConversationVersionPage />);
  const publish = await screen.findByRole('button', { name: 'chat.workflowPublishVersion' });
  expect(publish).toBeDisabled();
  mocks.save.mockResolvedValueOnce({ ...published, editVersion: 4 });
  await act(async () => { await mocks.props.onSave?.({ ...payload, stateYaml: 'steps: {}\n# comment' }); });
  expect(publish).toBeDisabled();
  mocks.save.mockResolvedValueOnce({ ...published, editVersion: 5, canPublish: true });
  await act(async () => { await mocks.props.onSave?.(payload); });
  expect(publish).toBeEnabled();
  mocks.save.mockResolvedValueOnce({ ...published, editVersion: 6 });
  await act(async () => { await mocks.props.onSave?.({ ...payload, stateYaml: 'steps: {}\n# reverted' }); });
  expect(publish).toBeDisabled();
  mocks.save.mockResolvedValueOnce({ ...published, editVersion: 7, canPublish: true });
  await act(async () => { await mocks.props.onSave?.(payload); });
  mocks.publish.mockResolvedValue({ ...published, id: 'manual-version', displayVersion: 'v0.5.3', sourceVersionId: 'version', editVersion: 1 });
  fireEvent.click(publish);
  await waitFor(() => expect(mocks.publish).toHaveBeenCalledWith('session', 'version', 7));
  await waitFor(() => expect(mocks.navigate).toHaveBeenCalledWith('/memory-management/workflows/conversations/session/versions/manual-version', { replace: true }));
  expect(publish).toBeDisabled();
});

const historical = { workflow_ref: 'user:owner:workflow', revision_id: 'release-7', revision_no: 7, tree_hash: 'hash',
  workflow_yaml_content: 'id: historical', state_yaml_content: 'steps: {old: {}}', state_layout_content: '{}', scenario_content: 'Historical scenario', scripts_content: '{}', readonly: true as const };
function seedHistory() {
  mocks.get.mockResolvedValue({ ...content, publishedWorkflowRef: historical.workflow_ref, currentRevisionId: 'release-7', currentRevisionNo: 7 });
  mocks.historyList.mockResolvedValue([{ revision_id: 'release-7', revision_no: 7, current: true }]);
  mocks.historyGet.mockResolvedValue(historical);
}
async function selectVersion(label: string) {
  fireEvent.mouseDown(screen.getByRole('combobox', { name: '工作流版本' }));
  fireEvent.click(await screen.findByText(label));
}

it('shares online history controls, flushes before switching and never saves the read-only snapshot into the draft', async () => {
  seedHistory();
  const saved = { ...content, editVersion: 4, publishedWorkflowRef: historical.workflow_ref, currentRevisionId: 'release-7', currentRevisionNo: 7, files: { ...content.files, 'scenario/state.yml': payload.stateYaml } };
  mocks.save.mockResolvedValue(saved);
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await act(async () => { await mocks.props.onSave?.(payload); });
  expect(screen.queryByText('线上：v7')).not.toBeInTheDocument();
  await waitFor(() => expect(mocks.historyList).toHaveBeenCalled());
  await selectVersion('v7（线上）');
  await waitFor(() => expect(mocks.props.initialWorkflowYaml).toBe(historical.workflow_yaml_content));
  expect(mocks.flush).toHaveBeenCalledOnce();
  expect(mocks.props.readonly).toBe(true);
  expect(mocks.props.onSave).toBeUndefined();
  expect(screen.getByRole('button', { name: '编辑此版本' })).toBeInTheDocument();
  await selectVersion('草稿 · v0.5.2');
  await waitFor(() => expect(mocks.props.initialWorkflowYaml).toBe(content.files['workflow.yaml']));
  expect(mocks.props.readonly).toBe(false);
  expect(mocks.props.initialStateYaml).toBe(payload.stateYaml);
  expect(mocks.save).toHaveBeenCalledTimes(1);
  // A subsequent save must retain the restored node content.
  await act(async () => { await mocks.props.onSave?.({ ...payload, stateYaml: mocks.props.initialStateYaml!, scenarioContent: 'More guidance' }); });
  expect(mocks.save).toHaveBeenLastCalledWith('session', 'version', 4, expect.objectContaining({ stateYaml: payload.stateYaml, scenarioContent: 'More guidance' }), content.summary);
});

it('blocks version switching when pending edits cannot be saved', async () => {
  seedHistory(); mocks.flush.mockResolvedValue(false);
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await waitFor(() => expect(mocks.historyList).toHaveBeenCalled());
  await selectVersion('v7（线上）');
  await waitFor(() => expect(mocks.flush).toHaveBeenCalled());
  expect(mocks.historyGet).not.toHaveBeenCalled();
  expect(mocks.props.initialWorkflowYaml).toBe(content.files['workflow.yaml']);
});

it('switches between conversation versions only after flushing the current draft', async () => {
  mocks.list.mockResolvedValue({ versions: [{ id: 'another', displayVersion: 'v0.5.1' }] });
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await selectVersion('v0.5.1');
  await waitFor(() => expect(mocks.navigate).toHaveBeenCalledWith('/memory-management/workflows/conversations/session/versions/another'));
  expect(mocks.flush).toHaveBeenCalledOnce();
});

it('edits history through a conversation draft without calling the ordinary shared-draft replacement API', async () => {
  seedHistory(); mocks.editHistory.mockResolvedValue({ ...content, editVersion: 4, files: { ...content.files, 'scenario/state.yml': historical.state_yaml_content } });
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await waitFor(() => expect(mocks.historyList).toHaveBeenCalled());
  await selectVersion('v7（线上）');
  fireEvent.click(await screen.findByRole('button', { name: '编辑此版本' }));
  fireEvent.click(await screen.findByRole('button', { name: '替换并编辑' }));
  await waitFor(() => expect(mocks.editHistory).toHaveBeenCalledWith('session', 'version', 3, 'release-7'));
  await waitFor(() => expect(mocks.props.initialStateYaml).toBe(historical.state_yaml_content));
  expect(mocks.props.readonly).toBe(false);
  expect(mocks.navigate).not.toHaveBeenCalled();
});

it.each([true, false])('only autosaves AI repair after successful validation (valid: %s)', async valid => {
  mocks.repair.mockResolvedValue({ expectedVersion: 3, valid, payload, diagnostics: valid ? [] : [{ code: 'broken', severity: 'error', message: '步骤未连接' }] });
  mocks.save.mockResolvedValue({ ...content, editVersion: 4, files: { ...content.files, 'scenario/state.yml': payload.stateYaml } });
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await act(async () => { mocks.props.onRepair?.('node_integration', [], { node_ids: ['check'] }); });
  fireEvent.change(screen.getByRole('textbox', { name: '修复要求' }), { target: { value: '补齐节点连线' } });
  fireEvent.click(screen.getByRole('button', { name: 'selfEvolutionRun.workflowDetailRepairSubmit' }));
  await waitFor(() => expect(mocks.repair).toHaveBeenCalledWith('session', 'version', { expectedVersion: 3, target: 'statemachine', hint: '补齐节点连线', editContext: { node_ids: ['check'] } }, expect.any(AbortSignal)));
  if (valid) {
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith('session', 'version', 3, payload, content.summary));
    await waitFor(() => expect(mocks.props.initialStateYaml).toBe(payload.stateYaml));
  } else {
    await screen.findByText('步骤未连接');
    expect(mocks.save).not.toHaveBeenCalled();
    expect(mocks.props.initialStateYaml).toBe(content.files['scenario/state.yml']);
  }
  expect(mocks.publish).not.toHaveBeenCalled();
});

it('discards a model result arriving after repair was canceled', async () => {
  let resolve!: (result: unknown) => void;
  mocks.repair.mockImplementation(() => new Promise(done => { resolve = done; }));
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await act(async () => { mocks.props.onRepair?.('statemachine'); });
  fireEvent.click(screen.getByRole('button', { name: 'selfEvolutionRun.workflowDetailRepairSubmit' }));
  await waitFor(() => expect(mocks.repair).toHaveBeenCalledOnce());
  const signal = mocks.repair.mock.calls[0][3] as AbortSignal;
  fireEvent.click(screen.getByRole('button', { name: '停止修复' }));
  expect(signal.aborted).toBe(true);
  await act(async () => { resolve({ expectedVersion: 3, valid: true, payload, diagnostics: [] }); });
  expect(mocks.save).not.toHaveBeenCalled();
});

it('disables publishing when authoritative graph validation finds errors', async () => {
  mocks.validate.mockResolvedValue([{ code: 'missing', severity: 'error', message: 'Missing required node' }]);
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await act(async () => { await mocks.props.onValidate?.(); });
  expect(screen.getByRole('button', { name: 'chat.workflowPublishVersion' })).toBeDisabled();
});

it('renames through the same autosave queue before updating the editor heading', async () => {
  mocks.save.mockResolvedValue({ ...content, workflowName: 'Renamed workflow', editVersion: 4, files: { ...content.files, 'workflow.yaml': 'id: demo\nname: Renamed workflow\n' } });
  render(<WorkflowConversationVersionPage />);
  fireEvent.click(await screen.findByRole('button', { name: content.workflowName }));
  const input = screen.getByRole('textbox', { name: '工作流名称' });
  fireEvent.change(input, { target: { value: 'Renamed workflow' } }); fireEvent.blur(input);
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith('session', 'version', 3, expect.objectContaining({ workflowYaml: expect.stringContaining('name: Renamed workflow') }), content.summary));
  expect(await screen.findByRole('button', { name: 'Renamed workflow' })).toBeInTheDocument();
  expect(mocks.publish).not.toHaveBeenCalled();
});

function seedOrderedConversationVersions() {
  const selected = { ...content, displayVersion: 'v0.9.3' };
  mocks.get.mockResolvedValue(selected);
  mocks.list.mockResolvedValue({ versions: [
    { ...selected, id: 'later', displayVersion: 'v0.9.10' },
    selected,
    { ...selected, id: 'earlier', displayVersion: 'v0.9.1' },
    { ...selected, id: 'baseline', displayVersion: 'v0.9', isBaseline: true },
  ] });
}

it('includes the current draft exactly once in its numeric position within the conversation group', async () => {
  seedOrderedConversationVersions();
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  fireEvent.mouseDown(screen.getByRole('combobox', { name: '工作流版本' }));
  await screen.findByText('当前会话版本');
  await waitFor(() => expect(mocks.scrollTo).toHaveBeenCalledWith({ key: 'draft', align: 'auto' }));
  const labels = Array.from(document.querySelectorAll('.ant-select-item-option-content')).map(node => node.textContent);
  expect(labels).toEqual(['v0.9（初始版本）', 'v0.9.1', '草稿 · v0.9.3', 'v0.9.10']);
  expect(document.querySelectorAll('.ant-select-item-option-selected')).toHaveLength(1);
  expect(document.querySelector('.ant-select-item-option-selected')).toHaveTextContent('草稿 · v0.9.3');
});

it('repositions on every open, including the selected published revision', async () => {
  seedHistory();
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  await selectVersion('v7（线上）');
  await waitFor(() => expect(mocks.props.initialWorkflowYaml).toBe(historical.workflow_yaml_content));
  mocks.scrollTo.mockClear();
  const picker = screen.getByRole('combobox', { name: '工作流版本' });
  fireEvent.mouseDown(picker);
  await waitFor(() => expect(mocks.scrollTo).toHaveBeenCalledWith({ key: 'revision:release-7', align: 'auto' }));
  fireEvent.keyDown(picker, { key: 'Escape', keyCode: 27 });
  await waitFor(() => expect(picker).toHaveAttribute('aria-expanded', 'false'));
  mocks.scrollTo.mockClear();
  fireEvent.mouseDown(picker);
  await waitFor(() => expect(mocks.scrollTo).toHaveBeenCalledWith({ key: 'revision:release-7', align: 'auto' }));
});

it('keeps the current draft available during loading and relocates it when the version list arrives', async () => {
  let resolve!: (value: unknown) => void;
  mocks.list.mockImplementation(() => new Promise(done => { resolve = done; }));
  render(<WorkflowConversationVersionPage />);
  await screen.findByRole('region', { name: 'Node editor' });
  fireEvent.mouseDown(screen.getByRole('combobox', { name: '工作流版本' }));
  await waitFor(() => expect(mocks.scrollTo).toHaveBeenCalledWith({ key: 'draft', align: 'auto' }));
  mocks.scrollTo.mockClear();
  await act(async () => { resolve({ versions: [{ ...content, id: 'baseline', displayVersion: 'v0.5', isBaseline: true }, content] }); });
  await waitFor(() => expect(mocks.scrollTo).toHaveBeenCalledWith({ key: 'draft', align: 'auto' }));
  const labels = Array.from(document.querySelectorAll('.ant-select-item-option-content')).map(node => node.textContent);
  expect(labels).toEqual(['v0.5（初始版本）', '草稿 · v0.5.2']);
});
