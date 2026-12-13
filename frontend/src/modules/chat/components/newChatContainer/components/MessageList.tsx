import React, { useEffect, useMemo, useRef, useState } from "react";
import { Button, Input, Space, Tooltip } from "antd";
import {
  AppstoreOutlined,
  BookOutlined,
  CloseOutlined,
  CommentOutlined,
  CopyOutlined,
  DatabaseOutlined,
  EditOutlined,
  FileTextOutlined,
  ThunderboltOutlined,
} from "@ant-design/icons";
import { RoleTypes } from "@/modules/chat/constants/common";
import AssistantMessage from "../../AssistantMessage";
import PaperFollowUps from "./PaperFollowUps";
import ChatImages from "../../ChatImages";
import ChatFiles from "../../ChatFiles";
import type { PreferenceType } from "../../MultiAnswerDisplay";
import "../index.scss";
import dayjs from "dayjs";
import { useWorkflowMentionNames, workflowMentionLabel } from "@/modules/chat/store/workflowMentionNames";
import { useTranslation } from "react-i18next";
import type { ChatMention } from "../../ChatInput/MentionEditor";
import {
  CHAT_SELECT_CONVERSATION_EVENT,
  getChatConversationPath,
} from "@/modules/chat/constants/chat";
import { IdentityAvatar } from "@/modules/identityAvatar";
import type { ChatSource } from "@/modules/chat/utils/sourceAdapter";
import { mailDraftsFromAskPending } from "@/modules/chat/utils/message";
import { findEditableUserMessageIndex } from "../utils/citeMessage";

const WORKFLOW_CONTROL_NOTIFICATION_PATTERN = /^\[LazyMind action_id=[^\]\r\n]+\]\r?\nLazyMind workflow \S+ has a control notification\. Call workflow\.state first; the notification may be delayed\.[\s\S]*Do not create a new workflow\.$/;

const MENTION_ICONS = {
  knowledge_base: <DatabaseOutlined />,
  skill: <ThunderboltOutlined />,
  workflow: <AppstoreOutlined />,
  tool: <ThunderboltOutlined />,
  file: <FileTextOutlined />,
  conversation: <CommentOutlined />,
  document_directory: <BookOutlined />,
};

function mentionHref(mention: ChatMention) {
  const id = encodeURIComponent(mention.resource_id);
  switch (mention.type) {
    case "knowledge_base":
      return `/lib/knowledge/detail/${id}`;
    case "skill":
      return `/memory-management/skills/${id}`;
    case "workflow":
      return mention.resource_id.startsWith("builtin:")
        ? `/memory-management/workflows/builtin/${encodeURIComponent(mention.resource_id.slice(8))}`
        : `/memory-management/workflows/${id}`;
    case "tool":
      return "/settings?section=system_tools";
    case "conversation":
      return getChatConversationPath(mention.resource_id);
    case "document_directory":
      return `/document-directories/${id}`;
    default:
      return undefined;
  }
}

function UserMessageWithMentions({ text, mentions }: { text: string; mentions?: ChatMention[] }) {
  const { i18n } = useTranslation();
  const workflowNames = useWorkflowMentionNames(i18n?.resolvedLanguage || i18n?.language || "");
  if (!Array.isArray(mentions) || mentions.length === 0) return <>{text}</>;
  let cursor = 0;
  const ranges = mentions.map((mention) => {
    const displayName = String(mention.display_name || "");
    let start = -1;
    if (displayName) {
      start = Number.isInteger(mention.start) ? mention.start! : text.indexOf(displayName, cursor);
      if (start < cursor || text.slice(start, start + displayName.length) !== displayName) {
        start = text.indexOf(displayName, cursor);
      }
    }
    const end = start >= 0 ? start + displayName.length : -1;
    if (end >= 0) cursor = end;
    return { mention, start, end };
  }).sort((a, b) => a.start - b.start);
  const renderReference = (mention: ChatMention, index: number) => {
    const href = mentionHref(mention);
    const name = mention.type === "workflow" ? workflowMentionLabel(workflowNames, mention.resource_id, mention.display_name) : mention.display_name;
    const label = `${name}\n${mention.type}\nID: ${mention.resource_id}`;
    return (
      <Tooltip title={<span style={{ whiteSpace: "pre-line" }}>{label}</span>} key={`${mention.mention_id}-${index}`}>
        <a
          className="chat-history-mention"
          href={href}
          onClick={(event) => {
            if (!href || mention.type === "conversation") event.preventDefault();
            if (mention.type === "conversation") {
              window.dispatchEvent(new CustomEvent(CHAT_SELECT_CONVERSATION_EVENT, {
                detail: { conversationId: mention.resource_id, source: "mention" },
              }));
            }
          }}
        >
          {MENTION_ICONS[mention.type] || <BookOutlined />}
          <span>{name}</span>
        </a>
      </Tooltip>
    );
  };
  cursor = 0;
  const content: React.ReactNode[] = [];
  ranges.filter(({ start }) => start >= 0).forEach(({ mention, start, end }, index) => {
    if (start < cursor) return;
    if (start > cursor) content.push(text.slice(cursor, start));
    content.push(renderReference(mention, index));
    cursor = end;
  });
  if (cursor < text.length) content.push(text.slice(cursor));
  const boundReferences = ranges.filter(({ mention, start }) => start < 0 && mention.display_name?.trim());
  return <>
    {boundReferences.length > 0 && <div className="chat-history-resource-mentions">
      {boundReferences.map(({ mention }, index) => renderReference(mention, index))}
    </div>}
    {content}
  </>;
}

