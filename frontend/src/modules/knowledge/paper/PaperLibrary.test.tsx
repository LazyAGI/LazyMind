import { AgentAppsAuth } from "@/components/auth";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { ConfigProvider, Modal, message } from 'antd';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import PaperLibrary from './PaperLibrary';
import { AUTH_USER_CHANGE_EVENT } from '@/components/auth';
import PaperTasks from '../components/PaperTasks';
import { MemoryRouter } from 'react-router-dom';
import { libraryFixture, paperFixture } from './__tests__/fixtures';
import { emptyLibrary, type PaperLibraryData } from './libraryModel';
import { takeReaderReturn } from './libraryViewCache';
import type { PaperRecord } from './model';
import * as paperModel from './model';
import { readSavedPaperLibrary, deleteLibraryTag, importLibraryPapers, loadPersistedPaperLibrary, previewLibraryPapers, patchLibraryPaper, confirmLibraryPdf, createLibraryFolder, moveLibraryPapers, deleteLibraryPapers, deleteLibraryFolder } from './store';
import { paperFromPdf } from './pdfMeta';
import { computeFileSha256 } from '../utils/fileHash';
import { setPaperImportance } from '../api/paperWorkflows';
import { requestPdfIR } from '../api/pdfIR';
import { previewPaperLink, previewPaperPDF, importPaperLink, type ImportPreviewItem, getAcademicImportBatch, listAcademicImportBatches, type ImportOperation } from '../api/academicReferences';
vi.mock('../api/pdfIR', async original => ({ ...await original<typeof import('../api/pdfIR')>(), requestPdfIR: vi.fn() }));
vi.mock('@/runtime/readiness', () => ({ waitForRuntimeCapability: vi.fn().mockResolvedValue(undefined) }));
vi.mock('../components/PaperTasks', () => ({ default: vi.fn(() => null) }));
vi.mock('./pdfMeta', () => ({ paperFromPdf: vi.fn() }));
vi.mock('../utils/fileHash', () => ({ computeFileSha256: vi.fn().mockResolvedValue('hash') }));
vi.mock('../api/paperWorkflows', async (original) => ({ ...await original<typeof import('../api/paperWorkflows')>(), setPaperImportance: vi.fn() }));
vi.mock('../api/academicReferences', async (original) => ({ ...await original<typeof import('../api/academicReferences')>(), previewPaperLink: vi.fn(), previewPaperPDF: vi.fn(), importPaperLink: vi.fn(), getAcademicImportBatch: vi.fn(), listAcademicImportBatches: vi.fn() }));
vi.mock('./store', async (original) => ({ ...await original<typeof import('./store')>(), loadPersistedPaperLibrary: vi.fn(), readSavedPaperLibrary: vi.fn(), previewLibraryPapers: vi.fn(), patchLibraryPaper: vi.fn(), deleteLibraryTag: vi.fn(), confirmLibraryPdf: vi.fn(), createLibraryFolder: vi.fn(), moveLibraryPapers: vi.fn(), deleteLibraryPapers: vi.fn(), deleteLibraryFolder: vi.fn(), importLibraryPapers: vi.fn() }));
const datasetId = 'library';
vi.mock('./PaperAttachmentPreview', () => ({ default: ({ attachment }: { attachment: { name: string } }) => <div aria-label="附件预览">{attachment.name}</div> }));
const libraries = new Map<string, PaperLibraryData>();
function clone<T>(value: T): T { return JSON.parse(JSON.stringify(value)); }
const readLibrary = (id: string) => clone(libraries.get(id) || emptyLibrary());
const writeLibrary = (id: string, data: PaperLibraryData) => libraries.set(id, clone(data));
const makePaper = (id: string, title: string, folderId: string | null, important = false) => paperFixture({ id, folderId, important, metadata: { title } });
function seedLibrary() { const data = libraryFixture({ folders: [{ id: 'first', name: '第一个文件夹', revision: 1 }, { id: 'second', name: '第二个文件夹', revision: 1 }], papers: [makePaper('a', 'Folder paper', 'first', true), makePaper('b', 'Other favorite', 'second', true), makePaper('c', 'Unfiled paper', null)] }); data.attachments[0].contentRef = 'stored-pdf-a'; data.notes.push({ id: 'note-a', paperId: 'a', title: 'Reading notes', content: 'Keep these notes', kind: 'note', createdAt: '', updatedAt: '' }); data.papers[0].noteIds = ['note-a']; writeLibrary(datasetId, data); return data; }
const snapshot = (data: PaperLibraryData, canWrite = true) => ({ data: { ...data, attachments: data.attachments.map(attachment => attachment.contentRef ? { ...attachment, academicState: attachment.academicState || { document_id: attachment.contentRef, kind: 'paper' as const, status: 'succeeded', paper_id: data.papers.find(paper => paper.id === attachment.paperId)!.academicWorkId!, manual: true } } : attachment) }, canWrite, paperCount: data.papers.length, pdfAttachmentCount: data.attachments.filter(a => a.contentRef).length, active: false });
function mockReload(input: {
    data: PaperLibraryData;
    canWrite: boolean;
}) { vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(snapshot(input.data, input.canWrite)); }
function changes(dataset: string, data: PaperLibraryData, ids: string[]) { writeLibrary(dataset, data); return { data: { ...emptyLibrary(), collectionTags: data.collectionTags, papers: data.papers.filter(p => ids.includes(p.id)), attachments: data.attachments.filter(a => ids.includes(a.paperId)), notes: data.notes.filter(n => ids.includes(n.paperId)) } }; }
function browse() { return within(screen.getByRole('navigation', { name: '文献浏览' })); }
function libraryTools() { return within(screen.getByRole('toolbar', { name: '文献工具' })); }
function focusAfterIdle() { vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 16_000); fireEvent.focus(window); }
async function renderLibrary(props: Partial<React.ComponentProps<typeof PaperLibrary>> = {}) { let result!: ReturnType<typeof render>; await act(async () => { result = render(<ConfigProvider theme={{ token: { motion: false } }}><PaperLibrary datasetId={datasetId} {...props}/></ConfigProvider>); }); return result; }
async function openImportDialog(method: string, title: string) { fireEvent.click(browse().getByRole('button', { name: /导入/ })); fireEvent.click(await screen.findByRole('menuitem', { name: new RegExp(method) })); return screen.findByRole('dialog', { name: title }); }
function openUploadDetail(dialog: HTMLElement) { expect(dialog.querySelector('.paper-batch-detail')).not.toBeNull(); }
beforeEach(() => {
    vi.resetAllMocks();
    takeReaderReturn('', datasetId);
    vi.mocked(PaperTasks).mockImplementation(() => <></>);
    localStorage.clear();
    libraries.clear();
    seedLibrary();
    vi.mocked(previewLibraryPapers).mockImplementation(async (_id, papers) => papers);
    ConfigProvider.config({ holderRender: (children: React.ReactNode) => <ConfigProvider theme={{ token: { motion: false } }}>{children}</ConfigProvider> });
    vi.mocked(listAcademicImportBatches).mockResolvedValue({ items: [], next_cursor: '', notification: { active: 0, needs_action: 0 } });
    vi.mocked(loadPersistedPaperLibrary).mockImplementation(async (id) => snapshot(readLibrary(id)));
    vi.mocked(readSavedPaperLibrary).mockImplementation(async (id) => snapshot(readLibrary(id)));
    vi.mocked(setPaperImportance).mockResolvedValue(undefined);
    vi.mocked(patchLibraryPaper).mockImplementation(async (id, paper, patch) => { const data = readLibrary(id); const index = data.papers.findIndex(p => p.id === paper.id); if (patch.tags) data.collectionTags = [...new Set([...(data.collectionTags || []), ...data.papers[index].tags, ...patch.tags])]; data.papers[index] = { ...data.papers[index], ...patch, revision: paper.revision + 1 }; return changes(id, data, [paper.id]); });
    vi.mocked(createLibraryFolder).mockImplementation(async (id, key, name, parentId) => { const data = readLibrary(id); const folder = { id: key, name, parentId, revision: 1 }; data.folders.push(folder); writeLibrary(id, data); return { data: { ...emptyLibrary(), folders: [folder] } }; });
    vi.mocked(confirmLibraryPdf).mockImplementation(async (id, paper, doc) => {
        const data = readLibrary(id);
        if (!data.papers.some(p => p.id === paper.id))
            data.papers.push({ ...paper, revision: 1 });
        const target = data.papers.find(p => p.id === paper.id)!;
        const attachment = { id: 'uploaded-' + doc, paperId: target.id, name: paper.metadata.title + '.pdf', kind: 'pdf' as const, contentRef: doc, source: paper.source, addedAt: '', isPrimary: !target.attachmentIds.length };
        target.attachmentIds.push(attachment.id);
        target.revision++;
        data.attachments.push(attachment);
        return changes(id, data, [target.id]);
    });
});
afterEach(async () => { cleanup(); await act(async () => { Modal.destroyAll(); message.destroy(); }); vi.restoreAllMocks(); vi.unstubAllGlobals(); });
function captureDownload() {
    const browserUrl = URL;
    const createObjectURL = vi.fn<(object: Blob | MediaSource) => string>(() => "blob:paper-export");
    vi.stubGlobal("URL", class extends browserUrl {
        static createObjectURL = createObjectURL;
        static revokeObjectURL = vi.fn();
    });
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => { });
    return async () => {
        await waitFor(() => expect(createObjectURL).toHaveBeenCalledOnce());
        let content = "";
        await act(async () => {
            content = await new Promise<string>((resolve, reject) => {
                const reader = new FileReader();
                reader.onload = () => resolve(String(reader.result));
                reader.onerror = () => reject(reader.error);
                reader.readAsText(createObjectURL.mock.calls[0][0] as Blob);
            });
        });
        return content;
    };
}
it('adds tags from the whole collection and removes only the current paper association', async () => {
    const data = readLibrary(datasetId);
    data.papers[0].tags = ['paper', 'arxiv:2302.04761', '方法'];
    data.papers[1].tags = ['方法', '推理'];
    writeLibrary(datasetId, data);
    await renderLibrary();
    const row = within(screen.getByRole('row', { name: /Folder paper/ }));
    const openPicker = async () => {
        fireEvent.click(row.getByRole('button', { name: '添加标签' }));
        return within(await screen.findByRole('dialog', { name: '添加标签' }));
    };
    const picker = await openPicker();
    const applied = within(picker.getByRole('group', { name: '已添加' })).getByRole('checkbox', { name: '方法' });
    expect(applied).toBeChecked();
    expect(applied).toBeDisabled();
    expect(picker.queryByRole('checkbox', { name: 'paper' })).not.toBeInTheDocument();
    fireEvent.click(within(picker.getByRole('group', { name: '可添加' })).getByRole('checkbox', { name: '推理' }));
    fireEvent.change(picker.getByRole('textbox', { name: '搜索或新建标签' }), { target: { value: '工具调用' } });
    fireEvent.click(picker.getByRole('button', { name: '＋ 新建「工具调用」' }));
    fireEvent.click(picker.getByRole('button', { name: '添加' }));
    expect(await row.findByRole('button', { name: '移除标签 工具调用' })).toBeInTheDocument();
    expect(readLibrary(datasetId).papers[0].tags).toEqual(['paper', 'arxiv:2302.04761', '方法', '推理', '工具调用']);

    fireEvent.click(row.getByRole('button', { name: '移除标签 方法' }));
    await waitFor(() => expect(row.queryByRole('button', { name: '移除标签 方法' })).not.toBeInTheDocument());
    fireEvent.click(row.getByRole('button', { name: '移除标签 工具调用' }));
    await waitFor(() => expect(row.queryByRole('button', { name: '移除标签 工具调用' })).not.toBeInTheDocument());
    const reopened = await openPicker();
    expect(within(reopened.getByRole('group', { name: '可添加' })).getByRole('checkbox', { name: '方法' })).toBeEnabled();
    expect(reopened.getByRole('checkbox', { name: '工具调用' })).toBeEnabled();
    vi.mocked(deleteLibraryTag).mockImplementationOnce(async (id, tag) => {
        const saved = readLibrary(id);
        saved.collectionTags = saved.collectionTags?.filter(item => item !== tag);
        return changes(id, saved, []);
    });
    fireEvent.click(reopened.getByRole('button', { name: '删除论文集标签 工具调用' }));
    await waitFor(() => expect(reopened.queryByRole('checkbox', { name: '工具调用' })).not.toBeInTheDocument());
    expect(deleteLibraryTag).toHaveBeenCalledWith(datasetId, '工具调用');
});

it('combines any or all selected tags with the other paper filters', async () => {
    const data = readLibrary(datasetId);
    data.papers[0].tags = ['方法', '推理'];
    data.papers[1].tags = ['方法'];
    data.papers[2].tags = ['推理'];
    writeLibrary(datasetId, data);
    await renderLibrary();
    fireEvent.click(libraryTools().getByRole('button', { name: '筛选' }));
    const filter = within(await screen.findByRole('dialog', { name: '筛选文献' }));
    const tags = within(filter.getByRole('group', { name: '标签' }));
    fireEvent.click(tags.getByRole('button', { name: '方法' }));
    fireEvent.click(tags.getByRole('button', { name: '推理' }));
    expect(tags.getByRole('button', { name: '任一（OR）' })).toHaveAttribute('aria-pressed', 'true');
    expect(within(screen.getByRole('table', { name: '论文列表' })).getAllByRole('checkbox')).toHaveLength(4);
    fireEvent.click(tags.getByRole('button', { name: '全部（AND）' }));
    expect(within(screen.getByRole('table', { name: '论文列表' })).getAllByRole('checkbox')).toHaveLength(2);
    expect(screen.getByRole('row', { name: /Folder paper/ })).toBeInTheDocument();
    fireEvent.click(within(filter.getByRole('group', { name: '全文附件' })).getByRole('button', { name: '待补 PDF' }));
    expect(within(screen.getByRole('table', { name: '论文列表' })).getAllByRole('checkbox')).toHaveLength(1);
    fireEvent.click(screen.getByRole('button', { name: '移除标签筛选 方法' }));
    expect(within(screen.getByRole('table', { name: '论文列表' })).getAllByRole('checkbox')).toHaveLength(2);
    expect(screen.getByRole('row', { name: /Unfiled paper/ })).toBeInTheDocument();
});

