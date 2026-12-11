import type { ApiCoreWorkflowArtifactsArtifactIdDocumentActionsExecutePostRequest, ApiCoreWorkflowArtifactsArtifactIdDocumentActionsPreviewPostRequest, DocumentPublishRequest, DocumentPublishResult, DocumentPublicationStatus, DocumentPublicationLookup, DocumentPublicationRecoveryRequest, DocumentArtifactPatchRequest, DocumentProviderCatalog, WorkflowArtifactReadResponse, DocumentActionPreviewOpenAPIResponse, DocumentRewriteExecuteOpenAPIResponse } from "@/api/generated/core-client";
import {
  Configuration,
  type BatchChatJob,
  type BatchChatJobResult,
  type BatchChatResponse,
  type ConversationDetail,
  type ConversationServiceApiConversationServiceBatchChatRequest,
  type ConversationServiceApiConversationServiceDeleteConversationRequest,
  type ConversationServiceApiConversationServiceFeedBackChatHistoryRequest,
  type ConversationServiceApiConversationServiceGetBatchChatJobRequest,
  type ConversationServiceApiConversationServiceGetChatStatusRequest,
  type ConversationServiceApiConversationServiceGetConversationDetailRequest,
  type ConversationServiceApiConversationServiceListConversationsRequest,
  type ConversationServiceApiConversationServicePreviewBatchChatJobResultRequest,
  type ConversationServiceApiConversationServiceSetChatHistoryRequest,
  type ConversationServiceApiConversationServiceSetMultiAnswersSwitchStatusRequest,
  type ConversationServiceApiConversationServiceStopChatGenerationRequest,
  type FileServiceApiFileServicePresignAttachmentRequest,
  type GetChatStatusResponse,
  type GetMultiAnswersSwitchStatusResponse,
  type ListConversationsResponse,
  type PresignAttachmentResponse,
  type SetMultiAnswersSwitchStatusResponse,
} from "@/api/generated/chatbot-client";
import {
  Configuration as CoreConfiguration,
  DefaultApiFactory as CoreDefaultApiFactory,
  PromptsApiFactory as CorePromptsApiFactory,
  type ConversationHistoryListResponse,
  type CreateChatExportRequest,
  type ConversationPinResponse,
  type ConversationTrailListResponse,
  type DefaultApiApiCoreConversationsNameHistoryGetRequest,
  type DefaultApiApiCoreConversationsNameTrailGetRequest,
  type PromptItem,
  type PromptCategory,
  type PromptCategoryListResponse,
  type PromptCategoryRequest,
  type PromptListResponse,
  type PromptPolishOpenAPIResponse,
  type PromptPatchRequest,
  type PromptRequest,
  type PromptStateResponse,
  type PromptsApiApiCorePromptsPolishPostRequest,
} from "@/api/generated/core-client";
import {
  type AllDocumentCreatorsResponse,
  type AllDocumentTagsResponse,
  type DatasetServiceApiDatasetServiceListDatasetsRequest,
  type ListDatasetsResponse,
  type UserDatabaseSummary,
} from "@/api/generated/knowledge-client";
import { FileServiceApiFactory } from "@/api/generated/file-client";
import { axiosInstance, BASE_URL } from "@/components/request";
import type { ThinkingDepth } from "@/modules/chat/store/chatThink";
import type { AxiosResponse, RawAxiosRequestConfig } from "axios";

const coreApiBaseUrl = `${BASE_URL}/api/core`;

axiosInstance.defaults.timeout = 60 * 1000; // 10 seconds

const Config = new Configuration();
const CoreConfig = new CoreConfiguration({ basePath: BASE_URL });
const coreDefaultClient = CoreDefaultApiFactory(
  CoreConfig,
  BASE_URL,
  axiosInstance,
);
const corePromptsClient = CorePromptsApiFactory(
  CoreConfig,
  BASE_URL,
  axiosInstance,
);

export type ConversationOrderResult = ConversationPinResponse;

export interface PromptLibraryListParams {
  pageSize?: number; // 每页数量
  pageToken?: string; // 下一页游标
  keyword?: string; // 搜索关键词
  category?: string; // 固定分类或用户自定义分类编码
  scope?: string; // 展示范围
  sort?: string; // 排序方式
  locale?: string; // 界面语言
}

export const CHAT_STREAM_URL = `${coreApiBaseUrl}/conversations:chat`;
export const CHAT_RESUME_STREAM_URL = `${coreApiBaseUrl}/conversations:resumeChat`;

export type ConversationFollowUpStatus =
  | "pending"
  | "steering"
  | "accepted"
  | "failed"
  | "dispatching";

