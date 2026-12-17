import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { message } from 'antd';
import BatchPaperUpload from './BatchPaperUpload';
import { libraryFixture, paperFixture } from './__tests__/fixtures';
import { readDroppedFiles, type FileRow, type FileSelection } from './batchPaperFiles';

vi.mock('./pdfMeta', () => ({ paperFromPdf: vi.fn() }));

afterEach(() => { cleanup(); vi.restoreAllMocks(); });

const library = libraryFixture({ papers: ['old-a', 'old-b'].map(id => paperFixture({ id, metadata: { title: id } })) });
function renderUploader() {
    const save = vi.fn(async (row: FileRow) => {
        if (row.path === 'bad.pdf') throw new Error('此 PDF 上传失败');
        return {};
    });
    const recognize = vi.fn(async ({ file, path }: FileSelection): Promise<FileRow[]> => {
        const key = file!.name.split('.')[0];
        if (file!.name.endsWith('.txt')) return [{ key, path, file, state: 'skipped', reason: '不支持此文件格式' }];
        const paper = paperFixture({ id: key, metadata: { title: key } });
        const target = library.papers.find(p => p.id === key);
        return [{ key, path, file, state: 'ready', paper, pdf: paper, hash: key, target, attachmentId: target?.attachmentIds[0] }];
    });
    const done = vi.fn();
    render(<BatchPaperUpload data={library} disabled={false} fileDisabled={false} targetId={null} recognize={recognize} save={save} onSubmitting={vi.fn()} onSuccess={done}/>);
    const pick = (files: string[], folder = false) => fireEvent.change(screen.getByLabelText(folder ? '选择文献文件夹' : '选择文献文件'), {
        target: { files: files.map(name => new File(['PDF'], name)) },
    });
    return { save, recognize, done, pick };
}
describe('batch literature import', () => {
    it('reviews one PDF without a duplicate list and can remove it', async () => {
        const { pick } = renderUploader();
        pick(['one.pdf']);
        expect(await screen.findByRole('textbox', { name: '题名' })).toHaveValue('one');
        fireEvent.click(screen.getByRole('button', { name: '移除当前文件' }));
        expect(screen.getByText('把论文放进来')).toBeVisible();
    });
    it('opens the first paper for review, keeps the current selection while adding, and removes pending entries', async () => {
        const { pick, save, done } = renderUploader();
        const toast = vi.spyOn(message, 'success').mockImplementation(() => undefined as never);
        pick(['one.pdf', 'two.pdf'], true);
        await screen.findByText('可导入 2 篇文献');
        expect(screen.getByLabelText('选择文献文件夹')).toHaveAttribute('webkitdirectory');
        expect(screen.getByRole('textbox', { name: '题名' })).toHaveValue('one');
        fireEvent.click(screen.getByRole('button', { name: 'two' }));
        expect(screen.getByRole('textbox', { name: '题名' })).toHaveValue('two');
        pick(['three.pdf']);
        await screen.findByText('可导入 3 篇文献');
        expect(screen.getByRole('textbox', { name: '题名' })).toHaveValue('two');
        expect(screen.getByRole('button', { name: /继续添加/ })).toBeEnabled();
        fireEvent.click(within(screen.getByRole('button', { name: 'two' }).closest('li')!).getByRole('button', { name: '移除 two' }));
        expect(screen.getByText('可导入 2 篇文献')).toBeVisible();
        expect(screen.getByRole('textbox', { name: '题名' })).toHaveValue('one');
        expect(save).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(done).toHaveBeenCalledOnce());
        expect(save.mock.calls.map(([row]) => row.path)).toEqual(['one.pdf', 'three.pdf']);
        expect(toast).toHaveBeenCalledWith('2篇文献已导入成功');
    });
    it('skips identified duplicates by default, allows individual replacement, and keeps other imports available', async () => {
        const { pick, save, done } = renderUploader();
        pick(['old-a.pdf', 'old-b.pdf', 'new.pdf', 'bad.pdf', 'image.txt']);
        await screen.findByText('可导入 2 篇文献');
        expect(screen.queryByRole('button', { name: '全部替换' })).not.toBeInTheDocument();
        expect(screen.queryByRole('button', { name: '全部跳过' })).not.toBeInTheDocument();
        expect(within(screen.getByRole('button', { name: 'old-a' }).closest('li')!).getByText('库中已有 · 将跳过')).toBeVisible();
        expect(within(screen.getByRole('button', { name: 'old-b' }).closest('li')!).getByText('库中已有 · 将跳过')).toBeVisible();
        expect(screen.getByRole('button', { name: '加入论文库' })).toBeEnabled();
        fireEvent.click(screen.getByRole('button', { name: 'old-a' }));
        fireEvent.click(screen.getByRole('button', { name: '替换' }));
        expect(screen.getByText('可导入 3 篇文献')).toBeVisible();
        expect(save).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
        await screen.findByText('成功 2 篇 · 失败 1 项 · 跳过 2 项');
        const skipped = within(screen.getByRole('button', { name: 'old-b' }).closest('li')!);
        expect(skipped.getByText('库中已有 · 已跳过')).toBeVisible();
        expect(skipped.queryByText('请核对论文归属')).not.toBeInTheDocument();
        expect(within(screen.getByRole('button', { name: 'bad' }).closest('li')!).getByRole('alert')).toHaveTextContent('此 PDF 上传失败');
        expect(save.mock.calls.map(([row]) => [row.path, row.decision])).toEqual([['old-a.pdf', 'replace'], ['new.pdf', undefined], ['bad.pdf', undefined]]);
        expect(done).not.toHaveBeenCalled();
    });
    it('imports the selected copy when an earlier file with identical bytes is unchecked', async () => {
        const { pick, recognize, save } = renderUploader();
        const original = recognize.getMockImplementation()!;
        recognize.mockImplementation(async input => (await original(input)).map(row => ({ ...row, hash: 'same-content' })));
        pick(['first-copy.pdf', 'second-copy.pdf']);
        const first = await screen.findByRole('checkbox', { name: '导入 first-copy' });
        const second = await screen.findByRole('checkbox', { name: '导入 second-copy' });
        await waitFor(() => expect(second).toBeDisabled());
        fireEvent.click(first);
        fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
        await screen.findByText('成功 1 篇 · 失败 0 项 · 跳过 1 项');
        expect(save.mock.calls.map(([row]) => row.path)).toEqual(['second-copy.pdf']);
    });
    it('keeps the import action available when every file is already present', async () => {
        const { pick, save, done } = renderUploader();
        pick(['old-a.pdf']);
        expect(await screen.findByText('这份 PDF 已存在')).toBeVisible();
        expect(document.querySelector('.paper-batch-list > li')).toHaveClass('is-duplicate');
        const submit = screen.getByRole('button', { name: '添加 PDF' });
        expect(submit).toBeEnabled();
        fireEvent.click(submit);
        await screen.findByText('成功 0 篇 · 失败 0 项 · 跳过 1 项');
        expect(done).not.toHaveBeenCalled();
        expect(save).not.toHaveBeenCalled();
    });
    it('keeps the result summary after importing one PDF and skipping another', async () => {
        const { pick, save, done } = renderUploader();
        pick(['old-a.pdf', 'new.pdf']);
        await screen.findByText('可导入 1 篇文献');
        fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
        await screen.findByText('成功 1 篇 · 失败 0 项 · 跳过 1 项');
        expect(done).not.toHaveBeenCalled();
        expect(save).toHaveBeenCalledOnce();
    });
    it('retries only the failed PDF after a partial import and closes on success', async () => {
        const { pick, save, done } = renderUploader();
        pick(['good.pdf', 'bad.pdf']);
        await screen.findByText('可导入 2 篇文献');
        fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
        await screen.findByText('成功 1 篇 · 失败 1 项 · 跳过 0 项');
        expect(done).not.toHaveBeenCalled();
        expect(save.mock.calls.map(([row]) => row.path)).toEqual(['good.pdf', 'bad.pdf']);

        save.mockResolvedValueOnce({});
        fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(done).toHaveBeenCalledOnce());
        expect(save.mock.calls.map(([row]) => row.path)).toEqual(['good.pdf', 'bad.pdf', 'bad.pdf']);
        expect(screen.queryByText(/导入结果：/)).not.toBeInTheDocument();
    });
    it('does not let an auto-skipped duplicate with conflicting identity block the rest of a generic import', async () => {
        const data = libraryFixture({ papers: [paperFixture({ id: 'existing', metadata: { title: 'Existing', identifiers: { doi: '10.1000/existing' } } })] });
        const target = data.papers[0];
        const incoming = paperFixture({ id: 'incoming', metadata: { title: 'Different', identifiers: { doi: '10.1000/other' } } });
        const save = vi.fn(async () => ({}));
        const done = vi.fn();
        render(<BatchPaperUpload initialRow={{ key: 'duplicate', path: 'other.pdf', file: new File(['pdf'], 'other.pdf'), state: 'ready',
            paper: incoming, pdf: { ...incoming, identityVerified: true }, target, attachmentId: target.attachmentIds[0] }}
            data={data} disabled={false} fileDisabled={false} targetId={null} recognize={async () => []} save={save}
            onSubmitting={vi.fn()} onSuccess={done}/>);
        expect(screen.getByText('这份 PDF 已存在')).toBeVisible();
        expect(screen.queryByText('PDF 与当前论文身份不一致')).not.toBeInTheDocument();
        const submit = screen.getByRole('button', { name: '添加 PDF' });
        expect(submit).toBeEnabled();
        fireEvent.click(submit);
        await screen.findByText('成功 0 篇 · 失败 0 项 · 跳过 1 项');
        expect(done).not.toHaveBeenCalled();
        expect(save).not.toHaveBeenCalled();
    });
    it('confirms two different attachments of one paper using the revision returned by its first change', async () => {
        const data = libraryFixture();
        const target = data.papers[0];
        target.attachmentIds = ['first', 'second'];
        data.attachments = target.attachmentIds.map(id => ({ ...data.attachments[0], id }));
        const recognize = async ({ file, path }: FileSelection): Promise<FileRow[]> => {
            const id = file!.name.split('.')[0];
            return [{ key: id, file, path, state: 'ready', paper: target, pdf: target, target, hash: id, attachmentId: id }];
        };
        const save = vi.fn(async (row: FileRow) => ({
            updated: { ...row.target!, revision: row.target!.revision + 1,
                attachmentIds: row.target!.attachmentIds.filter(id => id !== row.attachmentId) },
        }));
        const done = vi.fn();
        vi.spyOn(message, 'success').mockImplementation(() => undefined as never);
        render(<BatchPaperUpload data={data} disabled={false} fileDisabled={false} targetId={null} recognize={recognize} save={save} onSubmitting={vi.fn()} onSuccess={done}/>);
        fireEvent.change(screen.getByLabelText('选择文献文件'), { target: { files: [new File(['a'], 'first.pdf'), new File(['b'], 'second.pdf')] } });
        await screen.findAllByText('库中已有 · 将跳过');
        const entries = document.querySelectorAll<HTMLButtonElement>('.paper-batch-entry');
        fireEvent.click(entries[0]);
        fireEvent.click(screen.getByRole('button', { name: '替换' }));
        fireEvent.click(entries[1]);
        fireEvent.click(screen.getByRole('button', { name: '替换' }));
        fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(done).toHaveBeenCalledOnce());
        expect(save.mock.calls.map(([row]) => [row.attachmentId, row.target?.revision])).toEqual([['first', 1], ['second', 2]]);
    });
    it('discards the obsolete paper when re-recognition fails', async () => {
        const { pick, recognize, save } = renderUploader();
        pick(['bad.pdf']);
        const submit = await screen.findByRole('button', { name: '加入论文库' });
        save.mockRejectedValueOnce(new Error('目标题录已更新，请重新识别后导入'));
        fireEvent.click(submit);
        const retry = await screen.findByRole('button', { name: '重试识别' });
        recognize.mockRejectedValueOnce(new Error('无法读取当前文件'));
        fireEvent.click(retry);
        await waitFor(() => expect(recognize).toHaveBeenCalledTimes(2));
        expect(screen.getByText('可导入 1 篇文献')).toBeVisible();
        expect(screen.getByRole('textbox', { name: '题名' })).toHaveValue('bad');
    });
    it('retains files from earlier directory pages when a later page cannot be read', async () => {
        const file = new File(['pdf'], 'a.pdf');
        let page = 0;
        const directory = { fullPath: '/papers', isFile: false, createReader: () => ({
            readEntries: (accept: (entries: unknown[]) => void, reject: (error: Error) => void) => {
                if (page++) reject(new Error('无法读取下一页'));
                else accept([{ fullPath: '/papers/a.pdf', isFile: true, file: (done: (value: File) => void) => done(file) }]);
            },
        }) };
        const transfer = { items: [{ kind: 'file', webkitGetAsEntry: () => directory, getAsFile: () => null }], files: [] };
        expect(await readDroppedFiles(transfer as unknown as DataTransfer)).toEqual([
            { file, path: 'papers/a.pdf' }, { path: 'papers', error: '无法读取下一页' },
        ]);
    });
    it.each([false, true])('retries an uploaded replacement after refresh removes the old attachment (recovered=%s)', async recovered => {
        const data = libraryFixture();
        const target = data.papers[0];
        const row: FileRow = {
            key: 'replacement', path: 'update.pdf', state: 'ready', paper: target, pdf: target, target,
            attachmentId: target.attachmentIds[0],
        };
        const save = vi.fn(async (current: FileRow, uploaded: (documentId: string) => void) => {
            if (!current.documentId) uploaded('new-document');
            throw new Error('确认响应丢失');
        });
        const props = { disabled: false, fileDisabled: false, targetId: null, recognize: async () => [row], save, onSubmitting: vi.fn(), onSuccess: vi.fn() };
        const initialRow = recovered ? { ...row, documentId: 'new-document' } : undefined;
        const { rerender } = render(<BatchPaperUpload {...props} initialRow={initialRow} data={data}/>);
        if (!recovered) fireEvent.change(screen.getByLabelText('选择文献文件'), { target: { files: [new File([], row.path)] } });
        fireEvent.click(await screen.findByRole('button', { name: '替换' }));
        fireEvent.click(screen.getByRole('button', { name: '添加 PDF' }));
        await screen.findByText('确认响应丢失');
        rerender(<BatchPaperUpload {...props} initialRow={initialRow} data={{ ...data, attachments: [{ ...data.attachments[0], id: 'replacement-attachment' }] }}/>);
        const retry = screen.getByRole('button', { name: '添加 PDF' });
        expect(retry).toBeEnabled();
        fireEvent.click(retry);
        await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
        expect(save.mock.calls[1][0]).toMatchObject({ decision: 'replace', attachmentId: target.attachmentIds[0], documentId: 'new-document' });
    });
    it('drains every directory page and recursively includes unsupported files for reporting', async () => {
        function leaf(fullPath: string) {
            return { fullPath, isFile: true, file: (accept: (file: File) => void) => accept(new File([''], fullPath.split('/').pop()!)) };
        }
        function directory(fullPath: string, pages: unknown[][]) {
            return { fullPath, isFile: false, createReader: () => ({ readEntries: (accept: (entries: unknown[]) => void) => accept(pages.shift() || []) }) };
        }
        const root = directory('/papers', [[leaf('/papers/a.pdf')], [directory('/papers/sub', [[leaf('/papers/sub/note.txt')]])]]);
        const transfer = { items: [{ kind: 'file', webkitGetAsEntry: () => root, getAsFile: () => null }], files: [] };
        expect((await readDroppedFiles(transfer as unknown as DataTransfer)).map(item => item.path)).toEqual(['papers/a.pdf', 'papers/sub/note.txt']);
    });
});