it('shows paper import methods and sources only in detail', async () => {
    const data = readLibrary(datasetId);
    Object.assign(data.papers[0], { importMethod: 'bibliography', source: 'local' });
    Object.assign(data.attachments[0], { importMethod: 'upload', sourceProvider: 'upload' });
    Object.assign(data.papers[1], { importMethod: 'conversation', source: 'arxiv' });
    writeLibrary(datasetId, data);
    await renderLibrary();
    const rows = within(screen.getByRole('table', { name: '论文列表' }));
    expect(rows.queryByText(/题录导入|对话来源导入|未记录/)).not.toBeInTheDocument();
    expect(rows.queryByText('本地')).not.toBeInTheDocument();
    fireEvent.click(rows.getByRole('button', { name: 'Folder paper' }));
    const detail = within(await screen.findByRole('dialog', { name: '文献详情' }));
    expect(detail.getByLabelText('论文导入信息')).toHaveTextContent('题录导入');
    expect(detail.getByLabelText('论文导入信息')).toHaveTextContent('本地');
    fireEvent.click(detail.getByRole('button', { name: '关闭' }));
    fireEvent.click(rows.getByRole('button', { name: 'Other favorite' }));
    const imported = within(await screen.findByRole('dialog', { name: '文献详情' })).getByLabelText('论文导入信息');
    expect(imported).toHaveTextContent('对话来源导入');
    expect(imported).toHaveTextContent('arXiv');
});
function folderTitle(name: RegExp): HTMLElement {
    return browse().getByText(name, { selector: '.paper-directory-node-name' }).closest('.paper-directory-folder-title') as HTMLElement;
}
async function closePopover(name: string) {
    fireEvent.mouseDown(document.body);
    fireEvent.click(document.body);
    await waitFor(() => expect(screen.queryByRole("dialog", { name })).not.toBeInTheDocument());
}
describe('paper library behavior', () => {
    it('lets readers change personal status from list and archive while shared edits stay disabled', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockImplementation(async id => snapshot(readLibrary(id), false));
        await renderLibrary();
        fireEvent.mouseDown(screen.getByRole('combobox', { name: 'Folder paper 的阅读状态' }));
        fireEvent.click(await screen.findByText('阅读中', { selector: '.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option-content' }));
        await waitFor(() => expect(readLibrary(datasetId).papers[0].status).toBe('reading'));
        fireEvent.click(screen.getByRole('button', { name: 'Folder paper' }));
        const detail = within(await screen.findByRole('dialog', { name: '文献详情' }));
        expect(detail.getByRole('button', { name: /编辑题录/ })).toBeDisabled();
        fireEvent.mouseDown(detail.getByRole('combobox', { name: '论文阅读状态' }));
        fireEvent.click(await screen.findByText('已读', { selector: '.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option-content' }));
        await waitFor(() => expect(readLibrary(datasetId).papers[0].status).toBe('read'));
        fireEvent.click(detail.getByRole('button', { name: '关闭' }));
        expect(screen.getByRole('combobox', { name: 'Folder paper 的阅读状态' })).toBeEnabled();
    });
    it('marks an unread paper as reading when its detail opens and keeps a read paper unchanged', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockImplementation(async id => snapshot(readLibrary(id), false));
        await renderLibrary();
        fireEvent.click(screen.getByRole('button', { name: 'Folder paper' }));
        await waitFor(() => expect(readLibrary(datasetId).papers[0].status).toBe('reading'));
        expect(patchLibraryPaper).toHaveBeenCalledWith(datasetId, expect.objectContaining({ id: 'a' }), { status: 'reading', status_if_unread: true });
        const detail = within(await screen.findByRole('dialog', { name: '文献详情' }));
        fireEvent.mouseDown(detail.getByRole('combobox', { name: '论文阅读状态' }));
        fireEvent.click(await screen.findByText('已读', { selector: '.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option-content' }));
        await waitFor(() => expect(readLibrary(datasetId).papers[0].status).toBe('read'));
        fireEvent.click(detail.getByRole('button', { name: '关闭' }));
        vi.mocked(patchLibraryPaper).mockClear();
        fireEvent.click(screen.getByRole('button', { name: 'Folder paper' }));
        expect(patchLibraryPaper).not.toHaveBeenCalled();
        expect(readLibrary(datasetId).papers[0].status).toBe('read');
    });
    it('applies batch successes immediately and retries only the failed papers', async () => {
        const original = vi.mocked(patchLibraryPaper).getMockImplementation()!;
        let attempts = 0;
        vi.mocked(patchLibraryPaper).mockImplementation(async (...args) => {
            if (args[1].id === 'b' && attempts++ === 0) throw new Error('暂时无法保存');
            return original(...args);
        });
        vi.mocked(loadPersistedPaperLibrary).mockImplementation(async id => snapshot(readLibrary(id), false));
        await renderLibrary();
        fireEvent.click(screen.getByRole('checkbox', { name: '选择本页全部论文' }));
        fireEvent.click(within(screen.getByRole('region', { name: '已选论文' })).getByRole('button', { name: /阅读状态/ }));
        fireEvent.click(await screen.findByRole('menuitem', { name: '标为已读' }));
        const retry = await screen.findByRole('button', { name: '仅重试失败项' });
        expect(screen.getByText(/《Other favorite》：暂时无法保存/)).toBeInTheDocument();
        expect(readLibrary(datasetId).papers.map(p => p.status)).toEqual(['read', 'unread', 'read']);
        expect(screen.getByRole('checkbox', { name: '选择 Other favorite' })).toBeChecked();
        expect(screen.getByRole('checkbox', { name: '选择 Folder paper' })).not.toBeChecked();
        fireEvent.click(retry);
        await waitFor(() => expect(readLibrary(datasetId).papers.every(p => p.status === 'read')).toBe(true));
        expect(vi.mocked(patchLibraryPaper).mock.calls.map(call => call[1].id)).toEqual(['a', 'b', 'c', 'b']);
        expect(screen.queryByRole('button', { name: '仅重试失败项' })).not.toBeInTheDocument();
    });
    it('always shows reading state and importance despite obsolete display preferences', async () => {
        localStorage.setItem('lazymind:user', JSON.stringify({ userId: 'alice', username: 'alice', token: 'test' }));
        localStorage.setItem('paper-library-display:alice', JSON.stringify({ status: false, importance: false }));
        await renderLibrary();
        expect(libraryTools().queryByRole('button', { name: '列表显示设置' })).not.toBeInTheDocument();
        expect(screen.getByRole('combobox', { name: 'Folder paper 的阅读状态' })).toBeEnabled();
        expect(document.querySelector('.paper-library-view-heading h2')?.textContent).toBe('全部论文');
        expect(patchLibraryPaper).not.toHaveBeenCalled();
    });
    it('does not apply an old users pending status response after switching users', async () => {
        let finish!: (value: Awaited<ReturnType<typeof patchLibraryPaper>>) => void;
        localStorage.setItem('lazymind:user', JSON.stringify({ userId: 'alice', username: 'alice', token: 'test' }));
        vi.mocked(patchLibraryPaper).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
        await renderLibrary();
        fireEvent.mouseDown(screen.getByRole('combobox', { name: 'Folder paper 的阅读状态' }));
        fireEvent.click(await screen.findByText('已读', { selector: '.ant-select-item-option-content' }));
        await act(async () => {
            localStorage.setItem('lazymind:user', JSON.stringify({ userId: 'bob', username: 'bob', token: 'test' }));
            window.dispatchEvent(new Event(AUTH_USER_CHANGE_EVENT));
        });
        const old = readLibrary(datasetId); old.papers[0].status = 'read';
        await act(async () => finish({ data: old }));
        expect(screen.getByRole('combobox', { name: 'Folder paper 的阅读状态' }).closest('.ant-select')).toHaveTextContent('未读');
    });

    it('cleans recovered upload authors and associates the original PDF without uploading again', async () => {
        const upload = vi.fn();
        const paper = makePaper('pending-paper', 'Recovered PDF', null);
        paper.metadata.authors = ['DeepSeek-AI', ' : ', '：', 'Ke Xu', 'Ke Xu'];
        const operation: ImportOperation = { id: 'pending-upload', entry_type: 'pdf_upload', target_dataset_id: datasetId, source: { file_name: 'paper.pdf' }, status: 'awaiting_association', created_at: '2026-10-29T06:00:00Z', summary: { total: 1, ready: 0, metadata_only: 0, skipped: 0, active: 0, failed: 0, canceled: 0, deleted: 0, removed: 0, resolved_later: 0, retryable: 0, needs_action: 1 } };
        vi.mocked(listAcademicImportBatches).mockResolvedValue({ items: [operation], next_cursor: '', notification: { active: 0, needs_action: 1 } });
        vi.mocked(getAcademicImportBatch).mockResolvedValue({ operation, next_cursor: '', items: [{ item_id: 'pending-item', batch_id: operation.id, work_id: '', title: paper.metadata.title, target_dataset_id: datasetId, library_paper_id: paper.id, document_id: 'original-pdf', upload_request_key: 'upload-key', pending_paper: paper, status: 'succeeded', stage: 'awaiting_association', result_kind: 'imported', current_state: 'awaiting_association', document_deleted: false, resolved_later: false, can_retry: false, created_at: '', updated_at: '' }] });
        await renderLibrary({ onUploadPdf: upload });
        fireEvent.click(screen.getByRole('button', { name: /^通知：/ }));
        fireEvent.click(screen.getByRole('button', { name: /^展开导入记录/ }));
        fireEvent.click(await screen.findByRole('button', { name: '继续关联' }));
        const dialog = await screen.findByRole('dialog', { name: '上传文献' });
        openUploadDetail(dialog);
        expect(within(dialog).getByRole('textbox', { name: '作者（分号分隔）' })).toHaveValue('DeepSeek-AI; Ke Xu; Ke Xu');
        fireEvent.click(within(dialog).getByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(screen.queryByRole('dialog', { name: '上传文献' })).not.toBeInTheDocument());
        expect(confirmLibraryPdf).toHaveBeenCalledWith(datasetId, expect.objectContaining({ metadata: expect.objectContaining({ authors: ['DeepSeek-AI', 'Ke Xu', 'Ke Xu'] }) }), 'original-pdf', 'upload-key', undefined);
        expect(upload).not.toHaveBeenCalled();
    });
    it('lists folders without paper leaves and opens list papers as drawers', async () => {
        await renderLibrary();
        const tree = browse().getByRole('tree', { name: '论文目录' });
        expect(within(tree).queryByText('Folder paper')).not.toBeInTheDocument();
        expect(within(tree).queryByText('论文库')).not.toBeInTheDocument();
        fireEvent.click(screen.getByRole('button', { name: 'Folder paper' }));
        expect(await screen.findByRole('dialog', { name: '文献详情' })).toBeInTheDocument();
    });
    it('does not open a folder menu when clicking the drag handle', async () => {
        await renderLibrary();
        const handle = screen.getAllByRole('button', { name: /^拖动 / })[0];
        fireEvent.click(handle);
        expect(screen.queryByRole('menu')).not.toBeInTheDocument();
        expect(screen.queryByRole('dialog', { name: '文献详情' })).not.toBeInTheDocument();
    });
    it.each(['queued', 'running'] as const)('explains and blocks single and batch deletion while a PDF is %s', async status => {
        const data = seedLibrary();
        data.attachments[0].pdf_structure = { status, available: false };
        writeLibrary(datasetId, data);
        await renderLibrary();
        fireEvent.mouseEnter(screen.getByRole('button', { name: 'Folder paper 的更多操作' }));
        const menu = await screen.findByRole('menuitem', { name: /彻底删除/ });
        expect(menu).toHaveAttribute('aria-disabled', 'true');
        expect(menu).toHaveTextContent(/PDF/);
        fireEvent.click(screen.getByRole('checkbox', { name: '选择 Folder paper' }));
        expect(screen.getByRole('button', { name: '彻底删除' })).toBeDisabled();
        expect(deleteLibraryPapers).not.toHaveBeenCalled();
    });

    it('keeps every selected paper when batch deletion is cancelled', async () => {
        await renderLibrary();
        fireEvent.click(screen.getByRole('checkbox', { name: '选择 Folder paper' }));
        fireEvent.click(screen.getByRole('checkbox', { name: '选择 Other favorite' }));
        const selection = screen.getByRole('region', { name: '已选论文' });
        fireEvent.click(within(selection).getByRole('button', { name: '彻底删除' }));
        const confirm = await screen.findByRole('dialog', { name: '彻底删除 2 篇论文？' });
        expect(deleteLibraryPapers).not.toHaveBeenCalled();
        fireEvent.click(within(confirm).getByRole('button', { name: /取\s*消|Cancel/ }));
        await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
        expect(deleteLibraryPapers).not.toHaveBeenCalled();
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
    });

    it('dismisses a stale delete confirmation and reloads without replaying the deletion', async () => {
        vi.mocked(deleteLibraryPapers).mockRejectedValueOnce(Object.assign(new Error('论文已更新'), {response: {status: 409}}));
        await renderLibrary();
        fireEvent.click(screen.getByRole('checkbox', { name: '选择 Folder paper' }));
        fireEvent.click(within(screen.getByRole('region', {name:'已选论文'})).getByRole('button', {name:'彻底删除'}));
        const confirm = await screen.findByRole('dialog', {name: '彻底删除 1 篇论文？'});
        const before = vi.mocked(loadPersistedPaperLibrary).mock.calls.length;
        fireEvent.click(within(confirm).getByRole('button', {name:/彻底删除/}));
        await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
        await waitFor(() => expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(before + 1));
        expect(deleteLibraryPapers).toHaveBeenCalledTimes(1);
        expect(screen.getByRole('checkbox', {name:'选择 Folder paper'})).not.toBeChecked();
    });

    it('refreshes import notifications immediately after permanently deleting a paper', async () => {
        let removed = false;
        const operation = (): ImportOperation => ({ id: 'upload', entry_type: 'pdf_upload', target_dataset_id: datasetId, source: { file_name: 'paper.pdf' }, status: removed ? 'removed' : 'succeeded', created_at: '2026-10-27T01:00:00Z', summary: { total: 1, ready: removed ? 0 : 1, metadata_only: 0, skipped: 0, active: 0, failed: 0, canceled: 0, deleted: 0, removed: removed ? 1 : 0, resolved_later: 0, retryable: 0, needs_action: 0 } });
        vi.mocked(listAcademicImportBatches).mockImplementation(async () => ({ items: [operation()], next_cursor: '', notification: { active: 0, needs_action: 0 } }));
        vi.mocked(getAcademicImportBatch).mockImplementation(async () => ({ operation: operation(), next_cursor: '', items: [{ item_id: 'upload-item', batch_id: 'upload', work_id: 'work-a', title: 'Imported paper', target_dataset_id: datasetId, library_paper_id: removed ? undefined : 'a', status: 'succeeded', stage: 'done', result_kind: 'imported', current_state: removed ? 'removed' : 'ready', document_deleted: false, resolved_later: false, can_retry: false, current_document: { document_id: 'stored-pdf-a', processing_status: 'ready' }, created_at: '', updated_at: '' }] }));
        vi.mocked(deleteLibraryPapers).mockImplementation(async (id, papers) => {
            const ids = papers.map(paper => paper.id), data = readLibrary(id);
            data.papers = data.papers.filter(paper => !ids.includes(paper.id));
            data.attachments = data.attachments.filter(attachment => !ids.includes(attachment.paperId));
            data.notes = data.notes.filter(note => !ids.includes(note.paperId));
            writeLibrary(id, data);
            removed = true;
            return { data: emptyLibrary(), removedPaperIds: ids };
        });
        await renderLibrary();
        fireEvent.click(screen.getByRole('button', { name: /^通知：/ }));
        fireEvent.click(screen.getByRole('button', { name: /^展开导入记录/ }));
        expect(await screen.findByText('已入库')).toBeInTheDocument();
        fireEvent.click(screen.getByRole('button', { name: '关闭通知' }));
        fireEvent.mouseEnter(screen.getByRole('button', { name: 'Folder paper 的更多操作' }));
        fireEvent.click(await screen.findByRole('menuitem', { name: '彻底删除' }));
        const firstConfirmation = await screen.findByRole('dialog', { name: '彻底删除 1 篇论文？' });
        const beforeCancel = readLibrary(datasetId);
        const deleteCalls = vi.mocked(deleteLibraryPapers).mock.calls.length;
        fireEvent.click(within(firstConfirmation).getByRole('button', { name: /取\s*消|Cancel/ }));
        await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
        expect(deleteLibraryPapers).toHaveBeenCalledTimes(deleteCalls);
        expect(readLibrary(datasetId)).toEqual(beforeCancel);
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
        fireEvent.mouseEnter(screen.getByRole('button', { name: 'Folder paper 的更多操作' }));
        fireEvent.click(await screen.findByRole('menuitem', { name: '彻底删除' }));
        const confirmation = await screen.findByRole('dialog', { name: '彻底删除 1 篇论文？' });
        fireEvent.click(within(confirmation).getByRole('button', { name: /彻底删除/ }));
        await waitFor(() => expect(screen.queryByRole('heading', { name: 'Folder paper' })).not.toBeInTheDocument());
        fireEvent.click(screen.getByRole('button', { name: /^通知：/ }));
        await waitFor(() => expect(screen.getAllByText('已移出论文库')).toHaveLength(2));
        expect(screen.queryByText('已入库')).not.toBeInTheDocument();
        expect(screen.getByRole('link', { name: 'Imported paper' })).toHaveAttribute('href', `/lib/knowledge/knowledge/${datasetId}/stored-pdf-a`);
    });
    it('moves a paper to the library root without deleting its PDF or notes', async () => {
        vi.mocked(moveLibraryPapers).mockImplementation(async (id, papers, folderId) => {
            const data = readLibrary(id);
            for (const paper of data.papers.filter(item => papers.some(candidate => candidate.id === item.id))) {
                paper.folderId = folderId;
                paper.collectionIds = folderId ? [folderId] : [];
                paper.revision += 1;
            }
            return changes(id, data, papers.map(paper => paper.id));
        });
        await renderLibrary();
        fireEvent.click(screen.getByRole('checkbox', { name: '选择 Folder paper' }));
        fireEvent.click(within(screen.getByRole('region', { name: '已选论文' })).getByRole('button', { name: /整理文件夹/ }));
        fireEvent.mouseEnter(await screen.findByText('从文件夹中移出'));
        fireEvent.click(await screen.findByText('第一个文件夹（1 篇）'));
        expect(moveLibraryPapers).toHaveBeenCalledWith(datasetId, [expect.objectContaining({ id: 'a' })], null, 'first');
        await waitFor(() => expect(readLibrary(datasetId).papers.find(paper => paper.id === 'a')?.folderId).toBeNull());
        expect(readLibrary(datasetId).attachments.some(attachment => attachment.paperId === 'a')).toBe(true);
        expect(readLibrary(datasetId).notes.some(note => note.paperId === 'a')).toBe(true);
        expect(deleteLibraryPapers).not.toHaveBeenCalled();
    });
    it('keeps real task controls available after saving a new DOI identity without another read', async () => {
        const { default: ActualTasks } = await vi.importActual<typeof import('../components/PaperTasks')>('../components/PaperTasks');
        vi.mocked(PaperTasks).mockImplementation(props => <MemoryRouter><ActualTasks {...props}/></MemoryRouter>);
        vi.mocked(patchLibraryPaper).mockImplementationOnce(async (id, paper, patch) => {
            const data = snapshot(readLibrary(id)).data;
            const index = data.papers.findIndex(item => item.id === paper.id);
            data.papers[index] = { ...data.papers[index], ...patch, academicWorkId: 'doi-work', revision: paper.revision + 1 };
            for (const attachment of data.attachments.filter(item => item.paperId === paper.id && item.academicState))
                attachment.academicState = { ...attachment.academicState!, paper_id: 'doi-work', manual: true, revision: 2 };
            return changes(id, data, [paper.id]);
        });
        await renderLibrary();
        fireEvent.click(screen.getByRole('checkbox', { name: '选择 Folder paper' }));
        expect(screen.getByRole('button', { name: '阅读心得' })).toBeEnabled();
        fireEvent.mouseEnter(screen.getByRole('button', { name: 'Folder paper 的更多操作' }));
        fireEvent.click(await screen.findByRole('menuitem', { name: '查看详情' }));
        const drawer = await screen.findByRole('dialog', { name: '文献详情' });
        fireEvent.click(within(drawer).getByRole('button', { name: '编辑文献信息' }));
        fireEvent.change(within(drawer).getByLabelText('DOI'), { target: { value: '10.1234/corrected' } });
        fireEvent.click(within(drawer).getByRole('button', { name: '保存' }));
        await waitFor(() => expect(within(drawer).queryByRole('button', { name: '保存' })).not.toBeInTheDocument());
        fireEvent.click(within(drawer).getByRole('button', { name: '关闭' }));
        expect(screen.getByRole('button', { name: '阅读心得' })).toBeEnabled();
        expect(vi.mocked(PaperTasks).mock.lastCall?.[0].selected).toEqual(['stored-pdf-a']);
        expect(loadPersistedPaperLibrary).toHaveBeenCalledOnce();
    }, 15_000);
    it('reads a complete library once per initial load, active poll and focus refresh', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
        try {
            const data = readLibrary(datasetId);
            const first = data.attachments[0];
            data.attachments = Array.from({ length: 201 }, (_, index) => ({ ...first, id: 'attachment-' + index, contentRef: 'pdf-' + index }));
            data.papers[0].attachmentIds = data.attachments.map(item => item.id);
            writeLibrary(datasetId, data);
            vi.mocked(loadPersistedPaperLibrary).mockImplementation(async id => ({ ...snapshot(readLibrary(id)), active: true }));
            await renderLibrary();
            expect(loadPersistedPaperLibrary).toHaveBeenCalledOnce();
            expect(listAcademicImportBatches).toHaveBeenCalledTimes(2);
            expect(listAcademicImportBatches).toHaveBeenCalledWith(datasetId, undefined, 'current');
            await act(async () => { await vi.advanceTimersByTimeAsync(12000); });
            expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(2);
            expect(listAcademicImportBatches).toHaveBeenCalledTimes(4);
            await act(async () => focusAfterIdle());
            expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(3);
        } finally {
            vi.useRealTimers();
        }
    });
    it('shows the library when the independent import notification request fails', async () => {
        vi.mocked(listAcademicImportBatches).mockRejectedValueOnce(new Error('通知暂时不可用'));
        await renderLibrary();
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
        expect(screen.queryByRole('alert')).not.toBeInTheDocument();
        fireEvent.click(screen.getByRole('button', { name: /^通知：/ }));
        expect(await screen.findByText('通知暂时不可用')).toBeInTheDocument();
        fireEvent.click(screen.getByRole('tab', { name: '导入记录' }));
        expect(screen.queryByText('暂无论文导入记录')).not.toBeInTheDocument();
        expect(loadPersistedPaperLibrary).toHaveBeenCalledOnce();
    });
    it('keeps load and sync failures in the bell and clears only the recovered request', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockRejectedValueOnce(new Error('library unavailable'));
        vi.mocked(listAcademicImportBatches).mockRejectedValue(new Error('sync unavailable'));
        await renderLibrary();
        expect(screen.queryByRole('alert')).not.toBeInTheDocument();
        expect(screen.getByText(/论文库尚未加载成功/)).toBeInTheDocument();
        const bell = screen.getByRole('button', { name: /通知：.*2 条待处理/ });
        fireEvent.click(bell);
        expect(await screen.findByText('论文库加载失败')).toBeInTheDocument();
        expect(screen.getByText('导入记录同步失败')).toBeInTheDocument();
        fireEvent.click(screen.getByRole('button', { name: '关闭通知' }));
        expect(bell).toHaveAccessibleName(/2 条待处理/);
        fireEvent.click(bell);
        fireEvent.click(await screen.findByRole('button', { name: '重新加载' }));
        expect(await screen.findByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
        await waitFor(() => expect(bell).toHaveAccessibleName(/1 条待处理/));
        expect(screen.queryByText('论文库加载失败')).not.toBeInTheDocument();
        await act(async () => focusAfterIdle());
        expect(bell).toHaveAccessibleName(/1 条待处理/);
    });
    it('summarizes failed automatic identification and removes it after manual confirmation', async () => {
        const data = readLibrary(datasetId);
        const attachment = data.attachments[0];
        attachment.academicState = { document_id: attachment.contentRef!, status: 'failed', kind: 'unknown', paper_id: '', manual: false, error: 'recognizer unavailable' };
        writeLibrary(datasetId, data);
        await renderLibrary();
        const bell = screen.getByRole('button', { name: /通知：.*1 条待处理/ });
        fireEvent.click(bell);
        expect(await screen.findByText('《Folder paper》自动识别失败')).toBeInTheDocument();
        const saved = readLibrary(datasetId);
        saved.attachments[0].academicState = { ...attachment.academicState, manual: true, status: 'succeeded' };
        writeLibrary(datasetId, saved);
        await act(async () => focusAfterIdle());
        await waitFor(() => expect(bell).toHaveAccessibleName(/0 条待处理/));
    });
    it('submits reparse from the overflow directly and clears its failure notice on retry', async () => {
        vi.mocked(requestPdfIR).mockRejectedValueOnce(new Error('parser unavailable')).mockResolvedValueOnce({ status: 'queued' });
        await renderLibrary();
        async function reparse() {
            fireEvent.mouseEnter(screen.getByRole('button', { name: 'Folder paper 的更多操作' }));
            fireEvent.click(await screen.findByRole('menuitem', { name: '重新解析' }));
        }
        await reparse();
        expect(await screen.findByRole('button', { name: /通知：.*1 条待处理/ })).toBeInTheDocument();
        expect(screen.queryByRole('dialog', { name: '重新解析' })).not.toBeInTheDocument();
        await reparse();
        await waitFor(() => expect(screen.getByRole('button', { name: /通知：.*0 条待处理/ })).toBeInTheDocument());
        expect(requestPdfIR).toHaveBeenCalledTimes(2);
        expect(requestPdfIR).toHaveBeenLastCalledWith(datasetId, 'stored-pdf-a', true);
    });
    it('defers a focus refresh until the active write finishes', async () => {
        let finish!: (value: Awaited<ReturnType<typeof patchLibraryPaper>>) => void;
        vi.mocked(patchLibraryPaper).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
        await renderLibrary();
        const row = screen.getByRole('combobox', { name: 'Folder paper 的阅读状态' });
        fireEvent.mouseDown(row);
        fireEvent.click(await screen.findByText('已读', { selector: '.ant-select-item-option-content' }));
        await waitFor(() => expect(patchLibraryPaper).toHaveBeenCalledOnce());
        await act(async () => { focusAfterIdle(); });
        expect(loadPersistedPaperLibrary).toHaveBeenCalledOnce();
        const data = readLibrary(datasetId);
        data.papers[0].status = 'read';
        data.papers[0].revision++;
        await act(async () => { finish(changes(datasetId, data, ['a'])); });
        await waitFor(() => expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(2));
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
    });

    it('keeps global views independent from nested directories', async () => {
        const data = readLibrary(datasetId);
        data.folders.push({ id: 'nested', name: '子目录', parentId: 'first' });
        data.papers[0].folderId = 'nested';
        writeLibrary(datasetId, data);
        await renderLibrary({ title: '我的论文知识库' });
        const tree = browse().getByRole('tree', { name: '论文目录' });
        expect(within(tree).queryByText('我的论文知识库')).not.toBeInTheDocument();
        expect(within(tree).queryByText('Unfiled paper')).not.toBeInTheDocument();
        expect(within(tree).queryByText('待整理')).not.toBeInTheDocument();
        fireEvent.click(folderTitle(/第一个文件夹/));
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
        expect(document.querySelector(".paper-library-view-heading")).toBeInTheDocument();
        fireEvent.click(folderTitle(/子目录/));
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
        fireEvent.click(browse().getByRole('button', { name: /收藏/ }));
        expect(screen.getByRole('heading', { name: 'Other favorite' })).toBeInTheDocument();
        fireEvent.click(browse().getByRole('button', { name: /全部/ }));
        expect(screen.getByRole('heading', { name: 'Unfiled paper' })).toBeInTheDocument();
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
    });
    it('keeps nested folder navigation in the sidebar without child folder cards above the paper list', async () => {
        const data = readLibrary(datasetId);
        data.folders.push({ id: 'nested', name: '实验记录', parentId: 'first' });
        data.papers[0].folderId = 'nested';
        writeLibrary(datasetId, data);
        await renderLibrary();

        fireEvent.click(folderTitle(/第一个文件夹/));
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
        expect(screen.queryByRole('region', { name: '子目录' })).not.toBeInTheDocument();
        expect(screen.queryByRole('button', { name: /实验记录.*1 篇/ })).not.toBeInTheDocument();

        fireEvent.click(folderTitle(/实验记录/));
        expect(screen.getByRole('heading', { name: '实验记录' })).toBeInTheDocument();
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
        expect(screen.queryByRole('heading', { name: 'Unfiled paper' })).not.toBeInTheDocument();

        fireEvent.click(browse().getByRole('button', { name: /全部/ }));
        expect(screen.getByRole('heading', { name: 'Unfiled paper' })).toBeInTheDocument();
        expect(screen.queryByRole('region', { name: '子目录' })).not.toBeInTheDocument();
    });
    it('adds a PDF from metadata-only paper details and blocks a reliably different paper before upload', async () => {
        const data = readLibrary(datasetId);
        data.papers[2].metadata.identifiers.doi = '10.1000/target';
        writeLibrary(datasetId, data);
        vi.mocked(paperFromPdf).mockResolvedValueOnce({ ...makePaper('wrong', 'Another paper', null), identityVerified: true, metadata: {
                ...makePaper('wrong', 'Another paper', null).metadata,
                identifiers: { doi: '10.1000/other' }
            } });
        const upload = vi.fn();
        await renderLibrary({ onUploadPdf: upload });
        const row = within(screen.getByRole('heading', { name: 'Unfiled paper' }).closest('tr')!);
        expect(row.queryByRole('button', { name: /阅读|添加 PDF/ })).not.toBeInTheDocument();
        fireEvent.click(screen.getByRole('button', { name: 'Unfiled paper' }));
        const detail = within(screen.getByRole('dialog', { name: '文献详情' }));
        expect(detail.getByRole('button', { name: /阅读/ })).toBeDisabled();
        fireEvent.click(detail.getByRole('button', { name: '添加 PDF' }));
        const dialog = await screen.findByRole('dialog', { name: '上传文献' });
        fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, { target: { files: [new File(['%PDF-1.7 pdf'], 'wrong.pdf')] } });
        await waitFor(() => expect(dialog.querySelector('.paper-batch-detail')).not.toBeNull());
        openUploadDetail(dialog);
        expect(await within(dialog).findByText('PDF 与当前论文身份不一致')).toBeInTheDocument();
        expect(within(dialog).getByRole('button', { name: '添加 PDF' })).toBeDisabled();
        expect(within(dialog).queryByRole('combobox', { name: 'PDF 关联论文' })).not.toBeInTheDocument();
        expect(upload).not.toHaveBeenCalled();
        expect(confirmLibraryPdf).not.toHaveBeenCalled();
    });
    it("opens paper details consistently and lets readers choose among PDF attachments", async () => {
        const open = vi.spyOn(window, 'open').mockReturnValue(null);
        const data = readLibrary(datasetId);
        data.attachments.push({ ...data.attachments[0], id: "second-pdf", contentRef: "second-doc", isPrimary: false, sourceVersion: 'v1' });
        data.papers[0].attachmentIds.push('second-pdf');
        writeLibrary(datasetId, data);
        await renderLibrary();
        const row = within(screen.getByRole('heading', { name: 'Folder paper' }).closest('tr')!);
        expect(row.queryByRole('button', { name: /阅读|添加 PDF/ })).not.toBeInTheDocument();
        fireEvent.click(within(screen.getByRole('heading', { name: 'Folder paper' }).closest('tr')!).getByRole('button', { name: /PDF ·/ }));
        const detail = within(screen.getByRole('dialog', { name: '文献详情' }));
        fireEvent.click(detail.getByRole('tab', { name: '附件 2' }));
        expect(detail.getByRole('link', { name: '阅读 PDF' })).toHaveAttribute('href', `/lib/knowledge/knowledge/${datasetId}/${data.attachments[0].contentRef}`);
        expect(open).not.toHaveBeenCalled();
        expect(detail.getByLabelText('附件预览')).toHaveTextContent(data.attachments[0].name);
        fireEvent.change(detail.getByRole('combobox', { name: '选择预览附件与版本' }), { target: { value: 'second-pdf' } });
        expect(detail.getByLabelText('附件预览')).toHaveTextContent(data.attachments.find(item => item.id === 'second-pdf')!.name);
        expect(detail.getByRole('link', { name: '阅读此附件' })).toHaveAttribute('href', `/lib/knowledge/knowledge/${datasetId}/second-doc`);
        expect(open).not.toHaveBeenCalled();
        expect(detail.getByLabelText('附件预览')).toHaveTextContent(data.attachments.find(item => item.id === 'second-pdf')!.name);
        expect(detail.getByRole('link', { name: '阅读 PDF' })).toHaveAttribute('href', `/lib/knowledge/knowledge/${datasetId}/${data.attachments[0].contentRef}`);
        expect(open).not.toHaveBeenCalled();
        expect(detail.getByLabelText('附件预览')).toHaveTextContent(data.attachments.find(item => item.id === 'second-pdf')!.name);
    });
    it("keeps metadata accessible separately and uses it when there is no readable attachment", async () => {
        const open = vi.spyOn(window, "open").mockReturnValue(null);
        await renderLibrary();
        fireEvent.mouseEnter(screen.getByRole("button", { name: "Folder paper 的更多操作" }));
        fireEvent.click(await screen.findByRole("menuitem", { name: "查看详情" }));
        expect(screen.getByRole("dialog", { name: "文献详情" })).toHaveTextContent("Folder paper");
        expect(open).not.toHaveBeenCalled();
    });
    it("opens metadata for papers without a readable PDF", async () => {
        const open = vi.spyOn(window, "open").mockReturnValue(null);
        await renderLibrary();
        fireEvent.click(screen.getByRole("button", { name: "Unfiled paper" }));
        expect(screen.getByRole("dialog", { name: "文献详情" })).toHaveTextContent("Unfiled paper");
        expect(open).not.toHaveBeenCalled();
    });
    it('opens attachment and note counts directly on their detail tabs', async () => {
        await renderLibrary();
        const row = within(screen.getByRole('heading', { name: 'Folder paper' }).closest('tr')!);
        fireEvent.click(row.getByRole('button', { name: 'PDF · 1 份' }));
        expect(within(screen.getByRole('dialog', { name: '文献详情' })).getByRole('tab', { name: '附件 1' })).toHaveAttribute('aria-selected', 'true');
        fireEvent.click(within(screen.getByRole('dialog', { name: '文献详情' })).getByRole('button', { name: '关闭' }));
        fireEvent.click(row.getByRole('button', { name: '1 条笔记' }));
        expect(within(screen.getByRole('dialog', { name: '文献详情' })).getByRole('tab', { name: '笔记 1' })).toHaveAttribute('aria-selected', 'true');
        expect(screen.getByText('Keep these notes')).toBeInTheDocument();
    });
    it("places the star beside the title and updates favorites without opening the reader", async () => {
        const open = vi.spyOn(window, "open").mockReturnValue(null);
        await renderLibrary();
        const title = screen.getByRole("heading", { name: "Folder paper" });
        await act(async () => fireEvent.click(within(title.parentElement!).getByRole("button", { name: /取消收藏|取消收藏|paperTasks.unmarkImportant/ })));
        expect(setPaperImportance).toHaveBeenCalledWith(datasetId, 'a', false, true);
        expect(open).not.toHaveBeenCalled();
    });
    it("places selection actions above the table and can clear the selection", async () => {
        await renderLibrary();
        fireEvent.click(screen.getByRole("checkbox", { name: "选择 Folder paper" }));
        const actions = screen.getByRole("region", { name: "已选论文" });
        expect(actions.compareDocumentPosition(screen.getByRole("table", { name: "论文列表" })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        fireEvent.click(within(actions).getByRole("button", { name: "取消选择" }));
        expect(screen.queryByRole("region", { name: "已选论文" })).not.toBeInTheDocument();
        expect(screen.getByRole("checkbox", { name: "选择 Folder paper" })).not.toBeChecked();
    });
    it("provides a back action and shows favorites across folders", async () => {
        const onBack = vi.fn();
        await renderLibrary({ title: "我的论文库", onBack });
        fireEvent.click(screen.getByRole("button", { name: "返回知识库" }));
        expect(onBack).toHaveBeenCalledOnce();
        fireEvent.click(folderTitle(/第一个文件夹/));
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Other favorite" })).not.toBeInTheDocument();
        fireEvent.click(browse().getByRole("button", { name: /收藏|收藏/ }));
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(screen.getByRole("heading", { name: "Other favorite" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Unfiled paper" })).not.toBeInTheDocument();
        expect(browse().queryByRole("button", { name: "删除文件夹" })).not.toBeInTheDocument();
    });
    it.each(["bib", "ris", "csv"] as const)("exports only selected papers as %s from the document toolbar", async (format) => {
        const readDownload = captureDownload();
        await renderLibrary();
        fireEvent.click(screen.getByRole("checkbox", { name: "选择 Folder paper" }));
        const bulkActions = within(screen.getByRole("region", { name: "已选论文" }));
        expect(bulkActions.queryByRole("button", { name: /更\s*多/ })).not.toBeInTheDocument();
        const latest = readLibrary(datasetId);
        latest.papers[0].metadata.title = 'Latest saved title';
        writeLibrary(datasetId, latest);
        fireEvent.click(libraryTools().getByRole("button", { name: "导出" }));
        fireEvent.click(await screen.findByRole("menuitem", { name: new RegExp(format === "bib" ? "BibTeX" : format.toUpperCase()) }));
        const content = await readDownload();
        expect(content).toContain("Latest saved title");
        expect(content).not.toContain("Folder paper");
        expect(content).not.toContain("Other favorite");
        expect(content).not.toContain("Unfiled paper");
        if (format === "csv")
            expect(content).toContain("第一个文件夹");
    });
    it("groups search, filter, export and import notifications in the document toolbar", async () => {
        await renderLibrary();
        const tools = libraryTools();
        expect(tools.getAllByRole("button")).toHaveLength(5);
        for (const name of ["搜索", "筛选", "导出", "预设 / AI 阅读准备"])
            expect(tools.getByRole("button", { name })).toBeInTheDocument();
        expect(tools.getByRole("button", { name: /通知/ })).toHaveAttribute("aria-expanded", "false");
        expect(screen.queryByRole("textbox", { name: "搜索文献" })).not.toBeInTheDocument();
        expect(screen.queryByPlaceholderText("搜索题名、作者、DOI 或 arXiv")).not.toBeInTheDocument();
        expect(screen.queryByRole("group", { name: "阅读状态" })).not.toBeInTheDocument();
        expect(screen.queryByRole("combobox", { name: "排序" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /添加筛选|添加条件|加上这条/ })).not.toBeInTheDocument();
    });
    it("distinguishes arXiv editions and offers a way back to all versions", async () => {
        const data = readLibrary(datasetId);
        data.papers[0].metadata.identifiers = { arxiv: "2205.14135" };
        data.papers[0].arxivVersion = "v1";
        data.attachments = [];
        writeLibrary(datasetId, data);
        await renderLibrary();
        fireEvent.click(libraryTools().getByRole("button", { name: "搜索" }));
        const search = await screen.findByRole("textbox", { name: "搜索文献" });
        fireEvent.change(search, { target: { value: "2205.14135v1" } });
        expect(screen.getByText("题录 · 2205.14135v1")).toBeInTheDocument();
        fireEvent.change(search, { target: { value: "2205.14135v2" } });
        expect(screen.queryByRole("heading", { name: "Folder paper" })).not.toBeInTheDocument();
        fireEvent.click(screen.getByRole("button", { name: "查看所有版本" }));
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Other favorite" })).not.toBeInTheDocument();
    });
    it("replaces the search button inline and keeps the query active after it closes", async () => {
        await renderLibrary();
        fireEvent.click(libraryTools().getByRole("button", { name: "搜索" }));
        const dialog = await screen.findByRole("dialog", { name: "搜索文献" });
        expect(libraryTools().queryByRole("button", { name: "搜索" })).not.toBeInTheDocument();
        expect(screen.getByRole("toolbar", { name: "文献工具" })).toContainElement(dialog);
        fireEvent.change(within(dialog).getByRole("textbox", { name: "搜索文献" }), { target: { value: "Folder" } });
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Other favorite" })).not.toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Unfiled paper" })).not.toBeInTheDocument();
        await closePopover("搜索文献");
        expect(screen.queryByRole("textbox", { name: "搜索文献" })).not.toBeInTheDocument();
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Other favorite" })).not.toBeInTheDocument();
    });
    it("switches between tools and import notifications without overlapping panels", async () => {
        await renderLibrary();
        for (const [tool, panel] of [["搜索", "搜索文献"], ["筛选", "筛选文献"], ["通知：0 项进行中 · 0 条待处理", "通知"], ["搜索", "搜索文献"]] as const) {
            const button = libraryTools().getByRole("button", { name: tool });
            fireEvent.mouseDown(button);
            fireEvent.mouseUp(button);
            fireEvent.click(button);
            await waitFor(() => {
                expect(screen.getAllByRole("dialog")).toHaveLength(1);
                expect(screen.getByRole("dialog", { name: panel })).toBeInTheDocument();
            });
        }
        const exportButton = libraryTools().getByRole("button", { name: "导出" });
        fireEvent.mouseDown(exportButton);
        fireEvent.mouseUp(exportButton);
        fireEvent.click(exportButton);
        await waitFor(() => {
            expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
            expect(screen.getAllByRole("menu")).toHaveLength(1);
            expect(screen.getByRole("menuitem", { name: /BibTeX/ })).toBeInTheDocument();
        });
    });
    it("filters reading state and real PDF availability from the grouped panel", async () => {
        const data = readLibrary(datasetId);
        data.papers[1].status = "read";
        writeLibrary(datasetId, data);
        await renderLibrary();
        fireEvent.click(libraryTools().getByRole("button", { name: "筛选" }));
        const filter = within(await screen.findByRole("dialog", { name: "筛选文献" }));
        fireEvent.click(within(filter.getByRole("group", { name: "阅读状态" })).getByRole("button", { name: "已读" }));
        expect(screen.getByRole("heading", { name: "Other favorite" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Folder paper" })).not.toBeInTheDocument();
        fireEvent.click(filter.getByRole("button", { name: "清除筛选" }));
        fireEvent.click(within(filter.getByRole("group", { name: "全文附件" })).getByRole("button", { name: "已有 PDF" }));
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Other favorite" })).not.toBeInTheDocument();
    });
    it("clears filters without clearing the search query", async () => {
        await renderLibrary();
        fireEvent.click(libraryTools().getByRole("button", { name: "搜索" }));
        fireEvent.change(await screen.findByRole("textbox", { name: "搜索文献" }), { target: { value: "Folder" } });
        await closePopover("搜索文献");
        fireEvent.click(libraryTools().getByRole("button", { name: "筛选" }));
        const filter = within(await screen.findByRole("dialog", { name: "筛选文献" }));
        fireEvent.click(within(filter.getByRole("group", { name: "全文附件" })).getByRole("button", { name: "待补 PDF" }));
        expect(screen.queryByRole("heading", { name: "Folder paper" })).not.toBeInTheDocument();
        fireEvent.click(filter.getByRole("button", { name: "清除筛选" }));
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(screen.queryByRole("heading", { name: "Other favorite" })).not.toBeInTheDocument();
    });
    it("does not filter the library when a paper tag is clicked", async () => {
        const data = readLibrary(datasetId);
        data.papers[0].tags = ["RAG"];
        writeLibrary(datasetId, data);
        await renderLibrary();
        fireEvent.click(screen.getByText("RAG", { exact: true }));
        for (const title of ["Folder paper", "Other favorite", "Unfiled paper"]) {
            expect(screen.getByRole("heading", { name: title })).toBeInTheDocument();
        }
        expect(screen.queryByRole("button", { name: /^移除条件/ })).not.toBeInTheDocument();
    });
    it("creates a child in the folder whose row action was used", async () => {
        await renderLibrary();
        expect(browse().queryByRole("button", { name: "删除文件夹" })).not.toBeInTheDocument();
        fireEvent.click(folderTitle(/第一个文件夹/));
        fireEvent.click(browse().getByRole("button", { name: "在「第二个文件夹」中新建文件夹" }));
        const dialog = await screen.findByRole("dialog", { name: "新建文件夹" });
        fireEvent.change(within(dialog).getByRole("textbox", { name: "文件夹名称" }), { target: { value: "新主题" } });
        fireEvent.click(within(dialog).getByRole("button", { name: /创\s*建/ }));
        await waitFor(() => expect(folderTitle(/新主题/).closest(".ant-tree-treenode")).toHaveClass("ant-tree-treenode-selected"));
        expect(readLibrary(datasetId).folders.find((folder) => folder.name === "新主题")?.parentId).toBe('second');
        expect(browse().getByRole("button", { name: "删除文件夹「新主题」" })).toBeEnabled();
    });
    it('returns to all papers after deleting the selected top-level folder', async () => {
        vi.mocked(deleteLibraryFolder).mockImplementation(async (id, folder) => {
            const data = readLibrary(id);
            data.folders = data.folders.filter(item => item.id !== folder.id);
            data.papers = data.papers.map(paper => paper.folderId === folder.id ? { ...paper, folderId: null } : paper);
            writeLibrary(id, data);
            return { data, removedFolderIds: [folder.id] };
        });
        await renderLibrary();
        fireEvent.click(folderTitle(/第一个文件夹/));
        fireEvent.click(browse().getByRole('button', { name: '删除文件夹「第一个文件夹」' }));
        const dialog = await screen.findByRole('dialog');
        fireEvent.click(within(dialog).getByRole('button', { name: '删除目录' }));
        await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
        expect(document.querySelector('.paper-library-view-heading h2')?.textContent).toBe('全部论文');
        expect(screen.getByRole('heading', { name: 'Other favorite' })).toBeInTheDocument();
        expect(screen.getByRole('heading', { name: 'Folder paper' })).toBeInTheDocument();
    });
    it("keeps the folder and its papers when deletion is cancelled", async () => {
        const before = readLibrary(datasetId);
        await renderLibrary();
        fireEvent.click(folderTitle(/第一个文件夹/));
        fireEvent.click(browse().getByRole("button", { name: "删除文件夹「第一个文件夹」" }));
        const dialog = await screen.findByRole("dialog");
        fireEvent.click(within(dialog).getByRole("button", { name: /取\s*消|Cancel/ }));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(readLibrary(datasetId)).toEqual(before);
        expect(folderTitle(/第一个文件夹/).closest(".ant-tree-treenode")).toHaveClass("ant-tree-treenode-selected");
    });
    it.each(['before selection', 'during recognition'])("keeps the first selected PDF when focus refresh starts %s and matches the refreshed library", async (refreshTiming) => {
        let finishRecognition!: (paper: PaperRecord) => void;
        vi.mocked(paperFromPdf).mockImplementationOnce(() => new Promise(resolve => { finishRecognition = resolve; }));
        const upload = vi.fn().mockResolvedValue('first-choice-document');
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog('直接上传', '上传文献');
        const input = dialog.querySelector<HTMLInputElement>('input[type="file"]')!;
        const file = new File(['%PDF-1.7 pdf'], 'first-choice.pdf', { type: 'application/pdf' });
        const shared = readLibrary(datasetId);
        shared.papers[0].metadata.title = 'Updated shared paper';
        writeLibrary(datasetId, shared);
        const refreshed = snapshot(shared);
        let finishRefresh!: (snapshot: typeof refreshed) => void;
        vi.mocked(loadPersistedPaperLibrary).mockImplementationOnce(() => new Promise(resolve => { finishRefresh = resolve; }));
        if (refreshTiming === 'before selection') {
            await act(async () => focusAfterIdle());
            expect(input).toBeEnabled();
            fireEvent.change(input, { target: { files: [file] } });
        }
        else {
            fireEvent.change(input, { target: { files: [file] } });
            await act(async () => focusAfterIdle());
        }
        await waitFor(() => expect(paperFromPdf).toHaveBeenCalledOnce());
        await act(async () => finishRecognition({...makePaper('incoming', 'Updated shared paper', null),arxivVersion:'v2'}));
        expect(within(dialog).getByRole('button', { name: '加入论文库' })).toBeEnabled();
        expect(upload).not.toHaveBeenCalled();
        await act(async () => finishRefresh(refreshed));
        expect(await within(dialog).findByText('库中已有匹配论文；请在该文献详情中添加 PDF')).toBeVisible();
        expect(within(dialog).queryByRole('button', { name: '添加 PDF' })).not.toBeInTheDocument();
        expect(upload).not.toHaveBeenCalled();
        expect(confirmLibraryPdf).not.toHaveBeenCalled();
        expect(readLibrary(datasetId).papers).toHaveLength(3);
        expect(readLibrary(datasetId).papers[0].metadata.title).toBe('Updated shared paper');
        expect(readLibrary(datasetId).attachments.find(item => item.contentRef === 'first-choice-document')).toBeUndefined();
    });
    it('retains the selected PDF when focus refresh fails and retries it without another file selection', async () => {
        vi.mocked(paperFromPdf).mockResolvedValue(makePaper('incoming', 'New paper', null));
        const upload = vi.fn();
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog('直接上传', '上传文献');
        let failRefresh!: (error: Error) => void;
        vi.mocked(loadPersistedPaperLibrary).mockImplementationOnce(() => new Promise((_, reject) => { failRefresh = reject; }));
        await act(async () => focusAfterIdle());
        fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, { target: { files: [new File(['%PDF-1.7 pdf'], 'retained.pdf')] } });
        await waitFor(() => expect(paperFromPdf).toHaveBeenCalledOnce());
        await act(async () => failRefresh(new Error('论文库刷新失败')));
        expect(dialog.querySelector('.paper-pdf-review-intro strong')).toHaveTextContent('retained.pdf');
        expect(upload).not.toHaveBeenCalled();
        expect(confirmLibraryPdf).not.toHaveBeenCalled();
        expect(within(dialog).getByRole('button', { name: '加入论文库' })).toBeDisabled();
        await act(async () => focusAfterIdle());
        await waitFor(() => expect(within(dialog).getByRole('button', { name: '加入论文库' })).toBeEnabled());
    });
    it("exposes Zotero and backup restore alongside standard imports", async () => {
        await renderLibrary();
        fireEvent.click(browse().getByRole("button", { name: /导入/ }));
        const menu = await screen.findByRole("menu");
        expect(within(menu).getAllByRole("menuitem")).toHaveLength(5);
        expect(within(menu).getByText(/Zotero/)).toBeInTheDocument();
        expect(within(menu).queryByText(/Semantic Scholar/)).not.toBeInTheDocument();
    });
    it.each(['BibTeX', 'RIS', 'CSV'])('aligns %s batch preview with immediate metadata saving', async format => {
        let release!: () => void;
        vi.mocked(previewLibraryPapers).mockImplementationOnce((_id, papers) => new Promise(resolve => { release = () => resolve(papers); }));
        await renderLibrary();
        const dialog = await openImportDialog('BibTeX / RIS / CSV', '导入文献题录');
        fireEvent.click(within(dialog).getByRole('radio', { name: format }));
        const entries = Array.from({ length: 10 }, (_, i) => format === 'BibTeX' ? `@article{p${i},title={Import sample ${i}},year={2024}}` : format === 'RIS' ? `TY  - JOUR\nTI  - Import sample ${i}\nPY  - 2024\nER  -` : `Import sample ${i},Author,2024`);
        const content = (format === 'CSV' ? 'title,authors,year\n' : '') + entries.join('\n');
        fireEvent.change(within(dialog).getByRole('textbox', { name: '文献题录内容' }), { target: { value: content } });
        fireEvent.click(within(dialog).getByRole('button', { name: '识别题录' }));
        expect(within(dialog).getByRole('status')).toHaveTextContent('正在识别文献并检查重复');
        expect(within(dialog).getByRole('button', { name: /识别题录/ })).toBeDisabled();
        await act(async () => release());
        expect(within(dialog).getByRole('status')).toHaveTextContent('已识别 10 篇文献，可立即入库');
        expect(within(dialog).getByRole('button', { name: '加入论文库' })).toBeEnabled();
        expect(previewPaperPDF).not.toHaveBeenCalled();
        vi.mocked(importLibraryPapers).mockResolvedValueOnce({ data: emptyLibrary() });
        fireEvent.click(within(dialog).getByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(importLibraryPapers).toHaveBeenCalledOnce());
        const args = vi.mocked(importLibraryPapers).mock.calls[0];
        expect(args[1]).toHaveLength(10);
        expect(args[4]).toBe(format === 'BibTeX' ? 'bib' : format.toLowerCase());
        await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    });
    it("shows synchronous bibliography parse errors without leaving a candidate to save", async () => {
        vi.spyOn(paperModel, "parseBibTeX").mockImplementation(() => { throw new Error("BibTeX 缺少闭合括号"); });
        await renderLibrary();
        const dialog = await openImportDialog("BibTeX / RIS / CSV", "导入文献题录");
        fireEvent.change(within(dialog).getByRole("textbox", { name: "文献题录内容" }), { target: { value: "@article{broken" } });
        fireEvent.click(within(dialog).getByRole("button", { name: "识别题录" }));
        expect(await within(dialog).findByRole("alert")).toHaveTextContent("BibTeX 缺少闭合括号");
        expect(within(dialog).queryByRole("button", { name: "加入论文库" })).not.toBeInTheDocument();
    });
    it("keeps an earlier candidate when an appended file cannot be read", async () => {
        vi.mocked(paperFromPdf)
            .mockResolvedValueOnce(makePaper("new", "Previous upload", null))
            .mockRejectedValueOnce(new Error("PDF 文件已损坏"));
        const before = readLibrary(datasetId);
        await renderLibrary({ onUploadPdf: async () => "uploaded-document" });
        const dialog = await openImportDialog("直接上传", "上传文献");
        const input = dialog.querySelector<HTMLInputElement>('input[type="file"]')!;
        fireEvent.change(input, { target: { files: [new File(["%PDF-1.7 first"], "first.pdf", { type: "application/pdf" })] } });
        expect(await within(dialog).findByRole("button", { name: "加入论文库" })).toBeInTheDocument();
        fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, { target: { files: [new File(["broken"], "broken.pdf", { type: "application/pdf" })] } });
        expect(await within(dialog).findByRole("button", { name: "broken" })).toBeVisible();
        expect(within(dialog).getByRole("button", { name: "加入论文库" })).toBeEnabled();
        expect(await within(dialog).findByText("Previous upload")).toBeVisible();
        expect(await within(dialog).findByText("PDF 文件无效或已损坏")).toBeVisible();
        expect(readLibrary(datasetId)).toEqual(before);
    });
    it('rejects a truncated PDF even when the user submits before the local reader reports it', async () => {
        let rejectOpen!: (error: Error) => void;
        vi.mocked(paperFromPdf).mockImplementationOnce(() => new Promise((_, reject) => { rejectOpen = reject; }));
        const upload = vi.fn().mockResolvedValue('unexpected-document');
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog('直接上传', '上传文献');
        const file = new File(['%PDF-1.7\n1 0 obj\n<< /Type /Catalog'], 'truncated.pdf');
        fireEvent.change(within(dialog).getByLabelText('选择文献文件'), { target: { files: [file] } });
        await waitFor(() => expect(paperFromPdf).toHaveBeenCalledOnce());
        fireEvent.click(within(dialog).getByRole('button', { name: '加入论文库' }));
        rejectOpen(Object.assign(new Error('Invalid PDF structure'), { name: 'InvalidPDFException' }));
        expect(await within(dialog).findByRole('alert')).toHaveTextContent('PDF 文件无效或已损坏');
        expect(upload).not.toHaveBeenCalled();
        expect(confirmLibraryPdf).not.toHaveBeenCalled();
    });
    it.each(['opening succeeded', 'worker unavailable'])('can submit before bibliography extraction when %s', async mode => {
        const upload = vi.fn().mockResolvedValue('fast-document');
        let finishRecognition!: (paper: PaperRecord) => void;
        vi.mocked(paperFromPdf).mockImplementationOnce((_file, _dataset, onOpened?) => {
            if (mode === 'worker unavailable') return Promise.reject(new Error('PDF worker unavailable'));
            onOpened?.();
            return new Promise(resolve => { finishRecognition = resolve; });
        });
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog('直接上传', '上传文献');
        const file = new File(['%PDF-1.7'], 'quick_王五_CNKI.pdf');
        fireEvent.change(within(dialog).getByLabelText('选择文献文件'), { target: { files: [file] } });
        fireEvent.click(await within(dialog).findByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(upload).toHaveBeenCalledOnce());
        expect(upload.mock.calls[0][1].paper.metadata).toMatchObject({
            title: 'quick_王五_CNKI', authors: [], titleSource: 'filename', authorsSource: 'missing',
        });
        if (finishRecognition) await act(async () => finishRecognition(makePaper('recognized', 'PDF title', null)));
    });
    it('imports different PDFs with the same provisional filename into separate nested paths', async () => {
        vi.mocked(paperFromPdf).mockImplementation((_file, _dataset, onOpened) => {
            onOpened?.();
            return new Promise(() => {});
        });
        vi.mocked(computeFileSha256).mockImplementation(async file => file.webkitRelativePath);
        const upload = vi.fn().mockResolvedValueOnce('left-document').mockResolvedValueOnce('right-document');
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog('直接上传', '上传文献');
        const files = ['left', 'right'].map(folder => {
            const file = new File(['%PDF-1.7 ' + folder], 'paper.pdf');
            Object.defineProperty(file, 'webkitRelativePath', { value: `root/${folder}/topic/paper.pdf` });
            return file;
        });
        fireEvent.change(within(dialog).getByLabelText('选择文献文件夹'), { target: { files } });
        await within(dialog).findByText('可导入 2 篇文献');
        fireEvent.click(within(dialog).getByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(confirmLibraryPdf).toHaveBeenCalledTimes(2));
        expect(upload.mock.calls.map(([, context]) => context.folder_path)).toEqual([
            ['root', 'left', 'topic'], ['root', 'right', 'topic'],
        ]);
        expect(vi.mocked(confirmLibraryPdf).mock.calls.map(([, paper]) => paper.metadata.titleSource)).toEqual(['filename', 'filename']);
    });
    it("cancels PDF confirmation without creating an upload, document or library record", async () => {
        const upload = vi.fn().mockResolvedValue("should-not-upload");
        const before = readLibrary(datasetId);
        vi.mocked(paperFromPdf).mockResolvedValueOnce(makePaper("new-pdf", "Unconfirmed PDF", null));
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog("直接上传", "上传文献");
        fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, { target: { files: [new File(["%PDF-1.7 pdf"], "cancel.pdf")] } });
        await within(dialog).findByRole("button", { name: "加入论文库" });
        fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(upload).not.toHaveBeenCalled();
        expect(confirmLibraryPdf).not.toHaveBeenCalled();
        expect(readLibrary(datasetId)).toEqual(before);
    });
    it('restores the open import dialog after connectivity returns', async () => {
        await renderLibrary();
        const dialog = await openImportDialog('直接上传', '上传文献');
        const file = new File([], 'offline.csv');
        Object.defineProperty(file, 'text', { value: async () => '题名,作者\nOffline paper,Author' });
        fireEvent.change(within(dialog).getByLabelText('选择文献文件'), { target: { files: [file] } });
        const submit = await within(dialog).findByRole('button', { name: '加入论文库' });
        vi.mocked(loadPersistedPaperLibrary).mockRejectedValue(new Error('offline'));
        fireEvent(window, new Event('online'));
        await waitFor(() => expect(submit).toBeDisabled());
        vi.mocked(loadPersistedPaperLibrary).mockImplementation(async (id) => snapshot(readLibrary(id)));
        fireEvent(window, new Event('online'));
        await waitFor(() => expect(submit).toBeEnabled());
        expect(within(dialog).getByText('Offline paper')).toBeInTheDocument();
    });
    it('keeps a selected directory above folders declared inside its CSV', async () => {
        await renderLibrary();
        fireEvent.click(folderTitle(/第一个文件夹/));
        const dialog = await openImportDialog('直接上传', '上传文献');
        const file = new File([], 'nested.csv');
        Object.defineProperties(file, {
            text: { value: async () => '题名,作者,文件夹\nNested paper,Author,Research / AI' },
            webkitRelativePath: { value: 'Collected/Topic/nested.csv' },
        });
        fireEvent.change(within(dialog).getByLabelText('选择文献文件夹'), { target: { files: [file] } });
        vi.mocked(importLibraryPapers).mockResolvedValueOnce({ data: emptyLibrary() });
        fireEvent.click(await within(dialog).findByRole('button', { name: '加入论文库' }));
        await waitFor(() => expect(importLibraryPapers).toHaveBeenCalledOnce());
        const [, papers, folders] = vi.mocked(importLibraryPapers).mock.calls[0];
        expect(folders.map(folder => folder.name)).toEqual(['Collected', 'Topic', 'Research', 'AI']);
        expect(folders.map(folder => folder.parentId)).toEqual(['first', ...folders.slice(0, -1).map(folder => folder.id)]);
        expect(papers[0].folderId).toBe(folders[3].id);
    });
    it('replays the original CSV folder IDs after a failed submission', async () => {
        await renderLibrary();
        const dialog = await openImportDialog('直接上传', '上传文献');
        const file = new File([], 'nested.csv');
        Object.defineProperty(file, 'text', { value: async () => '题名,作者,文件夹\nNested paper,Author,Research / AI' });
        fireEvent.change(within(dialog).getByLabelText('选择文献文件'), { target: { files: [file] } });
        const confirm = await within(dialog).findByRole('button', { name: '加入论文库' });
        vi.mocked(importLibraryPapers).mockRejectedValueOnce(new Error('响应丢失')).mockResolvedValueOnce({ data: emptyLibrary() });
        fireEvent.click(confirm);
        await within(dialog).findByText('响应丢失');
        fireEvent.click(confirm);
        await waitFor(() => expect(importLibraryPapers).toHaveBeenCalledTimes(2));
        const [first, retry] = vi.mocked(importLibraryPapers).mock.calls;
        expect(first[2].map(folder => folder.name)).toEqual(['Research', 'AI']);
        expect(retry).toEqual(first);
    });
    it('directs a staged PDF to its existing upload record after a revision conflict', async () => {
        const upload = vi.fn().mockResolvedValue('staged-document');
        vi.mocked(paperFromPdf).mockResolvedValueOnce(makePaper('new-pdf', 'Conflicting revision', null));
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog('直接上传', '上传文献');
        fireEvent.change(within(dialog).getByLabelText('选择文献文件'), { target: { files: [new File(['%PDF-1.7'], 'paper.pdf')] } });
        const confirm = await within(dialog).findByRole('button', { name: '加入论文库' });
        vi.mocked(confirmLibraryPdf).mockRejectedValueOnce(Object.assign(new Error('Conflict'), {
            isAxiosError: true, response: { status: 409, data: { code: 'PAPER_LIBRARY_CONFLICT', message: '论文已更新' } },
        }));
        fireEvent.click(confirm);
        expect(await within(dialog).findByRole('alert')).toHaveTextContent('继续关联');
        expect(confirm).toBeDisabled();
        expect(upload).toHaveBeenCalledOnce();
    });
    it("reuses a confirmed upload if saving its paper snapshot fails and is retried", async () => {
        const upload = vi.fn().mockResolvedValue("one-uploaded-document");
        vi.mocked(paperFromPdf).mockResolvedValueOnce(makePaper("new-pdf", "Retry PDF", null));
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog("直接上传", "上传文献");
        fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, { target: { files: [new File(["%PDF-1.7 pdf"], "retry.pdf")] } });
        const confirm = await within(dialog).findByRole("button", { name: "加入论文库" });
        vi.mocked(confirmLibraryPdf).mockRejectedValueOnce(new Error("数据库保存失败"));
        fireEvent.click(confirm);
        expect(await within(dialog).findByRole("alert")).toHaveTextContent("数据库保存失败");
        expect(upload).toHaveBeenCalledOnce();
        await waitFor(() => expect(confirm).toBeEnabled());
        fireEvent.click(confirm);
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(upload).toHaveBeenCalledOnce();
        expect(readLibrary(datasetId).attachments.find((item) => item.paperId === "new-pdf")?.contentRef).toBe("one-uploaded-document");
    });
    it("keeps the PDF choice and shows the name conflict when task creation fails", async () => {
        const upload = vi.fn().mockRejectedValue(Object.assign(new Error("Request failed with status code 400"), {
            response: { data: { code: 2000203, message: "Invalid request", data: { detail: "target already contains this name" } } },
        }));
        vi.mocked(paperFromPdf).mockResolvedValueOnce(makePaper("new-pdf", "Conflict PDF", null));
        await renderLibrary({ onUploadPdf: upload });
        const dialog = await openImportDialog("直接上传", "上传文献");
        fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, { target: { files: [new File(["%PDF-1.7"], "conflict.pdf", { type: "application/pdf" })] } });
        const confirm = await within(dialog).findByRole("button", { name: "加入论文库" });
        fireEvent.click(confirm);
        expect(await within(dialog).findByRole("alert")).toHaveTextContent("同名");
        expect(within(dialog).getAllByText("Conflict PDF").length).toBeGreaterThan(0);
        expect(confirm).toBeEnabled();
        expect(upload).toHaveBeenCalledOnce();
    });
    it("protects an edit draft while saving and restores editing after a failed write", async () => {
        let fail!: (error: Error) => void;
        const patch = vi.mocked(patchLibraryPaper).getMockImplementation()!;
        vi.mocked(patchLibraryPaper).mockImplementation(async (...args) => {
            if (args[2].metadata && !fail) return new Promise((_, reject) => { fail = reject; });
            return patch(...args);
        });
        await renderLibrary();
        const notificationButton = libraryTools().getByRole("button", { name: /^通知：/ });
        fireEvent.mouseEnter(screen.getByRole("button", { name: "Folder paper 的更多操作" }));
        fireEvent.click(await screen.findByRole("menuitem", { name: "查看详情" }));
        const dialog = await screen.findByRole("dialog", { name: "文献详情" });
        const details = within(dialog);
        fireEvent.click(details.getByRole("tab", { name: /^笔记/ }));
        fireEvent.click(details.getByRole("button", { name: "编辑题录" }));
        const titleInput = details.getByLabelText("题名");
        const saveButton = details.getByRole("button", { name: "保存" });
        const closeButton = details.getByRole("button", { name: "关闭" });
        fireEvent.change(titleInput, { target: { value: "Keep this draft" } });
        fireEvent.click(saveButton);
        await waitFor(() => expect(vi.mocked(patchLibraryPaper).mock.calls.filter(([, , patch]) => patch.metadata)).toHaveLength(1));
        for (const input of details.getAllByRole("textbox"))
            expect(input).toBeDisabled();
        expect(closeButton).toBeDisabled();
        fireEvent.click(dialog.parentElement!);
        expect(dialog).toBeInTheDocument();
        await act(async () => fail(new Error("服务器保存失败")));
        expect(titleInput).toHaveValue("Keep this draft");
        expect(titleInput).toBeEnabled();
        expect(closeButton).toBeEnabled();
        expect(details.getByText(/修改尚未保存/)).toBeInTheDocument();
        fireEvent.click(details.getByRole("tab", { name: /^附件/ }));
        expect(await screen.findByText("请先保存题录或取消编辑，再切换标签页。")).toBeVisible();
        expect(details.getByRole("tab", { name: "概览" })).toHaveAttribute("aria-selected", "true");
        expect(titleInput).toHaveValue("Keep this draft");
        await act(async () => fireEvent.focus(window));
        expect(notificationButton).toBeInTheDocument();
        expect(notificationButton).toHaveAccessibleName(/通知：.*1 条待处理/);
        fireEvent.click(saveButton);
        await waitFor(() => {
            expect(notificationButton).toBeInTheDocument();
            expect(notificationButton).toHaveAccessibleName(/通知：.*0 条待处理/);
        });
        expect(readLibrary(datasetId).papers[0].metadata.title).toBe("Keep this draft");
        fireEvent.click(details.getByRole("tab", { name: /^附件/ }));
        expect(details.getByRole("tab", { name: /^附件/ })).toHaveAttribute("aria-selected", "true");
    });
    it("honors reader access and never writes an arXiv synchronization snapshot", async () => {
        mockReload({ data: readLibrary(datasetId), canWrite: false });
        await renderLibrary();
        expect(screen.getByRole("heading", { name: "Folder paper" })).toBeInTheDocument();
        expect(browse().getByRole("button", { name: /导入/ })).toBeDisabled();
        expect(browse().getByRole("button", { name: "新建顶层文件夹" })).toBeDisabled();
        expect(within(screen.getByRole("heading", { name: "Folder paper" }).parentElement!).getByRole("button", { name: /取消收藏|取消收藏|paperTasks.unmarkImportant/ })).toBeEnabled();
        expect(screen.getByRole("alert")).toHaveTextContent("只读");
        expect(confirmLibraryPdf).not.toHaveBeenCalled();
    });
    it("keeps the personal mark and shared metadata when a star update fails", async () => {
        const before = readLibrary(datasetId);
        vi.mocked(setPaperImportance).mockRejectedValueOnce(new Error('temporarily unavailable'));
        const error = vi.spyOn(message, 'error');
        await renderLibrary();
        const star = within(screen.getByRole('heading', { name: 'Folder paper' }).parentElement!).getByRole('button', { name: /取消收藏|paperTasks.unmarkImportant/ });
        await act(async () => fireEvent.click(star));
        await waitFor(() => expect(screen.getByRole('button', { name: /通知：.*1 条待处理/ })).toBeInTheDocument());
        expect(error).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole('button', { name: /^通知：/ }));
        expect(await screen.findByText('temporarily unavailable')).toBeInTheDocument();
        expect(readLibrary(datasetId).papers[0].important).toBe(true);
        expect(star).toHaveAttribute('aria-pressed', 'true');
        expect(readLibrary(datasetId)).toEqual(before);
        expect(confirmLibraryPdf).not.toHaveBeenCalled();
    });
});