export interface ConversationFollowUp {
  id: string;
  conversation_id: string;
  content: Record<string, unknown>;
  text: string;
  mode: "queued" | "steer";
  status: ConversationFollowUpStatus;
  sort_order: number;
  revision: number;
  target_run_id?: string;
  target_history_id?: string;
  steer_id?: string;
  error_code?: string;
  error_message?: string;
  accepted_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ConversationFollowUpList {
  items: ConversationFollowUp[];
  active_run_id: string;
  supports_steering: boolean;
}

const followUpPath = (conversationId: string) =>
  `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/follow-ups`;

const followUpItemPath = (conversationId: string, followUpId: string) =>
  `${followUpPath(conversationId)}/${encodeURIComponent(followUpId)}`;

function envelopeData<T>(response: AxiosResponse<{ data: T }>) {
  return response.data.data;
}

export const ConversationFollowUpApi = {
  list(conversationId: string) {
    return axiosInstance
      .get<{ data: ConversationFollowUpList }>(followUpPath(conversationId), { silentError: true } as never)
      .then(envelopeData);
  },
  create(conversationId: string, body: { text: string; content: Record<string, unknown>; idempotency_key: string }) {
    return axiosInstance
      .post<{ data: ConversationFollowUp }>(followUpPath(conversationId), body, { silentError: true } as never)
      .then(envelopeData);
  },
  update(conversationId: string, followUpId: string, body: { text: string; content: Record<string, unknown> }) {
    return axiosInstance
      .patch<{ data: ConversationFollowUp }>(followUpItemPath(conversationId, followUpId), body, { silentError: true } as never)
      .then(envelopeData);
  },
  remove(conversationId: string, followUpId: string) {
    return axiosInstance.delete(followUpItemPath(conversationId, followUpId), { silentError: true } as never);
  },
  reorder(conversationId: string, orderedIds: string[]) {
    return axiosInstance.post(`${followUpPath(conversationId)}:reorder`, { ordered_ids: orderedIds }, { silentError: true } as never);
  },
  steer(conversationId: string, followUpId: string, expectedRunId: string) {
    return axiosInstance
      .post<{ data: { item: ConversationFollowUp; delivery_mode: "steer" | "queued"; reason?: string } }>(
        `${followUpItemPath(conversationId, followUpId)}:steer`,
        { expected_run_id: expectedRunId },
        { silentError: true } as never,
      )
      .then(envelopeData);
  },
  retry(conversationId: string, followUpId: string) {
    return axiosInstance
      .post<{ data: ConversationFollowUp }>(`${followUpItemPath(conversationId, followUpId)}:retry`, {}, { silentError: true } as never)
      .then(envelopeData);
  },
  claimNext(conversationId: string) {
    return axiosInstance
      .post<{ data: { item: ConversationFollowUp | null } }>(`${followUpPath(conversationId)}:claim-next`, {}, { silentError: true } as never)
      .then(envelopeData);
  },
  complete(conversationId: string, followUpId: string, success: boolean, error?: unknown, requeue = false) {
    return axiosInstance.post(
      `${followUpItemPath(conversationId, followUpId)}:complete`,
      {
        success,
        requeue,
        error_code: success ? "" : "send_failed",
        error_message: success ? "" : String(error || "The queued message could not be sent"),
      },
      { silentError: true } as never,
    );
  },
};

export interface ContextUsageItem {
  item_id: string;
  category: string;
  title: string;
  source: string;
  estimated_tokens: number;
  char_count: number;
  item_count: number;
  channel?: string;
  content_kind?: string;
  authoritative?: boolean;
  content: string;
}

export interface ContextUsageCategory {
  category_id: string;
  title: string;
  estimated_tokens: number;
  char_count: number;
  item_count: number;
  items: ContextUsageItem[];
}

export interface ContextUsageReport {
  scope: "next_request";
  estimated_tokens: number;
  max_input_tokens?: number;
  estimated_ratio?: number;
  compression_applied?: boolean;
  compression_covered_through_seq?: number;
  categories: ContextUsageCategory[];
  estimation_version: string;
  preview_accuracy?: "deterministic" | "rule_only" | "llm_enhanced";
  mcp_catalog?: {
    source: "discovered_snapshot";
    complete: boolean;
    missing_services: string[];
  };
  requires_llm?: boolean;
  llm_reason?: string;
}

export function estimateContextUsage(payload: Record<string, unknown>) {
  return axiosInstance
    .post<{ data: ContextUsageReport }>(
      `${coreApiBaseUrl}/conversations:estimateContextUsage`,
      payload,
    )
    .then((response) => response.data.data);
}

export function exportContextPrompt(payload: Record<string, unknown>) {
  return axiosInstance
    .post(`${coreApiBaseUrl}/conversations:exportContextPrompt`, payload, {
      responseType: "blob",
    })
    .then((response) => response.data as Blob);
}

// SubAgent task SSE endpoint. Granular execution events are streamed here so
// they cannot crowd lifecycle events out of the conversation event channel.
export const taskStreamUrl = (taskId: string, view?: "ordinary" | "developer") =>
  `${coreApiBaseUrl}/tasks/${encodeURIComponent(taskId)}:stream${view === "ordinary" ? "?view=ordinary" : ""}`;

// Conversation-level events SSE endpoint.
export const convEventsUrl = (conversationId: string, view?: "ordinary" | "developer") =>
  `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/events${view === "ordinary" ? "?view=ordinary" : ""}`;

export function decideToolLimit(
  conversationId: string,
  decisionId: string,
  action: "continue" | "summarize",
) {
  return axiosInstance.post(
    `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}:toolLimitDecision`,
    { decision_id: decisionId, action },
  );
}

export function TaskServiceApi() {
  return {
    listConversationTasks(conversationId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/tasks`,
        options,
      );
    },
    createConversationArtifact(conversationId: string, body: CreateChatExportRequest) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/artifacts`, body,
      );
    },
    listConversationArtifacts(conversationId: string, options?: RawAxiosRequestConfig) {
      const encodedId = encodeURIComponent(conversationId);
      return axiosInstance.get(
        `${coreApiBaseUrl}/conversations/${encodedId}/artifacts?projection=v2`,
        options,
      );
    },
    getTaskDetail(taskId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/tasks/${encodeURIComponent(taskId)}`,
        options,
      );
    },
    getTaskArtifacts(taskId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/tasks/${encodeURIComponent(taskId)}/artifacts`,
        options,
      );
    },
  };
}

export interface ArtifactRevisionItem {
  artifact_id: string;
  revision_id: string;
  revision_no: number;
  content_type?: string;
  content_hash?: string;
  size?: number;
  caption?: string | null;
  producer_type?: string;
  created_at?: string;
  published?: boolean;
  change_summary?: string;
  head_version?: number;
}

export function ArtifactV2Api() {
  return {
    listRevisions(artifactId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/artifacts/${encodeURIComponent(artifactId)}/revisions`,
        options,
      );
    },
    downloadRevisionUrl(revisionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/artifact-revisions/${encodeURIComponent(revisionId)}:download-url`,
        {},
        options,
      );
    },
    moveHead(
      artifactId: string,
      channel: string,
      body: { revision_id: string; version?: number },
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/artifacts/${encodeURIComponent(artifactId)}/heads/${encodeURIComponent(channel)}:move`,
        body,
        options,
      );
    },
    diffRevisions(fromId: string, toId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(`${coreApiBaseUrl}/artifact-revisions:diff`, {
        ...options,
        params: { from: fromId, to: toId, ...(options?.params || {}) },
      });
    },
  };
}

// Workflow Info API — fetches workflow spec (including ui.tabs) from Go /api/core/workflows.
export function WorkflowInfoApi() {
  return {
    getWorkflow(workflowId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/workflows/${encodeURIComponent(workflowId)}`,
        options,
      );
    },
    listWorkflows(options?: RawAxiosRequestConfig) {
      return axiosInstance.get(`${coreApiBaseUrl}/workflows`, options);
    },
  };
}

export type SlotSaveMode = 'draft' | 'checkpoint';

export interface SyncWriterDocumentRequest {
  base_revision: number;
  base_draft_version?: number;
  source_document: Record<string, unknown>;
  revised_document: Record<string, unknown>;
  /** draft: overwrite selected human artifact; checkpoint (default): new revision. */
  mode?: SlotSaveMode;
}

export interface SyncWriterDocumentPatchResult {
  patch_id?: string;
  success: boolean;
  applied_hunks: string[];
  failed_hunks: string[];
  message: string;
  meta?: Record<string, unknown>;
}

export interface SyncWriterDocumentResult {
  status: "synced" | "no_change";
  revision: number;
  draft_version: number;
  provider_synced: boolean;
  artifact_saved: boolean;
  patch_result: SyncWriterDocumentPatchResult;
  document: Record<string, unknown>;
}

export interface WriteBackWriterDocumentResult {
  status: "synced";
  revision: number;
  draft_version: number;
  provider_synced: boolean;
  artifact_saved: boolean;
  patch_result: SyncWriterDocumentPatchResult;
  document: RenderedWriterDocument;
  representation: WriterDocumentRepresentation;
  provider?: string;
  write_result?: Record<string, unknown>;
}

export type WriterWriteBackProvider = string;

export interface WriteBackWriterDocumentRequest {
  base_revision: number;
  slot?: WriterDocumentSlot;
  template?: string;
  source_document: Record<string, unknown>;
  revised_document: Record<string, unknown>;
}

export type WriterDocumentSlot =
  | 'source_document'
  | 'outline_document'
  | 'flat_draft_document'
  | 'draft_document';
export type WriterDocumentRepresentation = 'markdown' | 'ir';
export type RenderedWriterDocument = string | Record<string, unknown>;
export type WriterHeadingNumberingMode = 'ordered' | 'unordered';
export type WriterOrderedHeadingNumberingStyle = 'hierarchical' | 'chinese' | 'parenthesized';

export interface WriterNumberingEntry {
  label: string;
  mode?: WriterHeadingNumberingMode;
  restart?: boolean;
}

