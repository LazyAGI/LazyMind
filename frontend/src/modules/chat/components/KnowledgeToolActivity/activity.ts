const SEARCH_PROVIDERS = ["GoogleSearch", "BingSearch", "BochaSearch", "TavilySearch", "KeenableSearch"];
const WEB_ACTIVITY_NAMES = new Map<string, string>([
  ["get_WebSearchToolkit_methods", "web_discovery"],
  ["url_fetch", "web_read"],
  ...SEARCH_PROVIDERS.flatMap((provider): [string, string][] => [
    [`get_${provider}_methods`, "web_discovery"],
    [`${provider}_search`, "web_search"],
    [`${provider}_get_content`, "web_read"],
    [`${provider}_get_contents`, "web_read"],
  ]),
]);

export function activityName(name: string): string {
  return WEB_ACTIVITY_NAMES.get(name) || name;
}

export const KNOWLEDGE_TOOLS = new Set([
  ...WEB_ACTIVITY_NAMES.keys(),
  "list", "read", "grep", "write", "edit", "view_image", "publish",
  "list_sources", "read_source", "search_knowledge", "list_knowledge_documents", "calculator",
  "save_plan", "write_section", "remove_section", "inspect_document", "publish_html",
]);

export interface ToolActivity {
  id: string;
  name: string;
  arguments: Record<string, unknown>;
  result?: unknown;
  received: boolean;
  sourceName?: string;
}

export function decodeValue(value: unknown): unknown {
  if (typeof value !== "string") return value;
  try { return JSON.parse(value); } catch { return value; }
}

export function parseToolActivity(raw: string): ToolActivity[] {
  const items = new Map<string, ToolActivity>();
  for (const match of raw.matchAll(/<(tool_call|tool_result)>([\s\S]*?)<\/\1>/g)) {
    try {
      const payload = JSON.parse(match[2]);
      if (!payload.id || !KNOWLEDGE_TOOLS.has(payload.name)) continue;
      const item: ToolActivity = items.get(payload.id) || {
        id: payload.id, name: payload.name, arguments: {}, received: false,
      };
      if (match[1] === "tool_call") item.arguments = decodeValue(payload.arguments) as Record<string, unknown> || {};
      else { item.result = decodeValue(payload.result); item.received = true; }
      items.set(item.id, item);
    } catch { /* An incomplete carrier is not a completed tool event. */ }
  }
  const sources = new Map<string, string>();
  for (const item of items.values()) {
    const value = resultValue(item.result);
    if (item.name === "list_sources" && value && typeof value === "object" && "attachments" in value
        && Array.isArray(value.attachments)) {
      for (const source of value.attachments) if (source?.id && source?.name) sources.set(source.id, source.name);
    }
  }
  return [...items.values()].map(item => ({ ...item, sourceName: sources.get(String(item.arguments.source_id || "")) }));
}

export function resultValue(result: unknown): unknown {
  const parsed = decodeValue(result);
  if (parsed && typeof parsed === "object" && "ok" in parsed && parsed.ok === true && "value" in parsed) {
    return decodeValue(parsed.value);
  }
  return parsed;
}

export function activityState(item: ToolActivity, streaming: boolean): "running" | "done" | "failed" | "stopped" | "partial" | "unavailable" {
  if (!item.received) return streaming ? "running" : "stopped";
  const result = decodeValue(item.result);
  if (result && typeof result === "object" && (("ok" in result && result.ok === false)
      || ("status" in result && result.status === "error"))) return "failed";
  const value = resultValue(item.result);
  if (value && typeof value === "object") {
    const fields = value as Record<string, unknown>;
    if (fields.ok === false || fields.status === "error" || fields.status === "failed") return "failed";
    if (WEB_ACTIVITY_NAMES.has(item.name)) {
      if (fields.status === "unavailable") return "unavailable";
      if (fields.status === "partial" || fields.truncated === true || fields.content_truncated === true) return "partial";
    }
  }
  if (WEB_ACTIVITY_NAMES.has(item.name) && result && typeof result === "object"
      && "truncated" in result && result.truncated === true) return "partial";
  return "done";
}

export function activityContext(item: ToolActivity): string {
  const args = item.arguments;
  const result = resultValue(item.result);
  const fields = result && typeof result === "object" ? result as Record<string, unknown> : {};
  if (WEB_ACTIVITY_NAMES.has(item.name)) {
    return String(args.query || args.url || (Array.isArray(args.urls) ? args.urls.join(", ") : args.urls) || fields.url || "");
  }
  return String(fields.path || args.path || fields.name || item.sourceName || args.title || args.section_key || args.key || args.pattern || args.query
    || args.expression || args.source_id || args.knowledge_base_id || "");
}
