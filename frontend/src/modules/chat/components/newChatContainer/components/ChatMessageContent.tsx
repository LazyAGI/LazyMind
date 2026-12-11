import { useContext, useId, useMemo } from "react";
import { Flex, Spin, Tooltip } from "antd";
import {
  BulbOutlined,
  CommentOutlined,
  DownOutlined,
  LoadingOutlined,
  UpOutlined,
  ToolOutlined,
} from "@ant-design/icons";
import { ChatConversationsResponseFinishReasonEnum } from "@/api/generated/chatbot-client";
import MarkdownViewer from "@/modules/chat/components/MarkdownViewer";
import { runStatusTitleKey } from "@/modules/chat/components/RunStatusCard";
import { getCitationSources } from "@/modules/chat/utils/sourceAdapter";
import { formatAgentQuestionReply } from "@/modules/chat/utils/agentQuestionReply";
import { stripAskUserReceipt } from "@/modules/chat/utils/message";
import { getTopicExplainerAnswer } from "@/modules/chat/utils/topicExplainerAnswer";
import { RoleTypes } from "@/modules/chat/constants/common";
import { formatThinkingForDisplay, hasThinkingPreviewTags, splitModelOutputContent, splitThinkingActivity, summarizeSearchToolsFromText } from "@/modules/chat/utils/thinking";
import { useTranslation } from "react-i18next";
import ChatImages from "../../ChatImages";
import ChatFiles from "../../ChatFiles";
import { getCiteMessages } from "../utils/citeMessage";
import MessageArtifactLinks from '../../ArtifactPreview/MessageArtifactLinks';
import { TopicExplainerPreviewContext } from "../../MarkdownViewer/TopicExplainerPreviewContext";
import { TOPIC_EXPLAINER_PROFILE } from "@/modules/chat/constants/agentProfile";

const PAPER_PROGRESS_LABELS: Record<string, string> = {
  paper_expansion: "paperTasks.recordsExpansion",
  expand_and_screen: "paperTasks.expansionDepth.steps.search",
  screen_and_supplement: "paperTasks.expansionDepth.steps.screen",
  analyze_relations: "paperTasks.expansionDepth.steps.analyze",
};

const ThinkIcon = new URL("../../../assets/images/think.png", import.meta.url)
  .href;

function formatThinkingDuration(value: number | string | undefined): string {
  const seconds = Math.floor(Number(value));
  if (!Number.isFinite(seconds) || seconds <= 0) return "";

  const minutes = Math.floor(seconds / 60);
  const remainingSeconds = seconds % 60;
  if (minutes === 0) return `${seconds}s`;
  return remainingSeconds > 0
    ? `${minutes}m${remainingSeconds}s`
    : `${minutes}m`;
}

const INTENT_FIELD_LABELS: Record<string, string> = {
  goal: "chat.intentGoal",
  deliverable: "chat.intentDeliverable",
  execution_mode: "chat.intentExecutionMode",
  constraints: "chat.intentConstraints",
  corrections: "chat.intentCorrections",
  emphasized_points: "chat.intentEmphasizedPoints",
};

interface ChatMessageContentProps {
  item: any;
  conversationId?: string;
  onCiteMessage?: (text: string, historyId?: string) => void;
  uniqueKey?: string;
  isThinkingCollapsed: (key: string, defaultCollapsed?: boolean) => boolean;
  onToggleThinkingCollapse: (key: string, currentCollapsed?: boolean) => void;
}

function ModelRetryStatus({
  retry,
}: {
  retry: {
    retry_index: number;
    max_attempts: number;
  };
}) {
  const { t } = useTranslation();

  return (
    <div className="chat-model-retry-status" role="status" aria-live="polite">
      <LoadingOutlined spin />
      {t("chat.modelRetrying", {
        attempt: retry.retry_index + 1,
        max: retry.max_attempts,
      })}
    </div>
  );
}