export interface WriterNumberingState {
  ordered_style: WriterOrderedHeadingNumberingStyle;
  entries: Record<string, WriterNumberingEntry>;
}

export type WriterNumberingUpdate =
  | {
    type: 'ordered_style';
    ordered_style: WriterOrderedHeadingNumberingStyle;
  }
  | {
    type: 'heading';
    target_id: string;
    mode?: WriterHeadingNumberingMode;
    restart?: boolean;
  };

export interface RenderWriterDocumentResult {
  revision?: number;
  draft_version?: number;
  selection_version?: number;
  title: string;
  representation: WriterDocumentRepresentation;
  document: RenderedWriterDocument;
  /** Session-authorized display URLs keyed by the unchanged Markdown image source. */
  media_urls?: Record<string, string>;
  /** Number-materialized Markdown used only by download/export flows. */
  export_document?: string;
  numbering: WriterNumberingState;
}

export interface SaveWriterDocumentResult extends RenderWriterDocumentResult {
  revision: number;
  draft_version: number;
}

export interface PptHtmlComputedStyle {
  font_size?: string;
  width?: string;
  height?: string;
  line_height?: string;
  letter_spacing?: string;
  text_align?: string;
  font_weight?: string;
}

export interface PptTextBlock {
  occurrence: number;
  el: string;
  tag: string;
  segments: string[];
  direct_index?: number;
}

export interface PptHtmlSelectionTarget {
  text_block?: PptTextBlock;
  el: string;
  index?: number;
  dom_path?: number[];
  tag?: string;
  group?: string;
  selected_text?: string;
  computed_style?: PptHtmlComputedStyle;
}

export type RewriteSelection =
  | { type: 'ir'; node_id: string; selected_text?: string }
  | { type: 'markdown'; selected_text: string }
  | {
    type: 'ppt_html';
    text_block?: PptTextBlock;
    page: number;
    el: string;
    /** 1-based occurrence among elements carrying the same data-el. */
    index?: number;
    dom_path?: number[];
    tag?: string;
    group?: string;
    selected_text?: string;
    computed_style?: PptHtmlComputedStyle;
    targets?: PptHtmlSelectionTarget[];
    scope?: 'item' | 'multi';
  };

export interface RewriteSelectionPreviewRequest {
  action: 'rewrite_selection';
  base_revision: number;
  base_draft_version?: number;
  input: {
    instruction: string;
  } & (
    | { type: 'ir'; selection_ranges: Array<{ node_id: string; selected_text?: string }> }
    | { type: 'markdown'; selection_ranges: Array<{ selected_text: string; start?: number; end?: number }> }
    | { selection: Extract<RewriteSelection, { type: 'ppt_html' }> }
  );
}

export interface RewriteSelectionPreview {
  results?: Array<Pick<RewriteSelectionPreview, 'target' | 'preview' | 'patch'>>;
  status: 'ready';
  action: 'rewrite_selection';
  base_revision: number;
  base_draft_version?: number;
  representation: 'ir' | 'markdown' | 'ppt_html';
  target: {
    type: 'block';
    block_type: string;
    node_id?: string;
    target_start?: number;
    target_end?: number;
    el?: string;
    index?: number;
    group?: string;
    page?: number;
    count?: number;
  };
  preview: {
    old_text: string;
    new_text: string;
  };
  patch: {
    type: 'writer_ir_patch' | 'string_replace_set' | 'ppt_html_ops';
    payload: Record<string, unknown>;
  };
  artifact: {
    content_type: string;
    value: Record<string, unknown> | string;
    caption?: string;
  };
  candidate_html?: string;
  commit?: { token: string };
  layout_notes?: string[];
}

/** Wire response for Writer; the existing single-paragraph UI consumes one result. */
export type DocumentRewriteSelectionPreview = Omit<RewriteSelectionPreview, 'target' | 'preview' | 'patch'> & {
  results: Array<Pick<RewriteSelectionPreview, 'target' | 'preview' | 'patch'>>;
};

export type WriterCopyFormat = 'markdown' | 'latex' | 'text';

export interface ConvertDocumentResult {
  provider: string;
  format: string;
  content: string;
}

export interface ExecuteArtifactActionRequest {
  action: 'rewrite_selection';
  base_revision: number;
  base_draft_version?: number;
  input: { commit_token: string };
}

export interface ExecuteArtifactActionResult {
  status: 'applied';
  action: 'rewrite_selection';
  base_revision: number;
  revision: number;
  draft_version: number;
  representation: 'ppt_html' | 'ir' | 'markdown';
  artifact: RewriteSelectionPreview['artifact'];
}

type PublicationRequestOptions = RawAxiosRequestConfig & { silentError?: boolean };

export interface LogRecord {
  time: string;
  event: string;
  truncated_fields?: string[];
}

export interface WorkflowRunLogExport {
  run_id: string;
  correlation_version?: number;
  conversation_id?: string;
  driver_session_id?: string;
  cutoff: string;
  scheduling: LogRecord[];
  agent: LogRecord[];
  host_required: boolean;
  host_provider?: string;
  host_grant?: string;
  unavailable?: string;
  agent_unavailable?: string;
  conversation?: LogRecord[];
  conversation_status?: string;
  diagnostics?: {
    workflow_id?: string;
    workflow_revision_id?: string;
    workflow_revision_no?: number;
    workflow_tree_hash?: string;
    graph_schema_version?: string;
    origin_host?: string;
    controller_host?: string;
    workflow_mode?: string;
    approval_mode?: string;
  };
}

