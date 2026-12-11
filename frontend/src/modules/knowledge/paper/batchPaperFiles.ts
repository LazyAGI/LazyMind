import { v4 as uuid } from 'uuid';
import { isAxiosError } from 'axios';
import { computeFileSha256 } from '../utils/fileHash';
import { getImportErrorMessage } from '../utils/importError';
import type { PaperUploadContext } from '../api/academicReferences';
import { createPaperRecord, duplicateOf, parseBibTeX, parseCSV, parseRIS, type PaperLibraryData, type PaperRecord } from './model';
import { pdfIdentityMatch, pdfTargetCandidates, type PdfPaper } from './pdfAssociation';
import { paperFromPdf } from './pdfMeta';
import { confirmLibraryPdf, previewLibraryPapers } from './store';

export interface FileSelection { file?: File; path: string; error?: string }
export type FileRow = FileSelection & {
    key: string;
    format?: 'bib' | 'csv' | 'ris';
    folderName?: string | null;
    paper?: PaperRecord;
    pdf?: PdfPaper;
    hash?: string;
    target?: PaperRecord;
    attachmentId?: string;
    decision?: 'replace' | 'skip';
    excluded?: boolean;
    confirmed?: boolean;
    documentId?: string;
    confirmationStarted?: boolean;
    state: 'pending' | 'ready' | 'failed' | 'needs_review' | 'skipped' | 'success';
    reason?: string;
};