export default function ChatMessageContent({
  item,
  conversationId,
  onCiteMessage,
  uniqueKey,
  isThinkingCollapsed,
  onToggleThinkingCollapse,
}: ChatMessageContentProps) {
  const sources = getCitationSources(item.sources);
  const { t } = useTranslation();
  const profile = useContext(TopicExplainerPreviewContext);
  const isExplainerReply = profile === TOPIC_EXPLAINER_PROFILE &&
    (item.role === RoleTypes.ASSISTANT || item.role === "assistant");
  const activity = useMemo(() => isExplainerReply && item.thinking_activity
    ? splitThinkingActivity(item.thinking_activity) : [], [isExplainerReply, item.thinking_activity]);
  const activityId = useId();
  const runId = item.model_output?.run_id || item.run_id || "";
  const { raw_delta, display_delta, delta, ask_pending } = item;
  const explainerAnswer = useMemo(() => isExplainerReply
    ? getTopicExplainerAnswer({ raw_delta, display_delta, delta, ask_pending }) : "",
  [isExplainerReply, raw_delta, display_delta, delta, ask_pending]);
  // Controller reasoning and tool progress arrive separately. For a paper workflow,
  // use only previews from the output channel, including when restoring older turns.
  const paperOutput = item.paperExpansionTurn
    ? splitModelOutputContent(item.raw_delta ?? item.delta, undefined, { includePendingPreview: false })
    : undefined;
  const thinking = paperOutput
    ? paperOutput.reasoning_content.replace(
      /\b(paper_expansion|expand_and_screen|screen_and_supplement|analyze_relations)\b/g,
      id => t(PAPER_PROGRESS_LABELS[id]),
    )
    : item.reasoning_content;
  const answer = isExplainerReply ? explainerAnswer : item.display_delta || (paperOutput && !item.model_output && hasThinkingPreviewTags(item.raw_delta)
    ? stripAskUserReceipt(paperOutput.content, Boolean(item.ask_pending))
    : item.delta);
  const questionReply = item.role === RoleTypes.USER ? formatAgentQuestionReply(answer) : undefined;
  const thinkingKey = uniqueKey || item.history_id || item.id || "default";
  const citeMessageList =
    item.role === RoleTypes.USER ? getCiteMessages(item) : [];
  const runStatus = item.run_terminal?.status || item.run_status;
  const isTerminalStatus =
    runStatus === "completed" ||
    runStatus === "failed" ||
    runStatus === "interrupted" ||
    runStatus === "cancelled";
  const isStreaming =
    !isTerminalStatus &&
    item.finish_reason !==
      ChatConversationsResponseFinishReasonEnum.FinishReasonStop;
  const thinkingTitleKey =
    isTerminalStatus && runStatus !== "completed"
      ? item.run_terminal
        ? runStatusTitleKey(item.run_terminal)
        : `chat.runStatus.${runStatus}`
      : item.delta || !isStreaming
        ? "chat.thinkingDone"
        : "chat.thinking";
  const isCollapsed = isThinkingCollapsed(thinkingKey, !isStreaming);
  const searchSummary = !paperOutput && summarizeSearchToolsFromText(
    item.raw_delta || item.reasoning_content,
  );
  const conversationIntent =
    item.intent_updated?.scope === "conversation"
      ? item.intent_updated.intent_context
      : null;
  const thinkingDuration = formatThinkingDuration(
    item.thinking_duration_s || item.thinking_time_s,
  );
  const intentTooltip = conversationIntent ? (
    <div className="chat-intent-tooltip">
      {Object.entries(INTENT_FIELD_LABELS).map(([field, labelKey]) => {
        const rawValue = conversationIntent[field];
        const values = Array.isArray(rawValue) ? rawValue : [rawValue];
        const display = values.filter(Boolean).map(String).join("；");
        return display ? (
          <div key={field}>
            <strong>{t(labelKey)}：</strong>
            {display}
          </div>
        ) : null;
      })}
    </div>
  ) : null;

  const renderMarkdown = (text: string) => (
    <MarkdownViewer
      previewArtifacts
      sources={sources}
      IS_STREAMING={isStreaming}
      conversationId={item.fork_read_only ? undefined : conversationId}
      historyId={item.history_id || item.id}
      onCiteMessage={(text: string) =>
        onCiteMessage?.(text, item.history_id || item.id)
      }
    >
      {text}
    </MarkdownViewer>
  );

  return (
    <Flex vertical>
      {item.model_retry ? <ModelRetryStatus retry={item.model_retry} /> : null}
      {conversationIntent ? (
        <Tooltip title={intentTooltip} placement="topLeft">
          <span className="chat-intent-updated">
            <BulbOutlined />
            <span>{t("chat.intentUpdated")}</span>
          </span>
        </Tooltip>
      ) : null}
      {item.images && <ChatImages images={item.images} />}
      {item.files && <ChatFiles files={item.files} />}
      {citeMessageList.length > 0 ? (
        <Tooltip
          placement="topRight"
          overlayClassName="chat-user-citation-tooltip"
          title={
            <div className="chat-user-citation-tooltip-content">
              {citeMessageList.map((citeMessage, index) => (
                <div
                  className="chat-user-citation-tooltip-item"
                  key={`${index}-${citeMessage}`}
                >
                  {citeMessage}
                </div>
              ))}
            </div>
          }
        >
          <span className="chat-user-citation-icon" aria-label={t("chat.cite")}>
            <CommentOutlined />
          </span>
        </Tooltip>
      ) : null}
      {paperOutput && !thinking && !answer && isStreaming && <Spin size="small" />}
      {activity.length > 0 && <div className="knowledge-tool-activity">
        {activity.map(({ kind, text }, index) => {
          const key = `${thinkingKey}:activity:${runId}:${index}:${kind}`;
          const panelId = `${activityId}-${index}`;
          const active = isStreaming && index === activity.length - 1;
          const collapsed = isThinkingCollapsed(key, !active);
          const title = kind === "think" ? (active ? "chat.thinking" : "chat.thinkingDone")
            : kind === "tp" ? "chat.topicExplainer.toolCall" : "chat.topicExplainer.toolResult";
          return <div key={key}>
            <button type="button" className="chat-think-status" aria-expanded={!collapsed} aria-controls={panelId}
              onClick={() => onToggleThinkingCollapse(key, collapsed)}>
              {kind === "think" ? <img src={ThinkIcon} className="chat-think-icon" alt="" /> : <ToolOutlined aria-hidden />}
              <span className="chat-think-title">{t(title)}</span>
              {collapsed ? <UpOutlined className="chat-arrow-icon" /> : <DownOutlined className="chat-arrow-icon" />}
            </button>
            <div id={panelId} className="chat-think-text" hidden={collapsed}>
              {!collapsed && <MarkdownViewer sources={sources} IS_STREAMING={active}>
                {formatThinkingForDisplay(text)}
              </MarkdownViewer>}
            </div>
          </div>;
        })}
      </div>}
      {thinking && !activity.length && (
        <>
          <button
            type="button"
            aria-expanded={!isCollapsed}
            className="chat-think-status"
            onClick={() => onToggleThinkingCollapse(thinkingKey, isCollapsed)}
          >
            <img src={ThinkIcon} className="chat-think-icon" alt="" />
            <span className="chat-think-title">
              {t(paperOutput ? "paperTasks.overview.progress" : thinkingTitleKey)}
              {searchSummary ? ` · ${searchSummary}` : ""}
              {!paperOutput && thinkingDuration ? ` (${thinkingDuration})` : ""}
            </span>
            {isCollapsed ? (
              <UpOutlined className="chat-arrow-icon" />
            ) : (
              <DownOutlined className="chat-arrow-icon" />
            )}
          </button>
          <div className={isCollapsed ? "chat-collapse" : "chat-expand"}>
            <div className="chat-think-text">
              <MarkdownViewer sources={sources} IS_STREAMING={isStreaming}>
                {formatThinkingForDisplay(thinking)}
              </MarkdownViewer>
            </div>
            {!item.delta && isStreaming && <Spin />}
          </div>
        </>
      )}
      <div className="chat-text">
        {questionReply ?? renderMarkdown(answer)}
      </div>
      {item.role !== RoleTypes.USER && !isStreaming && !item.fork_read_only && conversationId && (item.history_id || item.id) &&
        <MessageArtifactLinks conversationId={conversationId} historyId={item.history_id || item.id}
          content={item.delta || ''} rawContent={item.raw_delta} exports={item.exports} sources={item.sources} />}
    </Flex>
  );
}