interface MessageListProps {
  paperFollowUps?: boolean;
  onFork?: (historyId: string) => void;
  forkPending?: boolean;
  messageList: any[];
  initialCard?: React.ReactNode;
  capabilityConfigCard?: React.ReactNode;
  suppressAskPending?: boolean;
  sendMessage: (
    text: string,
    clearInput?: boolean,
    extras?: Record<string, unknown>,
  ) => void | Promise<boolean | void>;
  regenerate: () => void;
  regenerateDisabled?: boolean;
  chatBusy?: boolean;
  stopGeneration: () => void;
  renderText: (item: any, key?: string) => React.ReactNode;
  updateAssistantMessage: (data: any, id?: string, index?: number) => void;
  onScroll?: () => void;
  chatContentRef?: React.RefObject<HTMLDivElement>;
  sessionId?: string;
  vlmReady?: boolean | null;
  onPreferenceSelect?: (preference: PreferenceType, sessionId?: string) => void;
  editingUserMessageIndex?: number | null;
  editingUserMessageText?: string;
  editingUserMessageCites?: string[];
  onUserMessageEditTextChange?: (value: string) => void;
  onRemoveEditingUserMessageCite?: (index: number) => void;
  onStartEditUserMessage?: (item: any, index: number) => void;
  onCancelEditUserMessage?: () => void;
  onResendEditedUserMessage?: (index: number, value: string) => void;
  onCopyUserMessage?: (item: any) => void;
  onCiteMessage?: (text: string, historyId?: string) => void;
  onOpenSideChat?: (source: {
    selectedText?: string;
    historyId?: string;
    sequence?: number;
  }) => void;
  onOpenSources?: (sources: ChatSource[], summary?: string) => void;
  footer?: React.ReactNode;
}

function splitCiteMessages(citeMessage?: string) {
  return (citeMessage || "")
    .split(/\n{2,}/)
    .map((item) => item.trim())
    .filter(Boolean);
}

function getCiteMessages(message?: { cite_message?: string; cite_messages?: string[] }) {
  if (Array.isArray(message?.cite_messages)) {
    return message.cite_messages.map((item) => item.trim()).filter(Boolean);
  }
  const textInput = (message as any)?.inputs?.find((input: any) => {
    const inputType = input?.input_type || "text";
    return inputType === "text" && typeof input?.text === "string";
  });
  const inputCites = Array.from(
    `${textInput?.text || ""}`.matchAll(/<cite_message>([\s\S]*?)<\/cite_message>/gi),
  )
    .map((match) => match[1]?.trim())
    .filter(Boolean);
  if (inputCites.length > 0) {
    return inputCites;
  }
  return splitCiteMessages(message?.cite_message);
}

