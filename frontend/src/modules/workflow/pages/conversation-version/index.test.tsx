import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useImperativeHandle, type ComponentProps } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type StateGraphEditor from '../../components/StateGraphEditor';
import type { AdaptiveVersionContent } from '../../workflowAdaptiveApi';
import WorkflowConversationVersionPage from './index';

const mocks = vi.hoisted(() => ({ get: vi.fn(), save: vi.fn(), publish: vi.fn(), flush: vi.fn(), validate: vi.fn(), props: {} as ComponentProps<typeof StateGraphEditor> }));
vi.mock('react-router-dom', () => ({ useParams: () => ({ sessionId: 'session', versionId: 'version' }), useNavigate: () => vi.fn() }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock('@/components/request', () => ({ getLocalizedErrorMessage: (error: Error) => error.message }));
vi.mock('../../workflowAdaptiveApi', () => ({ getAdaptiveVersion: mocks.get, saveAdaptiveVersion: mocks.save, publishAdaptiveVersion: mocks.publish, validateAdaptiveVersion: mocks.validate }));
vi.mock('../../components/StateGraphEditor', () => ({ default: (props: ComponentProps<typeof StateGraphEditor>) => {
  mocks.props = props;
  useImperativeHandle(props.editorRef, () => ({ flushPendingChanges: mocks.flush }));
  return <div role='region' aria-label='Node editor' data-readonly={props.readonly}>{props.topbarActions}</div>;
} }));
const content: AdaptiveVersionContent = { id: 'version', displayVersion: 'v0.5.2', summary: 'Improve prompts', changes: [], outcome: 'passed', hasUnvalidatedEdits: false, editVersion: 3,
  files: { 'workflow.yaml': 'id: demo', 'scenario/state.yml': 'steps: {}', 'scenario/scenario.md': 'User requirements', 'scenario/layout.json': '{}' } };
const payload = { workflowYaml: 'id: demo', stateYaml: 'steps: {check: {prompt: Verify}}', scenarioContent: 'User requirements', scriptsContent: '{}', stateLayoutContent: '{}' };
beforeEach(() => {
  mocks.get.mockReset().mockResolvedValue(content); mocks.save.mockReset(); mocks.publish.mockReset();
  mocks.flush.mockReset().mockResolvedValue(true); mocks.validate.mockReset().mockResolvedValue([]);
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

describe('conversation version editor', () => {
  it('flushes pending node edits before publishing the exact saved version, then freezes editing', async () => {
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
    await waitFor(() => expect(screen.getByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'true'));
    await waitFor(() => expect(mocks.props.initialStateYaml).toBe(payload.stateYaml));
  });
  it('freezes node editing while publication is in flight and restores it after a failure', async () => {
    let reject!: (cause: Error) => void;
    mocks.publish.mockImplementation(() => new Promise((_resolve, fail) => { reject = fail; }));
    render(<WorkflowConversationVersionPage />);
    fireEvent.click(await screen.findByRole('button', { name: 'chat.workflowPublishVersion' }));
    await waitFor(() => expect(mocks.publish).toHaveBeenCalled());
    expect(screen.getByRole('region', { name: 'Node editor' })).toHaveAttribute('data-readonly', 'true');
    expect(screen.getByRole('textbox', { name: 'chat.workflowVersionDetails' })).toBeDisabled();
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
