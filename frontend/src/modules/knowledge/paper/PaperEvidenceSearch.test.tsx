import { ConfigProvider } from 'antd';
import { afterEach, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { getPdfIR, type PdfIRState } from '../api/pdfIR';
import PaperEvidenceSearch from './PaperEvidenceSearch';
vi.mock('../api/pdfIR', async original => ({ ...await original<typeof import('../api/pdfIR')>(), getPdfIR: vi.fn() }));
afterEach(() => { cleanup(); vi.resetAllMocks(); });
const ready: PdfIRState = {status:'ready', source_sha256:'a', document: {
    version:1, parser:{ name:'p', model:'m' }, source_sha256:'a', coordinate_space:'normalized_top_left',
    pages:[{index:0},{index:1}], blocks:[{id:'x',type:'text',page:1,text:'1613 TFLOPs/s'}],
}};
const start = () => {
    fireEvent.click(screen.getByRole('button',{name:/查原文/}));
    fireEvent.change(screen.getByRole('searchbox'), {target:{value:'1613'}});
    fireEvent.click(screen.getByRole('button',{name:'查找'}));
};
it('keeps unreadable, stale and missing PDFs out of the checked count and links to the matched page', async () => {
    vi.mocked(getPdfIR).mockResolvedValueOnce(ready).mockResolvedValueOnce(ready).mockRejectedValueOnce(new Error('offline'));
    render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="shared/a" sources={[
        {title:'A',document:'paper/a',hash:'a'}, {title:'B',document:'paper/b',hash:'b'},
        {title:'C',document:'paper/c'}, {title:'D'},
    ]}/></ConfigProvider>);
    start();
    await waitFor(() => expect(screen.getByText(/1 篇命中，已查 1 篇，3 篇无法检查/)).toBeVisible());
    expect(screen.getByRole('link')).toHaveAttribute('href','/lib/knowledge/knowledge/shared%2Fa/paper%2Fa?evidencePage=2&evidenceSha256=a');
    expect(getPdfIR).toHaveBeenCalledTimes(3);
});
it('cancels both workers and drops late results on stop', async () => {
    let resolve!: (value: PdfIRState) => void;
    const pending = new Promise<PdfIRState>(done => { resolve = done; });
    vi.mocked(getPdfIR).mockReturnValue(pending);
    render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="shared" sources={['a','b','c'].map(document => ({title:document,document}))}/></ConfigProvider>);
    start();
    expect(getPdfIR).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByRole('button',{name:'停止'}));
    expect(vi.mocked(getPdfIR).mock.calls[0][2]?.aborted).toBe(true);
    await act(async () => resolve(ready));
    expect(getPdfIR).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole('link')).toBeNull();
    expect(screen.getByRole('status')).toHaveTextContent('已停止');
});
it('stops on permission loss, clears found passages and requests an access check', async () => {
    const denied = vi.fn();
    vi.mocked(getPdfIR).mockRejectedValueOnce({response:{status:403}}).mockResolvedValue(ready);
    render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="shared" sources={['a','b','c','d'].map(document => ({title:document,document}))} onAccessFailure={denied}/></ConfigProvider>);
    start();
    await waitFor(() => expect(denied).toHaveBeenCalledOnce());
    expect(screen.queryByRole('link')).toBeNull();
    expect(screen.getByText(/已停止查找并重新核对权限/)).toBeInTheDocument();
    expect(getPdfIR).toHaveBeenCalledTimes(2);
});

it('copies only the selected passage and its public citation without a private route', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const previous = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
    Object.defineProperty(navigator, 'clipboard', {value:{writeText}, configurable:true});
    try {
        vi.mocked(getPdfIR).mockResolvedValue(ready);
        render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="private"
            sources={[{title:'Sample',document:'local-id',arxiv:'2603.05451'}]}/></ConfigProvider>);
        start();
        fireEvent.click(await screen.findByRole('button',{name:'复制第 2 页节选及出处'}));
        await waitFor(() => expect(writeText).toHaveBeenCalledWith('Sample\narXiv 2603.05451\nPDF 第 2 页 · 原文\n解析文本节选\n1613 TFLOPs/s'));
    } finally {
        if (previous) Object.defineProperty(navigator,'clipboard',previous);
        else Reflect.deleteProperty(navigator,'clipboard');
    }
});

