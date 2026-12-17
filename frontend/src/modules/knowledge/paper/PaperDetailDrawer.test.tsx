import { libraryFixture, paperFixture } from "./__tests__/fixtures";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { ConfigProvider } from 'antd';
import { afterEach, describe, expect, it, vi } from 'vitest';
import PaperDetailDrawer from './PaperDetailDrawer';
import { recognizeAttachment } from './attachmentPdf';
import { getBibliographyCompletion, retryBibliographyCompletion } from '../api/academicReferences';
vi.mock('./attachmentPdf', () => ({ recognizeAttachment: vi.fn() }));
vi.mock('../api/academicReferences', () => ({ getBibliographyCompletion: vi.fn().mockResolvedValue({status:'idle',task_name:'补充完整题录'}), retryBibliographyCompletion: vi.fn() }));
vi.mock('./PaperAttachmentPreview', () => ({ default: ({ attachment }: { attachment: { name: string } }) => <div aria-label="附件预览">{attachment.name}</div> }));
const fixture=()=>libraryFixture({papers:[paperFixture({metadata:{year:2026}})]});
afterEach(cleanup);
describe('durable paper notes', () => {
    it('offers PDF association from the paper details', () => {
        const data = fixture(), onAddPdf = vi.fn();
        render(<PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} onAddPdf={onAddPdf} onClose={vi.fn()} onAddNote={vi.fn()}/>);
        const actions = screen.getByRole('dialog', {name:'文献详情'}).querySelector<HTMLElement>('.paper-detail-actions')!;
        fireEvent.click(within(actions).getByRole('button', {name:'添加 PDF'}));
        expect(onAddPdf).toHaveBeenCalledOnce();
    });
    it('shows bibliography failure separately and refreshes the record after retry completes', async () => {
        const data = fixture(), onBibliographyUpdated = vi.fn();
        data.attachments[0].contentRef = 'stored';
        vi.mocked(getBibliographyCompletion).mockResolvedValueOnce({status:'failed',task_name:'补充完整题录',error:'检索超时'});
        vi.mocked(retryBibliographyCompletion).mockResolvedValueOnce({status:'succeeded',task_name:'补充完整题录'});
        render(<PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} onBibliographyUpdated={onBibliographyUpdated} onClose={vi.fn()} onAddNote={vi.fn()}/>);
        expect(await screen.findByRole('status', {name:'补充完整题录'})).toHaveTextContent('补全未完成');
        expect(screen.getByRole('status', {name:'补充完整题录'})).toHaveTextContent('检索超时');
        expect(screen.getByRole('heading', {name:'论文信息'})).toBeVisible();
        fireEvent.click(screen.getByRole('button', {name:'重新补全题录'}));
        await waitFor(() => expect(onBibliographyUpdated).toHaveBeenCalledOnce());
    });
    it('reviews PDF recognition before saving corrections to an existing record', async () => {
        const data = fixture(), current = data.papers[0], onSave = vi.fn().mockResolvedValue(true);
        data.attachments[0].contentRef = 'stored';
        vi.mocked(recognizeAttachment).mockResolvedValue(paperFixture({metadata:{title:'正文题名',authors:['张华'],venue:'',year:0,abstract:'正文摘要'}}));
        render(<PaperDetailDrawer datasetId="library" paper={current} data={data} onSave={onSave} onClose={vi.fn()} onAddNote={vi.fn()}/>);
        fireEvent.click(screen.getByRole('button',{name:'从 PDF 重新识别'}));
        expect(await screen.findByRole('textbox',{name:'题名'})).toHaveValue('正文题名');
        expect(onSave).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole('button',{name:'保存'}));
        await waitFor(() => expect(onSave).toHaveBeenCalledWith(expect.objectContaining({title:'正文题名',authors:'张华',venue:current.metadata.venue,abstract:'正文摘要'})));
    });
    it('keeps the paper import separate from a later PDF and from the selected primary version', () => {
        const data = fixture();
        Object.assign(data.papers[0], { importMethod: 'bibliography', source: 'local', sourceUrl: 'https://publisher.example/record' });
        Object.assign(data.attachments[0], { contentRef: 'uploaded-pdf', importMethod: 'upload', sourceProvider: 'upload', source: 'arxiv' });
        const props = { datasetId: 'library', paper: data.papers[0], data, onClose: vi.fn(), onAddNote: vi.fn() };
        const view = render(<PaperDetailDrawer {...props} />);
        const imported = screen.getByLabelText('论文导入信息');
        expect(imported).toHaveTextContent('题录导入');
        expect(imported).toHaveTextContent('本地');
        expect(within(imported).getByRole('link')).toHaveAttribute('href', 'https://publisher.example/record');
        expect(screen.getByLabelText('主附件来源')).toHaveTextContent('上传 PDF');
        expect(screen.getByLabelText('主附件来源')).toHaveTextContent('本地文件');
        const updated = { ...data, attachments: [{ ...data.attachments[0], importMethod: 'conversation' as const, sourceProvider: 'openalex', sourceUrl: 'https://publisher.example/fulltext.pdf', sourceVersion: 'publishedVersion' }] };
        view.rerender(<PaperDetailDrawer {...props} data={updated} />);
        expect(imported).toHaveTextContent('题录导入');
        const attachment = screen.getByLabelText('主附件来源');
        expect(attachment).toHaveTextContent('对话来源导入');
        expect(attachment).toHaveTextContent('publisher.example');
        expect(attachment).toHaveTextContent('OpenAlex');
        expect(within(attachment).getByRole('link')).toHaveAttribute('href', 'https://publisher.example/fulltext.pdf');
        expect(attachment).not.toHaveTextContent('arXiv');
    });
    it('does not infer a missing paper import or source link from its attachment', () => {
        const data = fixture();
        Object.assign(data.attachments[0], { importMethod: 'link', sourceProvider: 'arxiv', sourceUrl: 'https://arxiv.org/pdf/2106.09685v2' });
        render(<PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} onClose={vi.fn()} onAddNote={vi.fn()} />);
        const imported = screen.getByLabelText('论文导入信息');
        expect(within(imported).getAllByText('未记录')).toHaveLength(3);
        expect(within(imported).queryByRole('link')).not.toBeInTheDocument();
        expect(screen.getByLabelText('主附件来源')).toHaveTextContent('链接导入');
    });
    it.each(['notes', 'attachments'] as const)('opens metadata from %s and requires saving or cancelling before switching tabs', async initialTab => {
        const data = fixture();
        data.attachments[0].contentRef = 'main-document';
        const onSave = vi.fn();
        render(<ConfigProvider theme={{ token: { motion: false } }}><PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} initialTab={initialTab} onClose={vi.fn()} onAddNote={vi.fn()} onSave={onSave} /></ConfigProvider>);
        fireEvent.click(screen.getByRole('button', { name: '编辑题录' }));
        const title = screen.getByRole('textbox', { name: '题名' });
        expect(title).toBeVisible();
        expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true');
        fireEvent.change(title, { target: { value: 'Keep this metadata draft' } });
        for (const name of ['附件 1', '笔记 0', '批注', '关系']) {
            fireEvent.click(screen.getByRole('tab', { name }));
            expect(await screen.findByText('请先保存题录或取消编辑，再切换标签页。')).toBeVisible();
            expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true');
            expect(title).toHaveValue('Keep this metadata draft');
        }
        fireEvent.click(screen.getByRole('button', { name: 'PDF · 1 份，查看附件与版本' }));
        expect(screen.getByRole('tab', { name: '概览' })).toHaveAttribute('aria-selected', 'true');
        expect(onSave).not.toHaveBeenCalled();
        fireEvent.click(within(screen.getByRole('dialog').querySelector('header')!).getByRole('button', { name: '取消编辑' }));
        fireEvent.click(screen.getByRole('tab', { name: '笔记 0' }));
        expect(screen.getByRole('tab', { name: '笔记 0' })).toHaveAttribute('aria-selected', 'true');
        fireEvent.click(screen.getByRole('button', { name: '编辑题录' }));
        expect(screen.getByRole('textbox', { name: '题名' })).toHaveValue(data.papers[0].metadata.title);
    });
    it('saves a selected reading status and prevents changes while saving', async () => {
        const data = fixture();
        let finish!: () => void;
        const onStatusChange = vi.fn(() => new Promise<void>(resolve => { finish = resolve; }));
        const props = { datasetId: 'library', paper: data.papers[0], data, onClose: vi.fn(), onAddNote: vi.fn(), onStatusChange };
        const view = render(<ConfigProvider theme={{ token: { motion: false } }}><PaperDetailDrawer {...props} /></ConfigProvider>);
        const status = screen.getByRole('combobox', { name: '论文阅读状态' });
        fireEvent.mouseDown(status);
        fireEvent.click(screen.getByText('阅读中'));
        expect(onStatusChange).toHaveBeenCalledOnce();
        expect(onStatusChange).toHaveBeenCalledWith('reading');
        expect(status).toBeDisabled();
        await act(async () => finish());
        const updated = { ...data, papers: [{ ...data.papers[0], status: 'reading' as const }] };
        view.rerender(<ConfigProvider theme={{ token: { motion: false } }}><PaperDetailDrawer {...props} data={updated} /></ConfigProvider>);
        expect(status).toBeEnabled();
        expect(within(screen.getByRole('dialog', { name: '文献详情' })).getByText('阅读中')).toBeVisible();
        expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    });
    it('previews versions independently and changes the main reading target only after a primary update', async () => {
        const data = fixture();
        data.attachments[0].contentRef = 'main-document';
        data.attachments.push({ ...data.attachments[0], id: 'older-pdf', contentRef: 'older-document', name: 'Older version.pdf', sourceVersion: 'v1', isPrimary: false });
        data.papers[0].attachmentIds.push('older-pdf');
        const open = vi.fn(), setPrimary = vi.fn().mockResolvedValue(undefined);
        const props = { datasetId: 'library', paper: data.papers[0], data, initialTab: 'attachments' as const, onClose: vi.fn(), onAddNote: vi.fn(), onOpenAttachment: open, onSetPrimaryAttachment: setPrimary };
        const view = render(<PaperDetailDrawer {...props} />);
        fireEvent.change(screen.getByRole('combobox', { name: '选择预览附件与版本' }), { target: { value: 'older-pdf' } });
        expect(screen.getByLabelText('附件预览')).toHaveTextContent('Older version.pdf');
        fireEvent.click(screen.getByRole('button', { name: '阅读此附件' }));
        expect(open).toHaveBeenCalledWith('older-document');
        open.mockClear();
        expect(screen.getByLabelText('附件预览')).toHaveTextContent('Older version.pdf');
        fireEvent.click(screen.getByRole('button', { name: '阅读 PDF' }));
        expect(open).toHaveBeenCalledWith('main-document');
        expect(screen.getByLabelText('附件预览')).toHaveTextContent('Older version.pdf');
        fireEvent.change(screen.getByRole('combobox', { name: '选择预览附件与版本' }), { target: { value: 'older-pdf' } });
        fireEvent.click(screen.getByRole('button', { name: '设为主附件' }));
        await waitFor(() => expect(setPrimary).toHaveBeenCalledWith(data.attachments[1]));
        const updated = { ...data, attachments: [{ ...data.attachments[0], isPrimary: false }, { ...data.attachments[1], isPrimary: true }] };
        view.rerender(<PaperDetailDrawer {...props} data={updated} />);
        fireEvent.click(screen.getByRole('button', { name: '阅读 PDF' }));
        expect(open).toHaveBeenLastCalledWith('older-document');
        expect(screen.getByLabelText('附件预览')).toHaveTextContent('Older version.pdf');
        expect(screen.queryByRole('button', { name: '设为主附件' })).not.toBeInTheDocument();
        fireEvent.click(screen.getByRole('tab', { name: '笔记 0' }));
        expect(screen.getByText('这篇论文的所有 PDF 附件共用笔记。')).toBeInTheDocument();
    });
    it('retains note text through a delayed failure and clears it only after a successful retry', async () => {
        const data = fixture();
        let reject!: (error: Error) => void;
        let acknowledge!: () => void;
        let saved: {id:string,content:string}|undefined;
        const onAddNote = vi.fn<(id:string,content:string) => Promise<void>>()
            .mockImplementationOnce(() => new Promise((_, fail) => { reject = fail; }))
            .mockImplementationOnce((id,content) => new Promise((resolve) => { acknowledge = () => { saved = {id,content}; resolve(); }; }));
        render(<ConfigProvider theme={{ token: { motion: false } }}><PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} onClose={() => { }} onAddNote={onAddNote}/></ConfigProvider>);
        fireEvent.click(screen.getByRole('tab', { name: '笔记 0' }));
        const input = screen.getByPlaceholderText('写下这篇文献的阅读笔记');
        fireEvent.change(input, { target: { value: 'Do not lose this draft' } });
        fireEvent.click(screen.getByRole('button', { name: '添加笔记' }));
        expect(input).toHaveValue('Do not lose this draft');
        expect(screen.getByRole('button', { name: /添加笔记/ })).toBeDisabled();
        await act(async () => reject(new Error('后端保存失败')));
        expect(screen.getByRole('alert')).toHaveTextContent('后端保存失败');
        expect(input).toHaveValue('Do not lose this draft');
        expect(data.notes).toEqual([]);
        fireEvent.click(screen.getByRole('button', { name: '添加笔记' }));
        expect(input).toHaveValue('Do not lose this draft');
        await act(async () => acknowledge());
        expect(input).toHaveValue('');
        expect(saved?.content).toBe('Do not lose this draft');
        expect(onAddNote.mock.calls[0][0]).toBe(onAddNote.mock.calls[1][0]);
    });
    it('retries failed metadata recognition separately and prevents duplicate submission', async () => {
        const data = fixture();
        data.papers[0].parse = 'failed';
        data.papers[0].processingError = 'invalid literal for int()';
        let finish!: () => void;
        const retry = vi.fn(() => new Promise<void>(resolve => { finish = resolve; }));
        render(<ConfigProvider theme={{ token: { motion: false } }}><PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} academic={{ state: { document_id: 'pdf', kind: 'unknown', status: 'failed', paper_id: '', manual: false, error: 'Model unavailable' }, is_important: false }} onClose={() => { }} onAddNote={vi.fn()} onRetryIdentification={retry} onSave={vi.fn().mockResolvedValue(true)}/></ConfigProvider>);
        expect(screen.getByRole('status', { name: '论文信息自动识别' })).toHaveTextContent('识别失败');
        expect(screen.queryByRole('status', { name: '正文解析状态' })).not.toBeInTheDocument();
        expect(screen.getByRole('button', { name: '编辑文献信息' })).toBeEnabled();
        expect(screen.queryByRole('button', { name: '写笔记' })).not.toBeInTheDocument();
        expect(screen.queryByRole('combobox', { name: '论文阅读状态' })).not.toBeInTheDocument();
        expect(screen.queryByText('Model unavailable')).not.toBeInTheDocument();
        expect(screen.queryByText('invalid literal for int()')).not.toBeInTheDocument();
        expect(screen.queryByRole('alert')).not.toBeInTheDocument();
        fireEvent.click(screen.getByRole('button', { name: '重试自动识别' }));
        expect(screen.getByRole('button', { name: '重试自动识别' })).toBeDisabled();
        expect(retry).toHaveBeenCalledOnce();
        await act(async () => finish());
        await waitFor(() => expect(screen.getByRole('button', { name: '重试自动识别' })).toBeEnabled());
        expect(data.papers[0].metadata.title).toBe('A study');
    });
});

