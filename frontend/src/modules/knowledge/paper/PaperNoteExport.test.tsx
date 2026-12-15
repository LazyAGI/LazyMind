import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import Markdown from 'react-markdown';
import { libraryFixture, paperFixture } from './__tests__/fixtures';
import type { Note } from './libraryModel';
import { collectNotes, notesMarkdown } from './noteExport';
import PaperNoteExport, { CopyPaperNote } from './PaperNoteExport';
import { readPaperNotes } from './store';

vi.mock('./store', () => ({ readPaperNotes: vi.fn() }));
const read = vi.mocked(readPaperNotes);
const writeText = vi.fn();
const scope = { dataset: 'a & b', isCurrentScope: vi.fn(() => true), onAccessFailure: vi.fn() };
function saved() {
    const base: Note = { paperId: 'A', id: 'first', content: '待验证', kind: 'note', createdAt: '', updatedAt: '', title: '实验条件',
        source: { attachmentId: 'old-A', page: 12, quote: 'Original passage' } };
    const data = libraryFixture({
        papers: [paperFixture({ id: 'A', noteIds: ['first', 'second', 'foreign'] }),
            paperFixture({ id: 'B', metadata: { title: 'Study B' }, noteIds: ['ai'] })],
        notes: [base, { ...base, id: 'second', content: '不应输出', source: undefined },
            { ...base, id: 'ai', paperId: 'B', kind: 'ai_summary', title: '方法', content: '自动整理', source: {attachmentId: 'old-B', page: 7} },
            { ...base, id: 'foreign', paperId: 'B', content: '错误归属' }, { ...base, id: 'orphan', content: '未关联' }],
    });
    data.papers.forEach((paper, i) => {
        paper.attachmentIds.push('old-' + paper.id);
        const file = data.attachments[i];
        file.contentRef = 'primary';
        data.attachments.push({ ...file, id: 'old-' + paper.id, name: paper.id + '.pdf', isPrimary: false,
            contentRef: 'v(1)-' + paper.id, sourceVersion: 'v1' });
    });
    return { data, canWrite: false, active: true, paperCount: 2, pdfAttachmentCount: 4 };
}
beforeEach(() => {
    vi.clearAllMocks();
    scope.isCurrentScope.mockReturnValue(true);
    read.mockReset().mockImplementation(async () => saved());
    vi.stubGlobal('navigator', Object.create(navigator, { clipboard: { value: { writeText } } }));
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.restoreAllMocks(); });
const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }));
async function choose() {
    render(<PaperNoteExport scope={scope} paperIds={['A', 'B']}/>);
    click('整理笔记');
    await screen.findByText('待验证');
    expect(screen.getByRole('button', {name:'复制 Markdown'})).toBeDisabled();
    expect(screen.getAllByRole('checkbox')).toHaveLength(4);
    fireEvent.click(screen.getAllByRole('checkbox')[1]);
    fireEvent.click(screen.getAllByRole('checkbox')[3]);
}

it('copies only checked notes in a read-only library and downloads the same Markdown with the original PDFs', async () => {
    await choose();
    click('复制 Markdown');
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    const text = writeText.mock.calls[0][0] as string;
    expect(text).toContain('A. Author · 2024');
    expect(text).toContain('### 笔记 · 实验条件\n\n> 待验证\n\n**原文摘录**\n\n> Original passage');
    expect(text).toContain('### AI 摘要 · 方法');
    expect(text).toContain('A.pdf · v1 · 第 12 页');
    expect(text).toContain('/a%20%26%20b/v%281%29-A?evidencePage=12');
    expect(text).toContain('/v%281%29-B?evidencePage=7');
    expect(text).not.toMatch(/primary|错误归属|未关联|不应输出/);
    const createObjectURL = vi.fn((_blob: Blob) => 'blob:export');
    vi.stubGlobal('URL', Object.assign(class extends URL {}, {createObjectURL, revokeObjectURL: vi.fn()}));
    const download = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    click('导出 Markdown');
    await waitFor(() => expect(download).toHaveBeenCalledOnce());
    const reader = new FileReader();
    reader.readAsText(createObjectURL.mock.calls[0][0]);
    await waitFor(() => expect(reader.result).toBe(text));
    expect(read).toHaveBeenCalledTimes(3);
});

