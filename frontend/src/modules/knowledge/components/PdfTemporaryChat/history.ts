import type { ConversationHistoryItem } from "@/api/generated/core-client";

import { ChatServiceApi } from "@/modules/chat/utils/request";

export interface DocumentConversation {
  conversation_id: string;
  display_name: string;
  summary: string;
  update_time: string;
}

export async function getDocumentConversations(dataset: string, document: string, signal: AbortSignal, id?: string) {
  const records = new Map<string, DocumentConversation>();
  let pageToken: string | undefined;
  do {
    const response = await ChatServiceApi().listDocumentPreviewHistory(dataset, document, pageToken, signal, id);
    for (const row of response.data.conversations || []) {
      if (row.conversation_id) records.set(row.conversation_id, {
        conversation_id: row.conversation_id, display_name: row.display_name || "",
        summary: row.summary || "", update_time: row.update_time || "",
      });
    }
    pageToken = response.data.next_page_token || undefined;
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
