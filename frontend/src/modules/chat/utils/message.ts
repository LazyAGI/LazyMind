import { legacyKnowledgeConfirmation, type KnowledgeConfirmation } from "@/modules/chat/types/knowledgeConfirmation";
import {
  ChatConversationsResponseFinishReasonEnum,
  type ChatHistory as BaseChatHistory,
  type Query,
} from "@/api/generated/chatbot-client";
import type {
  ChatModelRoute,
  ChatModelSwitchRecord,
  ConversationHistoryItem as CoreConversationHistoryItem,
  ConversationTrailItem,
} from "@/api/generated/core-client";
import { RoleTypes } from "@/modules/chat/constants/common";
import { splitModelOutputContent, splitThinkingContent } from "@/modules/chat/utils/thinking";
import type { ChatMessage } from "@/modules/chat/components/newChatContainer/types";
import type { ChatMention } from "@/modules/chat/components/ChatInput/MentionEditor";
import type { ChatSourceCollection } from "@/modules/chat/utils/sourceAdapter";
import { mailConfirmationMetadata, mailConfirmationTurnSignature, type MailConfirmationMetadata } from "./mailConfirmationReplay";
import { assignSteeringIntent, type SteeringIntentUpdate } from "./steeringTimeline";

const CITE_MESSAGE_PATTERN = /<cite_message>([\s\S]*?)<\/cite_message>\s*/i;
const CITE_MESSAGE_GLOBAL_PATTERN =
  /<cite_message>([\s\S]*?)<\/cite_message>\s*/gi;
const ASK_USER_RECEIPT_PATTERN =
  /^Question sent to user \(ask_id=[^)]+\)\.\s*Waiting for answer on next turn\.?$/i;
const ASK_USER_PROTOCOL_TAG_PATTERN = /<\/?ask_user\b[^>]*>/gi;
const CODEX_REQUEST_MARKER_PATTERN = /^#+\s*My request for Codex:\s*$/im;
const CODEX_IMAGE_TAG_PATTERN = /<\/?image\b[^>]*>/gi;

export function normalizeImportedUserText(text: string | undefined) {
  const value = text || "";
  const marker = CODEX_REQUEST_MARKER_PATTERN.exec(value);
  if (!marker) return value;
  return value
    .slice(marker.index + marker[0].length)
    .replace(CODEX_IMAGE_TAG_PATTERN, "")
    .trim();
}

export function stripAskUserReceipt(
  text: string | undefined,
  hasAskPending: boolean,
) {
  // Some providers occasionally emit the ask_user protocol envelope as plain
  // text instead of making the structured tool call. Keep its user-facing
  // question, but never expose the internal XML-like tags. This also handles
  // an unfinished opening/closing tag while the answer is still streaming.
  const source = text || "";
  const withoutProtocolTags = source.replace(ASK_USER_PROTOCOL_TAG_PATTERN, "");
  const content = withoutProtocolTags === source
    ? source
    : withoutProtocolTags.trim();
  return hasAskPending && ASK_USER_RECEIPT_PATTERN.test(content.trim())
    ? ""
    : content;
}

export function isAskPendingReadOnly(
  askAnswered: boolean | undefined,
  isLatestMessage: boolean,
  hasLaterUserMessage = false,
) {
  return !!askAnswered || (!isLatestMessage && hasLaterUserMessage);
}

export function shouldRenderAskPending(
  _askAnswered: boolean | undefined,
  _isLatestMessage: boolean,
  _hasLaterUserMessage = false,
) {
  // Answered and older cards remain part of the transcript; the renderer uses
  // isAskPendingReadOnly to prevent them from being submitted again.
  return true;
}

export function mailDraftCardsReadOnly(
  disabled: boolean | undefined,
  askAnswered: boolean | undefined,
) {
  return !!disabled || !!askAnswered;
}