it('treats imported Markdown, image links, HTML and forged headings as text', () => {
    const {data} = saved();
    const payload = '![x](https://example.org/pixel)\n<script>alert(1)</script>\n## 伪造标题\n[click](javascript:evil)';
    data.notes[0].content = payload;
    data.notes[0].source!.quote = payload;
    data.papers[0].metadata.title = payload;
    data.attachments[2].name = payload;
    const text = notesMarkdown(collectNotes(scope.dataset, data, ['A']).slice(0, 1));
    const { container } = render(<Markdown>{text}</Markdown>);
    expect(container.querySelectorAll('img, script')).toHaveLength(0);
    expect(screen.getAllByRole('heading')).toHaveLength(2);
    expect(screen.getAllByRole('link')).toHaveLength(1);
    expect(screen.getByRole('link')).toHaveTextContent('查看原文');
});

it('exports the historical quote with an unavailable marker, never the replacement PDF or a foreign filename', async () => {
    const initial = saved();
    initial.data.attachments[2].paperId = 'B';
    read.mockResolvedValue(initial);
    render(<CopyPaperNote scope={scope} entry={collectNotes(scope.dataset, initial.data, ['A'])[0]}/>);
    click('复制笔记及出处');
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    const text = writeText.mock.calls[0][0];
    expect(text).toContain('Original passage');
    expect(text).toContain('第 12 页 · 无法定位原文');
    expect(text).not.toMatch(/evidencePage|A.pdf/);
});

it.each(['permission', 'body', 'attachment'])('refuses a stale export after a %s change', async change => {
    await choose();
    const latest = saved();
    if (change === 'permission') read.mockRejectedValueOnce({response:{status:403}});
    else {
        if (change === 'body') latest.data.notes[0].content = 'changed';
        else latest.data.attachments[2].contentRef = 'changed';
        read.mockResolvedValueOnce(latest);
    }
    click('复制 Markdown');
    await waitFor(() => expect(scope.onAccessFailure).toHaveBeenCalledOnce());
    expect(writeText).not.toHaveBeenCalled();
    expect(screen.queryByText('待验证')).toBeNull();
});

it('cancels a pending clipboard request when selection changes', async () => {
    await choose();
    click('复制 Markdown');
    const signal = read.mock.calls[1][2];
    cleanup();
    expect(signal?.aborted).toBe(true);
    await Promise.resolve();
    expect(writeText).not.toHaveBeenCalled();
});

it('compares persistent attachment metadata even if only the detail view has processing status', async () => {
    const { data } = saved();
    Object.assign(data.attachments[2], { pdf_structure: { source_sha256: 'parser-only' } });
    render(<CopyPaperNote scope={scope} entry={collectNotes(scope.dataset, data, ['A'])[0]}/>);
    click('复制笔记及出处');
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(writeText.mock.calls[0][0]).toContain('/v%281%29-A?evidencePage=12');
});

it('keeps identifiers and measured values searchable in plain Markdown while escaping list syntax', () => {
    const { data } = saved();
    data.papers[0].metadata.identifiers = { doi: '10.1145/3588964', arxiv: '2304.03946' };
    data.notes[0].source!.quote = '1.70× on average and up to 2.10×\n1. item\n- item';
    const text = notesMarkdown(collectNotes(scope.dataset, data, ['A']).slice(0, 1));
    expect(text).toContain('DOI 10.1145/3588964 · arXiv 2304.03946');
    expect(text).toContain('1.70× on average and up to 2.10×');
    const { container } = render(<Markdown>{text}</Markdown>);
    expect(container.querySelectorAll('ul, ol')).toHaveLength(0);
});

it('rechecks just the paper that owns the chosen note when preview covered two papers', async () => {
    await choose();
    fireEvent.click(screen.getAllByRole('checkbox')[3]);
    const single = saved();
    single.data.papers = single.data.papers.filter(p => p.id === 'A');
    single.data.notes = single.data.notes.filter(n => n.paperId === 'A');
    single.data.attachments = single.data.attachments.filter(a => a.paperId === 'A');
    read.mockResolvedValueOnce(single);
    click('复制 Markdown');
    await waitFor(() => expect(writeText).toHaveBeenCalledOnce());
    expect(read.mock.calls.map(call => call[1])).toEqual([['A', 'B'], ['A']]);
    expect(writeText.mock.calls[0][0]).not.toContain('Study B');
    expect(scope.onAccessFailure).not.toHaveBeenCalled();
});
