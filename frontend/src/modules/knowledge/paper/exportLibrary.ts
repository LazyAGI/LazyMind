import { conferencePaper, publication } from './publication';
import { citationArxiv, citationVenue, preprintOnly } from './paperVersion';
import { message } from 'antd';
import { BACKUP_COMPACT_BYTES, RESTORE_REQUEST_BYTES, serializeLibraryBackup } from './libraryBackup';
import { requireCitationFields, toBibTeX, toCSV, toRIS, type PaperRecord, type PaperLibraryData } from './model';
import { readSavedPaperLibrary } from './store';
export type PaperCitationFormat = 'bib' | 'ris' | 'csv';
export async function loadPaperLibraryForExport(datasetId: string): Promise<PaperLibraryData> {
    return (await readSavedPaperLibrary(datasetId)).data;
}
export function downloadPaperCitations(library: Pick<PaperLibraryData,'papers'|'folders'>, format: PaperCitationFormat, name = 'papers') {
    requireCitationFields(library.papers);
    const content = format === 'bib' ? toBibTeX(library.papers) : format === 'ris' ? toRIS(library.papers) : toCSV(library.papers, library.folders);
    const url = URL.createObjectURL(new Blob([content], { type: 'text/plain;charset=utf-8' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = `${name.replace(/[\\/:*?"<>|]/g, '_').trim() || 'papers'}.${format}`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(url);
}

export function toCslJson(items: PaperRecord[]) {
    requireCitationFields(items);
    return JSON.stringify(items.map(item => {
        const { id, metadata } = item;
        const arxiv = citationArxiv(item);
        const extra = publication(metadata.bibtex);
        return { id, type: conferencePaper(extra) ? 'paper-conference' : preprintOnly(item) ? 'article' : 'article-journal', title: metadata.title,
            author: metadata.authors.map(literal => ({ literal })), issued: { 'date-parts': [[metadata.year]] },
            'container-title': citationVenue(item), page: extra?.pages?.replace(/--/g, '-'),
            volume: extra?.volume, issue: extra?.number, publisher: extra?.publisher, 'publisher-place': extra?.address, DOI: metadata.identifiers.doi,
            URL: arxiv ? `https://arxiv.org/abs/${arxiv}` : undefined,
        };
    }), null, 2);
}
export { serializeLibraryBackup, parseLibraryBackup, prepareLibraryRestore } from './libraryBackup';
export function downloadLibraryJson(data: PaperLibraryData, name: string, backup = false, datasetId?: string) {
    const content = backup ? serializeLibraryBackup(data, datasetId) : toCslJson(data.papers);
    const file = new Blob([content], { type: 'application/json;charset=utf-8' });
    const url = URL.createObjectURL(file);
    const link = document.createElement('a');
    link.href = url;
    link.download = `${name.replace(/[\\/:*?"<>|]/g, '_').trim() || 'papers'}${backup ? '-backup' : '-csl'}.json`;
    document.body.appendChild(link); link.click(); link.remove(); URL.revokeObjectURL(url);
    if (backup && file.size > BACKUP_COMPACT_BYTES) {
        const notice = file.size > RESTORE_REQUEST_BYTES
            ? '文件超过 48 MiB，无法在此页面直接恢复。'
            : file.size * 2 >= RESTORE_REQUEST_BYTES
            ? '保留当前 PDF 关联时，附加原始快照后的请求会超过 48 MiB，无法直接恢复。'
            : '恢复时还会附加一份原始快照，完整请求不得超过 48 MiB。';
        message.warning(`已发起完整备份下载（${(file.size / 1024 / 1024).toFixed(1)} MiB）。${notice}请妥善保留备份文件。`, 10);
    }
}
