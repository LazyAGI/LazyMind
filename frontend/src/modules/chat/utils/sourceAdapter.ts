import { externalWebURL, openExternalUrl } from '@/runtime/externalNavigation';
import type { PublicSource } from "@/modules/chat/types/ordinaryTask";

interface BaseChatSource {
  index?: string | number;
  citation_id?: string;
  display_name?: string;
  display_index?: string | number;
  title?: string;
  platform?: string;
  url?: string;
  content?: string;
  file_name?: string;
  document_id?: string;
  segement_id?: string;
  dataset_id?: string;
  group_name?: string;
  segment_number?: number;
  pdf_page?: number;
  metadata?: { page?: number; source_sha256?: string; [key: string]: unknown };
  source_roles?: Array<"cited" | "fetched" | "searched">;
}

export interface ExternalChatSource extends BaseChatSource {
  source_type: "external";
  title?: string;
  url?: string;
}

export interface KnowledgeBaseChatSource extends BaseChatSource {
  source_type?: "knowledge_base";
  file_name?: string;
  document_id?: string;
  dataset_id?: string;
}

export type ChatSource = ExternalChatSource | KnowledgeBaseChatSource;
export type ChatSourceCollection = ChatSource[] | Record<string, ChatSource> | null;

function externalHostname(source: ChatSource) {
  try {
    return new URL(source.url || "").hostname;
  } catch {
    return "";
  }
}

export function getSourceFaviconUrl(source: ChatSource) {
  const hostname = isExternalSource(source) ? externalHostname(source) : "";
  return hostname
    ? `https://www.google.com/s2/favicons?domain=${encodeURIComponent(hostname)}&sz=64`
    : "";
}