it('does not show missing bibliography prompts in the paper list', async () => {
    const data = readLibrary(datasetId);
    data.papers[0].metadata.authors = [];
    data.papers[0].metadata.year = 0;
    data.papers[0].metadata.venue = '';
    data.papers[0].incomplete = true;
    writeLibrary(datasetId, data);
    await renderLibrary();
    const row = (await screen.findByRole('heading', { name: 'Folder paper' })).closest('tr')!;
    expect(within(row).getByText('作者待补全')).toBeInTheDocument();
    expect(within(row).queryByRole('button', { name: '待补全论文题名' })).not.toBeInTheDocument();
    expect(within(row).queryByText('年份待补全')).not.toBeInTheDocument();
    expect(within(row).queryByText('期刊／会议待补全')).not.toBeInTheDocument();
    expect(within(row).queryByRole('button', { name: '题录待补全' })).not.toBeInTheDocument();
    expect(row.querySelector('.paper-library-meta')).not.toBeInTheDocument();
});

describe('DOI import workflow', () => {
    const metadata: ImportPreviewItem = { work_id: 'doi-work', title: 'DOI preview paper', doi: '10.1234/example', disposition: 'metadata_only', fulltext_candidates: [], preview_token: 'metadata-receipt', presence: { status: 'absent', current_dataset: [], other_datasets: [], importing: false, coverage_complete: true } };
    it('saves metadata while PDF lookup is pending and ignores its late result', async () => {
        let finishPDF!: (item: ImportPreviewItem) => void;
        vi.mocked(previewPaperLink).mockResolvedValue(metadata);
        vi.mocked(previewPaperPDF).mockReturnValue(new Promise(resolve => { finishPDF = resolve; }));
        vi.mocked(importPaperLink).mockResolvedValue({ batch_id: 'batch' });
        await renderLibrary();
        const dialog = await openImportDialog('链接', '通过链接导入');
        fireEvent.change(within(dialog).getByRole('textbox', { name: /链接或标识符/ }), { target: { value: '10.1234/example' } });
        fireEvent.click(within(dialog).getByRole('button', { name: '查找文献' }));
        const save = await within(dialog).findByRole('button', { name: '立即加入文献库' });
        expect(save).toBeEnabled();
        fireEvent.click(save);
        await waitFor(() => expect(importPaperLink).toHaveBeenCalledWith(datasetId, expect.objectContaining({ preview_token: 'metadata-receipt', fulltext_candidates: [] }), expect.any(String), null, true));
        await waitFor(() => expect(screen.queryByRole('dialog', { name: '通过链接导入' })).not.toBeInTheDocument());
        await act(async () => { finishPDF({ ...metadata, preview_token: 'late-pdf-receipt' }); });
        expect(screen.queryByRole('dialog', { name: '通过链接导入' })).not.toBeInTheDocument();
        expect(importPaperLink).toHaveBeenCalledTimes(1);
    });
    it('shows actual request stages and retains an explicit metadata-only save after PDF timeout', async () => {
        let resolveMetadata!: (item: ImportPreviewItem) => void;
        let rejectPDF!: (error: Error) => void;
        vi.mocked(previewPaperLink).mockReturnValue(new Promise(resolve => { resolveMetadata = resolve; }));
        vi.mocked(previewPaperPDF).mockReturnValue(new Promise((_, reject) => { rejectPDF = reject; }));
        vi.mocked(importPaperLink).mockResolvedValue({ batch_id: 'batch' });
        await renderLibrary();
        const dialog = await openImportDialog('链接', '通过链接导入');
        fireEvent.change(within(dialog).getByRole('textbox', { name: /链接或标识符/ }), { target: { value: '10.1234/example' } });
        fireEvent.click(within(dialog).getByRole('button', { name: '查找文献' }));
        expect(await within(dialog).findByText('正在查询题名、作者与出版信息…')).toBeInTheDocument();
        expect(previewPaperPDF).not.toHaveBeenCalled();
        await act(async () => { resolveMetadata(metadata); });
        expect(within(dialog).getByText(/正在检查开放来源/)).toBeInTheDocument();
        expect(previewPaperLink).toHaveBeenCalledWith('10.1234/example', datasetId, true, false);
        expect(previewPaperPDF).toHaveBeenCalledWith('doi-work', datasetId);
        await act(async () => { rejectPDF(new Error('PDF lookup timeout')); });
        expect(within(dialog).getByText('PDF lookup timeout')).toBeInTheDocument();
        expect(within(dialog).getByText(/未找到可用 PDF/)).toBeInTheDocument();
        expect(importPaperLink).not.toHaveBeenCalled();
        fireEvent.click(within(dialog).getByRole('button', { name: '加入文献库' }));
        await waitFor(() => expect(importPaperLink).toHaveBeenCalledWith(datasetId, expect.objectContaining({ preview_token: 'metadata-receipt', fulltext_candidates: [] }), expect.any(String), null, true));
    });
    it('does not show success or offer saving when metadata lookup fails', async () => {
        vi.mocked(previewPaperLink).mockRejectedValue(new Error('Crossref HTTP 503'));
        await renderLibrary();
        const dialog = await openImportDialog('链接', '通过链接导入');
        fireEvent.change(within(dialog).getByRole('textbox', { name: /链接或标识符/ }), { target: { value: '10.1234/example' } });
        fireEvent.click(within(dialog).getByRole('button', { name: '查找文献' }));
        expect(await within(dialog).findByText('当前步骤失败，请查看错误详情后重试。')).toBeInTheDocument();
        expect(previewPaperPDF).not.toHaveBeenCalled();
        expect(within(dialog).queryByRole('button', { name: '加入文献库' })).not.toBeInTheDocument();
        expect(importPaperLink).not.toHaveBeenCalled();
    });
});