export function unansweredMailDrafts(
  askPending: any,
  answeredIds: string[] | undefined,
) {
  const drafts = mailDraftsFromAskPending(askPending);
  const answered = new Set(
    (answeredIds || []).map((id) => String(id).trim()).filter(Boolean),
  );
  return drafts.filter((draft) => {
    const id = String(draft.draft_id || "").trim();
    if (!id || answered.has(id)) {
      return false;
    }
    return String(draft.status || "") !== "sent";
  });
}

export function mailDraftsFromAskPending(askPending: any): any[] {
  if (!askPending || typeof askPending !== "object") {
    return [];
  }
  const listed = Array.isArray(askPending.mail_drafts) ? askPending.mail_drafts : [];
  const drafts = listed.filter((item: any) => item && typeof item === "object" && item.draft_id);
  if (drafts.length) {
    return drafts;
  }
  if (askPending.mail_draft?.draft_id) {
    return [askPending.mail_draft];
  }
  return [];
}

function mailDraftAttachments(draft: any): string[] {
  if (!Array.isArray(draft?.attachments)) {
    return [];
  }
  return draft.attachments.map((item: unknown) => String(item || "").trim()).filter(Boolean);
}

function mergeMailDraftRecord(current: any, incoming: any) {
  if (!current) {
    return incoming;
  }
  if (!incoming) {
    return current;
  }
  if (current.status === "sent" || Number(incoming.revision || 1) < Number(current.revision || 1)) {
    return current;
  }
  const merged = { ...current, ...incoming };
  const currentAttachments = mailDraftAttachments(current);
  if (!Object.prototype.hasOwnProperty.call(incoming, 'attachments') && currentAttachments.length) {
    merged.attachments = currentAttachments;
  }
  return merged;
}

export function mergeAskPending(previous: any, incoming: any) {
  if (!incoming) {
    return previous;
  }
  if (!previous) {
    const drafts = mailDraftsFromAskPending(incoming);
    return drafts.length
      ? { ...incoming, mail_drafts: drafts, mail_draft: drafts[drafts.length - 1] }
      : incoming;
  }
  const merged = new Map<string, any>();
  for (const draft of [...mailDraftsFromAskPending(previous), ...mailDraftsFromAskPending(incoming)]) {
    const draftId = String(draft.draft_id);
    merged.set(draftId, mergeMailDraftRecord(merged.get(draftId), draft));
  }
  const drafts = [...merged.values()];
  // Mail receipts span questions; business metadata and labels belong to one ask ID.
  const sameQuestion = !incoming.ask_id || incoming.ask_id === previous.ask_id;
  return {
    ...(sameQuestion ? previous : {}),
    ...incoming,
    mail_draft_only: incoming.mail_draft_only ?? (mailDraftsFromAskPending(incoming).length > 0),
    mail_draft: drafts[drafts.length - 1] || incoming.mail_draft || previous.mail_draft,
    mail_drafts: drafts.length ? drafts : undefined,
  };
}

interface ChatUserMessageLike {
  delta?: string;
  inputs?: Query[] | null;
}

export type ConversationHistoryRecord = Omit<
  Partial<BaseChatHistory>,
  "feed_back" | "input" | "sources" | "execution"
> &
  Omit<
    Partial<CoreConversationHistoryItem>,
    "feed_back" | "input" | "sources" | "execution" | "failed_attempts"
  > & {
    feed_back?: BaseChatHistory["feed_back"] | number | string;
    input?: Query[] | Array<Record<string, unknown>> | null;
    sources?: ChatSourceCollection | Array<Record<string, unknown>>;
    second_id?: string;
    second_reasoning_content?: string;
    thinking_activity?: string;
    second_result?: string;
    thinking_time_s?: number | string;
    second_thinking_time_s?: number | string;
    tool_call_turns?: number | string;
    mentions?: ChatMention[] | null;
    ask_pending?: ChatMessage["ask_pending"];
    ask_answered?: ChatMessage["ask_answered"];
    ask_saved_answers?: ChatMessage["ask_saved_answers"];
    mail_confirmation?: MailConfirmationMetadata;
    execution?: ExternalExecutionProjection;
    external_user_only?: boolean;
    run_id?: string;
    run_status?: "completed" | "interrupted" | "failed" | "cancelled";
    run_terminal?: Record<string, unknown>;
    model_route?: ChatModelRoute;
    failed_attempts?: Array<{
      result?: string;
      run_id?: string;
      run_status?: "interrupted" | "failed";
      run_terminal?: Record<string, unknown>;
      model_route?: ChatModelRoute;
      model_switches?: ChatModelSwitchRecord[];
      create_time?: string;
    }>;
    steering_messages?: Array<{
      id?: string;
      text?: string;
      target_history_id?: string;
      assistant_snapshot?: string;
      assistant_segment?: string;
      reasoning_content?: string;
      accepted_at?: string;
      intent_updated?: SteeringIntentUpdate;
    }>;
    assistant_remainder?: string;
    knowledge_confirmations?: KnowledgeConfirmation[];
  };

