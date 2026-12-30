import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import JSZip from '@progress/jszip-esm';
import { encodeWorkflowLogSource } from './workflowLogManifest';
import { useWorkflowLogExport } from './useWorkflowLogExport';

function WorkflowLogExportButton({ runId, includeConversation = false }: { runId: string; includeConversation?: boolean }) {
  const { busy, exportLogs } = useWorkflowLogExport(runId);
  return <button aria-busy={busy} onClick={() => void exportLogs(includeConversation)}>Export logs</button>;
}

const mocks = vi.hoisted(() => ({
  read: vi.fn(), host: vi.fn(), download: vi.fn(), warning: vi.fn(), error: vi.fn(), success: vi.fn(), info: vi.fn(),
}));

vi.mock('@/modules/chat/utils/request', () => ({ WorkflowSessionApi: () => ({ getRunLogs: mocks.read }) }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({
  t: (key: string, options?: { reason?: string }) => options?.reason ?? key,
}) }));
vi.mock('@/components/auth', () => ({ AgentAppsAuth: { getSessionIdentity: () => 'owner' } }));
vi.mock('@/runtime/assistantSession', () => ({ assistantBridgeJSON: mocks.host, AssistantBridgeRequestError: Error }));
vi.mock('@/modules/chat/utils/workflowDownload', async importOriginal => ({
  ...await importOriginal<typeof import('@/modules/chat/utils/workflowDownload')>(),
  downloadWorkflowFile: mocks.download,
  readEmbeddedWorkflowHostLogs: () => undefined,
}));
vi.mock('antd', () => ({
  Button: ({ onClick, children, loading }: { onClick: () => void; children: string; loading: boolean }) => (
    <button onClick={onClick} aria-busy={loading}>{children}</button>
  ),
  message: { warning: mocks.warning, error: mocks.error, success: mocks.success, info: mocks.info },
}));

beforeEach(() => {
  vi.resetAllMocks();
});

it('includes persisted run context in the ZIP without including the bridge grant', async () => {
  const time = '2026-11-26T01:00:00Z';
  mocks.read.mockResolvedValue({ data: { result: {
    run_id: 'run', cutoff: time, host_required: true,
    host_grant: 'private-grant', agent: [],
    scheduling: [{ time, event: 'workflow.started' }],
    diagnostics: { workflow_revision_id: 'revision', controller_host: 'external-agent' },
  } } });
  mocks.host.mockResolvedValue({ run_id: 'run', entries: [] });
  render(<WorkflowLogExportButton runId="run" />);
  fireEvent.click(screen.getByRole('button'));
  await waitFor(() => expect(mocks.download).toHaveBeenCalledTimes(1));
  const archive = await new JSZip().loadAsync(mocks.download.mock.calls[0][0].blob);
  expect(JSON.parse(await archive.file('diagnostics.json')!.async('string'))).toEqual({
    schema_version: 1, run_id: 'run', snapshot_kind: 'persisted_run_metadata',
    workflow: { workflow_revision_id: 'revision', controller_host: 'external-agent' },
  });
});

it.each([true, false])('settles the native save and only warns for a failure (cancelled: %s)', async cancelled => {
  const parent = window.parent;
  const location = window.location.href;
  const host = 'http://127.0.0.1:54321';
  const bridgeId = crypto.randomUUID();
  const parentFrame = { postMessage: vi.fn((request: { requestId: string; action: string }) => {
    const result = request.action === 'capabilities' ? { ok: true } : { ok: false, cancelled };
    window.dispatchEvent(new MessageEvent('message', { origin: host, source: parentFrame as unknown as Window, data: {
      type: 'lazymind.workflow.download.result', bridgeId, requestId: request.requestId, ...result,
    } }));
  }) };
  Object.defineProperty(window, 'parent', { configurable: true, value: parentFrame });
  history.replaceState({}, '', `/workflow-runs/run/embed?downloadHostOrigin=${encodeURIComponent(host)}&downloadBridgeId=${bridgeId}`);
  try {
    const { downloadWorkflowFile } = await vi.importActual<typeof import('@/modules/chat/utils/workflowDownload')>('@/modules/chat/utils/workflowDownload');
    mocks.download.mockImplementationOnce(downloadWorkflowFile);
    const time = '2026-11-26T01:00:00Z';
    mocks.read.mockResolvedValue({ data: { result: {
      run_id: 'run', cutoff: time, host_required: false,
      scheduling: [{ time, event: 'workflow.started' }], agent: [],
    } } });
    render(<WorkflowLogExportButton runId="run" />);
    const button = screen.getByRole('button');
    fireEvent.click(button);
    await waitFor(() => expect(parentFrame.postMessage).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(button.getAttribute('aria-busy')).toBe('false'));
    expect(mocks.error).toHaveBeenCalledTimes(cancelled ? 0 : 1);
    expect(mocks.info).toHaveBeenCalledTimes(cancelled ? 1 : 0);
    expect(mocks.warning).not.toHaveBeenCalled();
  } finally {
    Object.defineProperty(window, 'parent', { configurable: true, value: parent });
    history.replaceState({}, '', location);
  }
});

