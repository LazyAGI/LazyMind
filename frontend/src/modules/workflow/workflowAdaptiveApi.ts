import { axiosInstance, BASE_URL } from '@/components/request';
import type { SavePayload } from './components/StateGraphEditor';
import type { WorkflowAdaptiveAssessment, WorkflowConversationVersion, WorkflowConversationVersions } from '@/modules/chat/components/WorkflowPanel/workflowVersionTypes';

export interface AdaptiveVersionContent extends WorkflowConversationVersion {
  canPublish: boolean;
  publishedWorkflowRef?: string;
  currentRevisionId?: string;
  currentRevisionNo?: number;
  baselineRevisionId?: string;
  conversationId: string;
  workflowName: string;
  baselineVersion: string;
  baselineChanges: Array<{ kind: string; target: string; stepId?: string; fields?: string[] }>;
  baselineFiles?: Record<string, string>;
  adjustmentFeedback?: WorkflowAdaptiveAssessment['feedback'];
  editVersion: number;
  files: Record<string, string>;
}
const root = (session: string) => `${BASE_URL}/api/core/workflow-sessions/${encodeURIComponent(session)}`;
const versionPath = (session: string, version: string) => `${root(session)}/adaptive-versions/${encodeURIComponent(version)}`;
type Response<T> = { data: T };
export async function getAdaptiveVersions(session: string, signal?: AbortSignal) {
  const response = await axiosInstance.get<Response<WorkflowConversationVersions>>(`${root(session)}/adaptive-versions`, { signal });
  return response.data.data;
}
export async function setAdaptiveEnabled(session: string, enabled: boolean) {
  const response = await axiosInstance.put<Response<WorkflowConversationVersions>>(`${root(session)}/adaptive`, { enabled });
  return response.data.data;
}
export async function getAdaptiveVersion(session: string, version: string) {
  const response = await axiosInstance.get<Response<AdaptiveVersionContent>>(versionPath(session, version));
  return response.data.data;
}
export async function saveAdaptiveVersion(session: string, version: string, expectedVersion: number, payload: SavePayload, summary: string) {
  const response = await axiosInstance.put<Response<AdaptiveVersionContent>>(versionPath(session, version), { ...payload, expectedVersion, summary });
  return response.data.data;
}
export async function publishAdaptiveVersion(session: string, version: string, expectedVersion: number) {
  const response = await axiosInstance.post<Response<AdaptiveVersionContent>>(`${versionPath(session, version)}/publish`, { expectedVersion });
  return response.data.data;
}

export async function validateAdaptiveVersion(session: string, version: string) {
  const response = await axiosInstance.get<Response<{ diagnostics: Array<{ code: string; message: string; severity: string; path?: string; node_id?: string; edge_id?: string; material_id?: string }> }>>(`${versionPath(session, version)}/validation`);
  return response.data.data.diagnostics.map(item => ({ ...item, nodeId: item.node_id, edgeKey: item.edge_id, materialId: item.material_id }));
}

export async function answerAdaptiveQuestion(session: string, version: string, stateVersion: number, answer: string) {
  const response = await axiosInstance.post<Response<WorkflowConversationVersions & { stateVersion: number }>>(`${versionPath(session, version)}/answer`, { expectedStateVersion: stateVersion, answer });
  return response.data.data;
}

export async function getAdaptiveBest(session: string, signal?: AbortSignal) {
  const response = await axiosInstance.get<Response<WorkflowAdaptiveAssessment>>(`${root(session)}/adaptive-best`, { signal });
  return response.data.data;
}

export async function editAdaptiveHistory(session: string, version: string, expectedVersion: number, revisionId: string) {
  const response = await axiosInstance.post<Response<AdaptiveVersionContent>>(`${versionPath(session, version)}/edit-history`, { expectedVersion, revisionId });
  return response.data.data;
}
export async function repairAdaptiveVersion(session: string, version: string, request: {
  expectedVersion: number; target: string; hint: string;
  editContext?: import('./workflowDraftApi').WorkflowRepairEditContext;
}, signal: AbortSignal) {
  const response = await axiosInstance.post<Response<{ expectedVersion: number; valid: boolean; payload: SavePayload;
    diagnostics: Array<{ code: string; message: string; severity: string }> }>>(`${versionPath(session, version)}/repair`, request, { signal, timeout: 0 });
  return response.data.data;
}