export interface ExternalExecutionProjection {
  run_id: string;
  history_id: string;
  provider: string;
  model?: string;
  status: "pending" | "running" | "completed" | "failed" | "stopped";
  host_id?: string;
  host_online: boolean;
  claim_count: number;
  recovery_count: number;
  event_count: number;
  invocation: {
    total: number;
    running: number;
    succeeded: number;
    failed: number;
    interrupted: number;
    tools: string[];
  };
  workflows: Array<{
    session_id: string;
    workflow_id: string;
    status: string;
    current_step_id?: string;
    state_version: number;
    artifact_count: number;
    artifact_revision_count: number;
  }>;
  artifact_count: number;
  artifact_revision_count: number;
  error_message?: string;
  claimed_at?: string;
  last_heartbeat_at?: string;
  completed_at?: string;
  created_at: string;
  updated_at: string;
}

export type ConversationTrailRecord = ConversationTrailItem & {
  history_id?: string;
  seq?: number;
  depth?: number;
  parent_history_id?: string;
  source?: string;
  summary?: string;
  question?: string;
};

interface BuildChatMessageListOptions {
  fallbackCreateTime?: string;
  isGenerating?: boolean;
  reverseHistory?: boolean;
  stripCitations?: boolean;
}

export function normalizeMessageInputs(
  inputs?: Query[] | null,
  fallbackText?: string,
): Query[] {
  const normalizedInputs = Array.isArray(inputs)
    ? inputs
        .filter((item): item is Query => !!item)
        .map((item) => ({ ...item }))
    : [];

  const trimmedFallbackText = fallbackText?.trim();
  const hasTextInput = normalizedInputs.some((item) => {
    const inputType = item.input_type || "text";
    return inputType === "text" && !!item.text?.trim();
  });

  if (!hasTextInput && trimmedFallbackText) {
    normalizedInputs.unshift({
      input_type: "text",
      text: fallbackText,
    });
  }

  return normalizedInputs;
}

export function getRegenerationInputs(
  userMessage?: ChatUserMessageLike,
): Query[] {
  if (!userMessage) {
    return [];
  }

  return normalizeMessageInputs(userMessage.inputs, userMessage.delta);
}

export function getCitationFromText(text?: string) {
  return text?.match(CITE_MESSAGE_PATTERN)?.[1]?.trim() || "";
}

export function getCitationsFromText(text?: string) {
  return Array.from((text || "").matchAll(CITE_MESSAGE_GLOBAL_PATTERN))
    .map((match) => match[1]?.trim())
    .filter(Boolean);
}

export function stripCitationFromText(text?: string) {
  return (text || "").replace(CITE_MESSAGE_GLOBAL_PATTERN, "").trim();
}

