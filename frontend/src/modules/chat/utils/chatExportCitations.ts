import MarkdownIt from "markdown-it";
import { getCitationSources, getSourceHref, getSourceLabel, findSourceByCitationId, parseSourceCitationIds, type ChatSourceCollection } from "./sourceAdapter";

interface CitationMatch { start: number; end: number; ids: string[]; label: string }
interface InlineState {
  src: string;
  pos: number;
  linkLevel: number;
  env: { source: string; matches: CitationMatch[] };
  push(type: string, tag: string, nesting: number): { content: string };
}
type InlineRule = (state: InlineState, silent: boolean) => boolean;
type BlockToken = { type: string; map: [number, number] | null; content: string };
type CitationParser = MarkdownIt & {
  inline: { ruler: Record<"before" | "after", (key: string, name: string, rule: InlineRule) => void> };
  block: { parse(text: string, parser: MarkdownIt, env: Record<string, unknown>, tokens: BlockToken[]): void };
};

// Preserve the original Markdown. Only edit the exact spans identified by the
// inline parser, leaving code, escaped examples, images and normal links intact.
export function exportCitationMarkdown(content: string, sources: ChatSourceCollection, origin: string): string {
  const available = getCitationSources(sources);
  const references = new Map<string, string>();
  const edits: Array<{ start: number; end: number; text: string }> = [];
  const escape = (text: string) => text.replace(/[\\`*_[\]<>#]/g, "\\$&");
  const parser = new MarkdownIt() as CitationParser;
  function record(state: InlineState, text: string, label: string, ids: string[]) {
    const start = state.pos;
    state.pos += text.length;
    state.env.matches.push({ start, end: state.pos, label, ids });
    state.push("text", "", 0).content = text;
    return true;
  }
  const canCite = (state: InlineState, silent: boolean) =>
    !silent && !state.linkLevel && state.src === state.env.source && state.src[state.pos] === "[";
  parser.inline.ruler.before("link", "export_citation", (state, silent) => {
    if (!canCite(state, silent)) return false;
    const match = /^\[([^\]\n]*)\]\((#(?:user-content-)?source-[^\s)]+)(?:\s+"[^"\n]*")?\)/.exec(state.src.slice(state.pos));
    return !!match && record(state, match[0], match[1], parseSourceCitationIds(match[2]));
  });
  // Resolve ordinary Markdown and reference links first. An unlinked numeric
  // marker is evidence only if this answer actually supplied the matching ID.
  parser.inline.ruler.after("link", "export_raw_citation", (state, silent) => {
    if (!canCite(state, silent) || state.src[state.pos - 1] === "[") return false;
    const match = /^(?:\[\[(\d+\.\d+)\]\]|\[(\d+\.\d+)\])/.exec(state.src.slice(state.pos));
    if (!match) return false;
    const id = match[1] || match[2];
    return !!findSourceByCitationId(available, id) && record(state, match[0], id, [id]);
  });

  function renderCitation(match: CitationMatch) {
    return match.ids.map(id => {
      const source = findSourceByCitationId(available, id);
      const marker = escape(match.label || id);
      if (!source) return `${marker}（来源信息缺失）`;
      const href = getSourceHref(source);
      let url = "";
      try {
        const target = new URL(href, origin);
        if (!href.startsWith("#") && ["http:", "https:"].includes(target.protocol)) url = target.href;
      } catch { /* Keep source evidence even when its URL is unavailable. */ }
      const label = escape(getSourceLabel(source));
      references.set(id, `- ${escape(id)}：${label}${url ? ` — <${url}>` : ""}${source.content ? `\n\n  ${escape(source.content).replace(/\r?\n/g, "\n  ")}` : ""}`);
      return url ? `[${marker}](${url.replace(/[()]/g, c => c === "(" ? "%28" : "%29")})` : `${marker}（${label}）`;
    }).join(" ");
  }

  const lines = content.split("\n");
  const offsets: number[] = [];
  let offset = 0;
  for (const line of lines) { offsets.push(offset); offset += line.length + 1; }
  const tokens: BlockToken[] = [];
  const env = {};
  parser.block.parse(content, parser, env, tokens);
  let blockStart = 0;
  let blockEnd = content.length;
  let cursor = 0;
  let table = false;
  for (const token of tokens) {
    if (token.type === "table_open") table = true;
    if (token.type === "table_close") table = false;
    if (token.map) {
      blockStart = offsets[token.map[0]];
      blockEnd = offsets[token.map[1]] ?? content.length;
    }
    if (token.type !== "inline") continue;
    // markdown-it removes the backslash from escaped pipes in table cells.
    // Restore it before mapping offsets, and never search beyond this block.
    const source = table ? token.content.replaceAll("|", "\\|") : token.content;
    const matches: CitationMatch[] = [];
    parser.parseInline(source, { ...env, source, matches });
    const positions: number[] = [];
    let search = Math.max(blockStart, cursor);
    for (const line of source.split("\n")) {
      const found = content.indexOf(line, search);
      if (found < 0 || found + line.length > blockEnd) break;
      for (let i = 0; i <= line.length; i++) positions.push(found + i);
      search = found + line.length + 1;
    }
    for (const match of matches) {
      if (positions[match.start] !== undefined && positions[match.end - 1] !== undefined) {
        edits.push({ start: positions[match.start], end: positions[match.end - 1] + 1, text: renderCitation(match) });
      }
    }
    cursor = search - 1;
  }
  let result = content;
  for (const edit of edits.reverse()) result = result.slice(0, edit.start) + edit.text + result.slice(edit.end);
  return references.size ? `${result}\n\n## 参考资料\n\n${[...references.values()].join("\n\n")}\n` : result;
}
