import { composerMenuMaxHeight, composerMenuPlacement } from "./composerMenuLayout";
import { getLocalizedErrorMessage } from "@/components/request";
import {
  useState,
  useRef,
  forwardRef,
  useEffect,
  useLayoutEffect,
  useCallback,
  useImperativeHandle,
  useId,
  useMemo,
  type ReactNode,
} from "react";
import { RcFile } from "antd/es/upload";
import { Button, message, Modal, Popover, Select, Spin, Tag, Tooltip } from "antd";
import {
  BookOutlined,
  BulbOutlined,
  CloseOutlined,
  CommentOutlined,
  EditOutlined,
  LoadingOutlined,
  PaperClipOutlined,
  PlusOutlined,
  SettingOutlined,
  VideoCameraOutlined,
} from "@ant-design/icons";
import { debounce } from "lodash";
import SkillRecordingPanel from "../SkillRecording";
import SendIcon from "../../assets/icons/send_icon.svg?react";

import ImageUpload, {
  allowedImageTypes,
  allowedFileTypes,
  allowedTextTypes,
  allowedUploadTypes,
  EXAMPLE_FILE_UID_PREFIX,
  ImageUploadImperativeProps,
  OnBeforeAddFilesResult,
} from "../ImageUpload";
import { fileToBase64 } from "@/modules/chat/utils/upload";
import { useChatMessageStore } from "@/modules/chat/store/chatMessage";
import { NEW_CHAT_INPUT_DRAFT_KEY, useChatInputStore } from "@/modules/chat/store/chatInput";
import { resolveMarkdownImageUrlAsync } from "@/modules/knowledge/utils/imageUrl";
import { getRuntimeMode, isLocalLikeRuntimeMode } from "@/runtime/mode";

import "./index.scss";

import { ChatConfig } from "../ChatConfigs";
import LocalWorkspaceControl from "./LocalWorkspaceControl";
import { CONVERSATION_GROUPS_CHANGED_EVENT, getConversationGroup, type ConversationGroup } from "../../conversationOrganizer/api";
import { CHAT_PENDING_CONVERSATION_GROUP_KEY } from "../../constants/chat";
import type { WorkspacePermissionMode } from "@/modules/chat/utils/localWorkspace";
import ChatSelector, { type ChatSelectorImperativeProps } from "../ChatSelector";
import PromptModal, { PromptImperativeProps } from "../PromptModal";
import { appendPromptToDraft } from "../PromptModal/promptLibrary";
import ChatConfigModal from "./ChatConfigModal";
import { useWorkflowSelection } from "./useWorkflowSelection";
import { useShowcaseAttachments } from "./useShowcaseAttachments";
import type { ShowcaseCaseAttachment } from "@/modules/showcase/api";
import type { ConversationRuntimeSettings } from "../../utils/request";
import { WorkflowSessionApi } from "../../utils/request";
import { useWorkflowStore } from "@/modules/chat/store/workflowPanel";
import BatchChatComponent, { BatchChatImperativeProps } from "../BatchChat";
import MentionEditor, {
  type ChatMention,
  type MentionEditorRef,
} from "./MentionEditor";
import FeaturedCapabilityMenu from "./FeaturedCapabilityMenu";
import ResumePresentationControl from './ResumePresentationControl';
import { RESUME_CASE_ID, normalizeResumePresentation, prepareResumeSubmission, type ResumePresentation } from '../../utils/resumePresentation';
import { buildComposerReferences, type ComposerFileCandidate } from "./composerReferences";
import { useFeaturedSelectionStore } from "@/modules/chat/store/featuredSelection";
import ContextUsageButton from "./ContextUsageButton";
import PerformanceStatsBar from "./PerformanceStatsBar";
import type { SessionPerformanceStats } from "../../utils/performanceStats";
import { buildCitedMessageText } from "../newChatContainer/utils/citeMessage";
import ChatModelSelector from "../ChatModelSelector";
import {
  NEW_CHAT_MODEL_SELECTION_KEY,
  toChatModelSelectionRequest,
  useModelSelectionStore,
  type ChatModelSelectionRequest,
} from "@/modules/chat/store/modelSelection";
import { useTaskCenterStore } from "@/modules/chat/store/taskCenter";
import {
  listSkillLinkedWorkflows,
  type SkillLinkedWorkflow,
} from "@/modules/workflow/workflowDraftApi";
import { useRAGComponent } from "@/modules/modelProvider/contexts/RAGComponentContext";

// Stable empty array reference — must NOT be inline `?? []` in a zustand selector
// because a new array on every call triggers useSyncExternalStore to fire React error #185.
const EMPTY_COMPOSER_FILES: ComposerFileCandidate[] = [];
const EMPTY_DISMISSED: Array<{ session_id: string; workflow_id: string }> = [];
const THINKING_DEPTH_LABEL_KEYS: Record<ThinkingDepth, string> = {
  low: "chat.thinkingDepthLow",
  medium: "chat.thinkingDepthMedium",
  high: "chat.thinkingDepthHigh",
  max: "chat.thinkingDepthMax",
};

function linkedWorkflowUnavailableReasonKey(reason?: string): string {
  const normalized = (reason || "").trim();
  if (normalized.startsWith("required_capability_config_missing:")) {
    const capability = normalized.split(":")[1] || "";
    switch (capability) {
      case "web_search":
        return "chat.skillLinkedWorkflowUnavailableReasonWebSearch";
      case "academic_search":
        return "chat.skillLinkedWorkflowUnavailableReasonAcademicSearch";
      case "cloud_files":
        return "chat.skillLinkedWorkflowUnavailableReasonCloudFiles";
      case "vlm":
      case "text2image":
      case "image_editing":
        return "chat.skillLinkedWorkflowUnavailableReasonModelCapability";
      default:
        return "chat.skillLinkedWorkflowUnavailableReasonCapabilityConfig";
    }
  }
  switch (normalized) {
    case "workflow_disabled":
      return "chat.skillLinkedWorkflowUnavailableReasonDisabled";
    case "workflows_paused":
      return "chat.skillLinkedWorkflowUnavailableReasonPaused";
    case "workflow_unpublished":
      return "chat.skillLinkedWorkflowUnavailableReasonUnpublished";
    case "required_capability_missing":
      return "chat.skillLinkedWorkflowUnavailableReasonCapabilityMissing";
    case "required_capability_unsupported":
      return "chat.skillLinkedWorkflowUnavailableReasonCapabilityUnsupported";
    case "workflow_projection_unavailable":
      return "chat.skillLinkedWorkflowUnavailableReasonProjection";
    default:
      return "chat.skillLinkedWorkflowUnavailableReasonUnknown";
  }
}

function firstUnavailableLinkedWorkflow(workflows: SkillLinkedWorkflow[]): SkillLinkedWorkflow | undefined {
  return workflows.find((item) => !item.available) ?? workflows[0];
}
import ShowChatFileList from "../ShowChatFileList";
import { formatFileSize } from "@/modules/chat/utils";
import {
  THINKING_DEPTH_VALUES,
  useChatThinkStore,
  type ThinkingDepth,
} from "@/modules/chat/store/chatThink";
import { CHAT_SUBMIT_INPUT_EVENT, CHAT_CAPTURE_MODE_DRAFT_EVENT, CHAT_SELECT_CONVERSATION_EVENT, selectChatConversationFilter } from "@/modules/chat/constants/chat";
import type { AgentProfile } from "@/modules/chat/constants/agentProfile";
import type { ShowcaseEntryType } from "@/modules/showcase/classification";
import { useChatNewMessageStore } from "@/modules/chat/store/chatNewMessage";
import { useTranslation } from "react-i18next";
import { PromptServiceApi } from "@/modules/chat/utils/request";
import {
  listToolAssetsPage,
  TOOL_AVAILABILITY_CHANGED_EVENT,
  type ToolAvailabilityChange,
} from "@/modules/memory/toolApi";
import type {
  ChatFileList,
  ChatInputImperativeProps,
  SendMessageParams,
} from "./types";

export type { ChatFileList, ChatInputImperativeProps, SendMessageParams } from "./types";

/**
 * Shows a button in the toolbar when there are dismissed workflow sessions.
 * Clicking it opens a popover listing dismissed sessions with restore buttons.
 * Dismissed sessions are cached in workflowPanel store so the button survives component remounts.
 */