function UserCitationPreview({ citeMessages }: { citeMessages: string[] }) {
  const [expanded, setExpanded] = useState(false);
  const [isHiding, setIsHiding] = useState(false);
  const hideTimerRef = useRef<number | null>(null);

  const clearHideTimer = () => {
    if (hideTimerRef.current) {
      window.clearTimeout(hideTimerRef.current);
      hideTimerRef.current = null;
    }
  };

  const showCitation = () => {
    clearHideTimer();
    setIsHiding(false);
    setExpanded(true);
  };

  const handleClick = (event: React.MouseEvent<HTMLButtonElement>) => {
    if (event.detail >= 2) {
      showCitation();
    }
  };

  const handleMouseDown = (event: React.MouseEvent<HTMLButtonElement>) => {
    if (event.detail >= 2) {
      showCitation();
    }
  };

  const handleKeyDown = (event: React.KeyboardEvent<HTMLButtonElement>) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      showCitation();
    }
  };

  const handleMouseEnter = () => {
    if (!expanded) {
      return;
    }
    clearHideTimer();
    setIsHiding(false);
  };

  const handleMouseLeave = () => {
    if (!expanded) {
      return;
    }
    clearHideTimer();
    setIsHiding(true);
    hideTimerRef.current = window.setTimeout(() => {
      setExpanded(false);
      setIsHiding(false);
      hideTimerRef.current = null;
    }, 500);
  };

  const primaryCiteMessage = citeMessages[0] || "";

  useEffect(() => clearHideTimer, []);

  return (
    <button
      type="button"
      className={`chat-user-citation-preview${expanded ? " is-expanded" : ""}${
        isHiding ? " is-hiding" : ""
      }`}
      onClick={handleClick}
      onDoubleClick={showCitation}
      onMouseDown={handleMouseDown}
      onKeyDown={handleKeyDown}
      onMouseEnter={handleMouseEnter}
      onMouseLeave={handleMouseLeave}
      onPointerEnter={handleMouseEnter}
      onPointerLeave={handleMouseLeave}
      title={expanded ? "" : primaryCiteMessage}
      aria-label={primaryCiteMessage}
    >
      {!expanded ? (
        <CommentOutlined className="chat-user-citation-preview-icon" />
      ) : (
        <div className="chat-user-citation-preview-content">
          {citeMessages.map((citeMessage, citeIndex) => (
            <div
              className="chat-user-citation-preview-item"
              key={`${citeIndex}-${citeMessage}`}
            >
              {citeMessage}
            </div>
          ))}
        </div>
      )}
    </button>
  );
}

function mailboxAddresses(value: unknown) {
  const values = Array.isArray(value)
    ? value
    : typeof value === "string"
      ? value.split(/[,;]/)
      : [];
  return values.map((item) => String(item).trim().toLowerCase()).filter(Boolean);
}

function mailboxDraftKey(draft: any) {
  return JSON.stringify({
    to: mailboxAddresses(draft?.to),
    cc: mailboxAddresses(draft?.cc),
    subject: String(draft?.subject || "").trim(),
    body: String(draft?.body || ""),
    inReplyTo: String(draft?.in_reply_to || "").trim(),
    mailboxes: (Array.isArray(draft?.mailboxes) ? draft.mailboxes : [])
      .map((item: any) => String(item?.email || "").trim().toLowerCase())
      .filter(Boolean)
      .sort(),
  });
}