it('can submit a PDF while local metadata reading is still pending', async () => {
    const recognize = vi.fn(() => new Promise<FileRow[]>(() => undefined));
    const save = vi.fn(async (_row: FileRow) => ({}));
    render(<BatchPaperUpload data={library} disabled={false} fileDisabled={false} targetId={null}
        recognize={recognize} save={save} onSubmitting={vi.fn()} onSuccess={vi.fn()}/>);
    fireEvent.change(screen.getByLabelText('选择文献文件'), {
        target: { files: [new File(['PDF'], 'unread.pdf', { type: 'application/pdf' })] },
    });
    const submit = await screen.findByRole('button', { name: '加入论文库' });
    expect(submit).toBeEnabled();
    fireEvent.click(submit);
    await waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(save.mock.calls[0]?.[0]?.paper?.metadata.title).toBe('unread');
});

it('keeps the active library directory when submitting before PDF recognition', async () => {
    const recognize = () => new Promise<FileRow[]>(() => undefined);
    const save = vi.fn(async (_row: FileRow) => ({}));
    render(<BatchPaperUpload data={library} disabled={false} fileDisabled={false} targetId={null}
        folderId="destination" recognize={recognize} save={save} onSubmitting={vi.fn()} onSuccess={vi.fn()}/>);
    const file = new File(['PDF'], 'paper.pdf');
    Object.defineProperty(file, 'webkitRelativePath', { value: 'root/topic/paper.pdf' });
    fireEvent.change(screen.getByLabelText('选择文献文件夹'), { target: { files: [file] } });
    fireEvent.click(await screen.findByRole('button', { name: '加入论文库' }));
    await waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(save.mock.calls[0][0]).toMatchObject({ path: 'root/topic/paper.pdf', paper: { folderId: 'destination' } });
});