it('bounds mounted paper rows and preserves selections when paging', async () => {
    const data = readLibrary(datasetId);
    data.attachments = [];
    data.papers = Array.from({ length: 52 }, (_, i) => makePaper(`paged-${i}`, `Paged ${String(i).padStart(2, '0')}`, null, false));
    writeLibrary(datasetId, data);
    await renderLibrary();
    const table = screen.getByRole('table', { name: '论文列表' });
    expect(within(table).getAllByRole('row')).toHaveLength(51);
    fireEvent.click(screen.getByRole('checkbox', { name: '选择 Paged 00' }));
    fireEvent.click(document.querySelector('.paper-library-pagination .ant-pagination-next')!);
    expect(within(table).getAllByRole('row')).toHaveLength(3);
    expect(screen.getByRole('heading', { name: 'Paged 51' })).toBeInTheDocument();
    fireEvent.click(document.querySelector('.paper-library-pagination .ant-pagination-prev')!);
    expect(screen.getByRole('checkbox', { name: '选择 Paged 00' })).toBeChecked();
});

it('keeps import enabled while a background refresh is pending', async () => {
  await renderLibrary();
  let finish!: (value: ReturnType<typeof snapshot>) => void;
  vi.mocked(loadPersistedPaperLibrary).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  await act(async () => fireEvent(window, new Event('online')));
  expect(browse().getByRole('button', { name: /导入/ })).toBeEnabled();
  fireEvent.click(browse().getByRole('button', { name: /导入/ }));
  expect(await screen.findByRole('menuitem', { name: /直接上传/ })).toBeInTheDocument();
  await act(async () => finish(snapshot(readLibrary(datasetId))));
});
it('deduplicates immediate focus and visibility refreshes', async () => {
  await renderLibrary();
  await act(async () => { fireEvent.focus(window); fireEvent(document, new Event('visibilitychange')); });
  expect(loadPersistedPaperLibrary).toHaveBeenCalledOnce();
});
it('opens the PDF using app navigation instead of document navigation', async () => {
  const open = vi.fn();
  await renderLibrary({ onOpenAttachment: open });
  fireEvent.click(screen.getByRole('link', { name: 'Folder paper' }));
  expect(open).toHaveBeenCalledOnce();
  await waitFor(() => expect(readLibrary(datasetId).papers[0].status).toBe('reading'));
});

