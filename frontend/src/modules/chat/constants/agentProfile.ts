import { CHAT_HOME_PATH } from "./chat";

export const TOPIC_EXPLAINER_PROFILE = "topic_explainer";
export const AGENT_PROFILE_PARAM = "agent_profile";
export const TOPIC_EXPLAINER_PATH = `${CHAT_HOME_PATH}?${AGENT_PROFILE_PARAM}=${TOPIC_EXPLAINER_PROFILE}`;

export type AgentProfile = typeof TOPIC_EXPLAINER_PROFILE;

export function parseAgentProfile(value: unknown): AgentProfile | undefined {
  if (value === TOPIC_EXPLAINER_PROFILE || value === "knowledge_explainer") return TOPIC_EXPLAINER_PROFILE;
  return undefined;
}

export function readConversationAgentProfile(conversation: unknown): AgentProfile | undefined {
  return parseAgentProfile((conversation as { agent_profile?: unknown } | undefined)?.agent_profile);
}
