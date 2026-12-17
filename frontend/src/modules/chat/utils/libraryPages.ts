import { AgentAppsAuth } from "@/components/auth";
import type { Dataset } from "@/api/generated/knowledge-client";
import { KnowledgeBaseServiceApi } from "@/modules/chat/utils/request";

export async function loadLibraryPages(signal: AbortSignal) {
  const api = KnowledgeBaseServiceApi();
  const identity = AgentAppsAuth.getSessionIdentity();
  const seen = new Set<string>();
  const datasets = new Map<string, Dataset>();
  let pageToken: string | undefined;
  do {
    const options = { signal, silentError: true };
    const { data } = await api.datasetServiceListDatasets({ pageSize: 100, pageToken }, options);
    if (signal.aborted || identity !== AgentAppsAuth.getSessionIdentity()) return;
    for (const item of data.datasets ?? []) {
      if (item.dataset_id) datasets.set(item.dataset_id, item);
    }
    pageToken = data.next_page_token?.trim();
    if (!pageToken) break;
    // A partial catalog must not become the source for Select all or pinned defaults.
    if (seen.has(pageToken)) throw new Error("Repeated dataset page token");
    seen.add(pageToken);
  } while (pageToken);
  return Array.from(datasets.values());
}