const MessageList: React.FC<MessageListProps> = ({
  paperFollowUps = false,
  onFork,
  forkPending,
  messageList,
  initialCard,
  capabilityConfigCard,
  suppressAskPending = false,
  sendMessage,
  regenerate,
  regenerateDisabled = false,
  chatBusy = false,
  stopGeneration,
  renderText,
  updateAssistantMessage,
  onScroll,
  chatContentRef,
  sessionId = "",
  vlmReady,
  onPreferenceSelect,
  editingUserMessageIndex = null,
  editingUserMessageText = "",
  editingUserMessageCites = [],
  onUserMessageEditTextChange,
  onRemoveEditingUserMessageCite,
  onStartEditUserMessage,
  onCancelEditUserMessage,
  onResendEditedUserMessage,
  onCopyUserMessage,
  onCiteMessage,
  onOpenSideChat,
  onOpenSources,
  footer,
}) => {
  const { t } = useTranslation();
  const scrollContainerRef = useRef<HTMLDivElement>(null);
  const latestAssistantIndex = messageList.findLastIndex(message =>
    message.role === RoleTypes.ASSISTANT && !message.archived_failure);
  const latestMailCards = useMemo(() => {
    const latest = new Map<string, number>();
    messageList.forEach((message, index) => {
      if (message.role !== RoleTypes.ASSISTANT || message.archived_failure) return;
      for (const draft of mailDraftsFromAskPending(message.ask_pending)) latest.set(String(draft.draft_id), index);
    });
    return latest;
  }, [messageList]);
  const latestMailboxCards = useMemo(() => {
    const latest = new Map<string, string>();
    messageList.forEach((message, index) => {
      if (message.role !== RoleTypes.ASSISTANT || message.archived_failure) return;
      for (const draft of mailDraftsFromAskPending(message.ask_pending)) {
        if (String(draft.status || "") !== "needs_mailbox") continue;
        latest.set(mailboxDraftKey(draft), `${index}:${String(draft.draft_id || "")}`);
      }
    });
    return latest;
  }, [messageList]);
  const latestOrdinaryAsks = useMemo(() => {
    const latest = new Map<string, number>();
    messageList.forEach((message, index) => {
      if (message.role !== RoleTypes.ASSISTANT || message.archived_failure) return;
      const pending = message.ask_pending;
      if (pending?.ask_id && (pending.mail_draft_only === false || !mailDraftsFromAskPending(pending).length)) {
        latest.set(pending.ask_id, index);
      }
    });
    return latest;
  }, [messageList]);
  const editComposeRef = useRef(false);

  const contentRef = chatContentRef || scrollContainerRef;
  const conversationFiles = useMemo(() => {
    const seen = new Set<string>();
    const files: Array<{ name: string }> = [];
    for (const msg of messageList) {
      for (const file of msg.files || []) {
        const name = String(file?.name || "").trim();
        if (!name || seen.has(name)) {
          continue;
        }
        seen.add(name);
        files.push({ name });
      }
    }
    return files;
  }, [messageList]);

  const lastUserIndex = useMemo(() => findEditableUserMessageIndex(messageList), [messageList]);

  const handleEditMessageKeyDown = (
    event: React.KeyboardEvent<HTMLTextAreaElement>,
    index: number,
  ) => {
    if (event.key !== "Enter" || event.shiftKey) {
      return;
    }

    if (
      editComposeRef.current ||
      event.nativeEvent.isComposing ||
      event.nativeEvent.keyCode === 229
    ) {
      return;
    }

    event.preventDefault();
    onResendEditedUserMessage?.(index, editingUserMessageText);
  };

  const renderUser = (item: any, index: number) => {
    const isLastUserMessage = index === lastUserIndex && !item.steering_message;
    const isEditing = editingUserMessageIndex === index;
    const citeMessageList = isEditing
      ? editingUserMessageCites
      : getCiteMessages(item);

    return (
      <div className="user-message-row">
        {item.create_time && (
          <div className="chat-time">
            {dayjs(item.create_time).format("MM/DD HH:mm")}
          </div>
        )}
        <div className={`user-wrap ${isEditing ? "editing" : ""}`}>
		  {!isEditing && Array.isArray(item.collected_inputs) && item.collected_inputs.length > 0 ? (
			<details className="chat-collected-inputs">
			  <summary>{t("chat.collectedHistoryInputs", { count: item.collected_inputs.length })}</summary>
			  <div className="chat-collected-input-list">
				{item.collected_inputs.map((source: any, sourceIndex: number) => (
				  <div className="chat-collected-input" key={`${source.task_id}-${sourceIndex}`}>
					<div className="chat-collected-input-title">
					  {source.conversation_id ? (
						<a
						  href={getChatConversationPath(source.conversation_id)}
						  onClick={(event) => {
							event.preventDefault();
							window.dispatchEvent(new CustomEvent(CHAT_SELECT_CONVERSATION_EVENT, {
							  detail: { conversationId: source.conversation_id, source: "mention" },
							}));
						  }}
						>
						  @{source.source_name || source.task_id}
						</a>
					  ) : `@${source.source_name || source.task_id}`}
					</div>
					<div className="chat-collected-input-meta">
					  {t("chat.collectedHistoryInputMode", {
						mode: source.mode || "—",
						time: source.executed_at ? dayjs(source.executed_at).format("YYYY/MM/DD HH:mm") : "—",
					  })}
					</div>
					<div className="chat-collected-input-summary">
					  {source.summary || t("chat.collectedHistoryInputEmpty")}
					</div>
				  </div>
				))}
			  </div>
			</details>
		  ) : null}
          {!isEditing && citeMessageList.length > 0 ? (
            <UserCitationPreview citeMessages={citeMessageList} />
          ) : null}
          <div className="chat-user-bubble-row">
            <div className="chat-user">
              {isEditing ? (
                <div className="chat-user-edit-wrap">
                {citeMessageList.length > 0 ? (
                  <div className="chat-user-edit-citation-list">
                    {citeMessageList.map((citeMessage, citeIndex) => (
                      <div
                        className="chat-user-edit-citation"
                        key={`${citeIndex}-${citeMessage}`}
                      >
                        <CommentOutlined className="chat-user-edit-citation-icon" />
                        <Tooltip
                          title={citeMessage}
                          placement="topLeft"
                          overlayClassName="chat-user-citation-tooltip"
                        >
                          <span className="chat-user-edit-citation-text">
                            {citeMessage}
                          </span>
                        </Tooltip>
                        <Button
                          type="text"
                          size="small"
                          className="chat-user-edit-citation-close"
                          icon={<CloseOutlined />}
                          onClick={() => onRemoveEditingUserMessageCite?.(citeIndex)}
                        />
                      </div>
                    ))}
                  </div>
                ) : null}
                <Input.TextArea
                  value={editingUserMessageText}
                  autoSize={{ minRows: 2, maxRows: 6 }}
                  onChange={(event) =>
                    onUserMessageEditTextChange?.(event.target.value)
                  }
                  onCompositionStart={() => {
                    editComposeRef.current = true;
                  }}
                  onCompositionEnd={() => {
                    editComposeRef.current = false;
                  }}
                  onKeyDown={(event) => handleEditMessageKeyDown(event, index)}
                />
                <Space size={6} className="chat-user-edit-actions">
                  <Button
                    className="chat-user-edit-btn cancel-btn"
                    onClick={onCancelEditUserMessage}
                  >
                    {t("common.cancel")}
                  </Button>
                  <Button
                    className="chat-user-edit-btn send-btn"
                    onClick={() =>
                      onResendEditedUserMessage?.(
                        index,
                        editingUserMessageText,
                      )
                    }
                  >
                    {t("chat.send")}
                  </Button>
                </Space>
                </div>
              ) : Array.isArray(item.mentions) && item.mentions.length > 0 ? (
                <>
                  {item.images?.length > 0 && <ChatImages images={item.images} />}
                  {item.files?.length > 0 && <ChatFiles files={item.files} />}
                  <div className="chat-user-mention-text">
                    <UserMessageWithMentions
                      mentions={item.mentions}
                      text={item.display_delta || item.delta || ""}
                    />
                  </div>
                </>
              ) : (
                renderText(item)
              )}
            </div>
            <IdentityAvatar
              className="chat-user-avatar"
              kind="profile"
              size={32}
            />
          </div>
          {!isEditing ? (
            <div className="chat-user-toolbar">
              <Tooltip title={t("chat.copy")}>
                <Button
                  type="text"
                  size="small"
                  icon={<CopyOutlined />}
                  onClick={() => onCopyUserMessage?.(item)}
                />
              </Tooltip>
              {isLastUserMessage ? (
                <Tooltip title={t("chat.editAndResend")}>
                  <Button
                    type="text"
                    size="small"
                    icon={<EditOutlined />}
                    onClick={() => onStartEditUserMessage?.(item, index)}
                  />
                </Tooltip>
              ) : null}
            </div>
          ) : null}
        </div>
      </div>
    );
  };

  let paperExpansionTurn = false;
  return (
    <div
      className="message-container chat-content"
      style={{ flex: messageList.length > 0 ? 1 : undefined }}
      ref={contentRef}
      onScroll={onScroll}
    >
      {messageList.length > 0 &&
        messageList.map((item, index) => {
          if (item.role === RoleTypes.SYSTEM) return null;
          if (item.role === RoleTypes.USER && !item.steering_message) {
            paperExpansionTurn = item.mentions?.some((mention: ChatMention) =>
              mention.type === "workflow" && mention.resource_id === "builtin:paper_expansion",
            ) ?? false;
          }
          // Native hosts import dispatcher notifications as user turns. Hide
          // only their bubbles; keep the turn and its reply for execution tracking.
          if (item.role === RoleTypes.USER && WORKFLOW_CONTROL_NOTIFICATION_PATTERN.test(
            String(item.display_delta || item.delta || "").trim(),
          )) return null;
          // Retried attempts remain in history, but only the current reply is shown.
          if (item.role === RoleTypes.ASSISTANT && item.archived_failure) return null;
          const next = messageList[index + 1];
          if (item.role === RoleTypes.ASSISTANT && next?.steering_pending
            && next.history_id === item.history_id
            && !String(item.display_delta || item.delta || "").trim()
            && !item.ask_pending && !item.knowledge_confirmations?.length && !item.answers?.length && !item.images?.length && !item.files?.length) return null;
          const historyId = item.history_id || item.id;
          const pending = item.ask_pending;
          const hasMailDraft = Boolean(
            pending &&
            (pending.mail_draft ||
              (Array.isArray(pending.mail_drafts) && pending.mail_drafts.length)),
          );
          const visibleItem =
            suppressAskPending &&
            item.role === RoleTypes.ASSISTANT &&
            item.ask_pending &&
            !hasMailDraft
              ? { ...item, ask_pending: undefined }
              : item;
          return (
            <div
              className="chat-item"
              key={`chat-${index}`}
              data-chat-history-id={historyId || undefined}
              data-chat-role={item.role === RoleTypes.ASSISTANT ? "assistant" : "user"}
            >
              {item.role === RoleTypes.USER && renderUser(item, index)}
              {item.role === RoleTypes.ASSISTANT && (
                <AssistantMessage
                  onFork={onFork}
                  forkPending={forkPending}
                  item={visibleItem}
                  index={index}
                  length={messageList.length}
                  sendMessage={sendMessage}
                  regenerate={regenerate}
                  regenerateDisabled={regenerateDisabled}
                  chatBusy={chatBusy}
                  stopGeneration={stopGeneration}
                  renderText={paperExpansionTurn
                    ? (message: any, key?: string) => renderText({ ...message, paperExpansionTurn: true }, key)
                    : renderText}
                  updateMessage={(msg: any) =>
                    updateAssistantMessage(msg, msg.id || msg.history_id, index)
                  }
                  sessionId={sessionId}
                  vlmReady={vlmReady}
                  conversationFiles={conversationFiles}
                  supersededAskPending={(latestOrdinaryAsks.get(pending?.ask_id) ?? index) > index}
                  supersededMailDraftIds={mailDraftsFromAskPending(pending)
                    .map((draft) => String(draft.draft_id))
                    .filter((id) => (latestMailCards.get(id) ?? index) > index)}
                  hiddenMailDraftIds={mailDraftsFromAskPending(pending)
                    .filter((draft) => String(draft.status || "") === "needs_mailbox")
                    .filter((draft) => latestMailboxCards.get(mailboxDraftKey(draft)) !==
                      `${index}:${String(draft.draft_id || "")}`)
                    .map((draft) => String(draft.draft_id || ""))}
                  onPreferenceSelect={onPreferenceSelect}
                  onCiteMessage={(text: string) =>
                    onCiteMessage?.(text, item.history_id || item.id)
                  }
                  onOpenSideChat={
                    item.archived_failure ? undefined : onOpenSideChat
                  }
                  onOpenSources={onOpenSources}
                  hasLaterUserMessage={messageList
                    .slice(index + 1)
                    .some(
                      (nextItem) =>
                        nextItem?.role === RoleTypes.USER &&
                        !!String(nextItem?.display_delta || nextItem?.delta || "").trim(),
                    )}
                  isLatestDualAnswer={
                    index === messageList.length - 1 &&
                    !!(
                      item.answers &&
                      Array.isArray(item.answers) &&
                      item.answers.length >= 2
                    )
                  }
                />
              )}
              {paperFollowUps && item.role === RoleTypes.ASSISTANT && historyId && (
                <PaperFollowUps
                  key={`paper-followups-${sessionId}-${historyId}`}
                  conversationId={sessionId}
                  historyId={historyId}
                  questions={item.prompt_questions}
                  completed={item.finish_reason === "FINISH_REASON_STOP" && (!item.run_status || item.run_status === "completed")}
                  latest={index === latestAssistantIndex}
                  busy={chatBusy}
                  hasAnswer={Boolean(String(item.delta || "").trim())}
                  onSelect={question => sendMessage(question, true)}
                />
              )}
            </div>
          );
        })}

      {capabilityConfigCard}

      {messageList.length === 0 && initialCard}
      {footer}
    </div>
  );
};

export default MessageList;