it.each([true, false])('records source coverage in the ZIP (host available: %s)', async available => {
  const time = '2026-11-26T01:00:00Z';
  mocks.read.mockResolvedValue({ data: { result: {
    run_id: 'run', cutoff: time, host_required: true, host_grant: 'private-grant',
    scheduling: [{ time, event: 'workflow.started' }], agent: [],
  } } });
  if (available) {
    mocks.host.mockResolvedValue({ run_id: 'run', entries: [{ time, event: 'tool.result', tool: 'search' }] });
  } else {
    mocks.host.mockRejectedValue(new Error('unavailable'));
  }
  render(<WorkflowLogExportButton runId="run" />);
  fireEvent.click(screen.getByRole('button'));
  await waitFor(() => expect(mocks.download).toHaveBeenCalledTimes(1));
  const { blob, filename } = mocks.download.mock.calls[0][0];
  expect(filename).toBe('workflow-logs-run.zip');
  const archive = await new JSZip().loadAsync(blob);
  expect(Object.keys(archive.files).sort()).toEqual(
    available ? ['external-agent.jsonl', 'lazymind.jsonl', 'manifest.json', 'summary.txt'] : ['lazymind.jsonl', 'manifest.json', 'summary.txt'],
  );
  expect(await archive.file('summary.txt')?.async('string')).toBe(`Workflow run ID: run\nExport cutoff (UTC): ${time}\n`);
  expect(await archive.file('lazymind.jsonl')?.async('string')).toContain('workflow.started');
  if (available) {
    expect(await archive.file('external-agent.jsonl')?.async('string')).toContain('"tool":"search"');
  }
  const manifest = JSON.parse((await archive.file('manifest.json')!.async('string')));
  expect(manifest).toEqual({ schema_version: 1, run_id: 'run', cutoff: time, sources: [
    { file: 'lazymind.jsonl', status: 'exported', record_count: 1, available_record_count: 1, truncated: false },
    available
      ? { file: 'external-agent.jsonl', status: 'exported', record_count: 1, available_record_count: 1, truncated: false }
      : { file: 'external-agent.jsonl', status: 'unavailable', record_count: 0, available_record_count: null, truncated: false, reason: 'log_host_unavailable' },
  ] });
  expect(mocks.warning).toHaveBeenCalledTimes(available ? 0 : 1);
  expect(mocks.success).toHaveBeenCalledTimes(available ? 1 : 0);
  expect(mocks.error).not.toHaveBeenCalled();
});

it('keeps recent rows and records the actual UTF-8 truncation', () => {
  const oversized = { time: '2026-11-26T01:00:00Z', event: '旧'.repeat(400_000), step_id: 'draft', status: 'failed' };
  const recent = { time: '2026-11-26T01:00:01Z', event: 'tool.result' };
  const { content, report } = encodeWorkflowLogSource('external-agent.jsonl', [oversized, recent]);
  expect(content).toBe(JSON.stringify(recent) + '\n');
  expect(report).toMatchObject({ record_count: 1, available_record_count: 2, truncated: true, reason: 'byte_limit' });
  expect(report.stages).toContainEqual({ step: 'draft', available: 1, exported: 0, failed: 1 });
});

it('retains a recent record from each stage in chronological order', () => {
  const rows = ['outline', 'render', 'render'].map((step_id, i) => ({
    step_id, time: new Date(1000 + i).toISOString(), event: 'x'.repeat(100_000),
  }));
  const { content, report } = encodeWorkflowLogSource('lazymind.jsonl', rows);
  expect(content.trim().split('\n').map(line => JSON.parse(line).time)).toEqual([rows[0].time, rows[2].time]);
  expect(report.record_count).toBe(2);
});