it('never exposes an old snapshot before access is rechecked or after revocation', async () => {
  const mounted = await renderLibrary();
  mounted.unmount();
  let deny!: (reason: unknown) => void;
  vi.mocked(loadPersistedPaperLibrary).mockImplementationOnce(() => new Promise((_, reject) => { deny = reject; }));
  await renderLibrary();
  expect(screen.queryByRole('heading', { name: 'Folder paper' })).toBeNull();
  expect(screen.getByText('正在加载文献…')).toBeInTheDocument();
  await act(async () => deny({ response: { status: 403 } }));
  expect(screen.getByText('当前无法访问此论文集')).toBeVisible();
  expect(screen.queryByText('Folder paper')).toBeNull();
});

it('closes open details and removes note text on a denied refresh', async () => {
  await renderLibrary();
  fireEvent.mouseEnter(screen.getByRole('button', {name: 'Folder paper 的更多操作'}));
  fireEvent.click(await screen.findByRole('menuitem', {name: '查看详情'}));
  expect(await screen.findByRole('dialog', { name: '文献详情' })).toBeVisible();
  vi.mocked(loadPersistedPaperLibrary).mockRejectedValueOnce({ response: { status: 403 } });
  fireEvent(window, new Event('online'));
  expect(await screen.findByText('当前无法访问此论文集')).toBeVisible();
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(screen.queryByText('Folder paper')).toBeNull();
});

