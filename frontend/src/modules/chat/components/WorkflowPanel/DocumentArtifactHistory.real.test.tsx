import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import type { MDXEditorMethods, MDXEditorProps } from '@mdxeditor/editor';
import i18n from '@/i18n';
import { enterMarkdownEditMode } from '@/test/markdownEditMode';
import { SlotRenderer } from './SlotComponents';
import { SlotEditingContext } from './slotEditingContext';
import type { SlotRevision } from '@/modules/chat/store/workflowPanel';

const capture = vi.hoisted(() => ({ change: undefined as MDXEditorProps['onChange'], editor: null as MDXEditorMethods | null }));
const api = vi.hoisted(() => ({ getSlotItemVersions: vi.fn(), rollbackSlotItem: vi.fn(), getSlots: vi.fn(), saveDocumentArtifact: vi.fn(), previewDocumentAction: vi.fn() }));
vi.mock('@mdxeditor/editor', async () => {
  const actual = await vi.importActual<typeof import('@mdxeditor/editor')>('@mdxeditor/editor');
  const React = await import('react');
  return { ...actual, MDXEditor: React.forwardRef<MDXEditorMethods, MDXEditorProps>((props, ref) => {
    capture.change = props.onChange;
    return <actual.MDXEditor {...props} ref={editor => { capture.editor = editor; if (typeof ref === 'function') ref(editor); else if (ref) ref.current = editor; }} />;
  }) };
});
vi.mock('@/modules/chat/utils/request', async original => ({
  ...await original<typeof import('@/modules/chat/utils/request')>(), WorkflowSessionApi: () => api,
}));
vi.mock('./FilePreviewDrawer', () => ({ FilePreviewDrawer: () => null }));
vi.mock('./useDocumentCopy', () => ({ useDocumentCopy: () => {} }));
vi.mock('./ArtifactRewriteDialog', () => ({ ArtifactRewriteDialog: () => null, ArtifactRewriteInlineDiff: () => null }));
vi.mock('./useWriterProviderAvailability', () => ({ useWriterProviderAvailability: () => ({ states: {} }) }));
afterEach(() => { cleanup(); vi.clearAllMocks(); vi.unstubAllGlobals(); });

it.each(['source_document', 'draft_document'])('binds delayed numbering to %s without overwriting edits or saving initialization', async slotId => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  await i18n.changeLanguage('zh-CN');
  let resolve!: (response: unknown) => void;
  api.previewDocumentAction.mockImplementation(() => new Promise(done => { resolve = done; }));
  const markdown = '# Title\n\n## Section\n\nOriginal paragraph.';
  const slot = { artifact_id: 'numbered', slot_id: slotId, revision: 1, draft_version: 1, selected: true,
    artifact_value: { data: markdown }, document: { representation: 'markdown', editable: true, capabilities: ['save', 'numbering'] },
  } as SlotRevision;
  const view = render(<SlotRenderer slot={slot} sessionId='numbering' slotId={slotId} />);
  await waitFor(() => expect(api.previewDocumentAction).toHaveBeenCalled());
  await act(async () => resolve({ data: { data: { representation: 'markdown', document: markdown.replace('## Section', '<a id="block-sec-1"></a>\n## Section'),
    numbering: { ordered_style: 'hierarchical', entries: { 'sec-1': { label: '1', mode: 'ordered' } } } } } }));
  await waitFor(() => expect(view.container.querySelector('h2')).toHaveAttribute('data-writer-numbering-label', '1'));
  expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
  // A new draft version starts a new metadata request while the editor stays editable.
  enterMarkdownEditMode(view.container);
  view.rerender(<SlotRenderer slot={{ ...slot, draft_version: 2 }} sessionId='numbering' slotId={slotId} />);
  await waitFor(() => expect(api.previewDocumentAction).toHaveBeenCalledTimes(2));
  await act(async () => capture.editor!.setMarkdown(markdown.replace('Original', 'Locally edited')));
  await act(async () => capture.change?.(capture.editor!.getMarkdown(), false));
  await act(async () => resolve({ data: { data: { representation: 'markdown', document: markdown.replace('## Section', '<a id="block-sec-1"></a>\n## Section'),
    numbering: { ordered_style: 'hierarchical', entries: { 'sec-1': { label: '2', mode: 'ordered' } } } } } }));
  await waitFor(() => expect(view.container.querySelector('h2')).toHaveAttribute('data-writer-numbering-label', '2'));
  expect(view.container).toHaveTextContent('Locally edited paragraph.');
  expect(view.container.querySelector('[role="alert"]')).toBeNull();
});