// Workflow Session API.
export function WorkflowSessionApi() {
  return {
    getRunLogs(sessionId: string, cutoffMS: number, options?: PublicationRequestOptions, includeConversation = false) {
      return axiosInstance.get<{ result: WorkflowRunLogExport }>(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/log-export`,
        { ...options, silentError: true, params: {
          cutoff_ms: cutoffMS, ...(includeConversation ? { include_conversation: true } : {}),
        } } as PublicationRequestOptions,
      );
    },
    pauseSession(sessionId: string) {
      return axiosInstance.post(`${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}:pause`);
    },
    createDocumentImageExport(artifactId: string, body: import('@/api/generated/core-client').DocumentImageExportRequest, options?: PublicationRequestOptions) {
      return axiosInstance.post<import('@/api/generated/core-client').DocumentImageExportResponse>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/image-exports`, body, { silentError: true, ...options } as PublicationRequestOptions);
    },
    readDocumentImageExport(artifactId: string, exportId: string, options?: PublicationRequestOptions) {
      return axiosInstance.get<import('@/api/generated/core-client').DocumentImageExportResponse>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/image-exports/${encodeURIComponent(exportId)}`, { silentError: true, ...options } as PublicationRequestOptions);
    },
    retryDocumentImageExport(artifactId: string, exportId: string, options?: PublicationRequestOptions) {
      return axiosInstance.post<import('@/api/generated/core-client').DocumentImageExportResponse>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/image-exports/${encodeURIComponent(exportId)}:retry`, undefined, { silentError: true, ...options } as PublicationRequestOptions);
    },
    downloadDocumentImages(artifactId: string, exportId: string, fileId: string, options?: PublicationRequestOptions) {
      return axiosInstance.get<Blob>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/image-exports/${encodeURIComponent(exportId)}/files/${encodeURIComponent(fileId)}`, { silentError: true, ...options, responseType: 'blob' } as PublicationRequestOptions);
    },
    getControl(sessionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(`${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/control`, options);
    },
    control(sessionId: string, command: import('./workflowControl').WorkflowControlRequest, options?: PublicationRequestOptions) {
      return axiosInstance.post(`${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/control`, command, options);
    },
    listDocumentProviders(options?: RawAxiosRequestConfig) {
      return axiosInstance.get<{ data: DocumentProviderCatalog }>(`${coreApiBaseUrl}/document-providers`, options);
    },
    publishDocument(artifactId: string, body: DocumentPublishRequest, options?: RawAxiosRequestConfig) {
      return axiosInstance.post<{ data: DocumentPublishResult }>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/document-actions:execute`, body, options);
    },
    getPublicationTargets(artifactId: string, options?: PublicationRequestOptions) {
      return axiosInstance.get<{ data: import('@/api/generated/core-client').DocumentPublicationGroupState }>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/publications`, options);
    },
    getObsidianPublicationStatus(options?: PublicationRequestOptions) {
      return axiosInstance.get<{ data: import('@/api/generated/core-client').PublicationTargetCheck }>(`${coreApiBaseUrl}/document-providers/obsidian/status`, { timeout: 120 * 1000, ...options });
    },
    preflightPublication(artifactId: string, body: import('@/api/generated/core-client').DocumentPublicationGroupRequest, options?: PublicationRequestOptions) {
      return axiosInstance.post<{ data: import('@/api/generated/core-client').PublicationPreflightResult }>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/publications:preflight`, body, options);
    },
    createPublicationGroup(artifactId: string, body: import('@/api/generated/core-client').DocumentPublicationGroupRequest, options?: PublicationRequestOptions) {
      return axiosInstance.post<{ data: import('@/api/generated/core-client').DocumentPublicationGroupState }>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/publications`, body, options);
    },
    getPublicationForArtifact(artifactId: string, options?: PublicationRequestOptions) {
      return axiosInstance.get<{ data: DocumentPublicationLookup }>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/publication`, options);
    },
    readPublication(operationId: string, options?: PublicationRequestOptions) {
      return axiosInstance.get<{ data: DocumentPublicationStatus }>(`${coreApiBaseUrl}/document-publications/${encodeURIComponent(operationId)}`, options);
    },
    cancelPublication(operationId: string, options?: PublicationRequestOptions) {
      return axiosInstance.post<{ data: DocumentPublicationStatus }>(`${coreApiBaseUrl}/document-publications/${encodeURIComponent(operationId)}:cancel`, undefined, options);
    },
    recoverPublication(operationId: string, body: DocumentPublicationRecoveryRequest, options?: PublicationRequestOptions) {
      return axiosInstance.post<{ data: DocumentPublicationStatus }>(`${coreApiBaseUrl}/document-publications/${encodeURIComponent(operationId)}:recover`, body, options);
    },
    retryPublicationLocal(operationId: string, options?: PublicationRequestOptions) {
      return axiosInstance.post<{ data: DocumentPublishResult }>(`${coreApiBaseUrl}/document-publications/${encodeURIComponent(operationId)}:retry-local`, undefined, options);
    },
    saveDocumentArtifact(artifactId: string, body: DocumentArtifactPatchRequest, options?: RawAxiosRequestConfig) {
      return axiosInstance.patch<WorkflowArtifactReadResponse>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}`, body,
        { ...options, headers: { ...options?.headers, 'Workflow-Contract-Version': 'workflow.v1' } });
    },
    getDocumentArtifact(artifactId: string, options?: PublicationRequestOptions) {
      return axiosInstance.get<WorkflowArtifactReadResponse>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}`,
        { ...options, headers: { ...options?.headers, 'Workflow-Contract-Version': 'workflow.v1' } });
    },
    previewDocumentAction(artifactId: string, body: ApiCoreWorkflowArtifactsArtifactIdDocumentActionsPreviewPostRequest, options?: RawAxiosRequestConfig) {
      return axiosInstance.post<DocumentActionPreviewOpenAPIResponse>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/document-actions:preview`, body,
        { timeout: 10 * 60 * 1000, ...options });
    },
    executeDocumentAction(artifactId: string, body: ApiCoreWorkflowArtifactsArtifactIdDocumentActionsExecutePostRequest, options?: RawAxiosRequestConfig) {
      return axiosInstance.post<DocumentRewriteExecuteOpenAPIResponse>(`${coreApiBaseUrl}/workflow-artifacts/${encodeURIComponent(artifactId)}/document-actions:execute`, body, options);
    },
    getLatestSession(conversationId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/workflow-sessions:latest`,
        options,
      );
    },
    listSessions(conversationId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/workflow-sessions`,
        options,
      );
    },
    getSession(sessionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}`,
        options,
      );
    },
    getSlots(sessionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots`,
        options,
      );
    },
    getSteps(sessionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/steps`,
        options,
      );
    },
    getProjection(sessionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/projection`,
        options,
      );
    },
    setApprovalPreference(
      sessionId: string,
      payload: { step_id?: string; scope: 'step' | 'following' | 'session' | 'workflow'; approval_required: boolean; remember?: boolean; expected_state_version?: number },
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}:approval-preference`,
        payload,
        options,
      );
    },
    patchSlot(sessionId: string, slotId: string, selectedRevision: number, options?: RawAxiosRequestConfig) {
      return axiosInstance.patch(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}`,
        { selected_revision: selectedRevision },
        options,
      );
    },
    syncSessionSearchConfig(
      sessionId: string,
      searchConfig: Record<string, unknown>,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}:sync-search-config`,
        { search_config: searchConfig },
        options,
      );
    },
    // Phase 3: slot item management — addressed by stable list_index (not sort_order).
    deleteSlotItem(sessionId: string, slotId: string, listIndex: number, orderVersion?: number, options?: RawAxiosRequestConfig) {
      return axiosInstance.delete(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}`,
        { ...options, data: orderVersion !== undefined ? { order_version: orderVersion } : undefined },
      );
    },
    savePptPage(sessionId: string, index: number, body: {
      slide: {revision: number; draft_version?: number; text?: string};
      notes?: {list_index: number; revision: number; draft_version?: number; text?: string; file?: {path: string; size: number}};
    }) {
      return axiosInstance.patch(`${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/preview_html/items/idx/${index}`, {ppt_page_edit: body});
    },
    patchSlotItem(
      sessionId: string,
      slotId: string,
      listIndex: number,
      value: any,
      contentType?: string,
      mode?: SlotSaveMode,
      baseRevision?: number,
      baseDraftVersion?: number,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.patch(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}`,
        {
          value,
          ...(contentType ? { content_type: contentType } : {}),
          ...(mode ? { mode } : {}),
          ...(baseRevision !== undefined ? { base_revision: baseRevision } : {}),
          ...(baseDraftVersion !== undefined ? { base_draft_version: baseDraftVersion } : {}),
        },
        options,
      );
    },
    convertDocument(
      sessionId: string,
      slotId: string,
      listIndex: number,
      baseRevision: number,
      outputFormat: WriterCopyFormat,
      document: unknown,
      baseDraftVersion?: number,
    ) {
      return axiosInstance.post<{ code: number; data: ConvertDocumentResult }>(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}:action-preview`,
        { action: 'convert_document', base_revision: baseRevision,
          ...(baseDraftVersion !== undefined ? { base_draft_version: baseDraftVersion } : {}),
          input: { output_format: outputFormat, document } },
        { silentError: true } as RawAxiosRequestConfig,
      );
    },
    async previewRewriteSelection(
      sessionId: string,
      slotId: string,
      listIndex: number,
      payload: RewriteSelectionPreviewRequest,
      options?: RawAxiosRequestConfig,
    ) {
      const response = await axiosInstance.post<{
        code: number;
        message: string;
        data: RewriteSelectionPreview | DocumentRewriteSelectionPreview;
      }>(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}:action-preview`,
        payload,
        options ? { ...options, signal: undefined } : undefined,
      );
      let pending = response.data.data as unknown as { status: string; job_id?: string };
      if (pending.job_id && pending.status === 'waiting_agent') {
        const jobUrl = `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/artifact-actions/${encodeURIComponent(pending.job_id)}`;
        const cancel = () => { void axiosInstance.post(jobUrl, { cancel: true }, { silentError: true } as RawAxiosRequestConfig).catch(() => undefined); };
        options?.signal?.addEventListener?.('abort', cancel, { once: true });
        try {
          if (options?.signal?.aborted) { cancel(); throw new Error('Edit cancelled'); }
          while (pending.status === 'waiting_agent') {
            await new Promise(resolve => window.setTimeout(resolve, 1500));
            if (options?.signal?.aborted) throw new Error('Edit cancelled');
            const update = await axiosInstance.get(jobUrl, options);
            pending = update.data.data;
            response.data.data = update.data.data;
          }
          if (pending.status !== 'ready') throw new Error('Edit cancelled');
        } catch (error) {
          cancel();
          options?.signal?.removeEventListener?.('abort', cancel);
          throw error;
        } finally {
          options?.signal?.removeEventListener?.('abort', cancel);
        }
      }
      const result = response.data.data;
      if ('type' in payload.input) {
        if (!('results' in result) || !Array.isArray(result.results) || result.results.length !== 1) {
          throw new Error('Expected one paragraph rewrite result');
        }
        const { results, ...preview } = result;
        return { ...response, data: { ...response.data, data: { ...preview, ...results[0] } } };
      }
      return { ...response, data: { ...response.data, data: result as RewriteSelectionPreview } };
    },
    cancelArtifactActionPreview(sessionId: string, token: string) {
      if (!token.startsWith('external:')) return Promise.resolve();
      return axiosInstance.post(`${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/artifact-actions/${encodeURIComponent(token.slice('external:'.length))}`, { cancel: true }, { silentError: true } as RawAxiosRequestConfig);
    },
    executeArtifactAction(
      sessionId: string,
      slotId: string,
      listIndex: number,
      payload: ExecuteArtifactActionRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<{
        code: number;
        message: string;
        data: ExecuteArtifactActionResult;
      }>(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}:action-execute`,
        payload,
        options,
      );
    },
    syncWriterDocument(
      sessionId: string,
      slotId: string,
      listIndex: number,
      payload: SyncWriterDocumentRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<{
        code: number;
        message: string;
        data: SyncWriterDocumentResult;
      }>(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}:sync-writer-document`,
        payload,
        options,
      );
    },
    renderWriterDocument(
      sessionId: string,
      slot: WriterDocumentSlot | 'source_materials',
      options?: RawAxiosRequestConfig,
      listIndex?: number,
    ) {
      return axiosInstance.post<{
        code: number;
        message: string;
        data: RenderWriterDocumentResult;
      }>(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/writer-document:render`,
        { slot, ...(listIndex !== undefined ? { list_index: listIndex } : {}) },
        options,
      );
    },
    saveWriterDocument(
      sessionId: string,
      baseRevision: number,
      baseDraftVersion: number | undefined,
      document: RenderedWriterDocument,
      slot: WriterDocumentSlot,
      mode: SlotSaveMode,
      numberingUpdate?: WriterNumberingUpdate,
      options?: RawAxiosRequestConfig,
    ) {
      const payload: Record<string, unknown> = {
        base_revision: baseRevision,
        ...(baseDraftVersion !== undefined ? { base_draft_version: baseDraftVersion } : {}),
        document,
        mode,
        ...(numberingUpdate ? { numbering_update: numberingUpdate } : {}),
      };
      if (slot !== 'draft_document') payload.slot = slot;
      return axiosInstance.post<{
        code: number;
        message: string;
        data: SaveWriterDocumentResult;
      }>(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/writer-document:save`,
        payload,
        options,
      );
    },
    writeBackWriterDocument(
      sessionId: string,
      baseRevision: number,
      baseDraftVersion: number | undefined,
      sourceDocument?: Record<string, unknown>,
      revisedDocument?: Record<string, unknown>,
      slot?: WriterDocumentSlot,
      provider?: WriterWriteBackProvider,
      template?: string,
      options?: RawAxiosRequestConfig,
    ) {
      const payload: Record<string, unknown> = {
        base_revision: baseRevision,
        ...(baseDraftVersion !== undefined ? { base_draft_version: baseDraftVersion } : {}),
      };
      // Keep the legacy IR payload compatible while the server treats the
      // selected revision as the authoritative write-back input.
      if (sourceDocument !== undefined) payload.source_document = sourceDocument;
      if (revisedDocument !== undefined) payload.revised_document = revisedDocument;
      if (slot !== undefined && slot !== 'draft_document') payload.slot = slot;
      if (provider !== undefined) payload.provider = provider;
      if (template !== undefined) payload.template = template;
      return axiosInstance.post<{
        code: number;
        message: string;
        data: WriteBackWriterDocumentResult;
      }>(
		`${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/writer-document:write-back`,
        payload,
        options,
      );
    },
    reorderSlotItems(sessionId: string, slotId: string, order: number[], version: number, options?: RawAxiosRequestConfig, linkedOrders?: { slot_id: string; order: number[]; version: number }[]) {
      return axiosInstance.patch(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/order`,
        { order, version, linked_orders: linkedOrders },
        options,
      );
    },
    getSlotOrder(sessionId: string, slotId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/order`,
        options,
      );
    },
    getSlotItemVersions(sessionId: string, slotId: string, listIndex: number, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}/versions`,
        options,
      );
    },
    rollbackSlotItem(sessionId: string, slotId: string, listIndex: number, revision: number, options?: RawAxiosRequestConfig) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}/rollback`,
        { revision },
        options,
      );
    },
    createSlotItem(sessionId: string, slotId: string, value: any, caption?: string, insertBefore?: number, contentType?: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items`,
        { value, ...(caption !== undefined ? { caption } : {}), ...(insertBefore !== undefined ? { insert_before: insertBefore } : {}), ...(contentType ? { content_type: contentType } : {}) },
        options,
      );
    },
    patchSlotCaption(sessionId: string, slotId: string, listIndex: number, caption: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.patch(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}/slots/${encodeURIComponent(slotId)}/items/idx/${listIndex}/caption`,
        { caption },
        options,
      );
    },
    dismissSession(sessionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}:dismiss`,
        {},
        { headers: { 'Content-Type': 'application/json' }, ...options },
      );
    },
    restoreSession(sessionId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/workflow-sessions/${encodeURIComponent(sessionId)}:restore`,
        {},
        { headers: { 'Content-Type': 'application/json' }, ...options },
      );
    },
    listDismissedSessions(conversationId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.get(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/dismissed-workflow-sessions`,
        options,
      );
    },
  };
}

function withJsonOptions(
  options: RawAxiosRequestConfig = {},
): RawAxiosRequestConfig {
  return {
    ...options,
    headers: {
      "Content-Type": "application/json",
      ...(options.headers ?? {}),
    },
  };
}

export function ChatServiceApi() {
  return {
    patchEditableBlock(
      payload: {
        conversation_id: string;
        history_id: string;
        base_content: string;
        content: string;
      },
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.patch<{ content: string; result: string }>(
        `${coreApiBaseUrl}/conversations:editable-block`,
        payload,
        withJsonOptions(options),
      );
    },
    conversationServiceGetMultiAnswersSwitchStatus(options?: RawAxiosRequestConfig) {
      return axiosInstance.get<GetMultiAnswersSwitchStatusResponse>(
        `${coreApiBaseUrl}/conversation:switchStatus`,
        options,
      );
    },
    conversationServiceSetMultiAnswersSwitchStatus(
      requestParameters: ConversationServiceApiConversationServiceSetMultiAnswersSwitchStatusRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<SetMultiAnswersSwitchStatusResponse>(
        `${coreApiBaseUrl}/conversation:switchStatus`,
        requestParameters.setMultiAnswersSwitchStatusRequest,
        withJsonOptions(options),
      );
    },
    conversationServiceFeedBackChatHistory(
      requestParameters: ConversationServiceApiConversationServiceFeedBackChatHistoryRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/conversations:feedBackChatHistory`,
        requestParameters.feedBackChatHistoryRequest,
        withJsonOptions(options),
      );
    },
    conversationServiceSetChatHistory(
      requestParameters: ConversationServiceApiConversationServiceSetChatHistoryRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/conversations:setChatHistory`,
        requestParameters.setChatHistoryRequest,
        withJsonOptions(options),
      );
    },
    conversationServiceStopChatGeneration(
      requestParameters: ConversationServiceApiConversationServiceStopChatGenerationRequest & {
        stopChatGenerationRequest: { conversation_id: string; history_id?: string };
      },
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/conversations:stopChatGeneration`,
        requestParameters.stopChatGenerationRequest,
        withJsonOptions(options),
      );
    },
    /** Save partial ask-user answers so they survive page reload. */
    conversationServiceSaveAskAnswers(
      conversationId: string,
      historyId: string,
      askId: string,
      answers: Record<string, any>,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.patch(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}:ask-answers`,
        { history_id: historyId, ask_id: askId, answers },
        withJsonOptions({ silentError: true, ...options } as RawAxiosRequestConfig),
      );
    },
    listDocumentPreviewHistory(dataset: string, document: string, pageToken: string | undefined, signal: AbortSignal, conversationId?: string) {
      const options = { signal, silentError: true };
      return coreDefaultClient.apiCoreConversationsGet({
        view: "document_preview_history", sourceDatasetId: dataset, sourceDocumentId: document,
        conversationId, pageToken, pageSize: 25,
      }, options);
    },
    conversationServiceListConversations(
      requestParameters: ConversationServiceApiConversationServiceListConversationsRequest = {},
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.get<ListConversationsResponse>(
        `${coreApiBaseUrl}/conversations`,
        {
          ...options,
          params: {
            ...(options?.params ?? {}),
            page_token: requestParameters.pageToken,
            page_size: requestParameters.pageSize,
            keyword: requestParameters.keyword,
          },
        },
      );
    },
    conversationServiceSetPinned(
      conversationId: string,
      pinned: boolean,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<ConversationOrderResult>(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}:${pinned ? "pin" : "unpin"}`,
        undefined,
        options,
      );
    },
    conversationServiceReorder(
      conversationId: string,
      targetConversationId: string,
      position: "before" | "after",
    ) {
      return axiosInstance.post<ConversationOrderResult>(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}:reorder`,
        { target_conversation_id: targetConversationId, position },
      );
    },
    conversationServiceDeleteConversation(
      requestParameters: ConversationServiceApiConversationServiceDeleteConversationRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.delete<void>(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(requestParameters.conversation)}`,
        options,
      );
    },
    conversationServiceGetChatStatus(
      requestParameters: ConversationServiceApiConversationServiceGetChatStatusRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.get<GetChatStatusResponse>(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(requestParameters.conversationId)}:status`,
        options,
      );
    },
    conversationServiceGetConversationDetail(
      requestParameters: ConversationServiceApiConversationServiceGetConversationDetailRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.get<ConversationDetail>(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(requestParameters.conversation)}:detail`,
        options,
      );
    },
    conversationServiceGetConversationHistory(
      requestParameters: DefaultApiApiCoreConversationsNameHistoryGetRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return coreDefaultClient.apiCoreConversationsNameHistoryGet(
        requestParameters,
        options,
      ) as Promise<AxiosResponse<ConversationHistoryListResponse>>;
    },
    conversationServiceGetConversationTrail(
      requestParameters: DefaultApiApiCoreConversationsNameTrailGetRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return coreDefaultClient.apiCoreConversationsNameTrailGet(
        requestParameters,
        options,
      ) as Promise<AxiosResponse<ConversationTrailListResponse>>;
    },
    conversationServiceBatchChat(
      requestParameters: ConversationServiceApiConversationServiceBatchChatRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<BatchChatResponse>(
        `${BASE_URL}/api/v1/conversations:batchChat`,
        requestParameters.batchChatRequest,
        withJsonOptions(options),
      );
    },
    conversationServiceGetBatchChatJob(
      requestParameters: ConversationServiceApiConversationServiceGetBatchChatJobRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.get<BatchChatJob>(
        `${BASE_URL}/api/v1/conversations/jobs/${encodeURIComponent(requestParameters.job)}`,
        options,
      );
    },
    conversationServicePreviewBatchChatJobResult(
      requestParameters: ConversationServiceApiConversationServicePreviewBatchChatJobResultRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<BatchChatJobResult>(
        `${BASE_URL}/api/v1/conversations/jobs/${encodeURIComponent(requestParameters.job)}:result`,
        undefined,
        options,
      );
    },
  };
}