it('persists corrected PDF metadata from the confirmation form', async () => {
    const upload = vi.fn().mockResolvedValue('corrected-pdf-document');
    vi.mocked(paperFromPdf).mockResolvedValueOnce(makePaper('corrected-pdf', 'Recognized PDF', null));
    await renderLibrary({ onUploadPdf: upload });
    const dialog = await openImportDialog('直接上传', '上传文献');
    fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, { target: { files: [new File(['%PDF-1.7 pdf'], 'corrected.pdf')] } });
    await within(dialog).findByRole('textbox', { name: '题名' });
    openUploadDetail(dialog);
    const title = await within(dialog).findByRole('textbox', { name: '题名' });
    fireEvent.change(title, { target: { value: '' } });
    expect(within(dialog).getByRole('button', { name: '加入论文库' })).toBeEnabled();
    fireEvent.change(title, { target: { value: '  Corrected system card  ' } });
    fireEvent.change(within(dialog).getByRole('textbox', { name: '作者（分号分隔）' }), { target: { value: 'OpenAI; Research' } });
    fireEvent.click(within(dialog).getByRole('button', { name: '加入论文库' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(upload).toHaveBeenCalledWith(expect.any(File), expect.objectContaining({
        title: 'Corrected system card',
        paper: expect.objectContaining({ metadata: expect.objectContaining({ title: 'Corrected system card' }) }),
    }));
    expect(readLibrary(datasetId).papers.find(paper => paper.id === 'corrected-pdf')?.metadata).toMatchObject({ title: 'Corrected system card', authors: ['OpenAI', 'Research'] });
});

it('keeps PDF identifiers outside the title and author confirmation form', async () => {
    vi.mocked(paperFromPdf).mockResolvedValueOnce(makePaper('verified-pdf', 'Verified PDF', null));
    await renderLibrary();
    const dialog = await openImportDialog('直接上传', '上传文献');
    fireEvent.change(dialog.querySelector<HTMLInputElement>('input[type="file"]')!, {
        target: { files: [new File(['%PDF-1.7 pdf'], 'verified.pdf')] },
    });
    await within(dialog).findByRole('textbox', { name: '题名' });
    openUploadDetail(dialog);
    await within(dialog).findByRole('textbox', { name: '题名' });
    expect(within(dialog).queryByRole('textbox', { name: 'DOI' })).not.toBeInTheDocument();
});

it('keeps bulk actions scoped to the page unless explicitly expanded, and clears on search', async () => {
    const data = seedLibrary();
    data.papers.push(...Array.from({ length: 48 }, (_, i) => makePaper('extra-' + i, 'Test ' + i, null)));
    writeLibrary(datasetId, data);
    await renderLibrary();
    fireEvent.click(screen.getByRole('checkbox', { name: '选择本页全部论文' }));
    const region = screen.getByRole('region', { name: '已选论文' });
    expect(region).toHaveTextContent('已选 50 篇');
    fireEvent.click(within(region).getByRole('button', { name: '选择全部 51 篇' }));
    expect(region).toHaveTextContent('其他页 1 篇');
    fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
    fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), { target: { value: 'missing' } });
    expect(screen.queryByRole('region', { name: '已选论文' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '移除条件 搜索「missing」' }));
    expect(screen.getByRole('checkbox', { name: '选择本页全部论文' })).not.toBeChecked();
});

