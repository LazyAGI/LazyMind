import type { RawAxiosRequestConfig } from "axios";

import {
  Configuration,
  KnowledgeMarketApiFactory,
  type InstallPreview,
  type InstallRequest,
  type KnowledgeMarketDetailOpenAPIResponse,
  type KnowledgeMarketDomainsOpenAPIResponse,
  type KnowledgeMarketInstallOpenAPIResponse,
  type KnowledgeMarketInstallsOpenAPIResponse,
  type KnowledgeMarketListItemOpenAPIResponse,
  type KnowledgeMarketTaskDetailOpenAPIResponse,
  type KnowledgeMarketTaskListItemOpenAPIResponse,
  type KnowledgeMarketTaskListOpenAPIResponse,
  type KnowledgeMarketTaskFilesOpenAPIResponse,
  type KnowledgeMarketTaskFileOpenAPIResponse,
  type PrebuiltUpdatePreview,
} from "@/api/generated/core-client";
import { axiosInstance, BASE_URL } from "@/components/request";

const knowledgeMarketClient = KnowledgeMarketApiFactory(
  new Configuration({ basePath: BASE_URL }),
  BASE_URL,
  axiosInstance,
);

interface CoreEnvelope<T> {
  data?: T;
}

type KnowledgeMarketRequestOptions = RawAxiosRequestConfig & {
  silentError?: boolean;
};

export type KnowledgeMarketDetail = KnowledgeMarketDetailOpenAPIResponse & {
  online_access_url?: string;
};

export interface KnowledgeMarketIndexProgress {
  state: "waiting" | "running" | "succeeded" | "partial_failed" | "failed" | "unknown" | "canceled";
  total: number;
  done: number;
  failed: number;
  pending: number;
  unknown: number;
}

type WithIndexProgress<T> = T & { index_progress?: KnowledgeMarketIndexProgress };
export type KnowledgeMarketTaskDetail = WithIndexProgress<KnowledgeMarketTaskDetailOpenAPIResponse>;
export type KnowledgeMarketTaskListItem = WithIndexProgress<KnowledgeMarketTaskListItemOpenAPIResponse>;
export type KnowledgeMarketTaskList = Omit<KnowledgeMarketTaskListOpenAPIResponse, "items"> & {
  items?: KnowledgeMarketTaskListItem[];
};

function unwrap<T>(payload: T | CoreEnvelope<T>): T {
  if (
    payload &&
    typeof payload === "object" &&
    Object.prototype.hasOwnProperty.call(payload, "data")
  ) {
    return (payload as CoreEnvelope<T>).data as T;
  }
  return payload as T;
}