it('keeps intake failures visible after successfully importing the remaining files', async () => {
    const { pick, recognize, save, done } = renderUploader();
    const original = recognize.getMockImplementation()!;
    recognize.mockImplementation(item => item.path === 'invalid.bib'
        ? Promise.resolve([{ ...item, key: 'invalid', state: 'failed', reason: '题录格式无效' }])
        : original(item));
    pick(['one.pdf', 'invalid.bib', 'unsupported.txt']);
    await screen.findByText('题录格式无效');
    fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
    await screen.findByText('成功 1 篇 · 失败 1 项 · 跳过 1 项');
    expect(screen.getByText('题录格式无效')).toBeVisible();
    expect(screen.getByText('不支持此文件格式')).toBeVisible();
    expect(save).toHaveBeenCalledOnce();
    expect(done).not.toHaveBeenCalled();
});

it('keeps a typed title and an explicitly cleared author list when recognition finishes', async () => {
    let finish!: (rows: FileRow[]) => void;
    const recognize = () => new Promise<FileRow[]>(resolve => { finish = resolve; });
    const save = vi.fn(async (_row: FileRow) => ({}));
    render(<BatchPaperUpload data={library} disabled={false} fileDisabled={false} targetId={null}
        recognize={recognize} save={save} onSubmitting={vi.fn()} onSuccess={vi.fn()}/>);
    const file = new File(['PDF'], 'paper_王五_CNKI.pdf');
    fireEvent.change(screen.getByLabelText('选择文献文件'), { target: { files: [file] } });
    fireEvent.change(await screen.findByRole('textbox', { name: '题名' }), { target: { value: '人工校订' } });
    const authors = screen.getByRole('textbox', { name: '作者（分号分隔）' });
    fireEvent.change(authors, { target: { value: '用户录入' } });
    fireEvent.change(authors, { target: { value: '' } });
    const paper = paperFixture({ id: 'auto', metadata: { title: 'PDF 题名', authors: ['张三', '李四'] } });
    await act(async () => finish([{ key: 'auto', file, path: file.name, state: 'ready', paper, pdf: paper }]));
    fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
    await waitFor(() => expect(save).toHaveBeenCalledOnce());
    expect(save.mock.calls[0][0].paper?.metadata).toMatchObject({
        title: '人工校订', authors: [], titleSource: 'manual', authorsSource: 'manual',
    });
});