it.each(['markdown', 'ir', 'ir-to-markdown'] as const)('preserves edits and resumes real %s editing after rollback', async mode => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  await i18n.changeLanguage('zh-CN');
  const document = (title: string) => ({ document_id: 'history-document', stage: 'draft', title,
    blocks: [{ node_id: 'p', type: 'paragraph', content: 'Existing paragraph.' }] });
  const slot = (revision: number): SlotRevision => {
    const markdown = mode === 'markdown' || (mode === 'ir-to-markdown' && revision === 1);
    return { artifact_id: `history-${revision}`, slot_id: 'flat_draft_document', revision, draft_version: revision + 1,
      selected: true, change_source: 'ai', artifact_value: { data: markdown ? `# Version ${revision}\n\nExisting paragraph.\n` : document(`Version ${revision}`) },
      document: { representation: markdown ? 'markdown' : 'ir', editable: true, capabilities: ['save'] },
    } as SlotRevision;
  };
  api.getSlotItemVersions.mockResolvedValue({ data: { data: { versions: [1, 3].map(revision => ({
    revision, change_source: 'ai', selected: revision === 3, created_at: '2026-09-16T00:00:00Z', content_snapshot: slot(revision).artifact_value,
  })) } } });
  api.rollbackSlotItem.mockResolvedValue({ data: { data: { revision: 1 } } });
  api.getSlots.mockResolvedValue({ data: { data: { slots: [slot(1)] } } });
  api.saveDocumentArtifact.mockImplementation(async (_id, body) => ({ data: { ok: true, result: {
    artifact_id: `local-${body.base_revision}`, revision: body.base_revision + 1, draft_version: 1, value: body.value,
  } } }));
  const onBrowse = vi.fn();
  const view = render(<SlotEditingContext.Provider value={{ onBrowse, setEditing: vi.fn(),
    registerFlush: () => () => {}, registerFooterAction: () => () => {},
  }}><SlotRenderer slot={slot(3)} sessionId='real-history' slotId='flat_draft_document' revisionCount={3} /></SlotEditingContext.Provider>);
  await screen.findByRole('button', { name: '版本历史' });
  const typeTitle = async (text: string, markdown: boolean) => {
    if (markdown) {
      if (screen.queryByRole('button', { name: '编辑文本' })) enterMarkdownEditMode(view.container);
      expect(screen.getByRole('button', { name: '退出编辑' })).toBeEnabled();
      await act(async () => capture.editor!.setMarkdown(`# ${text}\n\nExisting paragraph.`));
      await act(async () => capture.change?.(capture.editor!.getMarkdown(), false));
    } else {
      const heading = view.container.querySelector('h1')!;
      heading.textContent = text;
      fireEvent.input(heading);
    }
  };
  await typeTitle('Saved before rollback', mode === 'markdown');
  onBrowse.mockClear();
  fireEvent.click(screen.getByRole('button', { name: '版本历史' }));
  expect(onBrowse).toHaveBeenCalledOnce();
  const dialog = await screen.findByRole('dialog');
  fireEvent.click(within(dialog).getAllByRole('option').at(-1)!);
  await act(async () => { fireEvent.click(within(dialog).getByRole('button', { name: /应用.*1/ })); });
  await waitFor(() => expect(dialog).not.toBeInTheDocument());
  await waitFor(() => expect(view.container.querySelector('h1')).toHaveTextContent('Version 1'));
  expect(api.saveDocumentArtifact.mock.invocationCallOrder[0]).toBeLessThan(api.rollbackSlotItem.mock.invocationCallOrder[0]);
  expect(JSON.stringify(api.saveDocumentArtifact.mock.calls[0][1].value)).toContain('Saved before rollback');
  await typeTitle('Edited after rollback', mode !== 'ir');
  await waitFor(() => expect(api.saveDocumentArtifact).toHaveBeenLastCalledWith('history-1', expect.objectContaining({
    base_revision: 1, base_draft_version: 2,
  }), expect.anything()), { timeout: 2500 });
  expect(JSON.stringify(api.saveDocumentArtifact.mock.calls.at(-1)![1].value)).toContain('Edited after rollback');
  expect(view.container.querySelector('[role="alert"]')).toBeNull();
});