export function PromptServiceApi() {
  return {
    listPromptCategories(options?: RawAxiosRequestConfig) {
      return axiosInstance.get<PromptCategoryListResponse>(
        `${coreApiBaseUrl}/prompt_categories`,
        options,
      );
    },
    createPromptCategory(
      category: PromptCategoryRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<PromptCategory>(
        `${coreApiBaseUrl}/prompt_categories`,
        category,
        withJsonOptions(options),
      );
    },
    deletePromptCategory(categoryID: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.delete<void>(
        `${coreApiBaseUrl}/prompt_categories/${encodeURIComponent(categoryID)}`,
        options,
      );
    },
    listPrompts(
      requestParameters: PromptLibraryListParams = {},
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.get<PromptListResponse>(`${coreApiBaseUrl}/prompts`, {
        ...options,
        params: {
          ...(options?.params ?? {}),
          page_size: requestParameters.pageSize,
          page_token: requestParameters.pageToken,
          keyword: requestParameters.keyword,
          category: requestParameters.category,
          scope: requestParameters.scope,
          sort: requestParameters.sort,
          locale: requestParameters.locale,
        },
      });
    },
    getPrompt(
      promptID: string,
      locale?: string,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.get<PromptItem>(
        `${coreApiBaseUrl}/prompts/${encodeURIComponent(promptID)}`,
        { ...options, params: { ...(options?.params ?? {}), locale } },
      );
    },
    createPrompt(
      prompt: PromptRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<PromptItem>(
        `${coreApiBaseUrl}/prompts`,
        prompt,
        withJsonOptions(options),
      );
    },
    updatePrompt(
      promptID: string,
      prompt: PromptPatchRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.patch<PromptItem>(
        `${coreApiBaseUrl}/prompts/${encodeURIComponent(promptID)}`,
        prompt,
        withJsonOptions(options),
      );
    },
    deletePrompt(promptID: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.delete<void>(
        `${coreApiBaseUrl}/prompts/${encodeURIComponent(promptID)}`,
        options,
      );
    },
    favoritePrompt(promptID: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.post<PromptStateResponse>(
        `${coreApiBaseUrl}/prompts/${encodeURIComponent(promptID)}:favorite`,
        undefined,
        options,
      );
    },
    unfavoritePrompt(promptID: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.post<PromptStateResponse>(
        `${coreApiBaseUrl}/prompts/${encodeURIComponent(promptID)}:unfavorite`,
        undefined,
        options,
      );
    },
    usePrompt(promptID: string, options?: RawAxiosRequestConfig) {
      const silentOptions = {
        ...options,
        silentError: true, // 使用统计失败不触发全局错误提示
      } as RawAxiosRequestConfig;
      return axiosInstance.post<PromptStateResponse>(
        `${coreApiBaseUrl}/prompts/${encodeURIComponent(promptID)}:use`,
        undefined,
        silentOptions,
      );
    },
    polishEditableSelection(
      payload: {
        content: string;
        user_instruct: string;
        allow_empty: true;
        full_content?: string;
        selection_ranges?: Array<{ start: number; end: number; content: string }>;
      },
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<{
        results: Array<{ content: string; old_content: string; target_start: number; target_end: number }>;
      }>(
        `${coreApiBaseUrl}/prompts:polish`,
        payload,
        withJsonOptions(options),
      );
    },
    promptServicePolishPrompt(
      requestParameters: PromptsApiApiCorePromptsPolishPostRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return corePromptsClient.apiCorePromptsPolishPost(
        requestParameters,
        options,
      ) as Promise<AxiosResponse<PromptPolishOpenAPIResponse>>;
    },
  };
}

