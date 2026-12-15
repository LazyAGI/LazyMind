import { axiosInstance, BASE_URL } from '@/components/request';
import { pdfDocumentOptions } from '@/components/ui/pdfDocumentOptions';
import { pdfjs } from 'react-pdf';
import workerUrl from '@react-pdf-worker/pdf.worker.min.mjs?url';
import { DocumentServiceApi, normalizeProxyableUrl } from '../utils/request';
import { computeBufferSha256 } from '../utils/fileHash';
import { originalEvidence, type Passage } from './originalEvidence';

pdfjs.GlobalWorkerOptions.workerSrc = workerUrl;

// This pass is explicitly requested for one document. It reads its text layer
// page by page, without adding an OCR task or storing a local copy.
export async function searchPdfText(dataset: string, document: string, hash: string | undefined, terms: string[], signal: AbortSignal) {
    const { data } = await DocumentServiceApi().documentServiceGetDocument({ dataset, document }, {signal});
    signal.throwIfAborted();
    const path = data.download_file_url || data.file_url;
    if (!path) throw new Error('PDF unavailable');
    const url = normalizeProxyableUrl(`${BASE_URL || window.location.origin}/api/core${path}`);
    const response = await axiosInstance.get<ArrayBuffer>(url, {responseType:'arraybuffer', signal});
    signal.throwIfAborted();
    const verifiedHash = await computeBufferSha256(response.data);
    if (hash && verifiedHash !== hash) throw new Error('PDF_VERSION_CHANGED');
    signal.throwIfAborted();
    const job = pdfjs.getDocument({ ...pdfDocumentOptions, data:new Uint8Array(response.data) });
    const cancel = () => { void job.destroy().catch(() => {}); };
    signal.addEventListener('abort', cancel, {once:true});
    try {
        const pdf = await job.promise;
        const passages: Passage[] = [];
        let readable = false;
        let count = 0;
        for (let page = 1; page <= pdf.numPages; page++) {
            signal.throwIfAborted();
            const current = await pdf.getPage(page);
            try {
                const content = await current.getTextContent();
                const text = content.items.map(item => 'str' in item ? item.str + (item.hasEOL ? '\n' : '') : '').join('');
                const hit = originalEvidence({pages:[{index:0}], blocks:[{id:'text',type:'text',page:0,text}]},terms);
                readable ||= hit.readable;
                if (hit.count) {
                    count++;
                    if (passages.length < 50) passages.push({...hit.passages[0], page, kind:'PDF 文字层'});
                }
            } finally { current.cleanup(); }
        }
        return {passages, count, readable, hash:verifiedHash};
    } finally {
        signal.removeEventListener('abort', cancel);
        if (!signal.aborted) await job.destroy();
    }
}
