import { CHAT_HOME_PATH } from "./chat";

export const KNOWLEDGE_EXPLAINER_PROFILE = "knowledge_explainer";
export const AGENT_PROFILE_PARAM = "agent_profile";
export const KNOWLEDGE_EXPLAINER_PATH = `${CHAT_HOME_PATH}?${AGENT_PROFILE_PARAM}=${KNOWLEDGE_EXPLAINER_PROFILE}`;

export type AgentProfile = typeof KNOWLEDGE_EXPLAINER_PROFILE;

export function parseAgentProfile(value: unknown): AgentProfile | undefined {
  return value === KNOWLEDGE_EXPLAINER_PROFILE ? value : undefined;
}

export function readConversationAgentProfile(conversation: unknown): AgentProfile | undefined {
  return parseAgentProfile((conversation as { agent_profile?: unknown } | undefined)?.agent_profile);
}