it('reports clipped fields without claiming that records were omitted', async () => {
  const row = { time: '2026-11-26T01:00:00Z', event: 'tool.result', truncated_fields: ['error_stack'] };
  const { report } = encodeWorkflowLogSource('external-agent.jsonl', [row]);
  expect(report).toMatchObject({
    record_count: 1, available_record_count: 1, truncated: true,
    reason: 'field_limit', truncated_field_counts: { error_stack: 1 },
  });
  mocks.read.mockResolvedValue({ data: { result: {
    run_id: 'run', cutoff: row.time, correlation_version: 1, scheduling: [row], agent: [row],
  } } });
  render(<WorkflowLogExportButton runId="run" />);
  fireEvent.click(screen.getByRole('button'));
  await waitFor(() => expect(mocks.warning).toHaveBeenCalled());
  expect(mocks.warning.mock.calls[0][0]).toContain('workflowLogsFieldsClipped');
  expect(mocks.warning.mock.calls[0][0]).not.toContain('workflowLogsTruncated');
});

it('exports recorded host runtime and identifies missing fields', async () => {
  const time = '2026-11-26T01:00:00Z';
  mocks.read.mockResolvedValue({ data: { result: {
    run_id: 'run', cutoff: time, host_required: true, host_provider: 'codex', host_grant: 'grant',
    scheduling: [{ time, event: 'workflow.started' }], agent: [], diagnostics: { workflow_revision_id: 'revision' },
  } } });
  mocks.host.mockResolvedValue({ run_id: 'run', entries: [{ time, event: 'agent.turn' }],
    runtime_turns: [{ turn_id: 'turn', client_version: '1.2.3', model: 'recorded-model', reasoning_effort: 'low' }],
  });
  render(<WorkflowLogExportButton runId="run" />);
  fireEvent.click(screen.getByRole('button'));
  await waitFor(() => expect(mocks.download).toHaveBeenCalledTimes(1));
  const archive = await new JSZip().loadAsync(mocks.download.mock.calls[0][0].blob);
  expect(JSON.parse(await archive.file('diagnostics.json')!.async('string'))).toMatchObject({
    external_runtime: {
      provider: 'codex', source: 'codex_rollout', missing_fields: ['model_provider'],
      turns: [{ turn_id: 'turn', client_version: '1.2.3', model: 'recorded-model', reasoning_effort: 'low' }],
    },
  });
});

it.each([[false, true], [true, true], [true, false]])('isolates conversation text (opt-in: %s, untimed: %s)', async (includeConversation, untimed) => {
  const time = '2026-11-26T01:00:00Z';
  mocks.read.mockResolvedValue({ data: { result: {
    run_id: 'run', cutoff: time, correlation_version: 1, host_required: true, host_provider: 'codex',
    host_grant: 'grant', scheduling: [{ time, event: 'workflow.started' }], agent: [],
    conversation_status: 'exported', conversation: [{ time, event: 'conversation.user', text: 'native text' }],
  } } });
  mocks.host.mockResolvedValue({ run_id: 'run', entries: [
    { time, event: 'tool.result', tool: 'search' }, { time, event: 'conversation.assistant', text: 'external text' },
    ...(untimed ? [{ time, event: 'conversation.untimed', omitted_count: 1 }] : []),
  ] });
  render(<WorkflowLogExportButton runId="run" includeConversation={includeConversation} />);
  fireEvent.click(screen.getByRole('button'));
  await waitFor(() => expect(mocks.download).toHaveBeenCalledTimes(1));
  expect(mocks.read.mock.calls[0][3]).toBe(includeConversation);
  const archive = await new JSZip().loadAsync(mocks.download.mock.calls[0][0].blob);
  expect(await archive.file('timeline.jsonl')?.async('string')).not.toContain('conversation.');
  expect(await archive.file('external-agent.jsonl')?.async('string')).not.toContain('external text');
  expect(Boolean(archive.file('lazymind-conversation.jsonl'))).toBe(includeConversation);
  expect(Boolean(archive.file('external-conversation.jsonl'))).toBe(includeConversation);
  expect(await archive.file('external-agent.jsonl')?.async('string')).not.toContain('conversation.untimed');
  const { sources } = JSON.parse(await archive.file('manifest.json')!.async('string'));
  const transcript = sources.find((source: { file: string }) => source.file === 'external-conversation.jsonl');
  if (includeConversation && !untimed) {
    expect(transcript).toMatchObject({ status: 'partial', reason: 'user_input_unavailable', truncated: false });
  } else if (includeConversation) {
    expect(transcript).toMatchObject({
      status: 'partial', reason: 'steering_timestamp_unavailable', untimed_steering_record_count: 1,
    });
  } else {
    expect(transcript).toBeUndefined();
  }
});
