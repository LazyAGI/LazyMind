import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import { useWorkflowStore, type SlotRevision, type WorkflowSession } from '@/modules/chat/store/workflowPanel';
import { SlotDownloadContext, SlotImage, SlotRenderer } from './SlotComponents';

vi.mock('./FilePreviewDrawer', () => ({ FilePreviewDrawer: () => null }));

beforeEach(async () => {
  await i18n.changeLanguage('zh-CN');
  vi.stubGlobal('Image', class {
    onload?: () => void;
    set src(_: string) { queueMicrotask(() => this.onload?.()); }
  });
});
afterEach(() => vi.unstubAllGlobals());

const slot: SlotRevision = {
  slot_id: 'images', slot: 'images', revision: 1, selected: true,
  list_index: 0, created_at: '', content_type: 'image',
};

const published = { ...slot, artifact_value: { url: 'https://images.example/chart.png?v=1', name: 'chart.png' } };

it.each([true, false])('groups gallery actions and keeps delete confirmation (card=%s)', async cardMode => {
  const original = useWorkflowStore.getState().deleteSlotItem;
  const deleteSlotItem = vi.fn().mockResolvedValue(undefined);
  useWorkflowStore.setState({ deleteSlotItem });
  try {
    const { container } = render(<SlotImage slot={published} sessionId="s" slotId="images" cardMode={cardMode} />);
    const download = await screen.findByRole('link', { name: '下载' });
    expect(download).toHaveAttribute('href', 'https://images.example/chart.png?v=1&download=1');
    expect(download).toHaveAttribute('download', 'chart.png');
    const toolbar = download.closest('.image-action-toolbar');
    expect(toolbar).toContainElement(screen.getByRole('button', { name: '上传并选用' }));
    expect(toolbar).toContainElement(screen.getByRole('button', { name: '删除图片' }));
    const picker = vi.spyOn(container.querySelector<HTMLInputElement>('input[type=file]')!, 'click');
    fireEvent.click(screen.getByRole('button', { name: '上传并选用' }));
    expect(picker).toHaveBeenCalledOnce();
    fireEvent.click(screen.getByRole('button', { name: '删除图片' }));
    fireEvent.click(screen.getByRole('button', { name: '取消删除' }));
    expect(deleteSlotItem).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '删除图片' }));
    fireEvent.click(screen.getByRole('button', { name: '确认删除' }));
    await waitFor(() => expect(screen.queryByRole('button', { name: '确认删除' })).toBeNull());
    expect(deleteSlotItem).toHaveBeenCalledWith('s', 'images', 0);
  } finally {
    useWorkflowStore.setState({ deleteSlotItem: original });
  }
});

it.each([{ readOnly: true }, { hideMutationActions: true }])('respects independent image permissions %o', async permissions => {
  const image = <SlotImage slot={published} sessionId="s" slotId="images" {...permissions} />;
  const view = render(image);
  expect(await screen.findByRole('link', { name: '下载' })).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: '上传并选用' })).toBeNull();
  expect(screen.queryByRole('button', { name: '删除图片' })).toBeNull();
  view.rerender(<SlotDownloadContext.Provider value={false}>{image}</SlotDownloadContext.Provider>);
  await screen.findByRole('button', { name: /预览/ });
  expect(screen.queryByRole('link', { name: '下载' })).toBeNull();
  expect(view.container.querySelector('.image-action-toolbar')).toBeNull();
});

it('displays a published image using the Core image object', async () => {
  render(<SlotRenderer slot={{ ...slot, caption: 'published image',
    artifact_value: { url: 'https://images.example/published.png' } }} readOnly expectedType='image' />);
  expect(await screen.findByRole('img', { name: 'published image' })).toHaveAttribute('src', 'https://images.example/published.png');
  expect(screen.queryByText('处理中…')).not.toBeInTheDocument();
});

it.each([{}, { url: '' }, 'unusable image metadata'])('reports invalid published image data instead of waiting forever: %j', (value) => {
  render(<SlotRenderer slot={{ ...slot, artifact_value: value }} readOnly expectedType='image' />);
  expect(screen.getByText('图片加载失败')).toBeVisible();
  expect(screen.queryByText('处理中…')).not.toBeInTheDocument();
});

it('keeps the pending placeholder for an image that has not been published', () => {
  render(<SlotRenderer slot={slot} readOnly expectedType='image' />);
  expect(screen.getByText('处理中…')).toBeVisible();
  expect(screen.queryByText('图片加载失败')).not.toBeInTheDocument();
});

it('loads a registered PPT figure from the selected material in the outline editor', async () => {
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} });
  const text = '![虹桥局部](material_02_abcd1234.png)';
  const outline = { ...slot, slot_id: 'deck_outline', slot: 'deck_outline', content_type: 'text', artifact_value: { text } };
  const material = { ...slot, slot_id: 'material_images', slot: 'material_images',
    artifact_value: { filename: 'material_02_abcd1234.png', url: 'https://images.example/stored.png' } };
  const session = { workflow_id: 'ppt-workflow', slots: [outline, material] } as WorkflowSession;
  const { container } = render(<SlotRenderer slot={outline} workflowSession={session} sessionId="ppt" />);
  await waitFor(() => expect(container.querySelector('img')).toHaveAttribute('src', material.artifact_value.url));
});