export function DocumentServiceApi() {
  return {
    documentServiceAllDocumentCreators(options?: RawAxiosRequestConfig) {
      return axiosInstance.get<AllDocumentCreatorsResponse>(
        `${coreApiBaseUrl}/document/creators`,
        options,
      );
    },
    documentServiceAllDocumentTags(options?: RawAxiosRequestConfig) {
      return axiosInstance.get<AllDocumentTagsResponse>(
        `${coreApiBaseUrl}/document/tags`,
        options,
      );
    },
  };
}

export function KnowledgeBaseServiceApi() {
  return {
    datasetServiceListDatasets(
      requestParameters: DatasetServiceApiDatasetServiceListDatasetsRequest = {},
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.get<ListDatasetsResponse>(`${coreApiBaseUrl}/datasets`, {
        ...options,
        params: {
          ...(options?.params ?? {}),
          page_token: requestParameters.pageToken,
          page_size: requestParameters.pageSize,
          order_by: requestParameters.orderBy,
          keyword: requestParameters.keyword,
          tags: requestParameters.tags,
        },
      });
    },
    datasetServiceSetDefaultDataset(
      dataset: string,
      name: string,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/datasets/${encodeURIComponent(dataset)}:setDefault`,
        { name },
        withJsonOptions(options),
      );
    },
    datasetServiceUnsetDefaultDataset(
      dataset: string,
      name: string,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/datasets/${encodeURIComponent(dataset)}:unsetDefault`,
        { name },
        withJsonOptions(options),
      );
    },
  };
}