function DismissedWorkflowRestoreButton({
  conversationId,
}: {
  conversationId: string;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [restoring, setRestoring] = useState<string | null>(null);
  const bumpDismissedRefresh = useWorkflowStore((s) => s.bumpDismissedRefresh);
  const fetchDismissedSessions = useWorkflowStore(
    (s) => s.fetchDismissedSessions,
  );
  // Read the array reference from store; fall back to undefined and handle below.
  // IMPORTANT: do NOT use `?? []` inline — a fresh array on every selector call
  // causes useSyncExternalStore to detect a state change on every render, leading
  // to an infinite re-render loop (React error #185).
  const dismissedSessionsFromStore = useWorkflowStore(
    (s) => s.dismissedSessionsByConversation[conversationId],
  );
  const dismissedSessions = dismissedSessionsFromStore ?? EMPTY_DISMISSED;
  const dismissedRefreshTrigger = useWorkflowStore(
    (s) => s.dismissedRefreshTrigger[conversationId] ?? 0,
  );

  // Fetch on mount and whenever a dismiss/restore event fires.
  useEffect(() => {
    fetchDismissedSessions(conversationId);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [conversationId, dismissedRefreshTrigger]);

  const handleOpenChange = (v: boolean) => {
    setOpen(v);
    if (v) fetchDismissedSessions(conversationId);
  };

  const handleRestore = async (sessionId: string) => {
    setRestoring(sessionId);
    try {
      await WorkflowSessionApi().restoreSession(sessionId);
      bumpDismissedRefresh(conversationId);
      // Reload active session so WorkflowPanel re-appears immediately without needing a page refresh.
      useWorkflowStore.getState().loadActiveSession(conversationId);
      setOpen(false);
    } catch {
      // API errors are reported by the shared request interceptor.
    } finally {
      setRestoring(null);
    }
  };

  if (dismissedSessions.length === 0) return null;

  const content = (
    <div style={{ minWidth: 200 }}>
      <ul style={{ listStyle: "none", margin: 0, padding: 0 }}>
        {dismissedSessions.map((s) => (
          <li
            key={s.session_id}
            style={{
              display: "flex",
              alignItems: "center",
              gap: 8,
              marginBottom: 6,
            }}
          >
            <Tag style={{ flex: 1 }}>{s.workflow_id}</Tag>
            <Button
              size="small"
              loading={restoring === s.session_id}
              onClick={() => handleRestore(s.session_id)}
            >
              {t("chat.workflowRestoreBtn")}
            </Button>
          </li>
        ))}
      </ul>
    </div>
  );

  return (
    <Popover
      open={open}
      onOpenChange={handleOpenChange}
      trigger="click"
      content={content}
      title={t("chat.workflowDismissedTitle")}
    >
      <Tooltip title={t("chat.workflowDismissedTitle")}>
        <button
          type="button"
          className="input-bottom-actions-left-item input-bottom-actions-left-item--icon-only"
          aria-label={t("chat.workflowDismissedTitle")}
        >
          {/* Trash / recycle-bin icon */}
          <svg
            width="14"
            height="14"
            viewBox="0 0 14 14"
            fill="none"
            xmlns="http://www.w3.org/2000/svg"
            aria-hidden="true"
          >
            <path
              d="M1.75 3.5h10.5M5.25 3.5V2.333A.583.583 0 0 1 5.833 1.75h2.334a.583.583 0 0 1 .583.583V3.5M11.083 3.5l-.583 8.167A.583.583 0 0 1 9.917 12.25H4.083a.583.583 0 0 1-.583-.583L2.917 3.5"
              stroke="currentColor"
              strokeWidth="1.2"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
            <path
              d="M5.833 6.417v3.5M8.167 6.417v3.5"
              stroke="currentColor"
              strokeWidth="1.2"
              strokeLinecap="round"
            />
          </svg>
        </button>
      </Tooltip>
    </Popover>
  );
}

const MAX_UPLOAD_FILES = 3;
const isExampleAttachment = (file: ComposerFileCandidate) => file.id.startsWith(`upload:${EXAMPLE_FILE_UID_PREFIX}`);
export const SKILL_DEPOSIT_MIN_USER_TURNS = 3;
export const SKILL_DEPOSIT_MIN_TOOL_CALL_TURNS = 8;

const PROMPT_SUGGESTIONS = [
  {
    key: "persuasive",
    labelKey: "chat.promptSuggestionPersuasive",
    descriptionKey: "chat.promptSuggestionPersuasiveDesc",
    templateKey: "chat.promptSuggestionPersuasiveTemplate",
  },
  {
    key: "structure",
    labelKey: "chat.promptSuggestionStructure",
    descriptionKey: "chat.promptSuggestionStructureDesc",
    templateKey: "chat.promptSuggestionStructureTemplate",
  },
  {
    key: "tone",
    labelKey: "chat.promptSuggestionTone",
    descriptionKey: "chat.promptSuggestionToneDesc",
    templateKey: "chat.promptSuggestionToneTemplate",
  },
  {
    key: "polish",
    labelKey: "chat.promptSuggestionPolish",
    descriptionKey: "chat.promptSuggestionPolishDesc",
    templateKey: "chat.promptSuggestionPolishTemplate",
  },
];

function getSuffix(f: { name?: string }) {
  const name = f.name ?? "";
  if (!name.includes(".")) {
    return "";
  }
  return name.substring(name.lastIndexOf(".")).toLowerCase();
}
function isImage(f: { name?: string }) {
  const suffix = getSuffix(f);
  return suffix !== "" && allowedImageTypes.includes(suffix);
}
function isDoc(f: { name?: string }) {
  const suffix = getSuffix(f);
  return suffix !== "" && (
    allowedFileTypes.includes(suffix) || allowedTextTypes.includes(suffix)
  );
}

const MARKDOWN_IMAGE_PATTERN =
  /!\[[^\]]*\]\(([^\s)]+)(?:\s+["'][^"']*["'])?\)/g;

function extractMarkdownImageSources(text: string): string[] {
  return Array.from(
    text.matchAll(MARKDOWN_IMAGE_PATTERN),
    (match) => match[1] ?? "",
  ).filter(Boolean);
}

function removeMarkdownImages(text: string): string {
  return text.replace(MARKDOWN_IMAGE_PATTERN, "").trim();
}

async function markdownImageToFile(source: string): Promise<File> {
  const resolvedSource = await resolveMarkdownImageUrlAsync(source);
  const url = new URL(resolvedSource, window.location.origin);
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    throw new Error("Unsupported image URL protocol");
  }

  const response = await fetch(url, { credentials: "same-origin" });
  if (!response.ok) {
    throw Object.assign(new Error("Failed to fetch pasted image"), { response });
  }

  const blob = await response.blob();
  if (!blob.type.startsWith("image/")) {
    throw new Error("Pasted URL did not return an image");
  }
  const rawName = decodeURIComponent(url.pathname.split("/").pop() || "");
  const suffix = getSuffix({ name: rawName });
  const mimeExtension = blob.type.split("/")[1]?.split("+")[0] || "png";
  const fileName = allowedImageTypes.includes(suffix)
    ? rawName
    : `pasted-image-${Date.now()}.${mimeExtension}`;

  return new File([blob], fileName, { type: blob.type || "image/png" });
}

function preprocessUpload(
  newFiles: File[],
  currentFiles: { name: string }[],
  hasKB: boolean,
  t: (key: string) => string,
): OnBeforeAddFilesResult {
  const hasImage = currentFiles.some(isImage);
  const hasDoc = currentFiles.some(isDoc);
  const newImages = newFiles.filter((f) => isImage(f));
  const newDocs = newFiles.filter((f) => isDoc(f));
  const newHasBoth = newImages.length > 0 && newDocs.length > 0;

  let filesToAdd: File[];
  let clearFirst: boolean;
  const toasts: string[] = [];

  if (newHasBoth) {
    filesToAdd = newDocs;
    clearFirst = currentFiles.length > 0;
    toasts.push(t("chat.docImageExclusive"));
    if (hasKB) {
      toasts.push(t("chat.priorityFile"));
    }
  } else if (hasDoc && newImages.length > 0) {
    clearFirst = false;
    filesToAdd = [];
    toasts.push(t("chat.docImageExclusive"));
    if (hasKB) {
      toasts.push(t("chat.priorityFile"));
    }
  } else if (hasImage && newDocs.length > 0) {
    clearFirst = false;
    filesToAdd = [];
    toasts.push(t("chat.docImageExclusive"));
    if (hasKB) {
      toasts.push(t("chat.priorityFile"));
    }
  } else {
    clearFirst = false;
    filesToAdd = newFiles;
    if (hasKB && newFiles.length > 0) {
      toasts.push(t("chat.priorityFile"));
    }
  }

  return { filesToAdd, clearFirst, toasts };
}

interface ChatInputProps {
  transferredDraft?: { mentions: ChatMention[]; files: ComposerFileCandidate[]; featuredSelection?: import("@/modules/chat/store/featuredSelection").FeaturedSelection };
  conversationFiles?: ComposerFileCandidate[];
  draftWorkspace?: Pick<SendMessageParams, "workspace_id" | "workspace_permission_mode" | "project_name">;
  value: string;
  onChange: (value: string) => void;
  onSend?: (params: SendMessageParams) => void | boolean | Promise<void | boolean>;
  followUpQueue?: ReactNode;
  placeholder?: string;
  openHistory?: () => void;
  openNewChat?: () => void;
  isChatContent: boolean;
  showHistoryList?: boolean;
  showHistoryButton?: boolean;
  showPromptSuggestions?: boolean;
  setIsChatContent?: (isChatContent: boolean) => void;
  onHeightChange?: () => void;
  chatConfig?: ChatConfig;
  setChatConfig?: (chatConfig: ChatConfig) => void;
  setChatConfigFn?: (chatConfig: ChatConfig) => void;
  knowledgeRefreshKey?: number | string;
  /** Prevent embedded child conversations from replacing inherited knowledge bases. */
  allowKnowledgeBaseSelection?: boolean;
  /** Side-chat requests do not support resource mentions or skill-to-workflow resolution. */
  allowMentions?: boolean;
  /** Disable workspace binding and approvals for document-only conversations. */
  allowLocalWorkspace?: boolean;
  /** Bump to remount the chat config popover (e.g. when starting a fresh welcome-screen chat). */
  configResetKey?: number | string;
  sessionId?: string;
  launchAgentProfile?: AgentProfile;
  /** Optional persistence key for composers that do not have a conversation yet. */
  draftKey?: string;
  isStreaming?: boolean;
  /** Stop availability can outlive the Chat stream during workflow hand-off. */
  canStopGeneration?: boolean;
  onStopGeneration?: () => void;
  embeddingReady?: boolean | null;
  vlmReady?: boolean | null;
  /** Called when workflow settings change (e.g. from the chat config popover). */
  onConversationSettingsChange?: (settings: ConversationRuntimeSettings) => void;
  /** Initial workflow settings to pre-populate the config popover. */
  initialConversationSettings?: ConversationRuntimeSettings;
  /** When true, the allow-workflow toggle in config is locked (workflow session is active). */
  hasWorkflowSession?: boolean;
  /** Current mode of the active Workflow Session. */
  lockedWorkflowMode?: 'auto' | 'dynamic';
  /** Optional case-driven category selectors shown in the welcome composer. */
  showcaseSelection?: ShowcaseSelection;
  showcaseAttachments?: readonly ShowcaseCaseAttachment[];
  /** Resources bound by a curated experience and included in every send. */
  boundMentions?: ChatMention[];
  multimodalEmbeddingReady?: boolean | null;
  rerankReady?: boolean | null;
  disabled?: boolean;
  disabledLoading?: boolean;
  disabledReason?: string;
  disabledDescription?: ReactNode;
  disabledAction?: ReactNode;
  citeMessage?: string;
  citeMessages?: string[];
  citeHistoryIds?: (string | undefined)[];
  onRemoveCiteMessage?: (index: number) => void;
  onClearCiteMessage?: () => void;
  skillDepositStats?: SkillDepositStats;
  skillDepositDisabledReason?: string;
  onSkillDeposit?: () => void;
  /** Send the next message as a background task. Used by the new-task entry point. */
  runInBackground?: boolean;
  showThinkingDepth?: boolean;
  sideChatAction?: ReactNode;
  showSkillDeposit?: boolean;
  showConversationConfig?: boolean;
  /** Hide the main-chat model picker in specialized composers that own a separate model contract. */
  showModelSelector?: boolean;
  /** Minimal toolbar for document reading; resource invocation remains in the editor. */
  composerVariant?: "default" | "paper";
  modelSelectionDraft?: boolean;
  /** Locks model switching after a message was submitted but before the stream opens. */
  modelSelectorBusy?: boolean;
  /** Reports persisted model-selection saves so sibling retry actions can share the lock. */
  onModelSelectionSavingChange?: (saving: boolean) => void;
  /** Reports persisted workspace-permission saves so every session execution entry point shares the lock. */
  onWorkspacePermissionSavingChange?: (saving: boolean) => void;
  draftGroupId?: string;
  fixedThinkingDepth?: ThinkingDepth;
  performanceStats?: SessionPerformanceStats;
  showPerformanceStats?: boolean;
  /** Controlled thinking depth for embedded chat surfaces such as side chat. */
  thinkingDepth?: ThinkingDepth;
  onThinkingDepthChange?: (thinkingDepth: ThinkingDepth) => void;
}