export async function readDroppedFiles(transfer: DataTransfer): Promise<FileSelection[]> {
    const files = Array.from(transfer.files);
    const items = Array.from(transfer.items || []).filter(item => item.kind === 'file');
    if (!items.length) return files.map(file => ({ file, path: file.name }));
    const read = async (entry: FileSystemEntry): Promise<FileSelection[]> => {
        const path = entry.fullPath.replace(/^\//, '');
        const result: FileSelection[] = [];
        try {
            if (entry.isFile) {
                const file = await new Promise<File>((resolve, reject) => (entry as FileSystemFileEntry).file(resolve, reject));
                return [{ file, path }];
            }
            const reader = (entry as FileSystemDirectoryEntry).createReader();
            while (true) {
                const children = await new Promise<FileSystemEntry[]>((resolve, reject) => reader.readEntries(resolve, reject));
                if (!children.length) break;
                for (const child of children) result.push(...await read(child));
            }
        } catch (error) {
            result.push({ path, error: getImportErrorMessage(error, '文件或文件夹无法读取') });
        }
        return result;
    };
    // Capture every entry before the drop event's protected data store closes.
    const entries = items.map(item => ({ entry: item.webkitGetAsEntry?.(), file: item.getAsFile() }));
    const result: FileSelection[] = [];
    for (const { entry, file } of entries) {
        if (entry) result.push(...await read(entry));
        else if (file) result.push({ file, path: file.name });
    }
    return result;
}

export function pdfAttachments(data: PaperLibraryData, target?: PaperRecord) {
    if (!target) return [];
    return data.attachments.filter(a => target.attachmentIds.includes(a.id) && a.kind === 'pdf' && a.available !== false);
}

export function selectTarget(row: FileRow, data: PaperLibraryData, target?: PaperRecord): FileRow {
    const files = pdfAttachments(data, target);
    const versions = files.filter(a => row.pdf?.arxivVersion && a.sourceVersion === row.pdf.arxivVersion);
    const match = files.find(a => row.hash && a.contentHash === row.hash)
        || (versions.length === 1 ? versions[0] : undefined)
        || (files.length === 1 ? files[0] : undefined);
    return { ...row, target, attachmentId: match?.id, decision: undefined, confirmed: false };
}

export async function validatePdfHeader(file: File): Promise<void> {
    const prefix = new TextDecoder().decode(await file.slice(0, 1024).arrayBuffer());
    if (!/%PDF-[12]\.\d/.test(prefix)) {
        const error = new Error('PDF 文件无效或已损坏');
        error.name = 'InvalidPDFException';
        throw error;
    }
}

export async function recognizeFile(selection: FileSelection, datasetId: string, ready: () => Promise<PaperLibraryData>, folderId: string | null, targetId: string | null, onPdfOpened?: () => void): Promise<FileRow[]> {
    const row: FileRow = { ...selection, key: uuid(), state: 'ready' };
    const file = row.file;
    if (!file) return [{ ...row, state: 'failed', reason: selection.error || '文件不可用' }];
    const extension = file.name.split('.').pop()?.toLowerCase();
    if (extension === 'pdf') {
        await validatePdfHeader(file);
        const [pdf, hash] = await Promise.all([
            paperFromPdf(file, undefined, onPdfOpened).catch(error => {
                if (error?.name === 'InvalidPDFException') throw error;
                onPdfOpened?.();
                return { ...createPaperRecord({ title: '', authors: [], venue: '', year: 0 }, { source: 'local', importMethod: 'upload', incomplete: true }), identityVerified: false };
            }),
            computeFileSha256(file),
        ]);
        pdf.metadata = {
            ...pdf.metadata,
            titleSource: pdf.metadata.title ? 'pdf' : 'filename',
            authorsSource: pdf.metadata.authors.length ? 'pdf' : 'missing',
            title: pdf.metadata.title || file.name.replace(/\.pdf$/i, ''), year: 0, venue: '', abstract: undefined,
        };
        const data = await ready();
        const owner = data.attachments.find(a => hash && a.contentHash === hash && a.available !== false && a.kind === 'pdf');
        const selectedId = targetId || owner?.paperId;
        const candidates = pdfTargetCandidates(data.papers, pdf);
        const target = selectedId ? data.papers.find(p => p.id === selectedId) : undefined;
        if (targetId && !target) throw new Error('目标论文已移除，请重新打开后添加 PDF');
        if (!targetId && !owner && candidates.length)
            return [{ ...row, pdf, hash, paper: { ...pdf, folderId }, state: 'skipped', reason: '库中已有匹配论文；请在该文献详情中添加 PDF' }];
        return [selectTarget({ ...row, pdf, hash, paper: { ...pdf, folderId } }, data, target)];
    }
    if (targetId || (extension !== 'bib' && extension !== 'csv' && extension !== 'ris'))
        return [{ ...row, state: 'skipped', reason: '不支持此文件格式' }];
    const text = await file.text();
    const parsed = extension === 'csv' ? parseCSV(text) : {
        papers: extension === 'ris' ? parseRIS(text, 'local') : parseBibTeX(text, 'local'), folderNames: [],
    };
    if (!parsed.papers.length) throw new Error('没有识别到文献，请检查文件内容或题录格式');
    const papers = await previewLibraryPapers(datasetId, parsed.papers);
    if (!papers.length) throw new Error('没有识别到文献，请检查文件内容或题录格式');
    const data = await ready();
    return papers.map((paper, index) => {
        const exists = duplicateOf(data.papers, paper);
        return { ...row, key: uuid(), paper, format: extension, folderName: parsed.folderNames[index],
            state: exists ? 'skipped' : 'ready', reason: exists ? '库中已有此题录' : undefined };
    });
}

export class PdfRevisionConflict extends Error {
    constructor() {
        super('论文或附件已更新。请关闭此窗口，在右上角「通知」中展开这份 PDF 的导入记录，点击「继续关联」重新核对。已上传的文件会保留。');
    }
}

export async function savePdfRow(row: FileRow, datasetId: string, data: PaperLibraryData,
    upload: ((file: File, context: PaperUploadContext) => Promise<string | void>) | undefined,
    onUploaded: (documentId: string) => void, isCurrentScope: () => boolean, batchGroupId?: string) {
    if (!row.paper || (!row.file && !row.documentId)) throw new Error('请先识别文件');
    if (!row.pdf) throw new Error('PDF 文件不可用');
    // After upload, replay the original confirmation. A lost success response can
    // leave the cached revision behind while the server already holds the receipt.
    const target = row.target
        ? (row.documentId ? row.target : data.papers.find(p => p.id === row.target?.id))
        : { ...row.paper, metadata: { ...row.paper.metadata, title: row.paper.metadata.title.trim() } };
    if (!target || (row.target && target.revision !== row.target.revision)) throw new Error('目标题录已更新，请重新识别后导入');
    if (pdfIdentityMatch(target, row.pdf) === 'conflict') throw new Error('PDF 与目标论文身份冲突，未添加附件');
    const owner = row.hash && data.attachments.find(a => a.contentHash === row.hash && a.available !== false);
    if (owner && owner.paperId !== target.id) throw new Error('这份 PDF 已存在于其他论文，请重新核对归属');
    if (!row.documentId && !row.target && pdfTargetCandidates(data.papers, row.pdf).length)
        throw new Error('库中已有匹配论文；请在该文献详情中添加 PDF');
    let documentId = row.documentId;
    if (!documentId) {
        if (!upload || !row.file) throw new Error('PDF 上传不可用');
        const folderPath = row.target ? undefined : row.path.split('/').slice(0, -1);
        const result = await upload(row.file, { folder_path: folderPath?.length ? folderPath : undefined, idempotency_key: row.key, library_paper_id: target.id, title: target.metadata.title, paper: target, source_version: row.pdf.arxivVersion, batch_group_id: batchGroupId });
        if (!result?.trim()) throw new Error('PDF 上传未返回有效文档 ID');
        documentId = result.trim();
        onUploaded(documentId);
    }
    if (!isCurrentScope()) throw new Error('文献库已切换，请重新打开后重试');
    const confirmation = row.decision === 'replace' && row.attachmentId
        ? confirmLibraryPdf(datasetId, target, documentId, row.key, row.pdf.arxivVersion, row.attachmentId)
        : confirmLibraryPdf(datasetId, target, documentId, row.key, row.pdf.arxivVersion);
    return confirmation.catch(error => {
        if (isAxiosError(error) && error.response?.status === 409 && error.response.data?.code === 'PAPER_LIBRARY_CONFLICT')
            throw new PdfRevisionConflict();
        throw error;
    });
}
