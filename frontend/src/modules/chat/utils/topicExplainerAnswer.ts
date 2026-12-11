import { stripAskUserReceipt } from "./message";

const TOOL_MARKER = /<(?:tp|trp|tool_call|tool_result)(?=[\s>]|$)/;
const PUBLICATION = /<html\b[^>]*\bdata-lazymind-(?:topic|technical)-explainer\b/i;

type ExplainerReply = {
  raw_delta?: string;
  delta?: string;
  display_delta?: string;
  ask_pending?: unknown;
};

/** Text before a tool boundary is provisional. Published HTML fences survive a later tool round. */
export function getTopicExplainerAnswer(reply: ExplainerReply): string {
  const fallback = reply.display_delta || reply.delta || "";
  const raw = reply.raw_delta;
  if (reply.display_delta || !raw || !TOOL_MARKER.test(raw)) return fallback;

  const tokens = /^ {0,3}(`{3,}|~{3,})([^\r\n]*)|(`+)(?!`)[^\r\n]*?\3(?!`)|<(tp|trp|tool_call|tool_result)(?=[\s>]|$)/gm;
  let fence: { marker: string; start: number; content: number; html: boolean } | undefined;
  let lastToolEnd = 0;
  const publications: Array<{ start: number; end: number }> = [];

  for (let match = tokens.exec(raw); match; match = tokens.exec(raw)) {
    const [, marker, info, , toolTag] = match;
    if (marker) {
      if (!fence) {
        fence = { marker, start: match.index, content: tokens.lastIndex, html: info.trim() === "html" };
      } else if (marker[0] === fence.marker[0] && marker.length >= fence.marker.length && !info.trim()) {
        if (fence.html && PUBLICATION.test(raw.slice(fence.content, match.index))) {
          publications.push({ start: fence.start, end: tokens.lastIndex });
        }
        fence = undefined;
      }
      continue;
    }
    if (fence || !toolTag || raw[match.index - 1] === "\\") continue;
    const close = `</${toolTag}>`;
    const closeIndex = raw.indexOf(close, tokens.lastIndex);
    if (closeIndex < 0 && (toolTag === "tp" || toolTag === "trp") && tokens.lastIndex < raw.length &&
        !/^\s+id\s*=/.test(raw.slice(tokens.lastIndex))) continue;
    lastToolEnd = closeIndex < 0 ? raw.length : closeIndex + close.length;
    tokens.lastIndex = lastToolEnd;
  }

  const answer = lastToolEnd
    ? [...publications.filter(({ end }) => end <= lastToolEnd).map(({ start, end }) => raw.slice(start, end)),
      raw.slice(lastToolEnd).trimStart()].filter(Boolean).join("\n\n")
    : raw;
  return stripAskUserReceipt(answer, Boolean(reply.ask_pending));
}