interface ShowcaseSelectControl {
  value?: string;
  selectedLabel?: string;
  options: Array<{ value: string; label: string; description?: string; pageAction?: string }>;
  ariaLabel: string;
  placeholder?: string;
  heading: string;
  subheading?: string;
  valuePrefix?: string;
  moreLabel?: string;
  onMore?: () => void;
  disabled: boolean;
  onChange: (value: string) => void;
}

export interface ShowcaseSelection {
  onClear?: () => void;
  skill: ShowcaseSelectControl;
  task?: ShowcaseSelectControl;
  showTasksOnOpen?: boolean;
}

export interface SkillDepositStats {
  userTurns: number;
  toolCallTurns: number;
}

interface SendButtonProps {
  canStopGeneration: boolean;
  hasDraft: boolean;
  sendDisabled: boolean;
  disabled: boolean;
  sendLabel: string;
  stopLabel: string;
  onSend: () => void | Promise<void>;
  onStop?: () => void;
}
const SendButton: React.FC<SendButtonProps> = ({
  canStopGeneration,
  hasDraft,
  sendDisabled,
  disabled,
  sendLabel,
  stopLabel,
  onSend,
  onStop,
}) => {
  // While a response is running, an empty composer controls that response.
  // As soon as the user types a valid follow-up, the same control submits the
  // draft to the queue so it can subsequently be steered or sent normally.
  const isStopMode = canStopGeneration && Boolean(onStop) && !hasDraft;
  // Send prerequisites (empty input, runtime/config readiness) must not block stop.
  const isDisabled = !isStopMode && (sendDisabled || disabled);

  return (
    <button
      type="button"
      className={`send-button${isStopMode ? " stop-mode" : ""}${isDisabled ? " disabled" : ""}`}
      onClick={isDisabled ? undefined : isStopMode ? onStop : onSend}
      disabled={isDisabled}
      aria-label={isStopMode ? stopLabel : sendLabel}
    >
      {isStopMode ? (
        <span className="stop-icon" aria-hidden="true" />
      ) : (
        <SendIcon />
      )}
    </button>
  );
};

SendButton.displayName = "SendButton";