it('distinguishes three repeated PDFs in one batch and dismisses the receipt without another upload', async () => {
    const { pick, save, done } = renderUploader();
    const files = ['first.pdf', 'second.pdf', 'third.pdf'];
    pick(files);
    await screen.findByText('可导入 3 篇文献');
    pick(files);
    await waitFor(() => expect(screen.getAllByText('本批重复 · 将跳过')).toHaveLength(3));
    expect(screen.queryByText(/库中已有/)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '完成' })).not.toBeInTheDocument();
    expect(save).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
    await screen.findByText('成功 3 篇 · 失败 0 项 · 跳过 3 项');
    expect(screen.getAllByText('本批重复 · 已跳过')).toHaveLength(3);
    expect(screen.getAllByText('已导入')).toHaveLength(3);
    expect(screen.queryByText(/库中已有/)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '加入论文库' })).not.toBeInTheDocument();
    expect(screen.queryByLabelText('当前 PDF 详情')).not.toBeInTheDocument();
    expect(done).not.toHaveBeenCalled();
    const finish = screen.getByRole('button', { name: '完成' });
    expect(finish).toHaveAttribute('type', 'button');
    fireEvent.click(finish);
    expect(done).toHaveBeenCalledOnce();
    expect(save.mock.calls.map(([row]) => row.path)).toEqual(files);
});

