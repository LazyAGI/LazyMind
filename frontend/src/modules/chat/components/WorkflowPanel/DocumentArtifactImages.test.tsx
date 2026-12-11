import { useEffect, useState } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import { useWorkflowStore, type SlotRevision, type WorkflowSession } from '@/modules/chat/store/workflowPanel';
import { DocumentActionScope } from './DocumentActions';
import { DocumentArtifactEditor } from './DocumentArtifactEditor';
import { SlotEditingContext, type SlotFooterAction } from './slotEditingContext';

const api = vi.hoisted(() => ({ renderWriterDocument: vi.fn(), saveDocumentArtifact: vi.fn(), createDocumentImageExport: vi.fn() }));
vi.mock('@/modules/chat/utils/request', async (original) => ({
  ...await original<typeof import('@/modules/chat/utils/request')>(),
  WorkflowSessionApi: () => api,
}));
vi.mock('./useDocumentCopy', () => ({ useDocumentCopy: () => {} }));
vi.mock('./useWriterProviderAvailability', () => ({ useWriterProviderAvailability: () => ({ states: {} }) }));
vi.mock('./DocumentPublicationRecoveryPanel', () => ({ DocumentPublicationRecoveryPanel: () => null }));
vi.mock('./WriterIRControl', () => ({ WriterIRControl: () => <article>IR document</article> }));
vi.mock('./ArtifactRewriteDialog', () => ({ ArtifactRewriteDialog: () => null }));
vi.mock('./MarkdownArtifactEditor', () => ({
  MarkdownArtifactEditor: ({ markdown, resolveImageUrl, onSave, sourceRevision, onDownloadImage }: {
    markdown: string;
    resolveImageUrl: (source: string) => Promise<string>;
    onSave: (text: string, revision: number, mode: 'draft') => Promise<unknown>;
    sourceRevision: number;
    onDownloadImage?: (source: string) => Promise<void>;
  }) => {
    const [src, setSrc] = useState('');
    const [text, setText] = useState(markdown);
    useEffect(() => {
      const source = /!\[[^\]]*\]\(([^)]+)\)/.exec(markdown)?.[1];
      // MDXEditor's image preview handler can finish after a newer handler call.
      if (source) void resolveImageUrl(source).then(setSrc);
    }, [markdown, resolveImageUrl]);
    return <>
      <article>{markdown}</article><img alt='Document illustration' src={src || undefined} />
      <textarea aria-label='Document content' value={text} onChange={e => setText(e.target.value)} />
      <button onClick={() => void onSave(text, sourceRevision, 'draft')}>Save document</button>
      <button onClick={() => void onDownloadImage?.('docs/assets/knowledge-library-en.jpg')}>Download inline image</button>
    </>;
  },
}));

const source = 'docs/assets/knowledge-library-en.jpg';
const markdown = `# README\n\n![Knowledge library](${source})`;
const slot = {
  artifact_id: 'source-artifact', slot_id: 'source_document', revision: 1, selected: true,
  artifact_value: { text: markdown },
  document: { representation: 'markdown', editable: true, capabilities: ['save'] },
} as SlotRevision;

function session(id = 'session', revision = 1): WorkflowSession {
  return { session_id: id, workflow_id: 'writer-workflow', slots: [
    { slot_id: 'media_assets', artifact_id: `media-${revision}`, revision, selected: true },
  ] } as WorkflowSession;
}
function response(url?: string) {
  return { data: { code: 0, data: { representation: 'markdown', document: 'Server rendering must not replace the editor',
    media_urls: url ? { [source]: url } : {} } } };
}
function pending<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}

beforeEach(() => {
  api.renderWriterDocument.mockReset();
  api.saveDocumentArtifact.mockReset();
  api.createDocumentImageExport.mockReset();
  useWorkflowStore.setState({ sessionByConversation: { conversation: session() } });
  vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, json: async () => ({ urls: {} }) })));
});
afterEach(() => { cleanup(); useWorkflowStore.setState({ sessionByConversation: {} }); vi.unstubAllGlobals(); });