const ChatInput = forwardRef<ChatInputImperativeProps, ChatInputProps>(
  (props, ref) => {
    const [approvalContainer, setApprovalContainer] = useState<HTMLDivElement | null>(null);
    const {
      value,
      onChange,
      onSend,
      followUpQueue,
      placeholder,
      openHistory,
      isChatContent,
      showHistoryList,
      showHistoryButton = true,
      showPromptSuggestions = true,
      onHeightChange,
      setIsChatContent,
      chatConfig,
      setChatConfig,
      setChatConfigFn,
      knowledgeRefreshKey,
      allowKnowledgeBaseSelection = true,
      allowMentions = true,
      allowLocalWorkspace = true,
      configResetKey,
      sessionId,
      launchAgentProfile,
      draftKey,
      isStreaming = false,
      onStopGeneration,
      embeddingReady,
      vlmReady,
      multimodalEmbeddingReady,
      rerankReady,
      disabled = false,
      disabledReason,
      disabledLoading = false,
      disabledDescription,
      disabledAction,
      citeMessage,
      citeMessages,
      citeHistoryIds,
      onRemoveCiteMessage,
      onClearCiteMessage,
      skillDepositStats,
      skillDepositDisabledReason,
      onSkillDeposit,
      onConversationSettingsChange,
      initialConversationSettings,
      hasWorkflowSession,
      lockedWorkflowMode,
      showcaseSelection,
      showcaseAttachments,
      boundMentions = [],
      runInBackground = false,
      showThinkingDepth = true,
      sideChatAction,
      showSkillDeposit = true,
      showConversationConfig = true,
      showModelSelector = true,
      composerVariant = "default",
      modelSelectionDraft = false,
      modelSelectorBusy = false,
      onModelSelectionSavingChange,
      onWorkspacePermissionSavingChange,
      draftGroupId,
      fixedThinkingDepth,
      performanceStats,
      showPerformanceStats = false,
      thinkingDepth: controlledThinkingDepth,
      onThinkingDepthChange,
    } = props;
    const inputDraftKey = sessionId ?? draftKey;
    const persistedConversationId = sessionId && !sessionId.startsWith("temp_") ? sessionId : undefined;
    const previewAgentProfile = persistedConversationId ? undefined : launchAgentProfile;
    const showWorkspaceEnvironment = composerVariant !== "paper" && runInBackground && allowLocalWorkspace && isLocalLikeRuntimeMode(getRuntimeMode());
    const [workspaceId, setWorkspaceId] = useState<string>();
    const [projectName, setProjectName] = useState<string>();
    const [projectValid, setProjectValid] = useState(true);
    const [initialProject, setInitialProject] = useState<ConversationGroup>();
    const [groupRevision, setGroupRevision] = useState(0);
    useEffect(() => {
      const refresh = () => setGroupRevision(value => value + 1);
      window.addEventListener(CONVERSATION_GROUPS_CHANGED_EVENT, refresh);
      return () => window.removeEventListener(CONVERSATION_GROUPS_CHANGED_EVENT, refresh);
    }, []);
    const pendingDraftGroupId = draftGroupId || sessionStorage.getItem(CHAT_PENDING_CONVERSATION_GROUP_KEY) || "";
    useEffect(() => {
      let disposed = false;
      setInitialProject(undefined);
      setProjectName(undefined);
      setProjectValid(!pendingDraftGroupId);
      if (!pendingDraftGroupId || (sessionId && !sessionId.startsWith("temp_"))) {
        setProjectValid(true);
        return;
      }
      void getConversationGroup(pendingDraftGroupId).then(({ group }) => {
        if (disposed) return;
        setInitialProject(group.kind === "project" ? group : undefined);
        setProjectValid(group.kind !== "project");
      }).catch(() => {
        if (!disposed) setProjectValid(false);
      });
      return () => { disposed = true; };
    }, [pendingDraftGroupId, configResetKey, sessionId, groupRevision]);
    const handleProjectChange = useCallback((name: string | undefined, valid: boolean) => {
      setProjectName(name);
      setProjectValid(valid);
    }, []);
    const [workspacePermissionMode, setWorkspacePermissionMode] = useState<WorkspacePermissionMode>("ask_as_needed");
    const fileListRef = useRef<ImageUploadImperativeProps | null>(null);
    const showcaseAttachmentLoad = useShowcaseAttachments(showcaseAttachments, fileListRef);
    const showcaseAttachmentsPending = showcaseAttachmentLoad.status === "preparing" || showcaseAttachmentLoad.status === "failed";
    const knowledgeSelectorRef = useRef<ChatSelectorImperativeProps | null>(null);
    const promptRef = useRef<PromptImperativeProps>(null);
    const batchChatRef = useRef<BatchChatImperativeProps | null>(null);
    const innerRef = useRef<HTMLDivElement>(null);
    const textAreaRef = useRef<MentionEditorRef>(null);
    const isComposingRef = useRef(false);
    const rerankNoticeShownRef = useRef(false);
    const [isUploading, setIsUploading] = useState(false);
    const [polishingSuggestionKey, setPolishingSuggestionKey] = useState<
      string | null
    >(null);
    const { thinkingDepth: globalThinkingDepth, setThinkingDepth } =
      useChatThinkStore();
    const effectiveThinkingDepth =
      fixedThinkingDepth ?? controlledThinkingDepth ?? globalThinkingDepth;
    const handleThinkingDepthChange =
      onThinkingDepthChange ?? setThinkingDepth;
    const { setNewMessage } = useChatNewMessageStore();
    const { t } = useTranslation();
    const { availability: ragAvailability } = useRAGComponent();
    const ragReady = ragAvailability === "ready";
    const [recordingOpen, setRecordingOpen] = useState(false);
    const [text, setText] = useState("");
    const [featuredMentions, setFeaturedMentions] = useState<ChatMention[]>([]);
    const [featuredBusy, setFeaturedBusy] = useState(false);
    const handleFeaturedBindingChange = useCallback((items: ChatMention[], busy: boolean) => { setFeaturedMentions(items); setFeaturedBusy(busy); }, []);
    const [mentions, setMentions] = useState<ChatMention[]>([]);
    const [resolvingSkillWorkflow, setResolvingSkillWorkflow] = useState(false);
    const effectiveMentions = useMemo(() => {
      if (!allowMentions) return [];
      const merged = new Map<string, ChatMention>();
      for (const mention of [...boundMentions, ...featuredMentions, ...mentions]) {
        if ((!allowKnowledgeBaseSelection || !ragReady) && mention.type === "knowledge_base") continue;
        merged.set(`${mention.type}:${mention.resource_id}`, mention);
      }
      return [...merged.values()];
    }, [allowKnowledgeBaseSelection, allowMentions, boundMentions, featuredMentions, mentions, ragReady]);
    const featuredSelection = useFeaturedSelectionStore(state => state.selections[sessionId || 'new']);
    const isResumeCapability = composerVariant !== 'paper' && allowMentions
      && (featuredSelection?.caseId === RESUME_CASE_ID || showcaseSelection?.skill.value === RESUME_CASE_ID);
    const resumePresentation = normalizeResumePresentation(featuredSelection?.resumePresentation);
    const updateResumePresentation = (next: ResumePresentation) => useFeaturedSelectionStore.getState().setSelection(sessionId || 'new', {
      ...useFeaturedSelectionStore.getState().selections[sessionId || 'new'], caseId: RESUME_CASE_ID, resumePresentation: next,
    });
    const [contextRuntimeSettings, setContextRuntimeSettings] = useState(initialConversationSettings);
    const handleRuntimeSettingsChange = useCallback((settings: ConversationRuntimeSettings) => {
      setContextRuntimeSettings(settings);
      onConversationSettingsChange?.(settings);
    }, [onConversationSettingsChange]);
    const { beforeWorkflowSelect, validateWorkflowSelection, busy: selectingWorkflow } = useWorkflowSelection({
      conversationId: sessionId,
      runInBackground,
      settings: contextRuntimeSettings,
      onChange: handleRuntimeSettingsChange,
    });
    const [contextUsageReset, setContextUsageReset] = useState(0);
    const [menuHeight, setMenuHeight] = useState(composerMenuMaxHeight);
    const [activeMenu, setActiveMenu] = useState<string | null>(null);
    useLayoutEffect(() => {
      const updateHeight = () => {
        const rect = innerRef.current?.querySelector('.input-bottom-actions')?.getBoundingClientRect();
        if (!rect || !rect.height) return;
        setMenuHeight(Math.max(1, Math.min(composerMenuMaxHeight, Math.max(rect.top - 16, window.innerHeight - rect.bottom - 16))));
      };
      updateHeight();
      window.addEventListener('resize', updateHeight);
      window.addEventListener('scroll', updateHeight, true);
      return () => { window.removeEventListener('resize', updateHeight); window.removeEventListener('scroll', updateHeight, true); };
    }, [activeMenu]);
    const addMenuOpen = activeMenu === "add";
    const addMenuId = useId();
    const setAddMenuOpen = (open: boolean) => setActiveMenu(open ? "add" : null);
    const [knowledgeToolsEnabled, setKnowledgeToolsEnabled] = useState<{
      kb: boolean | null;
    }>({ kb: null });
    const disabledNoticeId = useId();
    const draftRef = useRef<{ sessionId?: string; content: string; mentions: ChatMention[] }>({ content: value, mentions: [] });
    const [initialModelSelection, setInitialModelSelection] =
      useState<ChatModelSelectionRequest>();
    const [workspacePermissionSaving, setWorkspacePermissionSaving] = useState(false);
    const workspacePermissionSavingRef = useRef(false);
    const handleWorkspaceSavingChange = useCallback((saving: boolean) => {
      workspacePermissionSavingRef.current = saving;
      setWorkspacePermissionSaving(saving);
      onWorkspacePermissionSavingChange?.(saving);
    }, [onWorkspacePermissionSavingChange]);
    const [modelSelectionSaving, setModelSelectionSaving] = useState(false);
    const handleModelSelectionChange = useCallback(
      (selection: ChatModelSelectionRequest) => {
        setInitialModelSelection(selection);
      },
      [],
    );
    const handleModelSavingChange = useCallback((saving: boolean) => {
      setModelSelectionSaving(saving);
      onModelSelectionSavingChange?.(saving);
    }, [onModelSelectionSavingChange]);
    useEffect(() => {
      setInitialModelSelection(undefined);
      setWorkspaceId(undefined);
      setWorkspacePermissionMode("ask_as_needed");
    }, [configResetKey, sessionId]);
    const workflowBlocksModelSwitch = useWorkflowStore((state) => {
      if (!sessionId) return false;
      const session = state.sessionByConversation[sessionId];
      return (
        session?.status === "active" ||
        Boolean(state.autoRunningByConversation[sessionId])
      );
    });
    const backgroundTaskBlocksModelSwitch = useTaskCenterStore((state) =>
      sessionId
        ? Boolean(
            state.tasksByConversation[sessionId]?.some(
              (task) => task.status === "pending" || task.status === "running",
            ),
          )
        : false,
    );

    useEffect(() => {
      setContextRuntimeSettings(initialConversationSettings);
    }, [initialConversationSettings]);

    const [fileList, setFileList] = useState<ChatFileList[]>([]);
    // Each uploader owns only its local files; late callbacks must preserve
    // restored attachments and uploads from other mounted conversations.
    const uploaderDraft = useMemo(() => ({ files: new Map<string, string | undefined>() }), [inputDraftKey]);
    const activeUploaderDraft = useRef<typeof uploaderDraft | null>(uploaderDraft);
    useLayoutEffect(() => {
      activeUploaderDraft.current = uploaderDraft;
      return () => { activeUploaderDraft.current = null; };
    }, [uploaderDraft]);
    const savedUploads = useChatInputStore(state => inputDraftKey !== undefined
      ? state.inputFiles[inputDraftKey] ?? EMPTY_COMPOSER_FILES : EMPTY_COMPOSER_FILES);
    const [removedTransferredFiles, setRemovedTransferredFiles] = useState<string[]>([]);
    useEffect(() => { setRemovedTransferredFiles([]); }, [props.transferredDraft]);
    const localUploadIds = new Set(fileList.map(file => `upload:${file.uid}`));
    const transferredUploads = [...new Map([...savedUploads, ...(props.transferredDraft?.files || EMPTY_COMPOSER_FILES)].map(file => [file.id, file])).values()]
      .filter(file => file.id.startsWith('upload:') && file.input?.uri && !removedTransferredFiles.includes(file.id) && !localUploadIds.has(file.id));
    const displayedFiles = [...fileList, ...transferredUploads.map(file => ({ uid: file.id, name: file.name, base64: '', previewUrl: file.input?.uri, suffix: file.name.slice(file.name.lastIndexOf('.')), size: '' }))];
    const conversationFiles = props.conversationFiles ?? EMPTY_COMPOSER_FILES;
    const composerFiles = useMemo(() => {
      const uploaded = fileListRef.current?.getFiles() ?? [];
      const files = [...conversationFiles.filter(file => !removedTransferredFiles.includes(file.id)), ...transferredUploads, ...fileList.map(file => {
        const stored = uploaded.find(item => item.uid === file.uid);
        return { id: `upload:${file.uid}`, name: file.name, disabled: !stored?.uri,
          input: stored?.uri ? { input_type: allowedImageTypes.includes(file.suffix.toLowerCase()) ? 'image' as const : 'file' as const, uri: stored.uri, filename: file.name } : undefined };
      })];
      return [...new Map(files.map(file => [file.id, file])).values()];
    }, [conversationFiles, fileList, removedTransferredFiles, savedUploads, props.transferredDraft]);
    const prepareReferences = () => buildComposerReferences(effectiveMentions, composerFiles, [...transferredUploads.map(file => file.input!), ...(fileListRef.current?.getFiles() ?? []).filter(file => file.uri).map(file => ({
      input_type: allowedImageTypes.includes(file.name.substring(file.name.lastIndexOf('.')).toLowerCase()) ? 'image' as const : 'file' as const,
      uri: file.uri, filename: file.name,
    }))], value);
    useEffect(() => { setActiveMenu(null); }, [runInBackground, sessionId]);

    useEffect(() => {
      if (props.transferredDraft) textAreaRef.current?.focusAtEnd();
    }, [props.transferredDraft]);

    const handleCapabilityModeChange = useCallback((entryType: ShowcaseEntryType, draft: {
      text: string;
      mentions: ChatMention[];
      featuredSelection: { caseId: string };
    }) => {
      const modeDraft = { ...draft, files: composerFiles.filter(file =>
        !isExampleAttachment(file) && (file.id.startsWith('upload:') && Boolean(file.input?.uri)
        || draft.mentions.some(mention => mention.type === 'file' && mention.resource_id === file.id)),
      ) };
      useChatInputStore.getState().setModeDraft(modeDraft);
      useChatInputStore.getState().saveInputContent(NEW_CHAT_INPUT_DRAFT_KEY, draft.text, draft.mentions);
      useChatInputStore.getState().saveInputFiles(NEW_CHAT_INPUT_DRAFT_KEY, modeDraft.files.filter(file => file.id.startsWith('upload:')));
      sessionStorage.removeItem(CHAT_PENDING_CONVERSATION_GROUP_KEY);
      selectChatConversationFilter(entryType === 'work' ? 'task' : 'normal');
      window.dispatchEvent(new CustomEvent(CHAT_SELECT_CONVERSATION_EVENT, {
        detail: { conversationId: '', runInBackground: entryType === 'work', source: 'mention' },
      }));
    }, [composerFiles]);
    // Keep synchronous mode-switch capture aligned with the committed composer.
    // Async uploads can commit before passive effects update the old listener.
    useLayoutEffect(() => {
      const transferDraft = (event: Event) => {
        const detail = (event as CustomEvent).detail;
        if (isChatContent || !allowMentions || !allowLocalWorkspace || detail?.runInBackground === undefined || detail.runInBackground === runInBackground
          || !innerRef.current?.getClientRects().length) return;
        const capabilityBindings = [...boundMentions, ...featuredMentions].filter(mention => mention.type === 'skill' || mention.type === 'workflow');
        const draft = textAreaRef.current?.getDraftWithoutMentions(capabilityBindings) ?? { text: value, mentions: [...mentions] };
        detail.draft = { ...draft, files: composerFiles.filter(file =>
          !isExampleAttachment(file) && (file.id.startsWith('upload:') && Boolean(file.input?.uri)
          || draft.mentions.some(mention => mention.type === 'file' && mention.resource_id === file.id)),
        ) };
        useChatInputStore.getState().setModeDraft(detail.draft);
        useChatInputStore.getState().saveInputContent(NEW_CHAT_INPUT_DRAFT_KEY, draft.text, draft.mentions);
        useChatInputStore.getState().saveInputFiles(NEW_CHAT_INPUT_DRAFT_KEY, detail.draft.files.filter((file: ComposerFileCandidate) => file.id.startsWith('upload:')));
      };
      window.addEventListener(CHAT_CAPTURE_MODE_DRAFT_EVENT, transferDraft, true);
      return () => window.removeEventListener(CHAT_CAPTURE_MODE_DRAFT_EVENT, transferDraft, true);
    }, [runInBackground, value, mentions, composerFiles, boundMentions, featuredMentions, isChatContent, allowMentions, allowLocalWorkspace]);
    const { setPendingMessage, clearPendingMessage } = useChatMessageStore();
    const { saveInputContent, getInputContent, getInputMentions, clearInputContent } =
      useChatInputStore();

    const refreshKnowledgeToolAvailability = useCallback(async () => {
      try {
        const response = await listToolAssetsPage({ silentError: true });
        const toolsByID = new Map(
          response.records.map((tool) => [tool.id, tool.isEnabled]),
        );
        setKnowledgeToolsEnabled({
          kb: toolsByID.get("kb") ?? null,
        });
      } catch {
        // Keep entries usable until the authoritative state can be read.
      }
    }, []);

    const handleToolAvailabilityChanged = useCallback((event: Event) => {
      const change = (event as CustomEvent<ToolAvailabilityChange>).detail;
      if (change?.id === "kb") {
        setKnowledgeToolsEnabled((current) => ({
          ...current,
          [change.id]: change.enabled,
        }));
      }
      void refreshKnowledgeToolAvailability();
    }, [refreshKnowledgeToolAvailability]);

    useEffect(() => {
      void refreshKnowledgeToolAvailability();
      window.addEventListener(
        TOOL_AVAILABILITY_CHANGED_EVENT,
        handleToolAvailabilityChanged,
      );
      return () => window.removeEventListener(
        TOOL_AVAILABILITY_CHANGED_EVENT,
        handleToolAvailabilityChanged,
      );
    }, [handleToolAvailabilityChanged, refreshKnowledgeToolAvailability]);

    const knowledgeBaseEnabled = knowledgeToolsEnabled.kb !== false && ragReady;
    const knowledgeBaseSelectable =
      allowKnowledgeBaseSelection && knowledgeBaseEnabled;
    const knowledgeBaseDisabledReason = !ragReady
      ? ragAvailability === "checking"
        ? "正在检查本地知识库组件状态"
        : "请先安装并启用本地知识库组件"
      : allowKnowledgeBaseSelection
        ? t("chat.knowledgeSearchDisabled")
        : t("chat.sideChat.knowledgeInheritedOnly");
    // Chat attachments use the independent reader, not knowledge-base indexing.
    const uploadTypes = allowedUploadTypes;

    const debouncedSaveInput = useMemo(
      () =>
        debounce((conversationId: string, content: string, draftMentions: ChatMention[]) => {
          saveInputContent(conversationId, content, draftMentions);
        }, 500),
      [saveInputContent],
    );

    const clearMultiData = useCallback(() => {
      setFileList((prev) => {
        prev.forEach((item) => {
          if (item.previewUrl?.startsWith("blob:")) {
            URL.revokeObjectURL(item.previewUrl);
          }
        });
        return [];
      });
      fileListRef.current?.clear();
      setRemovedTransferredFiles((props.transferredDraft?.files ?? []).map(file => file.id));
      if (inputDraftKey !== undefined) useChatInputStore.getState().saveInputFiles(inputDraftKey, []);
      setTimeout(() => onHeightChange?.(), 0);
    }, [onHeightChange, inputDraftKey, props.transferredDraft]);

    useImperativeHandle(
      ref,
      () => ({
        clearFiles: () => {
          clearMultiData();
          clearPendingMessage();
        },
        element: innerRef.current,
        selectWorkflow: async (workflow) => { await textAreaRef.current?.selectWorkflow(workflow); },
        selectSkill: async (skill) => { await textAreaRef.current?.selectSkill(skill); },
        focus: () => {
          textAreaRef.current?.focus?.();
        },
        uploadFiles: (files: File[]) => {
          if (disabled) {
            if (disabledReason) {
              message.warning(disabledReason);
            }
            return;
          }
          if (files.length > 0) {
            fileListRef.current?.uploadFiles(files);
          }
        },
      }),
      [
        clearPendingMessage,
        clearMultiData,
        disabled,
        disabledReason,
      ],
    );

    useLayoutEffect(() => {
      if (draftRef.current.sessionId === inputDraftKey && draftRef.current.content !== value) {
        draftRef.current = { sessionId: inputDraftKey, content: value, mentions: [] };
      }
    }, [inputDraftKey, value]);

    useEffect(() => {
      if (inputDraftKey === draftRef.current.sessionId) return;
      debouncedSaveInput.cancel();
      const previous = draftRef.current;
      if (previous.sessionId !== undefined) {
        saveInputContent(previous.sessionId, previous.content, previous.mentions);
        const previousFiles = useChatInputStore.getState().inputFiles[previous.sessionId] ?? [];
        if ((previous.content.trim() || previousFiles.length) && previous.sessionId.startsWith("temp_") && inputDraftKey && !inputDraftKey.startsWith("temp_")) {
          saveInputContent(inputDraftKey, previous.content, previous.mentions);
          useChatInputStore.getState().saveInputFiles(inputDraftKey, previousFiles);
          clearInputContent(previous.sessionId);
        }
      }
      const content = inputDraftKey !== undefined ? getInputContent(inputDraftKey) : value;
      const savedMentions = inputDraftKey !== undefined ? getInputMentions(inputDraftKey) : [];
      draftRef.current = { sessionId: inputDraftKey, content, mentions: savedMentions };
      setFileList(previousFiles => {
        previousFiles.forEach(file => {
          if (file.previewUrl?.startsWith('blob:')) URL.revokeObjectURL(file.previewUrl);
        });
        return [];
      });
      setRemovedTransferredFiles([]);
      setMentions(savedMentions);
      if (content !== value) onChange(content);
    }, [inputDraftKey, value, onChange, saveInputContent, getInputContent, getInputMentions, clearInputContent, debouncedSaveInput]);

    useEffect(() => () => {
      debouncedSaveInput.cancel();
      const draft = draftRef.current;
      if (draft.sessionId !== undefined) {
        saveInputContent(draft.sessionId, draft.content, draft.mentions);
      }
    }, [saveInputContent, clearInputContent, debouncedSaveInput]);

    useEffect(() => {
      const checkUploadStatus = () => {
        const uploadingCount = fileListRef.current?.getUploadingCount() || 0;
        setIsUploading(uploadingCount > 0);
      };

      const interval = setInterval(checkUploadStatus, 500);

      return () => clearInterval(interval);
    }, []);
    const updateImageList = async (list: (RcFile & { uri?: string })[]) => {
      // Save uploaded references before generating previews, including when the
      // upload finishes after its conversation's composer has unmounted.
      if (inputDraftKey !== undefined) {
        const store = useChatInputStore.getState();
        const previousFiles = uploaderDraft.files;
        // Catalog files belong to the active case.
        const draftFiles = list.filter(file => !file.uid.startsWith(EXAMPLE_FILE_UID_PREFIX));
        uploaderDraft.files = new Map(draftFiles.map(file => [`upload:${file.uid}`, file.uri]));
        // Apply only this upload event's changes. Replaying its whole list
        // would restore files removed or sent by a newer composer instance.
        const completed = draftFiles.filter(file => file.uri && previousFiles.get(`upload:${file.uid}`) !== file.uri);
        const completedIds = new Set(completed.map(file => `upload:${file.uid}`));
        store.saveInputFiles(inputDraftKey, [
          ...(store.inputFiles[inputDraftKey] ?? []).filter(file => !completedIds.has(file.id)
            && !(previousFiles.has(file.id) && !uploaderDraft.files.has(file.id))),
          ...completed.map(file => ({
            id: `upload:${file.uid}`, name: file.name,
            input: { input_type: allowedImageTypes.includes(file.name.substring(file.name.lastIndexOf('.')).toLowerCase()) ? 'image' as const : 'file' as const,
              uri: file.uri!, filename: file.name },
          })),
        ]);
      }
      if (activeUploaderDraft.current !== uploaderDraft) return;
      const data: ChatFileList[] = [];
      for (let i = 0; i < list.length; i++) {
        const suffix = list[i].name
          .substring(list[i].name.lastIndexOf("."))
          .toLowerCase();

        const tempImgData = allowedImageTypes.includes(suffix);
        const obj: ChatFileList = {
          name: list[i].name,
          uid: list[i].uid,
          suffix,
          size: formatFileSize(list[i].size),
          base64: "",
          previewUrl: "",
        };
        if (tempImgData) {
          const res = await fileToBase64(list[i]);
          obj.base64 = res as string;
          obj.previewUrl = obj.base64;
        } else {
          obj.base64 = "";
          // Object URL lets users open/preview non-image attachments on click.
          obj.previewUrl = URL.createObjectURL(list[i]);
        }
        data.push(obj);
      }
      if (activeUploaderDraft.current !== uploaderDraft) {
        data.forEach(file => {
          if (file.previewUrl?.startsWith('blob:')) URL.revokeObjectURL(file.previewUrl);
        });
        return;
      }
      setFileList((prev) => {
        prev.forEach((item) => {
          if (
            item.previewUrl &&
            item.previewUrl.startsWith("blob:") &&
            !data.some((next) => next.previewUrl === item.previewUrl)
          ) {
            URL.revokeObjectURL(item.previewUrl);
          }
        });
        return data;
      });
      setTimeout(() => onHeightChange?.(), 0);
    };

    const removeImage = (uid: string) => {
      setRemovedTransferredFiles(ids => [...ids, `upload:${uid}`]);
      fileListRef.current?.removeFile(uid);
      setFileList((prev) => {
        const target = prev.find((item) => item.uid === uid);
        if (target?.previewUrl?.startsWith("blob:")) {
          URL.revokeObjectURL(target.previewUrl);
        }
        return prev.filter((item) => item.uid !== uid);
      });
      setTimeout(() => onHeightChange?.(), 0);
    };

    const removeTransferredFiles = useCallback((uids: string[]) => {
      setRemovedTransferredFiles(ids => [...ids, ...uids]);
      if (inputDraftKey !== undefined) {
        const store = useChatInputStore.getState();
        store.saveInputFiles(inputDraftKey, (store.inputFiles[inputDraftKey] ?? []).filter(file => !uids.includes(file.id)));
      }
    }, [inputDraftKey]);

    const onKnowledgeBaseChange = (
      knowledgeBaseId: string[],
      creators: string[],
      tags: string[],
    ) => {
      const tempData = { ...chatConfig, knowledgeBaseId, creators, tags };
      setChatConfig?.(tempData);
      setChatConfigFn?.(tempData);

      const hadNoKB = (chatConfig?.knowledgeBaseId?.length ?? 0) === 0;
      const nowHasKB = knowledgeBaseId.length > 0;
      const hasFiles = fileList.length > 0;
      if (hadNoKB && nowHasKB && hasFiles) {
        message.info(t("chat.priorityFile"));
      }
    };

    const hasKB = (chatConfig?.knowledgeBaseId?.length ?? 0) > 0;
    const onBeforeAddFiles = useCallback(
      (newFiles: File[], currentFiles: { name: string }[], preserveExisting?: boolean) => {
        const result = preprocessUpload(newFiles, [...currentFiles, ...transferredUploads], hasKB, t);
        if (result?.clearFirst && !preserveExisting) removeTransferredFiles(transferredUploads.map(file => file.id));
        return result;
      },
      [hasKB, t, transferredUploads, removeTransferredFiles],
    );
    const onFilesAdded = useCallback(
      (files: File[]) => {
        if (vlmReady === false && files.some(isImage)) {
          message.warning(t("chat.vlmNotReadyWarning"));
        }
      },
      [t, vlmReady],
    );
    const normalizedCiteMessages = useMemo(() => {
      if (citeMessages) {
        return citeMessages.map((item) => item.trim()).filter(Boolean);
      }

      const normalizedCiteMessage = citeMessage?.trim();
      return normalizedCiteMessage ? [normalizedCiteMessage] : [];
    }, [citeMessage, citeMessages]);
    const isPromptPolishing = Boolean(polishingSuggestionKey);
    const hasSendableDraft = Boolean(value.trim())
      || composerFiles.some(file => localUploadIds.has(file.id) && file.input?.input_type === 'image')
      || transferredUploads.some(file => file.input?.input_type === 'image');
    const isSendDisabled =
      disabled ||
      isPromptPolishing ||
      modelSelectionSaving ||
      (runInBackground && (workspacePermissionSaving || !projectValid)) ||
      resolvingSkillWorkflow ||
      showcaseAttachmentsPending ||
      !hasSendableDraft ||
      isUploading;
    const shouldShowPromptSuggestions =
      composerVariant !== "paper" && showPromptSuggestions &&
      !disabled &&
      !isStreaming &&
      value.trim().length > 0;
    const skillDepositUserTurns = skillDepositStats?.userTurns ?? 0;
    const skillDepositToolCallTurns = skillDepositStats?.toolCallTurns ?? 0;
    const missingSkillDepositUserTurns = Math.max(
      0,
      SKILL_DEPOSIT_MIN_USER_TURNS - skillDepositUserTurns,
    );
    const missingSkillDepositToolTurns = Math.max(
      0,
      SKILL_DEPOSIT_MIN_TOOL_CALL_TURNS - skillDepositToolCallTurns,
    );
    const isSkillDepositBlocked = Boolean(skillDepositDisabledReason);
    const isSkillDepositReady =
      missingSkillDepositUserTurns === 0 &&
      missingSkillDepositToolTurns === 0 &&
      !isSkillDepositBlocked;
    const isSkillDepositDisabled =
      !isSkillDepositReady ||
      disabled ||
      isPromptPolishing ||
      modelSelectionSaving ||
      (runInBackground && (workspacePermissionSaving || !projectValid)) ||
      isStreaming ||
      !onSkillDeposit;
    const skillDepositTooltip = useMemo(() => {
      if (skillDepositDisabledReason) {
        return skillDepositDisabledReason;
      }
      if (isSkillDepositReady) {
        return t("chat.skillDepositReadyTooltip");
      }
      const missingParts: string[] = [];
      if (missingSkillDepositUserTurns > 0) {
        missingParts.push(
          t("chat.skillDepositMissingUserTurns", {
            count: missingSkillDepositUserTurns,
          }),
        );
      }
      if (missingSkillDepositToolTurns > 0) {
        missingParts.push(
          t("chat.skillDepositMissingToolTurns", {
            count: missingSkillDepositToolTurns,
          }),
        );
      }
      return t("chat.skillDepositDisabledTooltip", {
        missing: missingParts.join(t("chat.skillDepositMissingSeparator")),
      });
    }, [
      isSkillDepositReady,
      missingSkillDepositToolTurns,
      missingSkillDepositUserTurns,
      t,
    ]);

    useEffect(() => {
      setTimeout(() => onHeightChange?.(), 0);
    }, [onHeightChange, shouldShowPromptSuggestions]);

    const resolveSkillWorkflowMentions = useCallback(async (
      originalMentions: ChatMention[],
    ): Promise<ChatMention[]> => {
      if (originalMentions.some((mention) => mention.type === "workflow")) {
        return originalMentions;
      }
      const skillMention = originalMentions.find((mention) => mention.type === "skill");
      if (!skillMention) {
        return originalMentions;
      }
      try {
        const linked = await listSkillLinkedWorkflows(skillMention.resource_id);
        const workflows = linked.workflows || [];
        const workflow = workflows.find((item) => item.available);
        if (!workflow) {
          const unavailableWorkflow = firstUnavailableLinkedWorkflow(workflows);
          if (unavailableWorkflow) {
            message.info(t("chat.skillLinkedWorkflowUnavailableNotice", {
              reason: t(linkedWorkflowUnavailableReasonKey(unavailableWorkflow.unavailable_reason)),
            }));
          }
          return originalMentions;
        }
        const useWorkflow = await new Promise<boolean>((resolve) => {
          Modal.confirm({
            title: t("chat.skillLinkedWorkflowConfirmTitle"),
            content: workflow.name
              ? t("chat.skillLinkedWorkflowConfirmContent", { name: workflow.name })
              : undefined,
            okText: t("chat.skillLinkedWorkflowUseWorkflow"),
            cancelText: t("chat.skillLinkedWorkflowUseSkill"),
            onOk: () => resolve(true),
            onCancel: () => resolve(false),
          });
        });
        if (!useWorkflow) {
          return originalMentions;
        }
        if (!await beforeWorkflowSelect()) return originalMentions;
        return [
          ...originalMentions.filter((mention) => (
            mention.type !== "skill" || mention.resource_id !== skillMention.resource_id
          )),
          {
            mention_id: crypto.randomUUID(),
            type: "workflow",
            resource_id: workflow.workflow_ref,
            display_name: workflow.name || workflow.workflow_id || workflow.workflow_ref,
          },
        ];
      } catch {
        return originalMentions;
      }
    }, [beforeWorkflowSelect, t]);

    const handleSend = async () => {
      if (disabled) {
        if (disabledReason) {
          message.warning(disabledReason);
        }
        return;
      }
      if ((runInBackground && (!projectValid || workspacePermissionSavingRef.current)) || modelSelectionSaving) {
        return;
      }
      if (isSendDisabled || resolvingSkillWorkflow || featuredBusy || selectingWorkflow) {
        return;
      }
      let normalizedText = value.trim();
      const references = prepareReferences();
      if (references.unavailable) { message.warning(t('chat.mentionFileUnavailable')); return; }
      if (isResumeCapability) {
        const resumeFiles = [...composerFiles, ...transferredUploads];
        const prepared = prepareResumeSubmission(normalizedText, resumePresentation, resumeFiles, references.inputs);
        if (prepared.unavailablePhoto) { message.warning(t('chat.resumePresentation.photoUnavailableHint')); return; }
        normalizedText = prepared.text;
        references.inputs = prepared.inputs;
      }
      setResolvingSkillWorkflow(true);
      let resolvedMentions = references.mentions;
      try {
        resolvedMentions = await resolveSkillWorkflowMentions(references.mentions);
        if (resolvedMentions.some((mention) => mention.type === "workflow")
          && !await validateWorkflowSelection()) return;
      } finally {
        setResolvingSkillWorkflow(false);
      }
      const storedInitialModelSelection = (!sessionId || modelSelectionDraft)
        ? toChatModelSelectionRequest(
            useModelSelectionStore.getState().selections[
              modelSelectionDraft && sessionId ? sessionId : NEW_CHAT_MODEL_SELECTION_KEY
            ],
          )
        : undefined;
      const effectiveInitialModelSelection =
        storedInitialModelSelection ?? initialModelSelection;
      if (rerankReady === false && !rerankNoticeShownRef.current && knowledgeBaseEnabled && (
        (chatConfig?.knowledgeBaseId?.length ?? 0) > 0
        || resolvedMentions.some((mention) => mention.type === "knowledge_base")
      )) {
        rerankNoticeShownRef.current = true;
        message.info({
          key: "knowledge-rerank-optional",
          content: t("chat.knowledgeSearchWithoutRerank"),
          duration: 5,
        });
      }
      setNewMessage(false);
      const sendParams: SendMessageParams = {
        text: normalizedText,
        chatConfigSnapshot: {
          knowledgeBaseId: ragReady ? [...(chatConfig?.knowledgeBaseId ?? [])] : [],
          creators: ragReady ? [...(chatConfig?.creators ?? [])] : [],
          tags: ragReady ? [...(chatConfig?.tags ?? [])] : [],
          databaseBaseId: chatConfig?.databaseBaseId,
        },
        thinking_depth: effectiveThinkingDepth,
        mentions: resolvedMentions,
        referencedFiles: references.inputs,
        featuredSelection: useFeaturedSelectionStore.getState().selections[sessionId || "new"],
        citeMessage: normalizedCiteMessages.join("\n\n"),
        citeMessages: normalizedCiteMessages,
        citeHistoryIds: citeHistoryIds?.filter(
          (historyId): historyId is string => Boolean(historyId?.trim()),
        ),
        fileList,
        fileListRef,
        files: fileListRef.current?.getFiles(),
        create_time: new Date().toISOString(),
        ...(runInBackground ? { run_in_background: true } : {}),
        ...(runInBackground && workspaceId ? { workspace_id: workspaceId, workspace_permission_mode: workspacePermissionMode, project_name: projectName } : {}),
        ...((!sessionId || modelSelectionDraft) && effectiveInitialModelSelection
          ? { initial_model_selection: effectiveInitialModelSelection }
          : {}),
      };

      if (!isChatContent) {
        setPendingMessage(sendParams);
        setIsChatContent?.(true);
      } else {
        const submitted = await onSend?.(sendParams);
        if (submitted === false) {
          return;
        }
        clearMultiData();
      }

      draftRef.current = { sessionId: inputDraftKey, content: "", mentions: [] };
      setContextUsageReset((current) => current + 1);

      if (inputDraftKey !== undefined) {
        debouncedSaveInput.cancel();
        clearInputContent(inputDraftKey);
      }
      onChange("");
      setMentions([]);
      setText("");
      onClearCiteMessage?.();
    };

    useEffect(() => {
      const submit = () => handleSend();
      window.addEventListener(CHAT_SUBMIT_INPUT_EVENT, submit);
      return () => window.removeEventListener(CHAT_SUBMIT_INPUT_EVENT, submit);
    }, [handleSend]);

    const handleSkillDeposit = () => {
      if (isSkillDepositDisabled) {
        return;
      }
      onSkillDeposit?.();
    };

    const handleInputChange = (text: string) => {
      const draftMentions = draftRef.current.mentions;
      draftRef.current = { sessionId: inputDraftKey, content: text, mentions: draftMentions };
      if (draftKey !== undefined && inputDraftKey !== undefined) {
        saveInputContent(inputDraftKey, text, draftMentions);
      }
      onChange(text);
      setText(text);
    };

    const handleMentionsChange = useCallback((nextMentions: ChatMention[]) => {
      setMentions(nextMentions);
      const draft = draftRef.current;
      if (draft.sessionId !== inputDraftKey) return;
      draft.mentions = nextMentions;
      if (inputDraftKey !== undefined) debouncedSaveInput(inputDraftKey, draft.content, nextMentions);
    }, [inputDraftKey, debouncedSaveInput]);

    const handleApplyPromptSuggestion = async (
      suggestion: (typeof PROMPT_SUGGESTIONS)[number],
    ) => {
      const normalizedPrompt = value.trim();
      if (!normalizedPrompt || polishingSuggestionKey) {
        return;
      }

      setPolishingSuggestionKey(suggestion.key);
      try {
        const response = await PromptServiceApi().promptServicePolishPrompt({
          promptPolishOpenAPIRequest: {
            content: normalizedPrompt,
            user_instruct: t(suggestion.templateKey, { prompt: "" }).trim(),
          },
        });
        const nextPrompt = response.data.content?.trim();
        if (!nextPrompt) {
          return;
        }
        textAreaRef.current?.setPlainText(nextPrompt);
        draftRef.current = { sessionId: inputDraftKey, content: nextPrompt, mentions: [] };
        setMentions([]);
        onChange(nextPrompt);
        setText(nextPrompt);
        if (inputDraftKey !== undefined) {
          debouncedSaveInput(inputDraftKey, nextPrompt, []);
        }
        setTimeout(() => onHeightChange?.(), 0);
      } catch {
        // API errors are reported by the shared request interceptor.
      } finally {
        setPolishingSuggestionKey(null);
      }
    };

    const handlePaste = useCallback(
      (e: React.ClipboardEvent<HTMLDivElement>) => {
        const clipboardData = e.clipboardData;
        if (disabled) {
          e.preventDefault();
          if (disabledReason) {
            message.warning(disabledReason);
          }
          return;
        }
        if (!clipboardData) {
          return;
        }

        const items = clipboardData.items;
        const files: File[] = [];
        const invalidFiles: File[] = [];
        let hasAnyFile = false;

        for (let i = 0; i < items.length; i++) {
          const item = items[i];

          if (item.kind === "file") {
            hasAnyFile = true;
            const file = item.getAsFile();
            if (file) {
              const fileName = file.name || `pasted-file-${Date.now()}`;
              const suffix = fileName.includes(".")
                ? fileName.substring(fileName.lastIndexOf(".")).toLowerCase()
                : "";

              let finalFile = file;
              if (!suffix && file.type.startsWith("image/")) {
                const ext = file.type.split("/")[1] || "png";
                const newFileName = `pasted-image-${Date.now()}.${ext}`;
                finalFile = new File([file], newFileName, { type: file.type });
              }

              const finalSuffix = finalFile.name
                .substring(finalFile.name.lastIndexOf("."))
                .toLowerCase();
              if (uploadTypes.includes(finalSuffix)) {
                if (fileList.length + files.length < MAX_UPLOAD_FILES) {
                  files.push(finalFile);
                } else {
                  message.warning(t("chat.maxFilesWarning"));
                }
              } else {
                invalidFiles.push(finalFile);
              }
            }
          }
        }

        if (hasAnyFile) {
          e.preventDefault();
          e.stopPropagation();

          if (invalidFiles.length > 0) {
            message.warning(t("chat.unsupportedFileType", {
              types: t("chat.supportedUploadTypeSummary"),
            }));
          }

          if (files.length > 0) {
            fileListRef.current?.uploadFiles(files);
          }
        } else {
          const plainText = clipboardData.getData("text/plain");
          const imageSources = extractMarkdownImageSources(plainText);

          // Keep the structured editor plain-text only; pasted HTML must not be
          // able to manufacture trusted mention nodes.
          e.preventDefault();
          if (imageSources.length > 0) {
            e.stopPropagation();
            void Promise.all(imageSources.map(markdownImageToFile))
              .then((imageFiles) => {
                fileListRef.current?.uploadFiles(imageFiles);
                const remainingText = removeMarkdownImages(plainText);
                if (remainingText) {
                  document.execCommand("insertText", false, remainingText);
                }
              })
              .catch((error) => {
                message.error(getLocalizedErrorMessage(error));
                document.execCommand("insertText", false, plainText);
              });
            return;
          }

          document.execCommand("insertText", false, plainText);
        }
      },
      [
        disabled,
        disabledReason,
        fileList.length,
        t,
        uploadTypes,
      ],
    );

    return (
      <div
        className={`input-wrapper${disabled ? " is-disabled" : ""}${composerVariant === "paper" ? " paper-chat-composer" : ""}`}
        ref={innerRef}
      >
        <div ref={setApprovalContainer} className="workspace-approval-slot" />
        <SkillRecordingPanel conversationId={sessionId} open={recordingOpen} onClose={() => setRecordingOpen(false)} />
        {disabled && (disabledReason || disabledDescription) ? (
          <div
            className="chat-input-disabled-notice"
            id={disabledNoticeId}
            role="status"
            aria-live="polite"
          >
            <span className={`chat-input-disabled-icon${disabledLoading ? " is-loading" : ""}`} aria-hidden="true">
              {disabledLoading ? <LoadingOutlined spin /> : <SettingOutlined />}
            </span>
            <div className="chat-input-disabled-copy">
              {disabledReason ? (
                <span className="chat-input-disabled-title">
                  {disabledReason}
                </span>
              ) : null}
              {disabledDescription ? (
                <span className="chat-input-disabled-description">
                  {disabledDescription}
                </span>
              ) : null}
            </div>
            {disabledAction ? (
              <div className="chat-input-disabled-action">{disabledAction}</div>
            ) : null}
          </div>
        ) : null}
        {followUpQueue}
        <div className="input-container">
          <div className={`chat-input-surface${showWorkspaceEnvironment ? " has-environment" : ""}`}>
          {isResumeCapability && <ResumePresentationControl value={resumePresentation} onChange={updateResumePresentation}
            files={[...composerFiles, ...transferredUploads]} disabled={disabled || isStreaming || isUploading}
            onUploadPhoto={() => fileListRef.current?.openFileDialog()} />}
          <div className="input-top">
            <div className="input-field">
              <ShowChatFileList fileList={displayedFiles} onRemove={uid => uid.startsWith("upload:") ? removeTransferredFiles([uid]) : removeImage(uid)} />
              {showcaseAttachmentLoad.status === "preparing" ? (
                <div className="chat-input-example-attachments" role="status">
                  <LoadingOutlined aria-hidden="true" spin />
                  {t("showcase.preparingExampleAttachments")}
                </div>
              ) : showcaseAttachmentLoad.status === "failed" ? (
                <div className="chat-input-example-attachments" role="alert">
                  <span>{t("showcase.exampleAttachmentsFailed")}</span>
                  <Button size="small" onClick={showcaseAttachmentLoad.retry}>{t("showcase.retryExampleAttachments")}</Button>
                </div>
              ) : null}
              {normalizedCiteMessages.length > 0 && (
                <div className="cite-message-preview-list">
                  {normalizedCiteMessages.map((messageText, index) => (
                    <div
                      className="cite-message-preview"
                      key={`${index}-${messageText}`}
                    >
                      <CommentOutlined className="cite-message-preview-icon" />
                      <Tooltip
                        title={messageText}
                        placement="topLeft"
                        overlayClassName="cite-message-preview-tooltip"
                      >
                        <span
                          className="cite-message-preview-text"
                          tabIndex={0}
                          aria-label={messageText}
                        >
                          {messageText}
                        </span>
                      </Tooltip>
                      <Button
                        type="text"
                        size="small"
                        className="cite-message-preview-close"
                        icon={<CloseOutlined />}
                        onClick={() =>
                          onRemoveCiteMessage
                            ? onRemoveCiteMessage(index)
                            : onClearCiteMessage?.()
                        }
                        aria-label={t("chat.clearCitation")}
                      />
                    </div>
                  ))}
                  {normalizedCiteMessages.length > 1 && (
                    <Button
                      type="text"
                      size="small"
                      className="cite-message-preview-clear-all"
                      onClick={onClearCiteMessage}
                    >
                      {t("chat.clearCitation")}
                    </Button>
                  )}
                </div>
              )}
              <MentionEditor
                key={inputDraftKey}
                ref={textAreaRef}
                runInBackground={runInBackground}
                conversationId={sessionId}
                fileCandidates={composerFiles}
                onQueryOpen={() => setActiveMenu(null)}
                onEntryModeChange={allowMentions && allowLocalWorkspace ? handleCapabilityModeChange : undefined}
                entryModeSwitchDisabled={isUploading}
                initialMentions={inputDraftKey !== undefined ? getInputMentions(inputDraftKey) : props.transferredDraft?.mentions}
                placeholder={placeholder || t(allowMentions
                  ? "chat.inputPlaceholder"
                  : "chat.inputPlaceholderWithoutMentions")}
                value={value}
                onChange={handleInputChange}
                onMentionsChange={handleMentionsChange}
                allowKnowledgeBaseSelection={allowKnowledgeBaseSelection}
                allowMentions={allowMentions}
                workflowDisabled={contextRuntimeSettings?.enable_workflow === false}
                beforeWorkflowSelect={beforeWorkflowSelect}
                disabledMentionReasons={knowledgeBaseSelectable ? undefined : {
                  knowledge_base: knowledgeBaseDisabledReason,
                }}
                onPaste={handlePaste}
                onCompositionChange={(composing) => {
                  isComposingRef.current = composing;
                }}
                onSend={() => {
                  if (
                    isComposingRef.current ||
                    isUploading ||
                    disabled ||
                    isPromptPolishing ||
                    modelSelectionSaving ||
                    (runInBackground && (workspacePermissionSaving || !projectValid))
                  ) return;
                  void handleSend();
                  setNewMessage(false);
                }}
                disabled={disabled || isPromptPolishing}
              />

              <div className="input-bottom-actions">
                <div className="input-bottom-actions-left chat-core-actions">
                  <div className="chat-add-resource">
                    {composerVariant !== "paper" && <Popover
                      trigger="click"
                      open={addMenuOpen}
                      onOpenChange={(open: boolean) => {
                        if (open && (disabled || isPromptPolishing)) {
                          if (disabledReason) {
                            message.warning(disabledReason);
                          }
                          return;
                        }
                        setAddMenuOpen(open);
                      }}
                      {...composerMenuPlacement}
                      styles={{ body: { maxHeight: menuHeight } }}
                      classNames={{ root: "chat-composer-menu chat-add-resource-popover" }}
                      content={
                        <div id={addMenuId} className="chat-add-resource-menu">
                            <button
                              type="button"
                              onClick={() => {
                                if (displayedFiles.length >= MAX_UPLOAD_FILES) {
                                  message.warning(t("chat.maxFilesWarning"));
                                  setAddMenuOpen(false);
                                  return;
                                }
                                // Open the file picker while still inside the
                                // user gesture, then close the popover.
                                fileListRef.current?.openFileDialog();
                                setAddMenuOpen(false);
                              }}
                            >
                              <PaperClipOutlined className="chat-add-resource-menu-icon" />
                              {t("chat.addAttachment")}
                            </button>
                          {allowKnowledgeBaseSelection ? (
                            <Tooltip title={knowledgeBaseEnabled ? undefined : knowledgeBaseDisabledReason}>
                              <span className="chat-add-resource-menu-tooltip-anchor">
                                <button
                                  type="button"
                                  disabled={!knowledgeBaseEnabled}
                                  onClick={() => {
                                    setAddMenuOpen(false);
                                    // Let the menu click finish before opening the next Popover;
                                    // otherwise its outside-click handler closes it immediately.
                                    window.setTimeout(() => {
                                      knowledgeSelectorRef.current?.open(document.body);
                                    }, 0);
                                  }}
                                >
                                  <BookOutlined className="chat-add-resource-menu-icon" />
                                  {t("chat.knowledgeBase")}
                                </button>
                              </span>
                            </Tooltip>
                          ) : null}
                          {showSkillDeposit && isChatContent && (
                            <Tooltip title={skillDepositTooltip}>
                              <span className="chat-add-resource-menu-tooltip-anchor">
                                <button
                                  type="button"
                                  disabled={isSkillDepositDisabled}
                                  aria-disabled={isSkillDepositDisabled}
                                  onClick={handleSkillDeposit}
                                >
                                  <BulbOutlined className="chat-add-resource-menu-icon" />
                                  {t("chat.skillDeposit")}
                                </button>
                              </span>
                            </Tooltip>
                          )}
                          <button type="button" onClick={() => { setAddMenuOpen(false); setRecordingOpen(true); }}>
                            <VideoCameraOutlined className="chat-add-resource-menu-icon" />{t("recording.title")}
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setAddMenuOpen(false);
                              promptRef.current?.onOpen();
                            }}
                          >
                            <CommentOutlined className="chat-add-resource-menu-icon" />
                            {t("chat.promptTemplate")}
                          </button>
                        </div>
                      }
                    >
                      <Tooltip title={t(allowKnowledgeBaseSelection ? "chat.addResourceTooltip" : "chat.addFileTooltip")}>
                        <button type="button"
                          className="chat-add-resource-trigger"
                          tabIndex={disabled || isPromptPolishing ? -1 : 0}
                          aria-label={t("chat.addResource")}
                          aria-expanded={addMenuOpen}
                          aria-controls={addMenuOpen ? addMenuId : undefined}
                          aria-disabled={disabled || isPromptPolishing}
                        >
                          <PlusOutlined className="chat-add-resource-icon" aria-hidden="true" />
                        </button>
                      </Tooltip>
                    </Popover>}
                    {composerVariant !== "paper" && allowKnowledgeBaseSelection ? (
                      <div className="chat-add-resource-hidden-selector">
                        <ChatSelector
                          ref={knowledgeSelectorRef}
                          chatConfig={chatConfig ?? {}}
                          refreshKey={knowledgeRefreshKey}
                          embeddingReady={embeddingReady}
                          multimodalEmbeddingReady={multimodalEmbeddingReady}
                          disabled={!knowledgeBaseEnabled}
                          disabledReason={knowledgeBaseDisabledReason}
                          onChange={onKnowledgeBaseChange}
                        />
                      </div>
                    ) : null}
                    <div className="chat-add-resource-hidden-upload">
                      <ImageUpload
                        key={inputDraftKey}
                        updateFiles={updateImageList}
                        listNum={fileList.length}
                        ref={fileListRef}
                        types={uploadTypes}
                        max={Math.max(0, MAX_UPLOAD_FILES - transferredUploads.length)}
                        onBeforeAddFiles={onBeforeAddFiles}
                        onFilesAdded={onFilesAdded}
                        disabled={disabled || isPromptPolishing}
                        disabledReason={isPromptPolishing ? t("chat.promptPolishing") : disabledReason}
                        icon={<span />}
                      />
                    </div>
                  </div>
                  {showModelSelector ? (
                    <ChatModelSelector
                      iconOnly={composerVariant === "paper"}
                      key={`${sessionId || "new"}:${configResetKey ?? ""}`}
                      conversationId={modelSelectionDraft ? undefined : sessionId}
                      draftSelectionKey={modelSelectionDraft ? sessionId : undefined}
                      menuHeight={menuHeight}
                      open={activeMenu === "model"}
                      onOpenChange={open => setActiveMenu(open ? "model" : null)}
                      thinkingDepth={composerVariant !== "paper" && showThinkingDepth ? effectiveThinkingDepth : undefined}
                      thinkingDepthDisabled={disabled || isStreaming || Boolean(fixedThinkingDepth)}
                      onThinkingDepthChange={handleThinkingDepthChange}
                      disabled={
                        isStreaming ||
                        modelSelectorBusy ||
                        workflowBlocksModelSwitch ||
                        backgroundTaskBlocksModelSwitch
                      }
                      disabledReason={
                        isStreaming
                          ? t("chat.modelSelectorGenerating")
                          : modelSelectorBusy
                            ? t("runtime.aiServiceInitializingMessage")
                            : workflowBlocksModelSwitch
                              ? t("chat.modelSelectorWorkflowRunning")
                              : backgroundTaskBlocksModelSwitch
                                ? t("chat.modelSelectorBackgroundTaskRunning")
                                : undefined
                      }
                      onSavingChange={handleModelSavingChange}
                      onSelectionChange={handleModelSelectionChange}
                    />
                  ) : null}
                  {composerVariant !== "paper" && allowMentions && <FeaturedCapabilityMenu
                    menuHeight={menuHeight} selectionKey={sessionId || "new"} controls={showcaseSelection} runInBackground={runInBackground}
                    open={activeMenu === 'featured'} onOpenChange={open => setActiveMenu(open ? 'featured' : null)}
                    disabled={disabled || isStreaming} onBindingChange={handleFeaturedBindingChange}
                    onPromptChange={prompt => textAreaRef.current?.setPlainText(prompt)}
                  />}
                  {composerVariant !== "paper" && showHistoryButton && openHistory && (
                    <div
                      className={`input-bottom-actions-left-item ${showHistoryList ? "selected" : ""}`}
                      onClick={openHistory}
                    >
                      {t("chat.chatHistory")}
                    </div>
                  )}
                  {composerVariant !== "paper" && sideChatAction}
                  {composerVariant !== "paper" && showConversationConfig && <ChatConfigModal
                    menuHeight={menuHeight}
                    open={activeMenu === "config"}
                    onOpenChange={open => setActiveMenu(open ? "config" : null)}
                    key={configResetKey != null ? `config-reset-${configResetKey}` : undefined}
                    conversationId={sessionId && !sessionId.startsWith("temp_") ? sessionId : undefined}
                    initialSettings={contextRuntimeSettings}
                    disabled={disabled || isStreaming}
                    hasWorkflowSession={hasWorkflowSession}
                    lockedWorkflowMode={lockedWorkflowMode}
                    onSendWorkflowMessage={onSend ? (text, workflow_control) => onSend({ text, workflow_control }) : undefined}
                    onSave={handleRuntimeSettingsChange}
                  />}
                  {composerVariant !== "paper" && showConversationConfig && sessionId && !sessionId.startsWith("temp_") && (
                    <DismissedWorkflowRestoreButton conversationId={sessionId} />
                  )}
                </div>

                <div className="input-bottom-actions-right">
                  {composerVariant !== "paper" && showThinkingDepth && !showModelSelector && (
                    <Select
                      aria-label={t("chat.thinkingDepth")}
                      className="chat-thinking-depth-select"
                      size="small"
                      variant="borderless"
                      value={effectiveThinkingDepth}
                      disabled={disabled || isStreaming || Boolean(fixedThinkingDepth)}
                      onChange={handleThinkingDepthChange}
                      options={THINKING_DEPTH_VALUES.map((value) => ({
                        value,
                        label: t(THINKING_DEPTH_LABEL_KEYS[value]),
                      }))}
                    />
                  )}
                  {composerVariant !== "paper" && <div className="input-bottom-actions-right-item">
                    <ContextUsageButton
                      disabled={disabled || isUploading || isStreaming || featuredBusy || showcaseAttachmentsPending || prepareReferences().unavailable}
                      resetKey={`${previewAgentProfile ?? sessionId ?? "new"}:${contextUsageReset}`}
                      staleKey={JSON.stringify({
                        text: value,
                        mentions: effectiveMentions.map((item) => [item.type, item.resource_id]),
                        files: fileList.map((item) => item.uid),
                        cites: normalizedCiteMessages,
                        knowledge: {
                          ids: chatConfig?.knowledgeBaseId ?? [],
                          creators: chatConfig?.creators ?? [],
                          tags: chatConfig?.tags ?? [],
                        },
                        runtime: contextRuntimeSettings,
                        thinkingDepth: effectiveThinkingDepth,
                        workspaceId: runInBackground ? workspaceId : undefined,
                        workspacePermissionMode: runInBackground ? workspacePermissionMode : undefined,
                      })}
                      buildRequest={() => {
                        const references = prepareReferences();
                        return {
                          ...(persistedConversationId ? { conversation_id: persistedConversationId } : {}),
                          ...(previewAgentProfile ? { agent_profile: previewAgentProfile } : {}),
                          input: [
                            {
                              input_type: "text",
                              text: buildCitedMessageText(value.trim(), normalizedCiteMessages),
                            },
                            ...references.inputs,
                          ],
                          mentions: references.mentions,
                          cite_messages: normalizedCiteMessages,
                          filters: {
                            kb_id: chatConfig?.knowledgeBaseId ?? [],
                            creator: chatConfig?.creators ?? [],
                            tags: chatConfig?.tags ?? [],
                          },
                          thinking_depth: effectiveThinkingDepth,
                          ...(runInBackground ? { run_in_background: true } : {}),
                          ...(runInBackground && workspaceId ? { workspace_id: workspaceId, workspace_permission_mode: workspacePermissionMode, project_name: projectName } : {}),
                          ...(previewAgentProfile ? {} : contextRuntimeSettings),
                        };
                      }}
                    />
                  </div>}
                  <div className="input-bottom-actions-right-item">
                    <SendButton
                      canStopGeneration={props.canStopGeneration ?? isStreaming}
                      hasDraft={hasSendableDraft}
                      sendDisabled={isSendDisabled || featuredBusy || selectingWorkflow}
                      disabled={disabled}
                      sendLabel={t("chat.send")}
                      stopLabel={t("chat.stopGenerate")}
                      onSend={handleSend}
                      onStop={onStopGeneration}
                    />
                  </div>
                </div>
              </div>
            </div>
          </div>
          {showWorkspaceEnvironment && <div className="chat-input-environment">
            <LocalWorkspaceControl
                    approvalContainer={approvalContainer}
                    draftWorkspace={props.draftWorkspace}
                    initialProject={initialProject}
                    onProjectChange={handleProjectChange}
                    conversationId={sessionId && !sessionId.startsWith("temp_") ? sessionId : undefined}
                    configResetKey={configResetKey}
                    onSavingChange={handleWorkspaceSavingChange}
                    disabled={disabled || isStreaming}
                    onChange={(id, permissionMode) => {
                      setWorkspaceId(id);
                      setWorkspacePermissionMode(permissionMode);
                    }}
            />
          </div>}
          </div>
          {shouldShowPromptSuggestions ? (
            <div
              className="prompt-suggestion-panel"
              aria-label={t("chat.promptSuggestionsAria")}
            >
              {PROMPT_SUGGESTIONS.map((suggestion) => (
                <button
                  type="button"
                  className={`prompt-suggestion-item${
                    polishingSuggestionKey === suggestion.key
                      ? " is-loading"
                      : ""
                  }`}
                  key={suggestion.key}
                  disabled={isPromptPolishing}
                  onClick={() => handleApplyPromptSuggestion(suggestion)}
                  aria-busy={polishingSuggestionKey === suggestion.key}
                >
                  <span className="prompt-suggestion-icon" aria-hidden="true">
                    {polishingSuggestionKey === suggestion.key ? (
                      <Spin size="small" />
                    ) : (
                      <EditOutlined />
                    )}
                  </span>
                  <span className="prompt-suggestion-copy">
                    <span className="prompt-suggestion-title">
                      {polishingSuggestionKey === suggestion.key
                        ? t("chat.promptPolishing")
                        : t(suggestion.labelKey)}
                    </span>
                    <span className="prompt-suggestion-description">
                      {t(suggestion.descriptionKey)}
                    </span>
                  </span>
                </button>
              ))}
            </div>
          ) : null}
        </div>
        {composerVariant !== "paper" && showPerformanceStats ? (
          <PerformanceStatsBar stats={performanceStats} running={isStreaming} />
        ) : null}
        <PromptModal
          ref={promptRef}
          onSelectPrompt={(prompt) => onChange(appendPromptToDraft(text, prompt))}
        />
        <BatchChatComponent ref={batchChatRef} cancelFn={() => {}} />
      </div>
    );
  },
);

ChatInput.displayName = "ChatInput";

export default ChatInput;