it('opens the selected stored attachment in the current tab without waiting for parsing', () => {
 const data=fixture();
 data.attachments[0].contentRef='saved-document';
 render(<PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} initialTab="attachments" onClose={vi.fn()} onAddNote={vi.fn()} />);
 const link=screen.getByRole('link',{name:'阅读此附件'});
 expect(link).toHaveAttribute('href','/lib/knowledge/knowledge/library/saved-document');
 expect(link).not.toHaveAttribute('target','_blank');
});

it.each(['unknown', 'not_requested', 'ready'] as const)('shows %s beside the PDF attachment', state => {
 const data = fixture(); data.attachments[0].contentRef = 'pdf'; data.attachments[0].parse = state;
 render(<PaperDetailDrawer datasetId="library" paper={data.papers[0]} data={data} initialTab="attachments" onClose={vi.fn()} onAddNote={vi.fn()} />);
 const label = { unknown: '状态未知', not_requested: '尚未解析', ready: '已解析' }[state];
 expect(screen.getByRole('button', { name: `PDF 解析：${label}` })).toBeInTheDocument();
 expect(screen.getByRole('link', { name: '阅读 PDF' })).toHaveAttribute('href', '/lib/knowledge/knowledge/library/pdf');
});

it('offers acquisition only for writable saved records without an original', () => {
    const data = fixture();
    const paper = {...data.papers[0], revision: 4};
    const props = { datasetId: 'library', data: {...data, attachments: []}, paper,
        acquisitionScope: {dataset:'library', isCurrentScope: () => true, onAccessFailure: vi.fn()},
        onBibliographyUpdated: vi.fn(), onClose: vi.fn(), onAddNote: vi.fn() };
    const button = () => screen.queryByRole('button', {name: '查找并下载 PDF'});
    const view = render(<PaperDetailDrawer {...props}/>);
    expect(button()).toBeNull();
    view.rerender(<PaperDetailDrawer {...props} acquisitionOperations={[]}/>);
    expect(button()).toBeEnabled();
    data.attachments[0].contentRef = 'stored';
    view.rerender(<PaperDetailDrawer {...props} data={data} acquisitionOperations={[]}/>);
    expect(button()).toBeNull();
});
