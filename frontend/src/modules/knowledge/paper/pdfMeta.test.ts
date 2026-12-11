import { beforeEach, describe, expect, it, vi } from "vitest";
import { pdfjs } from "react-pdf";
import { paperFromPdf } from "./pdfMeta";
import { recognizePdfMetadata, previewPaperLink } from '../api/academicReferences';
import { pdfIdentityMatch } from './pdfAssociation';
import samples from './__tests__/pdfTitleSamples.json';
vi.mock("react-pdf", () => ({ pdfjs: { GlobalWorkerOptions: { workerSrc: "test-worker" }, getDocument: vi.fn() } }));
vi.mock('../api/academicReferences', () => ({ previewPaperLink: vi.fn(), recognizePdfMetadata: vi.fn() }));
const file = { name: "research.pdf", arrayBuffer: async () => new ArrayBuffer(0) } as File;
beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(recognizePdfMetadata).mockRejectedValue(new Error("Metadata service unavailable"));
    vi.mocked(previewPaperLink).mockRejectedValue(new Error('External lookup unavailable'));
});
// Title/header text and geometry come from the real PDFs in the experiment;
// body paragraphs are replaced with neutral text to keep fixtures small.
function readablePdf(sample: typeof samples[number]) {
    const document = {
        destroy: vi.fn(),
        getMetadata: vi.fn(async () => ({ info: sample.info, metadata: sample.xmpTitle ? { get: () => sample.xmpTitle } : null })),
        getPage: async () => ({ view: sample.view, getOperatorList: async () => ({ fnArray: [] }), getTextContent: async () => ({ items: sample.items }) }),
    };
    vi.mocked(pdfjs.getDocument).mockReturnValue({ promise: Promise.resolve(document) } as never);
    return document;
}
describe('PDF title recognition', () => {
    it.each(samples)('extracts the complete $id title when external lookup is unavailable', async (sample) => {
        readablePdf(sample);
        await expect(paperFromPdf(file, 'dataset')).resolves.toMatchObject({
            metadata: {title: sample.expectedTitle}, incomplete: true, identityVerified: false,
        });
    });
    it('reads a Chinese title and its byline when body lines contain fewer than 50 characters', async () => {
        const lines = [
            { text: '可回溯的缓存调度方法', size: 23, x: 182, y: 734 },
            { text: '张三，李四', size: 13, x: 265, y: 695 },
            { text: '计算系统实验室', size: 11, x: 259, y: 673 },
            { text: '摘要：本文给出可复现的系统测试方法，记录输入、运行环境和测量结果。', size: 11, x: 72, y: 630 },
            { text: '每轮独立复位作业队列，比较观察窗口内的任务完成顺序与时延。', size: 11, x: 72, y: 609 },
            { text: '参考文献', size: 11, x: 72, y: 485 },
            { text: '［１］王五。公开实验记录的整理方法。', size: 11, x: 72, y: 463 },
        ];
        readablePdf({ ...samples[0], info: { Title: '', Author: '' }, xmpTitle: '', view: [0, 0, 595, 842],
            items: lines.map(({ text, size, x, y }) => ({
                str: text, dir: 'ltr', height: size, width: text.length * size,
                transform: [size, 0, 0, size, x, y], fontName: 'g_d0_f2', hasEOL: true,
            })),
        });
        await expect(paperFromPdf(file)).resolves.toMatchObject({ metadata: {
            title: '可回溯的缓存调度方法', authors: ['张三', '李四'],
        } });
    });
    it('does not copy unchecked names from PDF properties or an external bibliography', async () => {
        readablePdf({ ...samples[0], info: { ...samples[0].info, Author: 'CNKI' } });
        vi.mocked(previewPaperLink).mockResolvedValue({ paper: { title: samples[0].expectedTitle, authors: ['External Author'] } } as never);
        const paper = await paperFromPdf(file, 'dataset');
        expect(paper.metadata.authors).not.toContain('External Author');
        expect(paper.metadata.authors).not.toContain('CNKI');
    });
    it.each(['CNKI', '中国知网'])('does not treat the embedded platform %s as a local PDF author', async platform => {
        readablePdf({ ...samples[0], info: { Title: '', Author: platform }, items: [] });
        const paper = await paperFromPdf(file);
        expect(paper.metadata.authors).toEqual([]);
    });
    it('verifies the arXiv identity after reconstructing small caps and line-end hyphenation', async () => {
        readablePdf(samples[0]);
        const title = 'LoRA: Low-Rank Adaptation of Large Language Models';
        vi.mocked(previewPaperLink).mockResolvedValue({ paper: { title, authors: ['Edward Hu'] } } as never);
        vi.mocked(recognizePdfMetadata).mockResolvedValue({ kind: 'paper', title, authors: ['Edward Hu', 'Yelong Shen'], arxiv_id: '2106.09685' });
        const paper = await paperFromPdf(file, 'dataset');
        expect(paper).toMatchObject({ metadata:{title,authors:['Edward Hu', 'Yelong Shen'],identifiers:{arxiv:'2106.09685'}}, arxivVersion: 'v2', incomplete: true, identityVerified: true });
        expect(previewPaperLink).toHaveBeenCalledWith('2106.09685v2', 'dataset', true, false);
        expect(pdfIdentityMatch({ ...paper, metadata: {
                ...paper.metadata,
                title: title
            } }, paper)).toBe('matched');
    });
    it('does not verify another paper just because its title appears in the body', async () => {
        const sample = samples[0];
        const otherTitle = 'Attention Is All You Need';
        readablePdf({ ...sample, items: [...sample.items, { str: otherTitle, transform: [10, 0, 0, 10, 108, 130], width: 150 }] });
        vi.mocked(previewPaperLink).mockResolvedValue({ paper: { title: otherTitle } } as never);
        const paper = await paperFromPdf(file, 'dataset');
        expect(paper).toMatchObject({ metadata: {title: sample.expectedTitle}, incomplete: true, identityVerified: false });
        expect(pdfIdentityMatch({ ...paper, metadata: {
                ...paper.metadata,
                title: otherTitle
            } }, paper)).toBe('uncertain');
    });
    it('supplements blank recognition fields from confirmed printed text when the model classified a paper', async () => {
        readablePdf(samples[0]);
        vi.mocked(recognizePdfMetadata).mockResolvedValue({ kind: 'paper', title: '', venue: 'Confirmed Journal' });
        const paper = await paperFromPdf(file, 'dataset');
        expect(paper.metadata.title).toBe(samples[0].expectedTitle);
        expect(paper.metadata.venue).toBe('Confirmed Journal');
    });

    it('stops at references even when their heading is beyond the per-page text limit', async () => {
        const item = { ...samples[0].items[0], hasEOL: true };
        const getPage = vi.fn(async (page: number) => ({
            view: samples[0].view,
            getTextContent: async () => ({ items: (page === 1
                ? ['Article '.repeat(1200), 'References:']
                : ['Journal of Old Results 7 (1998)']).map(str => ({ ...item, str })) }),
        }));
        vi.mocked(pdfjs.getDocument).mockReturnValue({ promise: Promise.resolve({
            numPages: 2, getMetadata: async () => ({ info: {} }), getPage, destroy: vi.fn(),
        }) } as never);
        vi.mocked(recognizePdfMetadata).mockResolvedValue({ kind: 'other' });
        await paperFromPdf(file, 'dataset');
        expect(getPage.mock.calls).toEqual([[1]]);
        expect(vi.mocked(recognizePdfMetadata).mock.calls[0][1]).toHaveLength(7999);
    });

    it('keeps an unidentifiable PDF incomplete instead of accepting a source-document filename as its title', async () => {
        readablePdf({ ...samples[0], info: { Title: 'Microsoft Word - draft.doc', Author: '' }, items: [] });
        await expect(paperFromPdf(file)).resolves.toMatchObject({metadata:{title:''}, incomplete: true, identityVerified: false });
    });
});
describe("PDF import errors", () => {
    it("keeps a locally readable PDF available for manual review when DOI verification fails", async () => {
        const sample = samples.find(sample => sample.id === 'dnn-testing-cn')!;
        const document = readablePdf(sample);
        const failure = new Error("Crossref HTTP 503");
        vi.mocked(previewPaperLink).mockRejectedValue(failure);
        await expect(paperFromPdf(file,'dataset')).resolves.toMatchObject({ metadata: {title: sample.expectedTitle}, incomplete: true, identityVerified: false, identificationError: "Metadata service unavailable" });
        expect(document.destroy).toHaveBeenCalledOnce();
    });
    it("propagates corrupt PDF errors", async () => {
        const failure = new Error("Invalid PDF structure");
        vi.mocked(pdfjs.getDocument).mockReturnValue({ promise: Promise.reject(failure) } as never);
        await expect(paperFromPdf(file)).rejects.toBe(failure);
    });
});