export function FileServiceApi() {
  return FileServiceApiFactory(
    Config,
    `${BASE_URL}/api/fileservice`,
    axiosInstance,
  );
}

export function DatabaseBaseServiceApi() {
  return {
    databaseServiceGetUserDatabaseSummaries(options?: RawAxiosRequestConfig) {
      return axiosInstance.get<UserDatabaseSummary[]>(
        `${coreApiBaseUrl}/rag/databases/summary`,
        options,
      );
    },
  };
}

export function ChatFileServiceApi() {
  return {
    fileServicePresignAttachment(
      requestParameters: FileServiceApiFileServicePresignAttachmentRequest,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post<PresignAttachmentResponse>(
        `${BASE_URL}/api/v1/attachment:presign`,
        requestParameters.presignAttachmentRequest,
        withJsonOptions(options),
      );
    },
  };
}

export function TempUploadServiceApi() {
  return {
    initUpload(request: any, options?: RawAxiosRequestConfig) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/temp/uploads:initUpload`,
        request,
        withJsonOptions(options),
      );
    },
    uploadPart(
      uploadId: string,
      partNumber: number,
      data: Blob,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.put(
        `${coreApiBaseUrl}/temp/uploads/${encodeURIComponent(uploadId)}/parts/${partNumber}`,
        data,
        {
          ...options,
          headers: {
            "Content-Type": "application/octet-stream",
            ...(options?.headers ?? {}),
          },
        },
      );
    },
    completeUpload(
      uploadId: string,
      request: any,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/temp/uploads/${encodeURIComponent(uploadId)}:complete`,
        request,
        withJsonOptions(options),
      );
    },
    abortUpload(uploadId: string, options?: RawAxiosRequestConfig) {
      return axiosInstance.post(
        `${coreApiBaseUrl}/temp/uploads/${encodeURIComponent(uploadId)}:abort`,
        {},
        withJsonOptions(options),
      );
    },
  };
}

export type ChatExecutor = string;

export interface ChatExecutorDescriptor {
  id: string;
  display_name: string;
  kind: 'internal' | 'external';
  installed: boolean;
  host_online: boolean;
  available: boolean;
  connected?: boolean;
  unavailable_reason?: string;
  unavailable_reason_code?: 'host_offline' | 'not_installed' | 'not_activated' | 'login_required' | 'model_unavailable' | 'unavailable' | 'inbound_only';
}

interface ChatExecutorsResponse {
  code: number;
  message: string;
  data: { executors: ChatExecutorDescriptor[] };
}

export interface ConversationRuntimeSettings {
  thinking_depth?: ThinkingDepth;
  workflow_mode?: 'dynamic' | 'auto';
  enable_subagent?: boolean;
  enable_workflow?: boolean;
  chat_executor?: ChatExecutor;
}

export interface ChatEntryConversationSettings {
  workflow_mode: 'dynamic' | 'auto';
  enable_subagent: boolean;
  enable_workflow: boolean;
  chat_executor: ChatExecutor;
}

export interface ChatEntryDefault {
  thinking_depth: ThinkingDepth;
  conversation_settings: ChatEntryConversationSettings;
}

export interface ChatEntryDefaults {
  quick_question: ChatEntryDefault;
  new_task: ChatEntryDefault;
}

