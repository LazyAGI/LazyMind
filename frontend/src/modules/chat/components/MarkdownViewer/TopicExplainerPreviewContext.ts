import { createContext } from "react";
import type { AgentProfile } from "../../constants/agentProfile";

export const TopicExplainerPreviewContext = createContext<AgentProfile | undefined>(undefined);