export function buildChatMessageListFromHistory(
  history?: Array<ConversationHistoryRecord | CoreConversationHistoryItem> | null,
  options: BuildChatMessageListOptions = {},
) {
  const {
    fallbackCreateTime = "",
    isGenerating = false,
    reverseHistory = true,
    stripCitations = true,
  } = options;
  const records = Array.isArray(history)
    ? reverseHistory
      ? [...history].reverse()
      : history
    : [];
  const lastRecord = records[records.length - 1];
  const list: any[] = [];

  records.forEach((rawRecord) => {
    const recordStart = list.length;
    // The generated Core schema is intentionally permissive. Normalize it at
    // this boundary before constructing the stricter UI message shape.
    const record = rawRecord as ConversationHistoryRecord;
    const normalizedInputs = normalizeMessageInputs(
      record.input as Query[] | null | undefined,
      record.query,
    );
    const displayInputs = normalizedInputs as (Query & { filename?: string; fork_unavailable?: boolean })[];
    const textInput = normalizedInputs.find((input) => {
      const inputType = input.input_type || "text";
      return inputType === "text" && !!input.text;
    });
    const rawQuery = normalizeImportedUserText(record.query || textInput?.text || "");
    const citeMessages = getCitationsFromText(rawQuery);
    const displayQuery = stripCitations
      ? stripCitationFromText(rawQuery)
      : rawQuery;

    const automaticTurn = record.synthetic_source === "driver" || record.synthetic_source === "auto_continue";
    list.push({
      role: automaticTurn ? RoleTypes.SYSTEM : RoleTypes.USER,
      mail_confirmation: mailConfirmationMetadata(record.mail_confirmation),
      history_id: record.id,
      seq: record.seq,
      delta: displayQuery,
      display_delta: displayQuery,
      cite_message: citeMessages.join("\n\n"),
      cite_messages: citeMessages,
      images: displayInputs
        ?.filter((input) => input.input_type === "image" && !input.fork_unavailable)
        .map((image) => ({
          base64: image?.input_base64 || image?.uri,
          uid: image.file_id,
        })),
      files: displayInputs
        ?.filter((input) => input.input_type === "file" || (input.input_type === "image" && input.fork_unavailable))
        .map((file) => ({
          name: file.filename || file?.uri?.split("/").pop(),
          ...(file.fork_unavailable ? { unavailable: true } : {}),
          uid: file.file_id,
          uri: file.fork_unavailable ? undefined : file.uri,
        })),
      finish_reason: ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
      inputs: normalizedInputs,
      create_time: record.create_time || fallbackCreateTime,
      mentions: Array.isArray(record.mentions) ? record.mentions : [],
      collected_inputs: Array.isArray((record as any).collected_inputs)
        ? (record as any).collected_inputs
        : [],
    });

    if (record.external_user_only) {
      return;
    }

    const failedAttempts = Array.isArray(record.failed_attempts)
      ? record.failed_attempts
      : [];
    failedAttempts.forEach((attempt, attemptIndex) => {
      const attemptResult = splitThinkingContent(attempt.result, undefined);
      const attemptId = `${record.id || "history"}:failed:${
        attempt.run_id || attemptIndex
      }`;
      list.push({
        role: RoleTypes.ASSISTANT,
        reasoning_content: attemptResult.reasoning_content,
        delta: attemptResult.content,
        raw_delta: attempt.result || "",
        finish_reason:
          ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
        id: attemptId,
        history_id: attemptId,
        original_history_id: record.id,
        run_id: attempt.run_id,
        run_status:
          attempt.run_status || attempt.run_terminal?.status || "failed",
        run_terminal: attempt.run_terminal,
        model_route: attempt.model_route,
        model_switches: attempt.model_switches,
        create_time: attempt.create_time,
        archived_failure: true,
      });
    });

    const isLastRecord = record === lastRecord;
    const isActuallyGenerating = isGenerating && isLastRecord;
    const steeringMessages = Array.isArray(record.steering_messages)
      ? record.steering_messages
      : [];
    const splitResult = record.model_output
      ? splitModelOutputContent(record.result, record.reasoning_content)
      : splitThinkingContent(record.result, record.reasoning_content);
    const askState = record as any;
    const legacyConfirmation = legacyKnowledgeConfirmation(askState.ask_pending, askState.ask_answered, askState.ask_saved_answers);
    const confirmations = [...(record.knowledge_confirmations ?? [])];
    if (legacyConfirmation && !confirmations.some(card => card.confirmation_id === legacyConfirmation.confirmation_id)) {
      confirmations.unshift(legacyConfirmation);
    }
    const hasAskPending = !!askState.ask_pending && !legacyConfirmation;
    const fullAssistantContent = stripAskUserReceipt(
      splitResult.content,
      hasAskPending,
    );
    const assistantSnapshots = steeringMessages.map((steeringMessage) =>
      String(steeringMessage?.assistant_snapshot || ""),
    );
    let snapshotOffset = 0;
    const snapshotsAreDurablePrefixes = assistantSnapshots.every((snapshot) => {
      if (!snapshot) return true;
      if (
        snapshot.length < snapshotOffset ||
        !fullAssistantContent.startsWith(snapshot)
      ) {
        return false;
      }
      snapshotOffset = snapshot.length;
      return true;
    });
    let assistantOffset = 0;
    steeringMessages.forEach((steeringMessage, steeringIndex) => {
      const steeringID = String(steeringMessage?.id || "").trim();
      const steeringText = String(steeringMessage?.text || "").trim();
      if (!steeringID || !steeringText) {
        return;
      }
      const snapshot = snapshotsAreDurablePrefixes
        ? assistantSnapshots[steeringIndex]
        : "";
      const rawSegment = steeringMessage.assistant_segment ?? fullAssistantContent.slice(
          assistantOffset,
          snapshot.length,
        );
      const segmentResult = record.model_output
        ? splitModelOutputContent(rawSegment, steeringMessage.reasoning_content)
        : { content: rawSegment, reasoning_content: steeringMessage.reasoning_content || "" };
      const segment = stripAskUserReceipt(segmentResult.content, hasAskPending);
      // Reasoning without user-facing text is an interrupted pre-answer
      // placeholder, not a completed assistant segment. Omitting it here keeps
      // refreshed history identical to the live steering timeline without
      // affecting ordinary (non-steering) reasoning messages.
      const segmentConfirmations = confirmations.filter(card => card.steering_segment === steeringIndex);
      if (segment.trim() || segmentConfirmations.length) {
        list.push({
          id: `steering-segment:${steeringID}`,
          history_id: `steering-segment:${record.id || "history"}:${steeringID}`,
          original_history_id: record.id,
          seq: record.seq,
          role: RoleTypes.ASSISTANT,
          reasoning_content: segmentResult.reasoning_content,
          intent_updated: steeringMessage.intent_updated,
          delta: segment,
          raw_delta: rawSegment,
          finish_reason:
            ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
          create_time: steeringMessage.accepted_at || record.create_time,
          steering_segment: true,
          knowledge_segment: steeringIndex,
          ...(segmentConfirmations.length ? { knowledge_confirmations: segmentConfirmations } : {}),
          steering_follow_up_id: steeringID,
          model_route: record.model_route,
          fork_read_only: (record as any).fork_read_only,
        });
        assistantOffset = snapshot.length;
      }
      list.push({
        id: `steering:${steeringID}`,
        history_id: steeringMessage.target_history_id || record.id,
        seq: record.seq,
        role: RoleTypes.USER,
        delta: steeringText,
        display_delta: steeringText,
        inputs: [{ input_type: "text", text: steeringText }],
        finish_reason:
          ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
        create_time: steeringMessage.accepted_at || record.create_time,
        is_resumed: true,
        steering_message: true,
        steering_follow_up_id: steeringID,
      });
    });

    const rawRemainder = record.assistant_remainder ?? (snapshotsAreDurablePrefixes
      ? fullAssistantContent.slice(assistantOffset)
      : fullAssistantContent);
    const remainderResult = record.model_output && record.assistant_remainder !== undefined
      ? splitModelOutputContent(rawRemainder, record.reasoning_content)
      : splitResult;
    const displayAssistantContent = stripAskUserReceipt(record.model_output && record.assistant_remainder !== undefined
      ? remainderResult.content : rawRemainder, hasAskPending);
    const displayReasoningContent = steeringMessages.length > 0
      && record.assistant_remainder !== undefined
      ? record.model_output ? remainderResult.reasoning_content : record.reasoning_content || ""
      : splitResult.reasoning_content;
    const assistantMessage: any = {
      role: RoleTypes.ASSISTANT,
      knowledge_segment: steeringMessages.length,
      ...(confirmations.length ? {
        knowledge_confirmations: confirmations.filter(card => card.steering_segment >= steeringMessages.length),
      } : {}),
      reasoning_content: displayReasoningContent,
      thinking_activity: steeringMessages.length ? undefined : record.thinking_activity,
      delta: displayAssistantContent,
      exports: record.exports,
      raw_delta: assistantOffset > 0 || record.assistant_remainder !== undefined
        ? rawRemainder
        : record.result || "",
      ...(record.model_output ? { raw_reasoning_content: record.reasoning_content || "" } : {}),
      finish_reason: isActuallyGenerating
        ? ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified
        : ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
      history_id: record.id,
      seq: record.seq,
      sources: record.sources,
      feed_back: record.feed_back,
      thinking_time_s: record.thinking_time_s,
      tool_call_turns: record.tool_call_turns,
      intent_updated: (record as any).intent_updated,
      execution: record.execution,
      run_id: record.run_id,
      run_status: isActuallyGenerating ? undefined : record.run_status,
      prompt_questions: (record as any).prompt_questions,
      run_terminal: isActuallyGenerating ? undefined : record.run_terminal,
      performance_metrics: (record as any).performance_metrics,
      model_route: record.model_route,
      model_switches: record.model_switches,
      model_output: record.model_output,
      fork_read_only: (record as any).fork_read_only,
    };

    // Restore ask_pending from persisted ext so the AskCard is visible after page reload.
    if (hasAskPending) {
      assistantMessage.ask_pending = (record as any).ask_pending;
      assistantMessage.env_input_result = (record as any).env_input_result;
      // Restore partially-filled answers so the wizard resumes where the user left off.
      if ((record as any).ask_saved_answers) {
        assistantMessage.ask_saved_answers = (record as any).ask_saved_answers;
      }
      // Mark as answered so the card is disabled when the user already replied.
      if ((record as any).ask_answered) {
        assistantMessage.ask_answered = true;
      }
      if (Array.isArray((record as any).answered_mail_draft_ids)) {
        assistantMessage.answered_mail_draft_ids = (
          record as any
        ).answered_mail_draft_ids
          .map((id: unknown) => String(id || "").trim())
          .filter(Boolean);
      }
    }

    list.push(assistantMessage);
    const intent = (record as any).intent_updated;
    if (typeof intent?.steering_segment_id === "string") {
      const attributed = assignSteeringIntent(list.slice(recordStart), record.id || "", intent);
      list.splice(recordStart, list.length - recordStart, ...attributed);
    }
  });

  const lastAssistant = list[list.length - 1];
  if (
    isGenerating &&
    (!lastAssistant ||
      lastAssistant.finish_reason ===
        ChatConversationsResponseFinishReasonEnum.FinishReasonStop)
  ) {
    list.push({
      role: RoleTypes.USER,
      delta: "",
      finish_reason: ChatConversationsResponseFinishReasonEnum.FinishReasonStop,
      inputs: [],
      is_resumed: true,
    });
    list.push({
      role: RoleTypes.ASSISTANT,
      delta: "",
      reasoning_content: "",
      finish_reason:
        ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
      answers: [],
      sources: [],
    });
  }

  return list;
}

