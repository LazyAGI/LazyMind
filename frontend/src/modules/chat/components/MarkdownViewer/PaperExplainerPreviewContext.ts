import { createContext } from "react";
import type { AgentProfile } from "../../constants/agentProfile";

/** Both surfaces support isolated HTML previews; only the explainer uses the planning card. */
export const PaperExplainerPreviewContext = createContext<AgentProfile | "paper_reader" | undefined>(undefined);