function externalSourceTarget(source: ChatSource): string | null {
  const target = source.url?.trim() || "";
  if (!/^https?:\/\//i.test(target)) return null;
  try {
    const url = new URL(target);
    if (["http:", "https:"].includes(url.protocol) && !url.username && !url.password) return target;
  } catch { /* Keep unsafe or incomplete sources visible without an executable link. */ }
  return null;
}

function normalizedExternalUrl(source: ChatSource) {
  try {
    const url = new URL(source.url || "");
    url.hash = "";
    if (url.pathname !== "/") {
      url.pathname = url.pathname.replace(/\/+$/, "");
    }
    return url.toString();
  } catch {
    return source.url || "";
  }
}

export function isExternalSource(source?: ChatSource): source is ExternalChatSource {
  return source?.source_type === "external" || Boolean(source?.url);
}

export function getSourceCitationId(source?: ChatSource) {
  return String(source?.citation_id ?? source?.index ?? "");
}

export function getSourceLabel(source: ChatSource) {
  if (isExternalSource(source)) {
    return source.title?.trim() || externalHostname(source) || source.url || "Source";
  }
  return source.display_name?.trim() || source.file_name?.trim() || source.title?.trim() || "Source";
}

export function getSourceSubtitle(source: ChatSource) {
  const domain = isExternalSource(source) ? externalHostname(source) : source.group_name?.trim() || "";
  return [...new Set([source.platform?.trim(), domain].filter(Boolean))].join(" · ");
}

export function getSourceEvidenceText(source: ChatSource) {
  return source.content || "";
}

export function getSourceDedupKey(source: ChatSource, fallbackIndex = 0) {
  if (isExternalSource(source)) {
    return `external:${normalizedExternalUrl(source) || getSourceCitationId(source) || fallbackIndex}`;
  }
  return `knowledge_base:${source.dataset_id || ""}:${source.document_id || source.file_name || getSourceCitationId(source) || fallbackIndex}`;
}

function sourceValues(collection: ChatSourceCollection) {
  return (Array.isArray(collection)
    ? collection
    : Object.entries(collection || {}).map(([index, source]) => (
      source?.index || source?.citation_id ? source : { ...source, index }
    ))).filter(Boolean);
}

export function getCitationSources(sources: ChatSourceCollection = []) {
  return sourceValues(sources);
}

const SOURCE_ROLE_ORDER = ["cited", "fetched", "searched"] as const;

function orderedSourceRoles(roles: Iterable<string>) {
  const present = new Set(roles);
  return SOURCE_ROLE_ORDER.filter((role) => present.has(role));
}

function sourceRank(source: ChatSource) {
  const roles = source.source_roles || [];
  if (roles.includes("cited")) return 0;
  if (roles.includes("fetched")) return 1;
  if (roles.includes("searched")) return 2;
  return 0;
}

export function getDisplaySources(
  sources: ChatSourceCollection = [],
) {
  const merged = new Map<string, ChatSource>();
  const add = (
    source: ChatSource,
    fallbackRole: "cited" | "fetched" | "searched",
    index: number,
  ) => {
    const key = getSourceDedupKey(source, index);
    const current = merged.get(key);
    const roles = new Set(current?.source_roles || []);
    (source.source_roles?.length ? source.source_roles : [fallbackRole])
      .forEach((role) => roles.add(role));
    merged.set(key, {
      ...source,
      ...current,
      source_roles: orderedSourceRoles(roles),
    });
  };
  const cited = sourceValues(sources);
  cited.forEach((source, index) => add(source, "cited", index));
  return [...merged.values()];
}

export function getReferenceSources(sources: ChatSourceCollection = []) {
  return [...getDisplaySources(sources)].sort((left, right) => (
    sourceRank(left) - sourceRank(right)
  ));
}

export function getSourceHref(source: ChatSource) {
  if (isExternalSource(source)) {
    return externalSourceTarget(source) || `#source-${encodeURIComponent(getSourceCitationId(source) || "unknown")}`;
  }
  const datasetId = source.dataset_id || "default";
  const documentId = source.document_id || source.file_name || getSourceCitationId(source) || "unknown";
  const query = new URLSearchParams({
    group_name: source.group_name || "",
    segement_id: source.segement_id || "",
    number: String(source.segment_number ?? ""),
    from: "chat",
  });
  if (source.group_name === "paper_ir" && !source.segement_id) {
    const { page, source_sha256: digest } = source.metadata ?? {};
    if (typeof page === "number" && Number.isSafeInteger(page) && page >= 0 && page < 999999 &&
        typeof digest === "string" && /^[a-f0-9]{64}$/.test(digest)) {
      query.set("parsedPage", String(page + 1));
      query.set("pdfHash", digest);
    }
  }
  if (source.segement_id && Number.isSafeInteger(source.pdf_page) && (source.pdf_page ?? 0) > 0) {
    query.set("pdf_page", String(source.pdf_page));
  }
  return `/lib/knowledge/knowledge/${encodeURIComponent(datasetId)}/${encodeURIComponent(documentId)}?${query}`;
}

export function getSourceOriginalHref(source: ChatSource) {
  return isExternalSource(source) ? externalSourceTarget(source) : getSourceHref(source);
}

export function openSource(source: ChatSource) {
  const href = getSourceOriginalHref(source);
  if (!href) return false;
  if (externalWebURL(href)) void openExternalUrl(href);
  else window.open(href, "_blank", "noopener,noreferrer");
  return true;
}

export function findSourceByCitationId(sources: ChatSource[], citationId: string) {
  return sources.find((source) => getSourceCitationId(source) === citationId);
}

const SOURCE_HREF_PATTERN = /^#(?:user-content-)?source-(.+)$/;

export function parseSourceCitationIds(href?: string | null): string[] {
  if (!href) {
    return [];
  }
  const match = SOURCE_HREF_PATTERN.exec(href);
  return match
    ? match[1].split(",").map((id) => {
      try {
        return decodeURIComponent(id.trim());
      } catch {
        return id.trim();
      }
    }).filter(Boolean)
    : [];
}

const SOURCE_LINK_PATTERN =
  String.raw`\[[^\]\n]*\]\(#(?:user-content-)?source-[^\s)]+(?:\s+"[^"\n]*")?\)`;
const COMPLETE_SOURCE_MARKER_PATTERN =
  /\[(\d+)\]\(#(?:user-content-)?source-(\d+\.\d+)(?:\s+"[^"\n]*")?\)/g;
const TRAILING_INCOMPLETE_SOURCE_MARKER_PATTERN =
  /\[(\d+)\]\(#(?:user-content-)?source-(\d+\.\d+)(?:\s+"[^"\n]*"?)?$/;
const DUPLICATE_SOURCE_MARKER_PATTERN =
  /(\[(\d+)\]\(#source-(\d+\.\d+)\))\s*[（(]\s*\[\2\]\(#source-\3\)\s*[)）]/g;
const REDUNDANT_SOURCE_URL_PATTERN = new RegExp(
  `(${SOURCE_LINK_PATTERN})\\s*[（(]\\s*(?:https?:\\/\\/|www\\.)[^\\s)）]+\\s*[)）]`,
  "g",
);

export function normalizeSourceMarkers(content: string) {
  return content
    .replace(COMPLETE_SOURCE_MARKER_PATTERN, "[$1](#source-$2)")
    .replace(DUPLICATE_SOURCE_MARKER_PATTERN, "$1")
    .replace(TRAILING_INCOMPLETE_SOURCE_MARKER_PATTERN, "[$1](#source-$2)");
}

export function stripRedundantSourceUrls(content: string) {
  return content.replace(REDUNDANT_SOURCE_URL_PATTERN, "$1");
}

export function publicSourcesToChatSources(sources: PublicSource[]): ChatSource[] {
  return sources.map(source => source.kind === "knowledge" && source.resource_id
    ? { source_type: "knowledge_base", citation_id: source.source_id, document_id: source.resource_id,
        dataset_id: source.dataset_id, title: source.title, platform: source.platform, content: source.snippet }
    : { source_type: "external", citation_id: source.source_id, title: source.title,
        url: source.url, platform: source.platform, content: source.snippet });
}
