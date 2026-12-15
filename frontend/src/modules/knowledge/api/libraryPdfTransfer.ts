import { axiosInstance, BASE_URL } from '@/components/request';

const core = () => `${BASE_URL}/api/core/academic`;

export interface PdfTarget {
  dataset_id: string;
  display_name: string;
  creator: string;
  is_owner: boolean;
  share_type: string;
}
export interface PdfTransfer {
  source_dataset_id: string;
  document_id: string;
  target_dataset_id: string;
}
interface PdfResult {
  document_id?: string;
  dataset_id?: string;
  target_dataset_id?: string;
  matched_title?: string;
}

function routeId(id: unknown): id is string {
  return typeof id === 'string' && id.trim() === id && id.length > 0 && id.length <= 255
    && !['.', '..'].includes(id) && !/[/\\%]/.test(id) && !/\p{Cc}/u.test(id) && !/\p{Cs}/u.test(id);
}

// Current receipts return a document within the requested destination, without
// repeating its dataset. Never substitute the source ID or follow a foreign one.
export function pdfOriginalHref(dataset: string, result?: PdfReview | PdfReceipt) {
  if (!result || !['imported', 'already_present'].includes(result.status)
      || !routeId(dataset) || !routeId(result.document_id)
      || (result.dataset_id !== undefined && result.dataset_id !== dataset)
      || (result.target_dataset_id !== undefined && result.target_dataset_id !== dataset)) return;
  return `/lib/knowledge/knowledge/${encodeURIComponent(dataset)}/${encodeURIComponent(result.document_id)}`;
}

export interface PdfReview extends PdfResult {
  status: 'ready' | 'variant' | 'already_present';
  name: string;
  source_sha256: string;
  source_version: string;
}
export interface PdfConfirmation extends PdfTransfer {
  idempotency_key: string;
  source_sha256: string;
  source_version: string;
  confirmed: true;
  allow_variant: boolean;
}
export interface PdfReceipt extends PdfResult {
  status: 'imported' | 'already_present';
}

export async function pdfTargets(signal: AbortSignal): Promise<PdfTarget[]> {
  const { data } = await axiosInstance.get(`${core()}/library-pdf-targets`, {
    signal, timeout: 20000, silentError: true,
  } as never);
  const targets = data?.items;
  if (!Array.isArray(targets) || targets.some(target =>
    !target || typeof target.display_name !== 'string' || !target.display_name.trim()
    || !routeId(target.dataset_id)) || new Set(targets.map(target => target.dataset_id)).size !== targets.length) {
    throw new Error('Invalid target list');
  }
  return targets;
}

export async function previewLibraryPdf(params: PdfTransfer, signal: AbortSignal): Promise<PdfReview> {
  const { data } = await axiosInstance.post(`${core()}/library-pdfs:preview`, params, {
    signal, timeout: 60000, silentError: true,
  } as never);
  if (!['ready', 'already_present', 'variant'].includes(data?.status)
    || (data.status !== 'already_present' && (typeof data.source_version !== 'string' || !data.source_version.trim() || !/^[0-9a-f]{64}$/.test(data.source_sha256)))) {
    throw new Error('Invalid PDF preview');
  }
  return data;
}

export async function importLibraryPdf(params: PdfConfirmation, signal: AbortSignal): Promise<PdfReceipt> {
  const { data } = await axiosInstance.post(`${core()}/library-pdfs:import`, params, {
    signal, timeout: 120000, silentError: true,
  } as never);
  if (!['imported', 'already_present'].includes(data?.status)) throw new Error('Missing PDF receipt');
  return data;
}