it('restores the search and scroll after reading, without reviving selected actions', async () => {
    vi.spyOn(AgentAppsAuth, 'getAccessToken').mockReturnValue('reader-return');
    const mounted = await renderLibrary({ onOpenAttachment: vi.fn() });
    fireEvent.click(screen.getByRole('checkbox', { name: '选择本页全部论文' }));
    fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
    fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), { target: { value: 'Folder' } });
    expect(screen.queryByRole('region', { name: '已选论文' })).toBeNull();
    fireEvent.click(screen.getByRole('checkbox', { name: '选择 Folder paper' }));
    document.querySelector('.paper-library-board')!.scrollTop = 130;
    fireEvent.click(screen.getByRole('link', { name: 'Folder paper' }));
    await waitFor(() => expect(readLibrary(datasetId).papers[0].status).toBe('reading'));
    mounted.unmount();
    await renderLibrary();
    expect(screen.getByRole('button', { name: '移除条件 搜索「Folder」' })).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: '已选论文' })).toBeNull();
    expect(document.querySelector('.paper-library-board')!.scrollTop).toBe(130);
});

it('searches linked notes and abstracts on demand and opens the actual matched passage for a reader', async () => {
    const data = readLibrary(datasetId);
    data.papers[0].metadata.abstract = 'Selective scan scheduling';
    data.papers[0].metadata.authors = ['Ada'];
    data.notes.push({ ...data.notes[0], id: 'second-note', content: '复核传输开销' });
    data.notes.push({ ...data.notes[0], id: 'foreign-note', paperId: 'b', content: '其他论文的笔记' });
    data.papers[0].noteIds.push('second-note', 'foreign-note');
    mockReload({ data, canWrite: false });
    await renderLibrary();
    fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
    fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), { target: { value: 'Ada scan 传输' } });
    expect(screen.queryByText('Folder paper')).toBeNull();
    fireEvent.click(screen.getByRole('checkbox', { name: '含摘要和笔记' }));
    expect(screen.getByText('Folder paper')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: /笔记.*传输/ }));
    const drawer = await screen.findByRole('dialog', { name: '文献详情' });
    expect(drawer.querySelector('mark')).toHaveTextContent('传输');
    expect(drawer).not.toHaveTextContent('其他论文的笔记');
    expect(within(drawer).getByRole('button', { name: '添加笔记' })).toBeDisabled();
    fireEvent.click(within(drawer).getByRole('button', { name: '关闭' }));
    fireEvent.click(screen.getByRole('button', { name: /摘要.*scan/ }));
    expect((await screen.findByRole('dialog', { name: '文献详情' })).querySelector('dd mark')).toHaveTextContent('scan');
});

it('rechecks access before restoring note search and clears the content scope with the query', async () => {
    vi.spyOn(AgentAppsAuth, 'getAccessToken').mockReturnValue('note-scope-session');
    const mounted = await renderLibrary({ onOpenAttachment: vi.fn() });
    fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
    fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), { target: { value: 'Keep' } });
    fireEvent.click(screen.getByRole('checkbox', { name: '含摘要和笔记' }));
    fireEvent.click(screen.getByRole('link', { name: 'Folder paper' }));
    mounted.unmount();
    let finish!: (value: ReturnType<typeof snapshot>) => void;
    vi.mocked(loadPersistedPaperLibrary).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    await renderLibrary();
    expect(screen.queryByText('Keep')).toBeNull();
    expect(screen.queryByRole('checkbox', { name: '含摘要和笔记' })).toBeNull();
    await act(async () => finish(snapshot(readLibrary(datasetId))));
    expect(screen.getByRole('checkbox', { name: '含摘要和笔记' })).toBeChecked();
    expect(screen.getByText('Keep')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: '移除条件 搜索「Keep」' }));
    fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
    fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), { target: { value: 'Keep' } });
    expect(screen.getByRole('checkbox', { name: '含摘要和笔记' })).not.toBeChecked();
    expect(screen.queryByText('Folder paper')).toBeNull();
});

