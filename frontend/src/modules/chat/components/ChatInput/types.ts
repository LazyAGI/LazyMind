import type { RefObject } from "react";
import type { RcFile } from "antd/es/upload";
import type { ImageUploadImperativeProps } from "../ImageUpload";
import type { ThinkingDepth } from "@/modules/chat/store/chatThink";
import type { ChatMention } from "./MentionEditor";
import type { ChatConfig } from "../ChatConfigs";
import type { ChatModelSelectionRequest } from "@/modules/chat/store/modelSelection";
import type { ComposerFileInput } from './composerReferences';
import type { FeaturedSelection } from '@/modules/chat/store/featuredSelection';

export interface ChatFileList {
  uid: string;
  name: string;
  base64: string;
  previewUrl?: string;
  suffix: string;
  size: string;
}

export interface SendMessageParams {
  text: string;
  workflow_control?: import('@/modules/chat/store/workflowStatus').NativeWorkflowControl;
  /** Preserve the resource selection when the welcome composer unmounts. */
  chatConfigSnapshot?: ChatConfig;
  mentions?: ChatMention[];
  referencedFiles?: ComposerFileInput[];
  featuredSelection?: FeaturedSelection;
  citeMessage?: string;
  citeMessages?: string[];
  citeHistoryIds?: (string | undefined)[];
  /** Captures the paper selection before the request enters a chat queue. */
  document_context?: Record<string, unknown>;
  clearInput?: boolean;
  fileList?: ChatFileList[];
  fileListRef?: RefObject<ImageUploadImperativeProps | null>;
  files?: (RcFile & { uri: string })[];
  create_time?: string;
  thinking_depth?: ThinkingDepth;
  run_in_background?: boolean;
  workspace_id?: string;
 project_name?: string;
  workspace_permission_mode?: import("@/modules/chat/utils/localWorkspace").WorkspacePermissionMode;
  /** Model binding used when the first message creates a conversation. */
  initial_model_selection?: ChatModelSelectionRequest;
  ask_answers_structured?: import("@/modules/chat/components/AskCard").AskAnswersStructured;
  /** Local identity of the workflow question whose receipt must be verified. */
  workflowAskHistoryId?: string;
  mail_draft_confirm_id?: string;
  mail_draft_confirm_revision?: number;
  mail_draft_patch?: {
    to?: string;
    cc?: string;
    subject?: string;
    body?: string;
    attachment_paths?: string[];
    attachments?: Array<{ filename: string; content_base64: string }>;
  };
  mail_mailbox_confirm?: string;
  mail_mailbox_confirm_draft_id?: string;
  /** Called when a mail confirmation was refused before it left the browser. */
  onMailSubmissionRefused?: (reason: import("@/modules/chat/utils/realtimeTransport").RealtimeRefusal) => void;
}

export interface ChatInputImperativeProps {
  clearFiles: () => void;
  element: HTMLDivElement | null;
  selectWorkflow: (workflow: import("../../utils/workflowLaunch").WorkflowLaunch) => Promise<void>;
  selectSkill: (skill: Pick<import("../../utils/skillLaunch").SkillLaunch, "skillId" | "name">) => Promise<void>;
  focus: () => void;
  uploadFiles: (files: File[]) => void;
}