describe('document artifact image previews', () => {
  it('renders an uploaded Markdown list item with its own scoped image map', async () => {
    api.renderWriterDocument.mockResolvedValue(response('https://example.test/material-2.png'));
    const material = { ...slot, slot_id: 'source_materials', list_index: 1, artifact_id: 'material-2' } as SlotRevision;
    render(<DocumentArtifactEditor sessionId='session' slot={material} readOnly />);
    await waitFor(() => expect(screen.getByAltText('Document illustration')).toHaveAttribute('src', 'https://example.test/material-2.png'));
    expect(api.renderWriterDocument).toHaveBeenCalledWith('session', 'source_materials', expect.any(Object), 1);
    expect(screen.getByRole('article').textContent).toBe(markdown);
  });

  it('keeps the uploaded Markdown body and shows a placeholder when its image map fails', async () => {
    api.renderWriterDocument.mockRejectedValue(new Error('offline'));
    render(<DocumentArtifactEditor sessionId='session' slot={{ ...slot, slot_id: 'source_materials', list_index: 0 } as SlotRevision} readOnly />);
    await waitFor(() => expect(screen.getByAltText('Document illustration').getAttribute('src')).toContain('data:image/svg+xml,'));
    expect(screen.getByRole('article').textContent).toBe(markdown);
  });

  it('keeps source images after a failed refresh without reusing them for another snapshot', async () => {
    const url = 'https://example.test/material.png';
    api.renderWriterDocument.mockResolvedValueOnce(response(url)).mockRejectedValue(new Error('offline'));
    const material = { ...slot, slot_id: 'source_materials', list_index: 0 } as SlotRevision;
    const view = render(<DocumentArtifactEditor sessionId='session' slot={material} readOnly />);
    const image = await screen.findByAltText('Document illustration');
    await waitFor(() => expect(image).toHaveAttribute('src', url));
    await act(async () => useWorkflowStore.setState({ sessionByConversation: { conversation: session('session', 2) } }));
    expect(api.renderWriterDocument).toHaveBeenCalledTimes(2);
    expect(image).toHaveAttribute('src', url);

    view.rerender(<DocumentArtifactEditor sessionId='session'
      slot={{ ...material, artifact_id: 'replacement-source', revision: 2 }} readOnly />);
    await waitFor(() => expect(api.renderWriterDocument).toHaveBeenCalledTimes(3));
    await waitFor(() => expect(image.getAttribute('src')).toContain('data:image/svg+xml,'));
    expect(screen.getByRole('article').textContent).toBe(markdown);
  });

  it('opens the clicked image directly without starting an export', async () => {
    const url = 'https://example.test/illustration.png';
    api.renderWriterDocument.mockResolvedValue(response(url));
    render(<DocumentArtifactEditor sessionId='session' slot={slot} />);
    const inline = await screen.findByAltText('Document illustration');
    await waitFor(() => expect(inline).toHaveAttribute('src', url));
    fireEvent.click(inline);
    await waitFor(() => expect(document.querySelector('.ant-image-preview-img')).toHaveAttribute('src', url));
    expect(document.querySelector('.document-image-downloads')).toBeNull();
    expect(api.createDocumentImageExport).not.toHaveBeenCalled();
  });

  it('exports an inline Markdown image from the current snapshot through the owned API', async () => {
    api.renderWriterDocument.mockResolvedValue(response('https://example.test/preview.jpg'));
    api.createDocumentImageExport.mockResolvedValue({ data: { data: { id: 'export', status: 'failed', total: 1, ready: 0, items: [] } } });
    const edited = `${markdown}\n\nUnsaved edits`;
    const context = { getSnapshot: () => edited, setEditing: vi.fn(), registerFlush: () => () => {}, registerFooterAction: () => () => {} };
    render(<SlotEditingContext.Provider value={context}><DocumentArtifactEditor slot={slot} sessionId='session' /></SlotEditingContext.Provider>);
    fireEvent.click(await screen.findByText('Download inline image'));
    await waitFor(() => expect(api.createDocumentImageExport).toHaveBeenCalledWith('source-artifact',
      expect.objectContaining({ base_revision: 1, document: edited, image_reference: source }), expect.anything()));
    expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
  });

  it('offers image downloads without document conversion and sends the current editor snapshot', async () => {
    api.renderWriterDocument.mockResolvedValue(response('https://example.test/preview.jpg'));
    api.createDocumentImageExport.mockResolvedValue({ data: { data: { id: 'export', status: 'failed', total: 1, ready: 0, items: [] } } });
    const edited = '# Changed article\n\n![New photo](https://example.test/new.jpg)';
    let downloadAction: SlotFooterAction | undefined;
    const context = { getSnapshot: () => edited, setEditing: vi.fn(), registerFlush: () => () => {},
      registerFooterAction: (_key: string, action: SlotFooterAction | null) => {
        if (action?.icon === 'download') downloadAction = action;
        return () => {};
      },
    };
    render(<SlotEditingContext.Provider value={context}><DocumentArtifactEditor slot={slot} sessionId='session' readOnly /></SlotEditingContext.Provider>);
    await waitFor(() => expect(downloadAction?.menu?.map(item => item.key)).toEqual(['images']));
    act(() => downloadAction!.menu!.find(item => item.key === 'images')!.onClick());
    await waitFor(() => expect(api.createDocumentImageExport).toHaveBeenCalledWith('source-artifact',
      expect.objectContaining({ base_revision: 1, document: edited }), expect.anything()));
    expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
  });

  it.each(['write_document_document', 'revise_document_document', 'redrawn_manuscript_document'])(
    'offers a package for the selected %s even without images',
    async slotId => {
      api.createDocumentImageExport.mockResolvedValue({ data: { data: { id: 'export', status: 'failed', items: [] } } });
      const edited = '# Paper\n\nCurrent editor text';
      const context = { getSnapshot: () => edited, setEditing: vi.fn(), registerFlush: () => () => {}, registerFooterAction: () => () => {} };
      const paper = { ...slot, slot_id: slotId, revision: 2, draft_version: 3, artifact_value: { text: '# Saved paper' },
        document: { ...slot.document!, capabilities: ['save', 'convert_document'] } };
      render(<SlotEditingContext.Provider value={context}>
        <DocumentActionScope inline label='Paper'><DocumentArtifactEditor slot={paper} sessionId='session' paperDocument /></DocumentActionScope>
      </SlotEditingContext.Provider>);

      fireEvent.click(await screen.findByRole('button', { name: i18n.t('chat.writerLocal.chooseDownload') }));
      expect(await screen.findByRole('menuitem', { name: i18n.t('chat.writerCopy.markdown') })).toBeInTheDocument();
      fireEvent.click(screen.getByRole('menuitem', { name: i18n.t('chat.paperPackage.download') }));
      await waitFor(() => expect(api.createDocumentImageExport).toHaveBeenCalledWith('source-artifact',
        expect.objectContaining({ paper_package: true, base_revision: 2, base_draft_version: 3, document: edited }), expect.anything()));
      expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
    },
  );

  it.each([
    { slotId: 'write_outline_document', paperDocument: true, selected: true },
    { slotId: 'write_document_document', paperDocument: false, selected: true },
    { slotId: 'revise_document_document', paperDocument: true, selected: false },
  ])('keeps package downloads off ineligible artifacts ($slotId)', async ({ slotId, paperDocument, selected }) => {
    let downloadAction: SlotFooterAction | undefined;
    const context = { setEditing: vi.fn(), registerFlush: () => () => {},
      registerFooterAction: (_key: string, action: SlotFooterAction | null) => {
        if (action?.icon === 'download') downloadAction = action;
        return () => {};
      },
    };
    const artifact = { ...slot, slot_id: slotId, selected };
    render(<SlotEditingContext.Provider value={context}><DocumentArtifactEditor slot={artifact} sessionId='session' paperDocument={paperDocument} /></SlotEditingContext.Provider>);

    await waitFor(() => expect(downloadAction?.menu?.map(item => item.key)).toEqual(['images']));
  });

  it('resolves downloaded media for a read-only source while retaining canonical Markdown', async () => {
    api.renderWriterDocument.mockResolvedValue(response('https://example.test/preview.jpg'));
    render(<DocumentArtifactEditor slot={slot} sessionId='session' readOnly />);
    await waitFor(() => expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/preview.jpg'));
    expect(screen.getByRole('article').textContent).toBe(markdown);
    expect(api.renderWriterDocument).toHaveBeenCalledWith('session', 'source_document', expect.any(Object));
    expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
  });

  it('keeps editing and saves original image references while previews are loading', async () => {
    const request = pending<ReturnType<typeof response>>();
    api.renderWriterDocument.mockReturnValue(request.promise);
    api.saveDocumentArtifact.mockResolvedValue({ data: { ok: true, result: {
      artifact_id: 'saved', revision: 2, draft_version: 1,
    } } });
    render(<DocumentArtifactEditor slot={slot} sessionId='session' />);
    const edited = `${markdown}\n\nUser edits`;
    fireEvent.change(await screen.findByLabelText('Document content'), { target: { value: edited } });
    await act(async () => request.resolve(response('https://example.test/preview.jpg')));
    await waitFor(() => expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/preview.jpg'));
    expect(screen.getByLabelText('Document content')).toHaveValue(edited);
    fireEvent.click(screen.getByText('Save document'));
    await waitFor(() => expect(api.saveDocumentArtifact).toHaveBeenCalledWith('source-artifact',
      expect.objectContaining({ value: { text: edited } }), expect.any(Object)));
  });

  it('reuses the media mapping when a saved draft changes image order', async () => {
    const url = 'https://example.test/preview.jpg';
    api.renderWriterDocument.mockResolvedValueOnce(response(url)).mockReturnValue(pending<ReturnType<typeof response>>().promise);
    const view = render(<DocumentArtifactEditor slot={slot} sessionId='session' />);
    const image = await screen.findByAltText('Document illustration');
    await waitFor(() => expect(image).toHaveAttribute('src', url));

    const reordered = `![Knowledge library](${source})\n\n# README`;
    view.rerender(<DocumentArtifactEditor slot={{ ...slot, draft_version: 2, artifact_value: { text: reordered } }} sessionId='session' />);
    await waitFor(() => expect(screen.getByRole('article').textContent).toBe(reordered));
    expect(api.renderWriterDocument).toHaveBeenCalledTimes(1);
    expect(image).toHaveAttribute('src', url);
  });

  it('keeps the image visible until an updated media mapping arrives', async () => {
    const media = pending<ReturnType<typeof response>>();
    const oldUrl = 'https://example.test/old.jpg';
    const newUrl = 'https://example.test/new.jpg';
    api.renderWriterDocument.mockResolvedValueOnce(response(oldUrl)).mockReturnValueOnce(media.promise);
    render(<DocumentArtifactEditor slot={slot} sessionId='session' />);
    const image = await screen.findByAltText('Document illustration');
    await waitFor(() => expect(image).toHaveAttribute('src', oldUrl));
    await act(async () => useWorkflowStore.setState({ sessionByConversation: { conversation: session('session', 2) } }));
    expect(api.renderWriterDocument).toHaveBeenCalledTimes(2);
    expect(image).toHaveAttribute('src', oldUrl);
    await act(async () => media.resolve(response(newUrl)));
    expect(image).toHaveAttribute('src', newUrl);
  });

  it('refreshes previews when media arrives without changing the document revision', async () => {
    api.renderWriterDocument.mockResolvedValueOnce(response()).mockResolvedValueOnce(response('https://example.test/ready.jpg'));
    render(<DocumentArtifactEditor slot={slot} sessionId='session' />);
    await waitFor(() => expect(api.renderWriterDocument).toHaveBeenCalledTimes(1));
    act(() => useWorkflowStore.setState({ sessionByConversation: { conversation: session('session', 2) } }));
    await waitFor(() => expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/ready.jpg'));
    expect(screen.getByRole('article').textContent).toBe(markdown);
  });

  it('does not let a late fallback lookup overwrite a resolved media preview', async () => {
    const media = pending<ReturnType<typeof response>>();
    const signing = pending<{ ok: boolean; json: () => Promise<{ urls: Record<string, string> }> }>();
    api.renderWriterDocument.mockReturnValue(media.promise);
    vi.mocked(fetch).mockReturnValue(signing.promise as Promise<Response>);
    render(<DocumentArtifactEditor slot={slot} sessionId='session' />);
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    await act(async () => media.resolve(response('https://example.test/ready.jpg')));
    await waitFor(() => expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/ready.jpg'));
    await act(async () => signing.resolve({ ok: true, json: async () => ({ urls: {} }) }));
    expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/ready.jpg');
  });

  it('ignores a late response after the user switches documents', async () => {
    const old = pending<ReturnType<typeof response>>();
    api.renderWriterDocument.mockReturnValueOnce(old.promise).mockResolvedValueOnce(response('https://example.test/new.jpg'));
    useWorkflowStore.setState({ sessionByConversation: { first: session(), second: session('second') } });
    const view = render(<DocumentArtifactEditor slot={slot} sessionId='session' />);
    await waitFor(() => expect(api.renderWriterDocument).toHaveBeenCalledTimes(1));
    view.rerender(<DocumentArtifactEditor slot={{ ...slot, artifact_id: 'second-artifact' }} sessionId='second' />);
    await waitFor(() => expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/new.jpg'));
    await act(async () => old.resolve(response('https://example.test/old.jpg')));
    expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/new.jpg');
  });

  it('keeps the body and ordinary image URLs available when media lookup fails', async () => {
    api.renderWriterDocument.mockRejectedValue(new Error('Media unavailable'));
    const text = '# Body\n\n![Remote](https://example.test/direct.jpg)';
    render(<DocumentArtifactEditor slot={{ ...slot, artifact_value: { text } }} sessionId='session' />);
    await waitFor(() => expect(screen.getByRole('img')).toHaveAttribute('src', 'https://example.test/direct.jpg'));
    expect(screen.getByRole('article').textContent).toBe(text);
    expect(screen.getByLabelText('Document content')).toBeEnabled();
  });

  it('does not call Writer rendering for a different workflow', async () => {
    useWorkflowStore.setState({ sessionByConversation: { conversation: { ...session(), workflow_id: 'other-workflow' } } });
    render(<DocumentArtifactEditor slot={slot} sessionId='session' />);
    await screen.findByRole('article');
    expect(api.renderWriterDocument).not.toHaveBeenCalled();
  });
});


it('retains the original resource document and uses its matching uploaded snapshot image scope', async () => {
  api.renderWriterDocument.mockResolvedValue(response('https://example.test/original-material.png'));
  const sourceSlot = { ...slot, step_id: 'prepare' };
  const original = session();
  original.slots!.push(sourceSlot, { ...sourceSlot, slot_id: 'source_materials', artifact_id: 'material-copy', list_index: 2 });
  useWorkflowStore.setState({ sessionByConversation: { conversation: original } });
  render(<DocumentArtifactEditor slot={sourceSlot} sessionId='session' readOnly />);
  await waitFor(() => expect(screen.getByAltText('Document illustration')).toHaveAttribute('src', 'https://example.test/original-material.png'));
  expect(api.renderWriterDocument).toHaveBeenCalledWith('session', 'source_materials', expect.any(Object), 2);
  expect(screen.getByRole('article').textContent).toBe(markdown);
  expect(api.saveDocumentArtifact).not.toHaveBeenCalled();
});
