import MarkdownIt from 'markdown-it';
import { ChatConversationsResponseFinishReasonEnum } from '@/api/generated/chatbot-client';
import { TOPIC_EXPLAINER_PROFILE, type AgentProfile } from '../../constants/agentProfile';
import { RoleTypes } from '../../constants/common';
import { exportCitationMarkdown } from '../../utils/chatExportCitations';
import { chatExportContent } from '../../utils/chatExportContent';
import type { ChatSourceCollection } from '../../utils/sourceAdapter';
import { getTopicExplainerAnswer } from '../../utils/topicExplainerAnswer';
import { getHtmlFilename, isTopicExplainerHtml } from '../MarkdownViewer/topicExplainerPreview';
import type { ChatExport, ChatMessage } from '../newChatContainer/types';
import type { ArtifactPreviewTarget } from './target';

export interface MessageDelivery {
  id: string;
  target: ArtifactPreviewTarget;
}

export function messageExportDeliveries(
  conversationId: string, historyId: string, content: string, rawContent: string | undefined,
  exports: ChatExport[], sources: ChatSourceCollection,
): MessageDelivery[] {
  if (!exports.length) return [];
  const body = chatExportContent(content, rawContent);
  let cursor = 0;
  const deliveries: MessageDelivery[] = [];
  for (const item of exports) {
    if (item.start < cursor || item.end <= item.start || item.end > body.length) continue;
    cursor = item.end;
    deliveries.push({
      id: item.export_id,
      target: {
        key: `${conversationId}:${historyId}:${item.export_id}`,
        conversationId,
        filename: item.filename,
        content: exportCitationMarkdown(body.slice(item.start, item.end), sources, window.location.origin),
        mimeType: 'text/markdown',
      },
    });
  }
  return deliveries;
}

const markdown = new MarkdownIt();
const publicationMarker = /data-lazymind-(?:topic|technical)-explainer\b/i;
type DeliveryMessage = ChatMessage & { id?: string; fork_read_only?: boolean };

export function hasMessageDeliveries(message: DeliveryMessage): boolean {
  const status = message.run_terminal?.status ?? message.run_status;
  const complete = status
    ? status === 'completed'
    : message.finish_reason === ChatConversationsResponseFinishReasonEnum.FinishReasonStop;
  return Boolean(complete && (message.history_id || message.id) &&
    (message.role === RoleTypes.ASSISTANT || message.role === 'assistant') && !message.fork_read_only &&
    (message.exports?.length || publicationMarker.test(message.display_delta || message.delta || '') ||
      publicationMarker.test(message.raw_delta || '')));
}

export function collectMessageDeliveries(
  conversationId: string, messages: DeliveryMessage[], profile?: AgentProfile,
): MessageDelivery[] {
  const deliveries = new Map<string, MessageDelivery>();
  for (const message of messages) {
    if (!hasMessageDeliveries(message)) continue;
    const historyId = (message.history_id || message.id)!;
    for (const item of messageExportDeliveries(conversationId, historyId, message.delta ?? '', message.raw_delta,
      message.exports ?? [], message.sources ?? [])) {
      deliveries.set(item.id, item);
    }
    if (profile !== TOPIC_EXPLAINER_PROFILE) continue;
    // Use the same answer as ChatMessageContent, including publications that
    // precede a later tool round. Never index the raw tool output itself.
    const body = getTopicExplainerAnswer(message);
    if (!publicationMarker.test(body)) continue;
    // The explainer publisher writes a marked, top-level HTML fence into this
    // reply. A quoted example or an unfinished fence isn't a publication.
    const lines = body.replace(/\r\n?/g, '\n').split('\n');
    let index = 0;
    for (const token of markdown.parse(body, {})) {
      if (token.type !== 'fence' || token.level !== 0 || !/^html?(?:\s|$)/i.test(token.info.trim()) || !token.map) continue;
      const opening = lines[token.map[0]]?.match(/^ {0,3}(\x60{3,}|~{3,})/)?.[1];
      const closing = lines[token.map[1] - 1]?.trim() ?? '';
      if (!opening || !closing.startsWith(opening) || closing.replace(/^~+|^\x60+/, '')) continue;
      const content = token.content.trim();
      if (!isTopicExplainerHtml(content)) continue;
      const id = `${historyId}:topic-explainer:${index++}`;
      deliveries.set(id, {
        id,
        target: {
          key: `${conversationId}:${id}`,
          conversationId, content,
          filename: getHtmlFilename(content),
          mimeType: 'text/html',
        },
      });
    }
  }
  return [...deliveries.values()];
}
