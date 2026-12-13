import type { ModelCapability } from "@/modules/modelProvider/components/DefaultModelConfigPanel";

const MODEL_CAPABILITY_TARGETS = new Set<ModelCapability>([
  "llm",
  "embed_main",
  "vlm",
  "reranker",
  "speech_to_text",
  "tts",
  "image_generator",
  "video_generator",
  "embed_image",
  "image_editor",
  "evo_llm",
]);

const supplierModelTypes = new Map<string, readonly string[]>([
  ["embed_main", ["embed_main"]],
  ["image_generator", ["text2image", "image_editing"]],
  ["video_generator", ["text2video"]],
  ["embed_image", ["embed_image"]],
  ["reranker", ["rerank"]],
]);

export function settingsSupplierModelTypes(value: string | null): readonly string[] | undefined {
  return value ? supplierModelTypes.get(value) : undefined;
}

export function settingsModelTarget(value: string | null): ModelCapability | undefined {
  if (value === "image_editor") return "image_generator";
  return value && MODEL_CAPABILITY_TARGETS.has(value as ModelCapability)
    ? value as ModelCapability
    : undefined;
}

export function settingsReturnTo(value: string | null): string | undefined {
  if (!value || !value.startsWith("/agent/chat/") || value.startsWith("//")) {
    return undefined;
  }
  return value;
}

export function settingsRouteParams(
  current: URLSearchParams,
  next: Record<string, string>,
): URLSearchParams {
  const params = new URLSearchParams(next);
  for (const key of ["return_to", "target", "provider_id"]) {
    const value = current.get(key);
    if (value) params.set(key, value);
  }
  return params;
}
