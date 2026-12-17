import { cleanSelectedAnswer } from "./cleanSelectedAnswer";
import type { ChatModelSelectionRequest } from "@/modules/chat/store/modelSelection";
import { AgentAppsAuth } from "@/components/auth";
import { axiosInstance, BASE_URL } from "@/components/request";
import { Method, SSE } from "@/modules/chat/utils/sse";
import type { ConversationHistoryItem } from "@/api/generated/core-client";

export interface SelectedSource {
  dataset_id: string;
  document_id: string;
  file_name: string;
  source_sha256?: string;
  datasetName?: string;
  title?: string;
  unavailable?: string;
}
export interface QaHistory {
  conversation_id: string;
  display_name?: string;
  summary?: string;
  update_time?: string;
}
export interface QaTurn {
  question: string;
  answer: string;
  failed?: boolean;
  generating?: boolean;
}

const endpoint = () => `${BASE_URL}/api/core/conversations`;
export const sourceKey = (item: SelectedSource) => JSON.stringify([item.dataset_id, item.document_id]);
function pathId(value: unknown): value is string {
  return typeof value === "string" && value.length > 0 && value.length <= 255 && value.trim() === value
    && ![".", ".."].includes(value) && !/[/\\%]/.test(value) && !/\p{Cc}|\p{Cs}/u.test(value);
}
const segment = (id: string) => encodeURIComponent(id).replace(/[!'()*]/g, char => "%" + char.charCodeAt(0).toString(16).toUpperCase());
export function originalPath(source: SelectedSource) {
  if (!pathId(source.dataset_id) || !pathId(source.document_id)) return;
  return `/lib/knowledge/knowledge/${segment(source.dataset_id)}/${segment(source.document_id)}`;
}
export function boundOriginal(path: string, conversation: string) {
  return path + (path.includes("?") ? "&" : "?") + "qaConversation=" + segment(conversation);
}

function conflict(): never {
  throw Object.assign(new Error("Selected originals unavailable"), { status: 409 });
}
export function selectedScope(sources: SelectedSource[]) {
  if (!sources.length || sources.length > 12 || new Set(sources.map(sourceKey)).size !== sources.length) conflict();
  return sources.map(source => {
    if (!originalPath(source) || source.unavailable) conflict();
    const { dataset_id, document_id, source_sha256 } = source;
    return { dataset_id, document_id, ...(source_sha256 && { source_sha256 }) };
  });
}

export async function listSelectedQa(sources: SelectedSource[], signal: AbortSignal, page?: string) {
  const { data } = await axiosInstance.get(`${endpoint()}`, {
    signal, params: { view: "document_set_history", document_set: JSON.stringify(selectedScope(sources)), page_size: 30, page_token: page },
    timeout: 30000, silentError: true,
  } as never);
  const rows: QaHistory[] = data?.conversations ?? [];
  if (!Array.isArray(rows) || rows.some(item => !pathId(item?.conversation_id))) conflict();
  return { rows, next: data.next_page_token as string | undefined };
}

// :detail reauthorizes and rehashes all originals in this exact conversation.
// Never fetch a transcript or load a reader on a different document set.
export async function readSelectedBindings(id: string, signal: AbortSignal): Promise<SelectedSource[]> {
  if (!pathId(id)) conflict();
  const { data } = await axiosInstance.get(`${endpoint()}/${segment(id)}:detail`, {
    signal, timeout: 60000, silentError: true,
  } as never);
  const context = data?.conversation?.document_context;
  const bound: SelectedSource[] = context?.document_set;
  if (data?.conversation?.conversation_id !== id || context?.paper_assistant !== true
    || !Array.isArray(bound) || bound.some(item => !item || !/^[a-f0-9]{64}$/i.test(item.source_sha256 || ""))) conflict();
  selectedScope(bound);
  return bound;
}

export async function readSelectedQa(id: string, sources: SelectedSource[], signal: AbortSignal) {
  const expected = selectedScope(sources);
  const bound = await readSelectedBindings(id, signal);
  if (bound.length !== expected.length) conflict();
  const url = `${endpoint()}/${segment(id)}`;
  const options = { signal, timeout: 60000, silentError: true };
  const verified = sources.map((source, index) => {
    const item = bound[index];
    if (!item || sourceKey(item) !== sourceKey(source)
      || (!item.source_sha256 || source.source_sha256 && item.source_sha256.toLowerCase() !== source.source_sha256.toLowerCase())) conflict();
    return { ...source, file_name: item.file_name || source.file_name, source_sha256: item.source_sha256 };
  });
  const turns: QaTurn[] = [];
  const ids = new Set<string>();
  const pages = new Set<string>();
  let page: string | undefined;
  do {
    if (signal.aborted) throw new Error("Cancelled");
    const response = await axiosInstance.get(url + ":history", {
      ...options, params: { page_size: 100, page_token: page },
    });
    const result = response.data;
    if (result?.conversation_id && result.conversation_id !== id) conflict();
    for (const turn of (result.history || []) as ConversationHistoryItem[]) {
      if (turn.id && ids.has(turn.id)) continue;
      if (turn.id) ids.add(turn.id);
      const question = turn.query || turn.input?.map(item => (item as {text?: string}).text).filter(Boolean).join("\n") || "";
      const status = turn.run_status || turn.run_terminal?.status;
      const generating = status === "generating";
      turns.push({question, answer: cleanSelectedAnswer(turn.result || ""), generating, failed: !generating && (!turn.result || !!status && status !== "completed")});
    }
    page = result.next_page_token;
    if (page && pages.has(page)) throw new Error("Repeated transcript page");
    if (page) pages.add(page);
  } while (page);
  return { sources: verified, turns: turns.reverse() };
}

interface StreamEvent extends CustomEvent { data?: string; status?: number; readyState?: number }
export function askSelectedQa(id: string, sources: SelectedSource[], query: string, signal: AbortSignal, update: (answer: string) => void, model?: ChatModelSelectionRequest) {
  if (!pathId(id) || !query.trim()) conflict();
  const payload = JSON.stringify({
    conversation_id: id, query, stream: true, surface: "knowledge_document_preview",
    ...(model && {initial_model_selection: model}),
    document_context: { paper_assistant: true, document_set: selectedScope(sources) },
  });
  return new Promise<string>((resolve, reject) => {
    if (signal.aborted) { reject(new Error("Cancelled")); return; }
    let answer = "", done = false;
    const finish = (error?: unknown) => {
      if (done) return;
      done = true;
      signal.removeEventListener("abort", abort);
      const cleaned = cleanSelectedAnswer(answer);
      if (error || !cleaned.trim()) reject(error || new Error("Empty response"));
      else resolve(cleaned);
      queueMicrotask(() => stream.close());
    };
    const abort = () => finish(new Error("Cancelled"));
    const stream = new SSE(endpoint() + ":chat", {
      method: Method.POST, timeout: 1800000, manual: true, payload,
      headers: { "Content-Type":"application/json", Accept:"text/event-stream", ...AgentAppsAuth.getAuthHeaders() },
      callbacks: {
        message(event: StreamEvent) {
          if (done || !event.data) return;
          if (event.data.trim() === "[DONE]") { finish(); return; }
          try {
            const { result, error } = JSON.parse(event.data);
            if (error) { finish(error); return; }
            if (!result) return;
            if (result.conversation_id && result.conversation_id !== id) conflict();
            if (typeof result.delta === "string" && (result.delta || result.delta_mode === "replace")) {
              answer = result.delta_mode === "replace" ? result.delta : answer + result.delta;
              update(cleanSelectedAnswer(answer));
            }
            if (result.runtime_event?.type === "run_finished") {
              finish(result.runtime_event.data?.status === "completed" ? undefined : new Error("Interrupted"));
            } else if (result.finish_reason && result.finish_reason !== "FINISH_REASON_UNSPECIFIED") {
              finish(result.finish_reason === "FINISH_REASON_STOP" ? undefined : new Error("Incomplete"));
            }
          } catch (error) { finish(error); }
        },
        error: finish,
        timeout: abort,
        abort,
        readystatechange(event: StreamEvent) {
          // XHR reports DONE before delivering the final chunk or HTTP error.
          if (event.readyState === 2) setTimeout(abort, 0);
        },
      },
    });
    signal.addEventListener("abort", abort, {once:true});
    stream.stream();
  });
}
