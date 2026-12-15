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
function readablePdf(sample: typeof samples[number], creators?: string[]) {
    const document = {
        destroy: vi.fn(),
        getMetadata: vi.fn(async () => ({ info: sample.info, metadata: sample.xmpTitle || creators
            ? { get: (key: string) => key === 'dc:creator' ? creators : sample.xmpTitle } : null })),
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

describe('multi-row bylines in direct PDF upload', () => {
    // Rounded first-page PDF.js geometry in content-stream order. Keep only
    // the header and replace personal addresses with synthetic values.
    const run = (str: string, x: number, y: number, width: number, size = 12, hasEOL = true) => ({
        str, width, height: size, transform: [size, 0, 0, size, x, y], fontName: 'body', dir: 'ltr', hasEOL,
    });
    function preview(title: string, items: ReturnType<typeof run>[]) {
        readablePdf({ ...samples[0], info: { Title: title, Author: '' }, xmpTitle: '', view: [0, 0, 612, 792], items });
        return paperFromPdf(file);
    }

    it('retains FlexMoE XMP creators when each byline has an inline affiliation', async () => {
        const title = 'FlexMoE: Scaling Large-scale Sparse Pre-trained Model Training via Dynamic Device Placement';
        const creators = ['Xiaonan Nie', 'Xupeng Miao', 'Zilong Wang', 'Zichao Yang', 'Jilong Xue', 'Lingxiao Ma', 'Gang Cao', 'Bin Cui'];
        readablePdf({ ...samples[0], info: { Title: title, Author: '' }, xmpTitle: '', view: [0, 0, 612, 792], items: [
            run('FlexMoE: Scaling Large-scale Sparse Pre-trained Model', 66, 705, 480, 19),
            run('Training via Dynamic Device Placement', 66, 683, 366, 19),
            run('XIAONAN NIE, Peking University, China', 66, 650, 305),
            run('XUPENG MIAO, Carnegie Mellon University, USA', 66, 634, 305),
        ] }, creators);
        expect((await paperFromPdf(file)).metadata).toMatchObject({ title, authors: creators });
    });

    it('reads DISTFLASHATTN rows with trailing italic markers and stops at leading affiliation markers', async () => {
        const title = 'DISTFLASHATTN: Distributed Memory-efficient Attention for Long-context LLMs Training';
        const result = await preview('Overleaf Example', [
            run('DISTFLASHATTN: Distributed Memory-efficient Attention', 108, 700, 396, 14),
            run('for Long-context LLMs Training', 108, 684, 209, 14),
            run('Dacheng Li ∗ 𝑏 Rulin Shao ∗𝑤 Anze Xie 𝑠 Eric P. Xing 𝑐', 117, 649, 381, 10),
            run('Xuezhe Ma 𝑢 Ion Stoica 𝑏 Joseph E. Gonzalez 𝑏 Hao Zhang 𝑠', 114, 621, 384, 10),
            run('𝑏 UC Berkeley 𝑤 Washington Research 𝑠', 117, 581, 350, 10),
            run('Abstract', 108, 550, 48, 10),
        ]);
        expect(result.metadata).toMatchObject({ title, authors: [
            'Dacheng Li', 'Rulin Shao', 'Anze Xie', 'Eric P. Xing', 'Xuezhe Ma', 'Ion Stoica', 'Joseph E. Gonzalez', 'Hao Zhang',
        ] });
    });

    it('deduplicates overprinted CUDA Agent in both the title and the byline anchor', async () => {
        const title = 'CUDA Agent: Large-Scale Agentic RL for High-Performance CUDA Kernel Generation';
        const result = await preview(title, [
            run('CUDA Agent', 149, 675, 105, 17, false), run('CUDA Agent', 149, 675, 105, 17, false),
            run(': Large-Scale Agentic RL', 254, 675, 209, 17),
            run('for High-Performance CUDA Kernel Generation', 108, 655, 397, 17),
            run('Weinan Dai1,2,3∗, Hanlin Wu1,2,3∗,', 118, 607, 377),
            run('Jiahao Li1, Chengquan Jiang1', 91, 593, 388),
            run('Abstract', 284, 527, 44, 10),
        ]);
        expect(result.metadata).toMatchObject({ title, authors: ['Weinan Dai', 'Hanlin Wu', 'Jiahao Li', 'Chengquan Jiang'] });
    });

    it('keeps identical title words at different positions', async () => {
        const title = 'Very Very Long Context Windows';
        const result = await preview(title, [
            run('Very', 108, 675, 38, 17, false), run('Very', 152, 675, 38, 17, false),
            run(' Long Context Windows', 190, 675, 202, 17),
            run('Weinan Dai, Hanlin Wu', 118, 607, 172),
            run('Abstract', 284, 527, 44, 10),
        ]);
        expect(result.metadata.title).toBe(title);
    });

    it('keeps both rows of DynaPipe author cards in reading order and skips their affiliations', async () => {
        const title = 'DynaPipe: Optimizing Multi-task Training through Dynamic Pipelines';
        const result = await preview(title, [
            run('DynaPipe: Optimizing Multi-task Training through', 66, 705, 480, 21),
            run('Dynamic Pipelines', 218, 681, 177, 21),
            run('Chenyu Jiang', 107, 654, 66, 12, false), run('∗', 173, 658, 3, 9),
            run('a@example.org', 90, 642, 105, 10), run('The University of Hong Kong', 82, 630, 121, 10),
            run('Zhen Jia', 285, 654, 41), run('b@example.org', 267, 642, 77, 10), run('Amazon Web Services', 261, 630, 90, 10),
            run('Shuai Zheng', 436, 654, 62, 12, false), run('†', 498, 658, 5, 9),
            run('c@example.org', 437, 642, 65, 10), run('Boson AI', 451, 630, 38, 10),
            run('Yida Wang', 197, 607, 53), run('d@example.org', 174, 595, 101, 10), run('Amazon Web Services', 179, 583, 90, 10),
            run('Chuan Wu', 362, 607, 53), run('e@example.org', 356, 595, 65, 10), run('The University of Hong Kong', 328, 583, 121, 10),
            run('Abstract', 54, 563, 46), run('Example Author', 58, 550, 80), run('body@example.org', 58, 538, 80, 10),
        ]);
        expect(result.metadata).toMatchObject({ title, authors: ['Chenyu Jiang', 'Zhen Jia', 'Shuai Zheng', 'Yida Wang', 'Chuan Wu'] });
    });

    it('splits FA4 names separated by superscripts without taking left-numbered affiliations as authors', async () => {
        const title = 'FlashAttention-4: Algorithm and Kernel Pipelining Co-Design for Asymmetric Hardware Scaling';
        const result = await preview(title, [
            run('FlashAttention-4: Algorithm and Kernel Pipelining Co-Design', 72, 665, 468, 17),
            run('for Asymmetric Hardware Scaling', 189, 643, 234, 17),
            run('Ted Zadouri', 170, 608, 63, 12, false), run('*1,6 ', 233, 612, 15, 8, false),
            run('Markus Hoehnerbach', 264, 608, 109, 12, false), run('*2 ', 373, 612, 8, 8, false),
            run('Jay Shah', 398, 608, 47, 12, false), run('*3', 445, 612, 8, 8),
            run('Timmy Liu', 197, 594, 58, 12, false), run('4 ', 255, 598, 4, 8, false),
            run('Vijay Thakkar', 275, 594, 74, 12, false), run('2,5 ', 349, 598, 11, 8, false),
            run('Tri Dao', 376, 594, 40, 12, false), run('1,6', 416, 598, 11, 8),
            run('3', 247, 583, 4, 7), run('Colfax Research', 251, 580, 70, 12),
            run('5', 389, 583, 4, 7), run('Georgia Tech', 394, 580, 58, 12),
            run('6', 465, 583, 4, 7), run('Together AI', 469, 580, 53, 12),
            run('Abstract', 284, 527, 44, 10),
        ]);
        expect(result.metadata).toMatchObject({ title, authors: ['Ted Zadouri', 'Markus Hoehnerbach', 'Jay Shah', 'Timmy Liu', 'Vijay Thakkar', 'Tri Dao'] });
    });
});
