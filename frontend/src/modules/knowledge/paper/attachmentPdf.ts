import { axiosInstance, BASE_URL } from '@/components/request';
import { DocumentServiceApi, normalizeProxyableUrl } from '../utils/request';
import type { Attachment } from './libraryModel';

export async function attachmentFileUrl(datasetId: string, attachment: Attachment) {
    const { data } = await DocumentServiceApi().documentServiceGetDocument({ dataset: datasetId, document: attachment.contentRef! });
    const path = /\.pdf$/i.test(attachment.name) ? data.download_file_url || data.file_url : data.file_url;
    if (!path) throw new Error('原文件暂不可用');
    return normalizeProxyableUrl(`${BASE_URL || window.location.origin}/api/core${path}`);
}

export async function recognizeAttachment(datasetId: string, attachment: Attachment) {
    const url = await attachmentFileUrl(datasetId, attachment);
    const { data } = await axiosInstance.get<Blob>(url, { responseType: 'blob' });
    const { paperFromPdf } = await import('./pdfMeta');
    return paperFromPdf(new File([data], attachment.name, { type: 'application/pdf' }), datasetId);
}
