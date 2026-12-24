import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { ConfigProvider, message } from 'antd';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { axiosInstance, BASE_URL } from '@/components/request';
import type { TabDef, WorkflowSession, WorkflowTabAction } from '@/modules/chat/store/workflowPanel';
import { PresentationExportAction } from './PresentationExportAction';

const action: WorkflowTabAction = {
  id: 'export', label: '导出测试', type: 'export', provider: 'presentation',
  inputs: { pages: 'preview_html' },
};
const tab: TabDef = { id: 'preview', label: '预览', slots: [] };
const session: WorkflowSession = {
  session_id: 'presentation-test', conversation_id: 'conversation-test', workflow_id: 'ppt-workflow',
  workflow_mode: 'auto', status: 'completed', current_step_id: '', created_at: '', updated_at: '',
  slots: [{
    slot_id: 'preview_html', slot: 'preview_html', sort_order: 1, revision: 1,
    selected: true, created_at: '', artifact_value: '<html><head><style>' +
      '@font-face{font-family:Unused;src:url(unused.woff)}' +
      ':root{--deck-font:"Songti SC",serif}p{font-family:var(--deck-font)}' +
      '</style></head><body style="font-family:Georgia"><p>内容</p></body></html>',
  }],
};

const pendingTimers: number[] = [];
beforeEach(() => {
  const setTimeout = window.setTimeout.bind(window);
  vi.spyOn(window, 'setTimeout').mockImplementation((handler, timeout, ...args) => {
    const timer = setTimeout(handler, timeout, ...args);
    pendingTimers.push(timer);
    return timer;
  });
  vi.spyOn(axiosInstance, 'get').mockResolvedValue({ data: { formats: [{ id: 'editable-pptx', available: true }] } });
  vi.spyOn(axiosInstance, 'post').mockResolvedValue({ data: new Blob(['pptx']),
    headers: { 'x-lazymind-pptx-quality': 'passed' } });
  vi.stubGlobal('URL', Object.assign(class extends URL {}, {
    createObjectURL: vi.fn(() => 'blob:test'),
    revokeObjectURL: vi.fn(),
  }));
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined);
});

afterEach(() => {
  message.destroy();
  pendingTimers.splice(0).forEach(timer => window.clearTimeout(timer));
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.clearAllMocks();
});

it.each([true, false])('exports editable PPTX with font embedding set to %s', async (embedFonts) => {
  render(
    <ConfigProvider theme={{ token: { motion: false } }}>
      <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
        <PresentationExportAction action={action} tab={tab} session={session} rows={[1]} />
      </MemoryRouter>
    </ConfigProvider>,
  );
  fireEvent.click(screen.getByRole('button', { name: '导出测试' }));
  await waitFor(() => expect(screen.getByText('幻灯片中指定的字体（Songti SC, Georgia）')).toBeVisible());
  expect(screen.queryByText(/Unused/)).toBeNull();
  expect(screen.getByText(/请在该设备下载并安装对应字体/)).toBeVisible();
  const checkbox = screen.getByRole('checkbox', { name: '在可编辑 PPTX 中嵌入字体' });
  expect(checkbox).toBeChecked();
  if (!embedFonts) fireEvent.click(checkbox);

  fireEvent.click(screen.getByRole('button', { name: '可编辑 PPTX' }));
  await waitFor(() => expect(axiosInstance.post).toHaveBeenCalledWith(
    BASE_URL + '/api/core/exporters/presentation:export',
    expect.objectContaining({ format: 'editable-pptx', embed_fonts: embedFonts, table_overflow: 'paginate' }),
    expect.objectContaining({ responseType: 'blob' }),
  ));
});

it.each([true, false])('delivers compact PPTX before asking and only paginates when approved (%s)', async paginate => {
  vi.mocked(axiosInstance.post).mockRejectedValueOnce({ response: {
    status: 422, data: new Blob(['retained-pptx']),
    headers: { 'x-pptx-readability-choice': 'available', 'x-lazymind-pptx-quality': 'needs_revision' },
  } });
  render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter>
    <PresentationExportAction action={action} tab={tab} session={{ ...session, approval_mode: 'dynamic' }} rows={[1]} />
  </MemoryRouter></ConfigProvider>);
  fireEvent.click(screen.getByRole('button', { name: '导出测试' }));
  fireEvent.click(await screen.findByRole('button', { name: '可编辑 PPTX' }));
  await screen.findByRole('button', { name: '优化为清晰的续表分页' }, { timeout: 5000 });
  expect(HTMLAnchorElement.prototype.click).toHaveBeenCalledTimes(1);
  expect(screen.getByText('文件已交付，但质量检查发现需要修改的问题。')).toBeVisible();
  expect(axiosInstance.post).toHaveBeenCalledTimes(1);
  expect(vi.mocked(axiosInstance.post).mock.calls[0][1]).toEqual(expect.objectContaining({ table_overflow: 'preserve' }));
  fireEvent.click(screen.getByRole('button', { name: paginate ? '优化为清晰的续表分页' : '保留当前小表，不修改' }));
  fireEvent.click(screen.getByRole('button', { name: /提\s*交/ }));
  await waitFor(() => expect(screen.queryByRole('button', { name: '优化为清晰的续表分页' })).toBeNull());
  expect(axiosInstance.post).toHaveBeenCalledTimes(paginate ? 2 : 1);
  if (paginate) {
    expect(vi.mocked(axiosInstance.post).mock.calls[1][1]).toEqual(expect.objectContaining({
      table_overflow: 'paginate', pages: (vi.mocked(axiosInstance.post).mock.calls[0][1] as { pages: unknown }).pages,
    }));
  }
});

it('hands the exported PPTX to the embedded host save window', async () => {
  const originalParent = window.parent;
  const originalURL = window.location.href;
  const origin = 'http://127.0.0.1:54321';
  const bridgeId = crypto.randomUUID();
  const frame = { postMessage: vi.fn((request: { requestId: string }) => {
    window.dispatchEvent(new MessageEvent('message', {
      source: frame as unknown as Window, origin,
      data: { type: 'lazymind.workflow.download.result', bridgeId, requestId: request.requestId, ok: true },
    }));
  }) };
  Object.defineProperty(window, 'parent', { configurable: true, value: frame });
  history.replaceState({}, '', `/workflow-runs/run/embed?downloadHostOrigin=${encodeURIComponent(origin)}&downloadBridgeId=${bridgeId}`);
  try {
    render(
      <ConfigProvider theme={{ token: { motion: false } }}>
        <MemoryRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
          <PresentationExportAction action={action} tab={tab} session={session} rows={[1]} />
        </MemoryRouter>
      </ConfigProvider>,
    );
    fireEvent.click(screen.getByRole('button', { name: '导出测试' }));
    fireEvent.click(await screen.findByRole('button', { name: '可编辑 PPTX' }));
    await waitFor(() => expect(frame.postMessage).toHaveBeenCalledWith(expect.objectContaining({
      action: 'save', bridgeId, filename: expect.stringMatching(/\.pptx$/), blob: expect.any(Blob),
    }), origin));
    expect(HTMLAnchorElement.prototype.click).not.toHaveBeenCalled();
  } finally {
    Object.defineProperty(window, 'parent', { configurable: true, value: originalParent });
    history.replaceState({}, '', originalURL);
  }
});