it('can reveal another note containing the same word as an abstract and earlier note', async () => {
    const data = readLibrary(datasetId);
    data.papers[0].metadata.abstract = 'Keep examples';
    data.notes.push({ ...data.notes[0], id: 'next', content: 'Keep more details' });
    data.papers[0].noteIds.push('next');
    writeLibrary(datasetId, data);
    await renderLibrary();
    fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
    fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), { target: { value: 'Keep' } });
    fireEvent.click(screen.getByRole('checkbox', { name: '含摘要和笔记' }));
    fireEvent.click(screen.getByRole('button', { name: '展开其余 1 条摘录' }));
    fireEvent.click(screen.getByRole('button', { name: /笔记.*more details/ }));
    const drawer = await screen.findByRole('dialog', { name: '文献详情' });
    expect(drawer.querySelector('mark')?.parentElement).toHaveTextContent('Keep more details');
});

it('stops the batch at the first access denial and verifies library access again', async () => {
    await renderLibrary();
    const denial = {response:{status:403}};
    vi.mocked(patchLibraryPaper).mockRejectedValueOnce(denial);
    vi.mocked(loadPersistedPaperLibrary).mockRejectedValueOnce(denial);
    fireEvent.click(screen.getByRole('checkbox', { name: '选择本页全部论文' }));
    fireEvent.click(within(screen.getByRole('region', { name: '已选论文' })).getByRole('button', { name: /阅读状态/ }));
    fireEvent.click(await screen.findByRole('menuitem', { name: '标为已读' }));
    expect(await screen.findByText('当前无法访问此论文集')).toBeVisible();
    expect(patchLibraryPaper).toHaveBeenCalledTimes(1);
});

describe('paper list density', () => {
    const toggle = () => screen.getByRole('button', { name: '紧凑列表' });
    it('preserves selection, long titles, author disclosure and reading controls when toggled', async () => {
        const data = readLibrary(datasetId);
        const title = 'Detailed evidence for '.repeat(8).trim();
        data.papers[0].metadata.title = title;
        data.papers[0].metadata.authors = ['Alpha', 'Bravo', 'Charlie', 'Delta'];
        writeLibrary(datasetId, data);
        await renderLibrary();
        const check = screen.getByRole('checkbox', { name: '选择 ' + title });
        const board = check.closest('.paper-library-board');
        expect(toggle()).toHaveAttribute('aria-pressed', 'false');
        expect(board).toHaveAttribute('data-density', 'standard');
        fireEvent.click(check);
        fireEvent.click(toggle());
        expect(board).toHaveAttribute('data-density', 'compact');
        expect(check).toBeChecked();
        expect(screen.getByText(title, { selector: '.paper-library-title-button' })).toBeVisible();
        expect(screen.getByRole('combobox', { name: title + ' 的阅读状态' })).toBeEnabled();
        fireEvent.click(screen.getByRole('button', { name: '查看全部 4 位作者' }));
        const authors = within(await screen.findByRole('dialog', { name: '全部作者' }));
        await waitFor(() => expect(authors.getByText('Delta')).toBeVisible());
        fireEvent.click(screen.getByRole('button', { name: '关闭作者名单' }));
        fireEvent.click(toggle());
        expect(board).toHaveAttribute('data-density', 'standard');
        expect(check).toBeChecked();
        expect(patchLibraryPaper).not.toHaveBeenCalled();
    });
    it('remembers density across mounts in both directions', async () => {
        const first = await renderLibrary();
        fireEvent.click(toggle());
        first.unmount();
        const next = await renderLibrary();
        expect(toggle()).toHaveAttribute('aria-pressed', 'true');
        fireEvent.click(toggle());
        next.unmount();
        await renderLibrary();
        expect(toggle()).toHaveAttribute('aria-pressed', 'false');
    });
    it('keeps toggling when browser storage is unavailable', async () => {
        const get = localStorage.getItem.bind(localStorage);
        const set = localStorage.setItem.bind(localStorage);
        const read = vi.spyOn(localStorage, 'getItem').mockImplementation(key => {
            if (key === 'lazymind:paper-library:density') throw new DOMException('blocked', 'SecurityError');
            return get(key);
        });
        const write = vi.spyOn(localStorage, 'setItem').mockImplementation((key, value) => {
            if (key === 'lazymind:paper-library:density') throw new DOMException('blocked', 'SecurityError');
            set(key, value);
        });
        await renderLibrary();
        expect(read).toHaveBeenCalledWith('lazymind:paper-library:density');
        expect(toggle()).toHaveAttribute('aria-pressed', 'false');
        fireEvent.click(toggle());
        expect(toggle()).toHaveAttribute('aria-pressed', 'true');
        expect(write).toHaveBeenCalledWith('lazymind:paper-library:density', 'compact');
        fireEvent.click(toggle());
        expect(toggle()).toHaveAttribute('aria-pressed', 'false');
    });
});

describe('summary list and complete content', () => {
    const list = () => {
        const data = readLibrary(datasetId);
        data.notes = [];
        data.papers.forEach(p => { delete p.metadata.abstract; });
        return { ...snapshot(data), summaryOnly: true as const };
    };
    function deferFull() {
        let finish!: (saved: ReturnType<typeof snapshot>) => void;
        vi.mocked(loadPersistedPaperLibrary).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
        return async (saved = snapshot(readLibrary(datasetId))) => act(async () => finish(saved));
    }
    it('keeps direct PDF links and note counts usable without hydrating the list', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list());
        const open = vi.fn();
        await renderLibrary({onOpenAttachment: open});
        expect(vi.mocked(loadPersistedPaperLibrary).mock.calls[0][3]).toBe(true);
        expect(screen.getByRole('button', {name: '1 条笔记'})).toBeVisible();
        await act(async () => { fireEvent.click(screen.getByRole('link', {name: 'Folder paper'})); });
        expect(open).toHaveBeenCalledWith('stored-pdf-a');
        expect(loadPersistedPaperLibrary).toHaveBeenCalledOnce();
    });
    it('opens only the latest detail after one complete read and keeps the abstract and latest revision on edit', async () => {
        const full = readLibrary(datasetId);
        full.papers[0].metadata.abstract = 'Preserve the complete abstract';
        full.papers[0].revision = 8;
        full.papers.forEach(p => {p.status = 'read';});
        writeLibrary(datasetId, full);
        const first = list();
        first.data.papers[0].revision = 6;
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(first);
        await renderLibrary();
        const finish = deferFull();
        fireEvent.click(screen.getByRole('button', {name: 'Other favorite'}));
        fireEvent.click(screen.getByRole('button', {name: 'Folder paper'}));
        expect(screen.queryByRole('dialog', { name: '文献详情' })).toBeNull();
        expect(screen.getByText('正在加载摘要、笔记和批注…')).toBeVisible();
        expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(2);
        expect(vi.mocked(loadPersistedPaperLibrary).mock.calls[1][3]).toBe(false);
        await finish();
        const detail = within(await screen.findByRole('dialog', {name: '文献详情'}));
        expect(detail.getByText('Preserve the complete abstract')).toBeVisible();
        fireEvent.click(detail.getByRole('button', {name: '编辑题录'}));
        fireEvent.change(detail.getByLabelText('题名'), {target: {value: 'Updated title'}});
        fireEvent.click(detail.getByRole('button', {name: '保存'}));
        await waitFor(() => expect(patchLibraryPaper).toHaveBeenCalledWith(datasetId, expect.objectContaining({revision: 8}), expect.objectContaining({
            metadata: expect.objectContaining({title: 'Updated title', abstract: 'Preserve the complete abstract'}),
        })));
        await waitFor(() => expect(detail.getByRole('heading', {name: 'Updated title'})).toBeVisible());
        const calls = vi.mocked(loadPersistedPaperLibrary).mock.calls.length;
        fireEvent(window, new Event('online'));
        await waitFor(() => expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(calls + 1));
        expect(vi.mocked(loadPersistedPaperLibrary).mock.calls.at(-1)?.[3]).toBe(false);
    });
    it('waits out a list refresh and does not show a false zero while loading notes', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list());
        await renderLibrary();
        const finishList = deferFull();
        fireEvent(window, new Event('online'));
        fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
        fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), {target: {value: 'Keep'}});
        fireEvent.click(screen.getByRole('checkbox', {name: '含摘要和笔记'}));
        expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(2);
        const finish = deferFull();
        await finishList(list());
        expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(3);
        expect(vi.mocked(loadPersistedPaperLibrary).mock.calls[2][3]).toBe(false);
        expect(screen.queryByText('0 篇')).toBeNull();
        expect(screen.queryByText(/没有符合条件的论文/)).toBeNull();
        expect(screen.getByRole('checkbox', {name:'选择本页全部论文'})).toBeDisabled();
        await finish();
        expect(screen.getByText('Keep')).toBeVisible();
        expect(screen.getByText('Folder paper')).toBeVisible();
        expect(screen.getByText('1 篇')).toBeVisible();
    });
    it('never mounts editors from a failed read and retries the same detail without writing the summary', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list()).mockRejectedValueOnce(new Error('offline'));
        await renderLibrary();
        fireEvent.click(screen.getByRole('button', {name: '1 条笔记'}));
        expect(await screen.findByText(/摘要、笔记和批注加载失败/)).toBeVisible();
        expect(screen.queryByRole('dialog', { name: '文献详情' })).toBeNull();
        expect(patchLibraryPaper).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole('button', {name: '重试'}));
        const drawer = within(await screen.findByRole('dialog', {name: '文献详情'}));
        expect(drawer.getByText('Keep these notes')).toBeVisible();
    });
    it('ignores a delayed full response after a switch and starts the next library in list mode', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list());
        const mounted = await renderLibrary();
        const finish = deferFull();
        fireEvent.click(screen.getByRole('button', {name: '1 条笔记'}));
        mounted.rerender(<PaperLibrary datasetId="another"/>);
        await finish();
        expect(screen.queryByRole('dialog', { name: '文献详情' })).toBeNull();
        expect(screen.queryByText('Folder paper')).toBeNull();
        expect(vi.mocked(loadPersistedPaperLibrary).mock.calls.at(-1)?.[3]).toBe(true);
    });

    it.each([
        ['直接上传', '上传文献'], ['恢复文献库备份', '恢复文献库备份'], ['从 Zotero 导入', '从 Zotero 导入'],
    ])('requires full content before opening %s', async (method, heading) => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list());
        await renderLibrary();
        const finish = deferFull();
        fireEvent.click(browse().getByRole('button', {name: /导入/}));
        fireEvent.click(await screen.findByRole('menuitem', {name: new RegExp(method)}));
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(vi.mocked(loadPersistedPaperLibrary).mock.calls[1][3]).toBe(false);
        await finish();
        expect(await screen.findByRole('dialog')).toHaveTextContent(heading);
    });
    it('keeps a newer DOI draft when a queued upload finishes loading', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list());
        await renderLibrary();
        const finish = deferFull();
        fireEvent.click(browse().getByRole('button', {name: /导入/}));
        fireEvent.click(await screen.findByRole('menuitem', {name: /直接上传/}));
        await screen.findByText('正在加载摘要、笔记和批注…');
        const dialog = await openImportDialog('DOI', '通过链接导入');
        fireEvent.change(within(dialog).getByRole('textbox'), {target: {value: '10.1234/draft'}});
        await finish();
        expect(screen.getByDisplayValue('10.1234/draft')).toBeInTheDocument();
        expect(screen.queryByRole('dialog', {name: '上传文献'})).toBeNull();
        expect(importLibraryPapers).not.toHaveBeenCalled();
    });
    it('cancels pending details before opening a bibliography form', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list());
        await renderLibrary();
        const finish = deferFull();
        fireEvent.click(screen.getByRole('button', {name: '1 条笔记'}));
        await screen.findByText('正在加载摘要、笔记和批注…');
        await openImportDialog('BibTeX', '导入文献题录');
        await finish();
        expect(screen.getByRole('dialog', {name: '导入文献题录'})).toBeInTheDocument();
        expect(screen.queryByRole('dialog', {name: '文献详情'})).toBeNull();
        expect(patchLibraryPaper).not.toHaveBeenCalled();
    });
    it.each([true, false])('rechecks access when automatic reading status is denied (read allowed: %s)', async allowed => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list());
        vi.mocked(patchLibraryPaper).mockRejectedValueOnce({response: {status: 403}});
        await renderLibrary();
        const finish = deferFull();
        if (!allowed) vi.mocked(loadPersistedPaperLibrary).mockRejectedValueOnce({response: {status: 403}});
        fireEvent.click(screen.getByRole('button', {name: '1 条笔记'}));
        await finish();
        await waitFor(() => expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(3));
        expect(patchLibraryPaper).toHaveBeenCalledOnce();
        if (allowed) {
            expect(await screen.findByText('Keep these notes')).toBeInTheDocument();
        } else {
            expect(await screen.findByText('当前无法访问此论文集')).toBeVisible();
            expect(screen.queryByText('Keep these notes')).toBeNull();
            expect(screen.queryByRole('dialog')).toBeNull();
        }
    });
    it('cancels a queued editor when the complete read loses access', async () => {
        vi.mocked(loadPersistedPaperLibrary).mockResolvedValueOnce(list()).mockRejectedValueOnce({response:{status:403}});
        await renderLibrary();
        fireEvent.click(screen.getByRole('button', {name:'Folder paper'}));
        expect(await screen.findByText('当前无法访问此论文集')).toBeVisible();
        expect(screen.queryByText('Folder paper')).toBeNull();
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(patchLibraryPaper).not.toHaveBeenCalled();
        expect(loadPersistedPaperLibrary).toHaveBeenCalledTimes(2);
    });
});

it('finds a reader quote on demand and reopens its exact attachment without requiring write access', async () => {
    const data = readLibrary(datasetId);
    data.notes[0].source = { attachmentId: data.attachments[0].id, page: 15, quote: 'relative to FasterMoE' };
    mockReload({ data, canWrite: false });
    await renderLibrary();
    fireEvent.click(libraryTools().getByRole('button', { name: '搜索' }));
    fireEvent.change(screen.getByRole('textbox', { name: '搜索文献' }), { target: { value: 'FasterMoE' } });
    expect(screen.queryByText('Folder paper')).toBeNull();
    fireEvent.click(screen.getByRole('checkbox', { name: '含摘要和笔记' }));
    fireEvent.click(await screen.findByRole('button', { name: /原文摘录.*FasterMoE/ }));
    const drawer = await screen.findByRole('dialog', { name: '文献详情' });
    expect(drawer.querySelector('blockquote mark')).toHaveTextContent('FasterMoE');
    expect(within(drawer).getByRole('link', { name: /第 15 页/ })).toHaveAttribute('href',
        `/lib/knowledge/knowledge/${encodeURIComponent(datasetId)}/stored-pdf-a?evidencePage=15`);
    expect(within(drawer).getByRole('button', { name: '添加笔记' })).toBeDisabled();
});