it('typesets the math identifying experimental conditions and keeps blank cells', async () => {
    const rows = [['$H_{l}^{\\text{post}}$', 'Loss'], ['', '1613']].map(row => ({
        cells: row.map(text => ({ text, row_span: 1, col_span: 1 })),
    }));
    vi.mocked(getPdfIR).mockResolvedValueOnce({ ...ready, document: { ...ready.document!, blocks: [
        { id:'table', type:'table', page:1, table:{rows,captions:[],footnotes:[],related_blocks:[]} },
    ] } });
    render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="library" sources={[{title:'Paper',document:'pdf'}]}/></ConfigProvider>);
    start();
    const table = await screen.findByRole('table');
    expect(table.querySelector('th .katex')).not.toBeNull();
    expect(table.querySelector('tr:last-child th')).toBeEmptyDOMElement();
});

vi.mock('./pdfTextEvidence', () => ({ searchPdfText: vi.fn() }));
it('offers an explicit PDF text check after a miss, without silently broadening to page matches', async () => {
    const { searchPdfText } = await import('./pdfTextEvidence');
    vi.mocked(getPdfIR).mockResolvedValue({ ...ready, document: { ...ready.document!, blocks: [
        { id:'x', type:'text', page:0, text:'OCR 163' },
    ] } });
    vi.mocked(searchPdfText).mockResolvedValue({ hash:'a', readable:true, count:1, passages:[
        {page:1, kind:'PDF 文字层', fragments:[{value:'1613', match:true}]},
    ] });
    render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="ds" sources={[{title:'Paper',document:'doc'}]}/></ConfigProvider>);
    start();
    const button = await screen.findByRole('button',{name:/查 PDF 文字层/});
    expect(searchPdfText).not.toHaveBeenCalled();
    fireEvent.click(button);
    expect(await screen.findByRole('link')).toHaveTextContent('PDF 文字层');
    expect(searchPdfText).toHaveBeenCalledWith('ds', 'doc', 'a', ['1613'], expect.any(AbortSignal));
    expect(screen.getByRole('status')).toHaveTextContent('1 篇命中');
});
it('discards a late PDF text result after stopping or revoking access', async () => {
    const { searchPdfText } = await import('./pdfTextEvidence');
    vi.mocked(getPdfIR).mockResolvedValue({status:'not_requested'});
    const denied = vi.fn();
    vi.mocked(searchPdfText).mockRejectedValue({response:{status:403}});
    render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="ds" sources={[{title:'Paper',document:'doc'}]} onAccessFailure={denied}/></ConfigProvider>);
    start();
    fireEvent.click(await screen.findByRole('button',{name:/查 PDF 文字层/}));
    await waitFor(()=> expect(denied).toHaveBeenCalledOnce());
    expect(screen.getByRole('alert')).toHaveTextContent('无法访问');
    expect(screen.queryByRole('link')).toBeNull();
});

it.each(['ready','queued','failed','not_requested'] as const)('retains source hashes and invalidates stale checks for %s', async status => {
    const { searchPdfText } = await import('./pdfTextEvidence');
    vi.mocked(getPdfIR).mockResolvedValue({ ...ready, status, document:status==='ready' ? {...ready.document!,blocks:[{id:'b',type:'text',page:0,text:'other'}]} : undefined });
    vi.mocked(searchPdfText).mockRejectedValue(new Error('PDF_VERSION_CHANGED'));
    render(<ConfigProvider theme={{token:{motion:false}}}><PaperEvidenceSearch dataset="ds" sources={[{title:'Paper',document:'doc'}]}/></ConfigProvider>);
    start();
    fireEvent.click(await screen.findByRole('button',{name:/查 PDF 文字层/}));
    await screen.findByText(/PDF 版本已变化/);
    expect(searchPdfText).toHaveBeenCalledWith('ds','doc','a',['1613'],expect.any(AbortSignal));
    expect(screen.getByRole('status')).toHaveTextContent('已查 0 篇，1 篇无法检查');
    expect(screen.queryByRole('button',{name:/查 PDF 文字层/})).toBeNull();
});