export interface ChatSettingsResponse extends ConversationRuntimeSettings, ChatEntryDefaults {
  default_permission_mode?: "always_ask" | "ask_as_needed" | "allow_all";
  permission_version?: number;
  enable_tool_retrieval?: boolean;
  updated_at?: string;
}

export type ChatEntryKind = keyof ChatEntryDefaults;

export const FALLBACK_CHAT_ENTRY_DEFAULTS: ChatEntryDefaults = {
  quick_question: {
    thinking_depth: 'medium',
    conversation_settings: {
      chat_executor: 'lazymind',
      enable_workflow: false,
      workflow_mode: 'dynamic',
      enable_subagent: true,
    },
  },
  new_task: {
    thinking_depth: 'high',
    conversation_settings: {
      chat_executor: 'lazymind',
      enable_workflow: true,
      workflow_mode: 'dynamic',
      enable_subagent: true,
    },
  },
};

const thinkingDepthValues = new Set<ThinkingDepth>(['low', 'medium', 'high', 'max']);

export function parseThinkingDepth(value: unknown): ThinkingDepth | undefined {
  if (typeof value !== 'string') return undefined;
  const normalized = value.trim().toLowerCase() as ThinkingDepth;
  return thinkingDepthValues.has(normalized) ? normalized : undefined;
}

export function resolveConversationThinkingDepth(conversation: unknown): ThinkingDepth {
  const value = conversation && typeof conversation === 'object'
    ? (conversation as { thinking_depth?: unknown }).thinking_depth
    : undefined;
  return parseThinkingDepth(value) ?? 'medium';
}

function normalizeChatEntryDefault(
  value: unknown,
  fallback: ChatEntryDefault,
): ChatEntryDefault {
  if (!value || typeof value !== 'object') return fallback;
  const raw = value as Partial<ChatEntryDefault>;
  const settings = raw.conversation_settings;
  if (!settings || typeof settings !== 'object') return fallback;
  const executor = typeof settings.chat_executor === 'string'
    ? settings.chat_executor.trim()
    : '';
  const workflowMode = settings.workflow_mode;
  const thinkingDepth = parseThinkingDepth(raw.thinking_depth);
  if (
    !thinkingDepth
    || !executor
    || (workflowMode !== 'dynamic' && workflowMode !== 'auto')
    || typeof settings.enable_workflow !== 'boolean'
    || typeof settings.enable_subagent !== 'boolean'
  ) {
    return fallback;
  }
  return {
    thinking_depth: thinkingDepth,
    conversation_settings: {
      chat_executor: executor,
      enable_workflow: settings.enable_workflow,
      workflow_mode: workflowMode,
      enable_subagent: settings.enable_subagent,
    },
  };
}

function unwrapChatSettings(payload: unknown): unknown {
  if (payload && typeof payload === 'object' && 'data' in payload) {
    return (payload as { data?: unknown }).data;
  }
  return payload;
}

export function parseChatEntryDefaults(payload: unknown): ChatEntryDefaults {
  const raw = unwrapChatSettings(payload) as Partial<ChatSettingsResponse> | undefined;
  const legacyWorkflowMode = raw?.workflow_mode === 'auto' || raw?.workflow_mode === 'dynamic'
    ? raw.workflow_mode
    : 'dynamic';
  const legacySubagent = typeof raw?.enable_subagent === 'boolean'
    ? raw.enable_subagent
    : true;
  const legacyWorkflow = typeof raw?.enable_workflow === 'boolean'
    ? raw.enable_workflow
    : true;
  const legacyFallbacks: ChatEntryDefaults = {
    quick_question: {
      thinking_depth: 'medium',
      conversation_settings: {
        chat_executor: 'lazymind',
        enable_workflow: false,
        workflow_mode: legacyWorkflowMode,
        enable_subagent: legacySubagent,
      },
    },
    new_task: {
      thinking_depth: 'high',
      conversation_settings: {
        chat_executor: 'lazymind',
        enable_workflow: legacyWorkflow,
        workflow_mode: legacyWorkflowMode,
        enable_subagent: legacySubagent,
      },
    },
  };
  return {
    quick_question: normalizeChatEntryDefault(
      raw?.quick_question,
      legacyFallbacks.quick_question,
    ),
    new_task: normalizeChatEntryDefault(
      raw?.new_task,
      legacyFallbacks.new_task,
    ),
  };
}

export function parseConversationRuntimeSettings(
  conversation?: {
    enable_workflow?: boolean | null;
    workflow_mode?: string | null;
    enable_subagent?: boolean | null;
    chat_executor?: string | null;
  } | null,
): ConversationRuntimeSettings | undefined {
  if (!conversation) {
    return undefined;
  }
  const settings: ConversationRuntimeSettings = {};
  if (conversation.enable_workflow != null) {
    settings.enable_workflow = conversation.enable_workflow;
  }
  const rawMode = conversation.workflow_mode;
  if (rawMode === 'dynamic' || rawMode === 'auto') {
    settings.workflow_mode = rawMode;
  }
  if (conversation.enable_subagent != null) {
    settings.enable_subagent = conversation.enable_subagent;
  }
  if (typeof conversation.chat_executor === 'string' && conversation.chat_executor.trim()) {
    settings.chat_executor = conversation.chat_executor.trim();
  }
  return Object.keys(settings).length > 0 ? settings : undefined;
}

export function ConversationSettingsApi() {
  return {
    setToolRetrieval(enabled: boolean) {
      return axiosInstance.patch<ChatSettingsResponse>(
        `${coreApiBaseUrl}/user/chat-settings`, { enable_tool_retrieval: enabled },
      );
    },
    getChatSettings(options?: RawAxiosRequestConfig) {
      return axiosInstance.get<ChatSettingsResponse>(
        `${coreApiBaseUrl}/user/chat-settings`,
        options,
      );
    },
    patchChatEntryDefault(
      kind: ChatEntryKind,
      settings: ChatEntryDefault,
      options?: RawAxiosRequestConfig,
    ) {
      return axiosInstance.patch<ChatSettingsResponse>(
        `${coreApiBaseUrl}/user/chat-settings`,
        { [kind]: settings },
        options,
      );
    },
    patchConversationSettings(
      conversationId: string,
      settings: ConversationRuntimeSettings,
      options?: RawAxiosRequestConfig & { silentError?: boolean },
    ) {
      return axiosInstance.patch(
        `${coreApiBaseUrl}/conversations/${encodeURIComponent(conversationId)}/settings`,
        settings,
        options,
      );
    },
    listChatExecutors(options?: RawAxiosRequestConfig & { silentError?: boolean }) {
      return axiosInstance.get<ChatExecutorsResponse>(
        `${coreApiBaseUrl}/chat/executors`,
        options,
      );
    },
  };
}

export interface ConversationOpeningState {
  batch: {status: string; scan_complete: boolean; scanned: number};
  pending: number;
  revision: number;
  completed: number;
  failed: number;
  skipped: number;
  unprocessed: number;
}

export async function conversationOpeningState(action?: "start" | "pause" | "resume" | "retry", signal?: AbortSignal) {
  const url = `${coreApiBaseUrl}/conversations/metadata-backfill`;
  const response = action
    ? await axiosInstance.post<ConversationOpeningState>(url, {action}, {signal})
    : await axiosInstance.get<ConversationOpeningState>(url, {signal});
  return response.data;
}