export async function listKnowledgeMarket(
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketListItemOpenAPIResponse[]> {
  const pageSize = 100;
  const firstResponse = await knowledgeMarketClient.apiCoreKnowledgeMarketGet(
    { page: 1, pageSize },
    options,
  );
  const first = unwrap(firstResponse.data);
  const items = [...(first.items || [])];
  const pageCount = Math.ceil(first.total / pageSize);

  if (pageCount <= 1) return items;

  const remaining = await Promise.all(
    Array.from({ length: pageCount - 1 }, (_, index) =>
      knowledgeMarketClient
        .apiCoreKnowledgeMarketGet(
          { page: index + 2, pageSize },
          options,
        )
        .then((response) => unwrap(response.data)),
    ),
  );
  remaining.forEach((page) => items.push(...(page.items || [])));
  return items;
}

export async function listKnowledgeMarketDomains(
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketDomainsOpenAPIResponse> {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketDomainsGet(
    options,
  );
  return unwrap(response.data);
}

export async function listKnowledgeMarketInstalls(
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketInstallsOpenAPIResponse> {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketInstallsGet(
    options,
  );
  return unwrap(response.data);
}

export async function getKnowledgeMarketItem(
  marketItemId: string,
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketDetail> {
  const response =
    await knowledgeMarketClient.apiCoreKnowledgeMarketItemsMarketItemIdGet(
      { marketItemId },
      options,
    );
  return unwrap(response.data) as KnowledgeMarketDetail;
}

export async function installKnowledgeMarketItem(
  marketItemId: string,
  installRequest?: InstallRequest,
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketInstallOpenAPIResponse> {
  const response =
    await knowledgeMarketClient.apiCoreKnowledgeMarketItemsMarketItemIdInstallPost(
      { marketItemId, installRequest },
      options,
    );
  return unwrap(response.data);
}

export async function getKnowledgeMarketInstallPreview(
  marketItemId: string,
  options?: KnowledgeMarketRequestOptions,
): Promise<InstallPreview> {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketItemsMarketItemIdInstallPreviewGet(
    { marketItemId },
    options,
  );
  return response.data.data;
}

export async function updateKnowledgeMarketItem(
  marketItemId: string,
  previewDigest?: string,
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketInstallOpenAPIResponse> {
  const response =
    await knowledgeMarketClient.apiCoreKnowledgeMarketItemsMarketItemIdUpdatePost(
      { marketItemId, previewDigest },
      options,
    );
  return unwrap(response.data);
}

export async function getKnowledgeMarketUpdatePreview(
  marketItemId: string,
  options?: KnowledgeMarketRequestOptions,
): Promise<PrebuiltUpdatePreview> {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketItemsMarketItemIdUpdatePreviewGet(
    { marketItemId },
    options,
  );
  return response.data.data;
}

export async function updateAllKnowledgeMarketItems(): Promise<KnowledgeMarketInstallOpenAPIResponse> {
  const response =
    await knowledgeMarketClient.apiCoreKnowledgeMarketUpdateAllPost();
  return unwrap(response.data);
}

export async function listKnowledgeMarketTasks(
  jobType: string,
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketTaskList> {
  const pageSize = 100;
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketTasksGet(
    { page: 1, pageSize, jobType },
    options,
  );
  const first = unwrap(response.data);
  const items = [...(first.items || [])];
  const pageCount = Math.ceil(first.total / pageSize);
  for (let page = 2; page <= pageCount; page += 1) {
    const next = await knowledgeMarketClient.apiCoreKnowledgeMarketTasksGet(
      { page, pageSize, jobType },
      options,
    );
    items.push(...(unwrap(next.data).items || []));
  }
  return { ...first, items };
}

export async function getKnowledgeMarketTask(
  jobId: string,
  options?: KnowledgeMarketRequestOptions,
): Promise<KnowledgeMarketTaskDetail> {
  const response =
    await knowledgeMarketClient.apiCoreKnowledgeMarketTasksJobIdGet(
      { jobId },
      options,
    );
  return unwrap(response.data);
}

export async function deleteKnowledgeMarketTask(jobId: string): Promise<void> {
  await knowledgeMarketClient.apiCoreKnowledgeMarketTasksJobIdDelete({ jobId });
}

export async function retryKnowledgeMarketTask(jobId: string): Promise<KnowledgeMarketInstallOpenAPIResponse & { parent_job_id?: string }> {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketTasksJobIdRetryPost({ jobId });
  return unwrap(response.data);
}

export async function cancelKnowledgeMarketTask(jobId: string, scope?: "index") {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketTasksJobIdCancelPost({ jobId, scope });
  return unwrap(response.data);
}

export type KnowledgeMarketFileStatus = KnowledgeMarketTaskFileOpenAPIResponse["status"];

export async function listKnowledgeMarketTaskPage(page: number, options?: KnowledgeMarketRequestOptions): Promise<KnowledgeMarketTaskList> {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketTasksGet(
    { jobType: "all", view: "summary", page, pageSize: 10 }, options,
  );
  return unwrap(response.data);
}

export async function listKnowledgeMarketTaskFiles(jobId: string, status: KnowledgeMarketFileStatus, page: number, options?: KnowledgeMarketRequestOptions): Promise<KnowledgeMarketTaskFilesOpenAPIResponse> {
  const response = await knowledgeMarketClient.apiCoreKnowledgeMarketTasksJobIdFilesGet(
    { jobId, status, page, pageSize: 10 }, options,
  );
  return unwrap(response.data);
}
