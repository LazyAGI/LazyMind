import { axiosInstance, BASE_URL } from "@/components/request";
import { selectedScope, type SelectedSource } from "./selectedQa";

export type RecentThread = { id: string; question: string; updated: string; sources: SelectedSource[] };
interface RecentRow {
  conversation_id: string;
  summary: string;
  update_time: string;
  document_context?: { paper_assistant?: boolean; document_set?: (SelectedSource & { dataset_name?: string })[] };
}

function parseThread(row: RecentRow, dataset: string): RecentThread[] {
  const files = row?.document_context?.document_set;
  if (row?.document_context?.paper_assistant !== true || !Array.isArray(files)
    || !files.some(file => file?.dataset_id === dataset)
    || files.some(file => typeof file?.file_name !== "string" || !file.file_name.trim()
      || typeof file.source_sha256 !== "string" || !/^[a-f0-9]{64}$/i.test(file.source_sha256))
    || typeof row.conversation_id !== "string" || !/^[\w-]{1,255}$/.test(row.conversation_id)
    || typeof row.summary !== "string" || !row.summary.trim()
    || typeof row.update_time !== "string" || !Number.isFinite(Date.parse(row.update_time))) return [];
  const sources = files.map(({ dataset_id, document_id, file_name, source_sha256, dataset_name }) => ({
    dataset_id, document_id, file_name, source_sha256, datasetName: typeof dataset_name === "string" ? dataset_name : "",
  }));
  try { selectedScope(sources); } catch { return []; }
  return [{ id: row.conversation_id, question: row.summary, updated: row.update_time, sources }];
}

// Older groups can all have expired. Don't scan the entire archive on open.
export async function recentSelectedQa(dataset: string, signal: AbortSignal, page?: string) {
  const seen = new Set<string>();
  for (let i = 0; ; i++) {
    if (signal.aborted) throw new Error("Cancelled");
    if (page) seen.add(page);
    const { data } = await axiosInstance.get(BASE_URL + "/api/core/conversations", {
      signal, params: { view: "document_set_recent", dataset_id: dataset, page_size: 10, page_token: page },
      timeout: 60000, silentError: true,
    } as never);
    if (!Array.isArray(data?.conversations)) throw new Error("Invalid recent conversations");
    const rows = (data.conversations as RecentRow[]).flatMap(row => parseThread(row, dataset));
    const next = data.next_page_token;
    if (next && (typeof next !== "string" || seen.has(next))) throw new Error("Invalid page token");
    if (rows.length || !next || i >= 2) return { rows, next: next as string | undefined };
    page = next;
  }
}