export function mergeConversationTrailIntoMessageList(
  messageList: any[],
  trailItems?: ConversationTrailRecord[] | null,
) {
  if (!Array.isArray(trailItems) || trailItems.length === 0) {
    return messageList;
  }
  const trailByHistoryID = new Map(
    trailItems
      .filter((item) => Boolean(item?.history_id))
      .map((item) => [item.history_id as string, item]),
  );
  if (trailByHistoryID.size === 0) {
    return messageList;
  }

  let changed = false;
  const mergedList = messageList.map((item) => {
    const historyID = item?.history_id || item?.id;
    const trail = historyID ? trailByHistoryID.get(historyID) : undefined;
    if (!trail) {
      return item;
    }
    if (item?.role === RoleTypes.ASSISTANT) {
      return item;
    }
    const nextItem = {
      ...item,
      seq: trail.seq ?? item.seq,
      trail_depth: trail.depth ?? 0,
      trail_parent_history_id: trail.parent_history_id || "",
      trail_source: trail.source || "",
      trail_summary: trail.summary || "",
      trail_question: trail.question || "",
      cite_history_ids:
        item.cite_history_ids ??
        (trail.parent_history_id ? [trail.parent_history_id] : undefined),
    };
    if (
      nextItem.seq !== item.seq ||
      nextItem.trail_depth !== item.trail_depth ||
      nextItem.trail_parent_history_id !== item.trail_parent_history_id ||
      nextItem.trail_source !== item.trail_source ||
      nextItem.trail_summary !== item.trail_summary ||
      nextItem.trail_question !== item.trail_question ||
      nextItem.cite_history_ids !== item.cite_history_ids
    ) {
      changed = true;
    }
    return nextItem;
  });
  return changed ? mergedList : messageList;
}

