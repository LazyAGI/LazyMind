import { TOPIC_EXPLAINER_PATH } from "@/modules/chat/constants/agentProfile";
import type { ShowcaseCase } from "./api";

export type ShowcaseEntryType = "chat" | "work";
export type ShowcaseTechnologyType = "skill" | "workflow" | "page";

export const SHOWCASE_ENTRY_QUERY_PARAM = "showcase_entry";
export const PAGE_ACTION_OPEN_PAPER_LIBRARY = "open_paper_library";
export const PAGE_ACTION_OPEN_TOPIC_EXPLAINER = "open_topic_explainer";

export function showcaseEntryType(capabilityType: string, preferred: ShowcaseEntryType = "chat"): ShowcaseEntryType {
  if (capabilityType === "page") return preferred;
  return capabilityType === "chat" ? "chat" : "work";
}

export function showcaseTechnologyType(capabilityType: string): ShowcaseTechnologyType {
  if (capabilityType === "page") return "page";
  return capabilityType === "workflow" ? "workflow" : "skill";
}

export function showcaseBuiltinWorkflowId(item: Pick<ShowcaseCase, "type" | "workflow_ref">) {
  return item.type === "workflow" ? item.workflow_ref?.match(/^builtin:([\w-]+)$/)?.[1] : undefined;
}

export function isWritingShowcase(item: Pick<ShowcaseCase, "type" | "workflow_ref">) {
  const workflowId = showcaseBuiltinWorkflowId(item);
  return workflowId === "paper-writing" || workflowId === "writer-workflow";
}

export function isSupportedShowcasePageAction(pageAction: string | undefined): boolean {
  return pageAction === PAGE_ACTION_OPEN_PAPER_LIBRARY || pageAction === PAGE_ACTION_OPEN_TOPIC_EXPLAINER;
}

export function showcasePageActionLabelKey(pageAction: string | undefined): string | undefined {
  if (pageAction === PAGE_ACTION_OPEN_PAPER_LIBRARY) return "showcase.openPaperLibrary";
  if (pageAction === PAGE_ACTION_OPEN_TOPIC_EXPLAINER) return "showcase.startTopicExplainer";
  return undefined;
}

export function showcasePagePath(pageAction: string | undefined) {
  if (pageAction === PAGE_ACTION_OPEN_PAPER_LIBRARY) {
    return "/lib/knowledge/list?scene=academic_papers";
  }
  if (pageAction === PAGE_ACTION_OPEN_TOPIC_EXPLAINER) {
    return TOPIC_EXPLAINER_PATH;
  }
  return undefined;
}

export function parseShowcaseEntryType(value: string | null): ShowcaseEntryType | null {
  return value === "chat" || value === "work" ? value : null;
}

export function buildShowcaseLaunchPath(
  caseId: string,
  capabilityType: string,
  taskId?: string,
  entryType?: ShowcaseEntryType,
) {
  const params = buildShowcaseLaunchParams(caseId, capabilityType, taskId, entryType);
  return `/agent/chat/home?${params.toString()}`;
}

export function buildShowcaseLaunchParams(
  caseId: string,
  capabilityType: string,
  taskId?: string,
  entryType?: ShowcaseEntryType,
) {
  const params = new URLSearchParams({ showcase_case: caseId });
  if (taskId) {
    params.set("showcase_task", taskId);
  }
  params.set(SHOWCASE_ENTRY_QUERY_PARAM, showcaseEntryType(capabilityType, entryType));
  return params;
}

export function matchesShowcaseEntryType(
  capabilityType: string,
  entryType: ShowcaseEntryType,
  pageAction?: string,
) {
  if (capabilityType === "page") {
    if (pageAction === PAGE_ACTION_OPEN_TOPIC_EXPLAINER) {
      return entryType === "chat";
    }
    return true;
  }
  return showcaseEntryType(capabilityType) === entryType;
}