it('saves a cleared heading with canonical styles and preserves its placeholder and children', async () => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  await i18n.changeLanguage('zh-CN');
  const document = { document_id: 'empty-heading', stage: 'draft', title: 'Document', blocks: [
    { node_id: 'section', type: 'heading', content: 'Section', numbering: { level: 1 }, spans: [],
      children: [{ node_id: 'body', type: 'paragraph', content: 'Keep this paragraph.' }] },
  ] };
  const slot = { artifact_id: 'empty-heading-artifact', slot_id: 'draft_document', revision: 1, draft_version: 1,
    selected: true, artifact_value: { data: document },
    document: { representation: 'ir', editable: true, capabilities: ['save'] },
  } as SlotRevision;
  api.saveDocumentArtifact.mockImplementation(async (_id, body) => ({ data: { ok: true, result: {
    artifact_id: 'empty-heading-saved', revision: 2, draft_version: 1, value: body.value,
  } } }));
  const view = render(<SlotRenderer slot={slot} sessionId='empty-heading-session' slotId='draft_document' />);
  const heading = view.container.querySelector<HTMLElement>('[data-node-id="section"] > h1')!;
  expect(heading).toHaveTextContent('Section');
  heading.textContent = '';
  fireEvent.input(heading);
  await waitFor(() => expect(api.saveDocumentArtifact).toHaveBeenCalledTimes(1), { timeout: 2500 });
  const saved = api.saveDocumentArtifact.mock.calls[0][1].value.data;
  expect(saved.blocks[0].spans[0].style).toStrictEqual({});
  expect(saved.blocks[0]).toMatchObject({ content: '', type: 'heading', numbering: { level: 1 },
    spans: [{ text: '', style: {} }], children: document.blocks[0].children });
  expect(view.container.querySelector('[data-node-id="section"] > h1')).toHaveAttribute('data-writer-heading-placeholder');
  expect(view.container).toHaveTextContent('Keep this paragraph.');
  expect(view.container.querySelector('[role="alert"]')).toBeNull();
});


it.each([false, true])('normalizes historical paper headings only in the paper workflow (paper=%s)', async paper => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  const source = '# Review\n\n## 1. Prior work\n\nOriginal evidence.';
  api.previewDocumentAction.mockResolvedValue({ data: { data: { representation: 'markdown',
    document: source.replace('## 1.', '<a id="block-sec-1"></a>\n## 1.'),
    numbering: { entries: { 'sec-1': { label: '1.', mode: 'ordered' } } } } } });
  const slot = { artifact_id: 'review', slot_id: 'literature_review_document', revision: 1, draft_version: 1,
    selected: true, artifact_value: { data: source },
    document: { representation: 'markdown', editable: true, capabilities: ['save', 'numbering'] } } as SlotRevision;
  const view = render(<SlotRenderer slot={slot} sessionId='review'
    workflowSession={{ workflow_id: paper ? 'paper-writing' : 'other' } as never} />);
  await waitFor(() => expect(view.container.querySelector('h2')).toHaveAttribute('data-writer-numbering-label', '1.'));
  expect(view.container.querySelector('h2')).toHaveTextContent(paper ? /^Prior work$/ : /^1\. Prior work$/);
  expect(view.container.querySelector('.workflow-slot--paper-document') !== null).toBe(paper);
  expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
});


it('previews paper images and keeps download and delete without image settings', async () => {
  // jsdom does not load image resources; let the real editor finish its image preload.
  vi.stubGlobal('Image', class {
    onload?: () => void;
    set src(_value: string) { queueMicrotask(() => this.onload?.()); }
  });
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  await i18n.changeLanguage('zh-CN');
  const signed = '/static-files/means.svg?expires=4102444800&sig=test';
  const slot = { artifact_id: 'paper-outline', slot_id: 'write_outline_document', revision: 1, draft_version: 1,
    selected: true, artifact_value: { data: '# Outline\n\n![Observed scores](media-placeholder://means)' },
    document: { representation: 'markdown', editable: true, capabilities: ['save'] } } as SlotRevision;
  const view = render(<SlotRenderer slot={slot} sessionId='paper-preview' workflowSession={{ workflow_id: 'paper-writing',
    slots: [{ slot_id: 'analysis_chart', slot: 'analysis_chart', selected: true, revision: 1,
      created_at: '', artifact_value: { filename: 'means.svg', url: signed } }],
  } as never} />);
  enterMarkdownEditMode(view.container);
  const image = await screen.findByRole('img', { name: 'Observed scores' });
  await waitFor(() => expect(image.getAttribute('src')).toContain('/api/core/static-files/means.svg?'));
  const actions = within(screen.getByRole('button', { name: '下载原图' }).closest<HTMLElement>('.image-action-toolbar')!);
  expect(actions.getByTitle('Delete image')).toBeInTheDocument();
  expect(actions.queryByTitle('Edit image')).not.toBeInTheDocument();
  expect(actions.getAllByRole('button')).toHaveLength(2);
  fireEvent.click(image);
  const dialog = await screen.findByRole('dialog');
  const preview = await within(dialog).findByRole('img', { name: 'Observed scores' });
  expect(preview).toHaveAttribute('src', image.getAttribute('src'));
  expect(screen.queryByRole('dialog', { name: '文章图片' })).not.toBeInTheDocument();
  expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
});