/** Prefer cached (in-memory) list over API list when switching back to a
 * conversation with an active stream. The cache always reflects the latest
 * client-side state (including edits and truncations), whereas the API list
 * may lag behind or contain messages that were already truncated by the user.
 * Fall back to the API list only when the cache is empty. */
export function mergeChatMessageLists(
  apiList: any[] = [],
  cachedList?: any[] | null,
) {
  const api = Array.isArray(apiList) ? apiList : [];
  const cached = Array.isArray(cachedList) ? cachedList : [];
  if (cached.length === 0) {
    return api;
  }
  if (api.length === 0) {
    return cached;
  }

  const messageKey = (item: any) => item?.history_id || item?.id || "";
  const apiKeys = new Set(api.map(messageKey).filter(Boolean));
  const hasPersistedOverlap = cached.some((item) =>
    apiKeys.has(messageKey(item)),
  );
  if (!hasPersistedOverlap) {
    return cached;
  }

  const apiUserTexts = new Set(
    api
      .filter((item) => item?.role === RoleTypes.USER)
      .map((item) => String(item?.display_delta || item?.delta || "").trim())
      .filter(Boolean),
  );
  const apiAssistantTexts = new Set(
    api
      .filter((item) => item?.role === RoleTypes.ASSISTANT)
      .map((item) => String(item?.raw_delta || item?.delta || "").trim())
      .filter(Boolean),
  );
  const apiHasAskPending = api.some(
    (item) => item?.role === RoleTypes.ASSISTANT && item?.ask_pending,
  );

  const unpersistedTail = cached.filter((item) => {
    const key = messageKey(item);
    if (key) {
      return !apiKeys.has(key);
    }
    const text = String(
      item?.display_delta || item?.raw_delta || item?.delta || "",
    ).trim();
    if (item?.role === RoleTypes.USER && text && apiUserTexts.has(text)) {
      return false;
    }
    if (item?.role === RoleTypes.ASSISTANT) {
      if (item?.ask_pending && apiHasAskPending) {
        return false;
      }
      if (text && apiAssistantTexts.has(text)) {
        return false;
      }
    }
    return true;
  });

  const reconciled = api.map(item => {
    if (item.role !== RoleTypes.USER || !item.mail_confirmation) return item;
    const previous = cached.find(candidate => candidate.role === RoleTypes.USER &&
      messageKey(candidate) === messageKey(item) && candidate.mail_confirmation_replay_key);
    if (!previous || !messageKey(item) ||
        JSON.stringify(mailConfirmationMetadata(previous.mail_confirmation)) !== JSON.stringify(mailConfirmationMetadata(item.mail_confirmation)) ||
        mailConfirmationTurnSignature(previous) !== mailConfirmationTurnSignature(item)) return item;
    return { ...item, mail_confirmation_replay_key: previous.mail_confirmation_replay_key };
  });
  return [...reconciled, ...unpersistedTail];
}
