import type { ConversationHistoryItem } from "@/api/generated/core-client";

import { ChatServiceApi } from "@/modules/chat/utils/request";

export interface DocumentConversation {
  conversation_id: string;
  display_name: string;
  summary: string;
  update_time: string;
}

export async function getDocumentConversationsPage(dataset: string, document: string, signal: AbortSignal, pageToken?: string, id?: string) {
  const response = await ChatServiceApi().listDocumentPreviewHistory(dataset, document, pageToken, signal, id);
  const rows = (response.data.conversations || []).filter(row => row.conversation_id).map(row => ({
    conversation_id: row.conversation_id!, display_name: row.display_name || "",
    summary: row.summary || "", update_time: row.update_time || "",
  }));
  return { rows, nextPageToken: response.data.next_page_token || undefined };
}

export async function getDocumentConversations(dataset: string, document: string, signal: AbortSignal, id?: string) {
  const records = new Map<string, DocumentConversation>();
  let pageToken: string | undefined;
  do {
    const page = await getDocumentConversationsPage(dataset, document, signal, pageToken, id);
    for (const row of page.rows) records.set(row.conversation_id, row);
    pageToken = page.nextPageToken;
  } while (pageToken && !signal.aborted);
  return [...records.values()];
}

export async function getDocumentTranscript(id: string, isCurrent: () => boolean) {
  const history: ConversationHistoryItem[] = [];
  const seen = new Set<string>();
  let pageToken: string | undefined;
  do {
    const response = await ChatServiceApi().conversationServiceGetConversationHistory({ name: id, pageToken, pageSize: 100 });
    for (const turn of response.data.history || []) {
      if (turn.id && seen.has(turn.id)) continue;
      history.push(turn);
      if (turn.id) seen.add(turn.id);
    }
    pageToken = response.data.next_page_token || undefined;
  } while (pageToken && isCurrent());
  return history;
}