it('keeps library and batch skips distinct across a failed PDF retry', async () => {
    const { pick, save, done } = renderUploader();
    pick(['old-a.pdf', 'first.pdf', 'first.pdf', 'bad.pdf']);
    await screen.findByText('本批重复 · 将跳过');
    expect(screen.getByText('库中已有 · 将跳过')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
    await screen.findByText('成功 1 篇 · 失败 1 项 · 跳过 2 项');
    expect(screen.queryByRole('button', { name: '完成' })).not.toBeInTheDocument();
    expect(screen.getByText('本批重复 · 已跳过')).toBeVisible();
    expect(screen.getByText('库中已有 · 已跳过')).toBeVisible();
    expect(done).not.toHaveBeenCalled();
    save.mockResolvedValueOnce({});
    fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
    await screen.findByText('成功 2 篇 · 失败 0 项 · 跳过 2 项');
    expect(screen.getByText('本批重复 · 已跳过')).toBeVisible();
    expect(screen.getByText('库中已有此题录 · 已跳过')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '完成' }));
    expect(done).toHaveBeenCalledOnce();
    expect(save.mock.calls.map(([row]) => row.path)).toEqual(['first.pdf', 'bad.pdf', 'bad.pdf']);
});

it('can finish after removing the last failure without resubmitting successful files', async () => {
    const { pick, save, done } = renderUploader();
    pick(['good.pdf', 'bad.pdf']);
    await screen.findByText('可导入 2 篇文献');
    fireEvent.click(screen.getByRole('button', { name: '加入论文库' }));
    await screen.findByText('成功 1 篇 · 失败 1 项 · 跳过 0 项');
    fireEvent.click(screen.getByRole('button', { name: '移除 bad' }));
    expect(screen.queryByRole('button', { name: '加入论文库' })).not.toBeInTheDocument();
    expect(done).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '完成' }));
    expect(done).toHaveBeenCalledOnce();
    expect(save.mock.calls.map(([row]) => row.path)).toEqual(['good.pdf', 'bad.pdf']);
});
