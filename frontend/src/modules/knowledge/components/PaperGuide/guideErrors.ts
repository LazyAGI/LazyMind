import { extractErrorCode } from "@/components/request";

export function invalidEvidence(code?: string) {
  return code === "2004406" || code === "paper_guide_invalid_evidence";
}

export function guideErrorCode(error: unknown) {
  const nested = (error as { response?: { data?: { data?: { error_code?: unknown } } } })?.response?.data?.data?.error_code;
  return typeof nested === "string" && nested.startsWith("paper_guide_") ? nested : extractErrorCode(error);
}
