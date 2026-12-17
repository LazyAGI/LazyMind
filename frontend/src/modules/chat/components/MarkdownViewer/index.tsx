import { remarkDocumentEmphasis } from "./remarkDocumentEmphasis";
import ExternalLink from '@/components/ExternalLink';
import { PaperCitationNavigation, parsePaperCitation } from "./paperCitation";
import Markdown, { defaultUrlTransform } from "react-markdown";
import remarkGfm from "remark-gfm";
import remarkMath from "remark-math";
import remarkTexDelimiters from "./remarkTexDelimiters";
import rehypeKatex from "rehype-katex";
import classnames from "classnames";
import "katex/dist/katex.min.css";
import { Dropdown, Image, Popover, Tooltip, message } from "antd";
import type { MenuProps } from "antd";
import { SourceImportActions } from "../SourceImports";
import rehypeSanitize from "rehype-sanitize";
import { useTranslation } from "react-i18next";
import "../../../../components/MarkdownViewer/markdown.scss";
import "./index.scss";
import {
  createContext,
  isValidElement,
  memo,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type MouseEvent,
  type ReactNode,
} from "react";
import { customSchema } from "./config";
import rehypeRaw from "rehype-raw";
import {
  basenameFromPath,
  resolveCoreAssetUrl,
  resolveMarkdownImageUrlAsync,
  type MarkdownImageResolver,
} from "@/modules/knowledge/utils/imageUrl";
import {
  useTaskCenterStore,
  type ConversationArtifact,
} from "@/modules/chat/store/taskCenter";
import {
  conversationHasFileIdLink,
  deliveriesForHistory,
  findArtifactByFileId,
  getArtifactFilename,
  getArtifactSignSource,
  getArtifactTextContent,
  getFileIdFromHref,
  isBrowserDownloadHref,
  isInlineDownloadableArtifact,
  normalizeArtifactFileLinks,
} from "@/modules/chat/utils/artifactLinks";
import {
  downloadArtifactFile,
  isAppleDesktopPlatform,
  revealArtifactFile,
  saveArtifactFileAs,
} from "@/modules/chat/utils/artifactFileActions";
import { hasDesktopFileBridge } from "@/runtime/desktopBridge";
import { useArtifactPreview } from '../ArtifactPreview/context';
import { filePreviewTarget, urlPreviewTarget, type ArtifactPreviewTarget } from '../ArtifactPreview/target';
import { toArtifactFiles } from '../ArtifactCollectorCard/artifactFiles';
import HtmlBlock from "./HtmlBlock";
import MermaidBlock from "./MermaidBlock";
import EditableBlock from "./EditableBlock";
import remarkLocalFiles, { localFilePath } from "./remarkLocalFiles";
import { actOnLocalChatFile, getExternalBrowserBridge, openChatExternal } from "@/runtime/desktopBridge";
import remarkSourceCitations from "./remarkSourceCitations";
import {
  getLanguageFromClassName,
  getRawLanguageFromClassName,
  highlightCode,
} from "./syntaxHighlight";
import {
  type ChatSource,
  findSourceByCitationId,
  getCitationSources,
  getSourceCitationId,
  getSourceEvidenceText,
  getSourceFaviconUrl,
  getSourceOriginalHref,
  getSourceLabel,
  getSourceSubtitle,
  isExternalSource,
  normalizeSourceMarkers,
  parseSourceCitationIds,
  stripRedundantSourceUrls,
} from "@/modules/chat/utils/sourceAdapter";
const EMPTY_CONVERSATION_ARTIFACTS: ConversationArtifact[] = [];
const BOLD_BARE_URL_PATTERN = /\*\*((?:https?:\/\/|www\.)[^\s*<>()]+)\*\*/g;
// Matches bare URLs that are NOT already inside Markdown link syntax [...](...)
// Captures trailing fullwidth/CJK punctuation so it can be excluded from the URL.
const BARE_URL_PATTERN = /(?<!\(|\[)(https?:\/\/[^\s<>[\]"'`（）。，、；：！？…—]+)/g;
// Fullwidth and CJK punctuation that should never be treated as part of a URL.
const TRAILING_FULLWIDTH_PUNCT = /[（）。，、；：！？…—\u3000-\u303F\uFF00-\uFFEF]+$/;
const SAFE_INLINE_IMAGE_DATA = /^data:image\/(?:png|jpe?g|gif|webp|bmp);base64,/i;
const FENCE_LINE = /^ {0,3}(`{3,}|~{3,})([^\r\n]*)/gm;

const markdownRehypeWorkflows = [
  rehypeRaw,
  rehypeKatex,
  [rehypeSanitize, customSchema],
];


export function markdownUrlTransform(value: string): string {
  return SAFE_INLINE_IMAGE_DATA.test(value) ? value : defaultUrlTransform(value);
}

const MarkdownRenderContext = createContext<{
  isStreaming: boolean;
  previewArtifacts?: boolean;
  markSources: ChatSource[];
  artifacts: ConversationArtifact[];
  conversationId?: string;
  historyId?: string;
  onCiteMessage?: (text: string) => void;
  resolveImageUrl?: MarkdownImageResolver;
}>({
  isStreaming: false,
  markSources: [],
  artifacts: EMPTY_CONVERSATION_ARTIFACTS,
});

const SOURCE_PREVIEW_TEXT_LIMIT = 280;

function getSourceBrandName(source: ChatSource) {
  if (!isExternalSource(source)) {
    // Internal retrieval groups such as "block" are not publication names.
    const id = getSourceCitationId(source);
    const page = source.pdf_page;
    const physical = typeof page === 'number' && Number.isSafeInteger(page) && page > 0;
    const label = getSourceLabel(source);
    return [id, physical && `p. ${page}`, label !== "title_example" && label].filter(Boolean).join(" · ") || "Source";
  }
  const subtitle = getSourceSubtitle(source).replace(/^www\./i, "");
  return subtitle || getSourceLabel(source);
}

function getSourcePreviewText(source: ChatSource) {
  const text = getSourceEvidenceText(source).replace(/\s+/g, " ").trim();
  return text.length > SOURCE_PREVIEW_TEXT_LIMIT
    ? `${text.slice(0, SOURCE_PREVIEW_TEXT_LIMIT).trimEnd()}…`
    : text;
}

function SourceBrandIcon({ source }: { source: ChatSource }) {
  const [hasFaviconError, setHasFaviconError] = useState(false);
  const faviconUrl = getSourceFaviconUrl(source);
  const label = getSourceBrandName(source);

  return (
    <span className="md-source-chip-icon" aria-hidden="true">
      {faviconUrl && !hasFaviconError ? (
        <img
          src={faviconUrl}
          alt=""
          loading="lazy"
          referrerPolicy="no-referrer"
          onError={() => setHasFaviconError(true)}
        />
      ) : (
        <span>{label.slice(0, 1).toLocaleUpperCase() || "S"}</span>
      )}
    </span>
  );
}

function SourcePreview({ sources }: { sources: ChatSource[] }) {
  const [activeIndex, setActiveIndex] = useState(0);
  const source = sources[activeIndex];
  if (!source) {
    return null;
  }
  const sourceHref = getSourceOriginalHref(source);
  const sourceUrl = isExternalSource(source) ? sourceHref : null;
  const previewText = getSourcePreviewText(source);
  const hasMultipleSources = sources.length > 1;
  const preview = <>
    <strong className="md-source-preview-title">{getSourceLabel(source)}</strong>
    {previewText && <p className="md-source-preview-summary">{previewText}</p>}
    {sourceUrl && <span className="md-source-preview-url">{sourceUrl}</span>}
  </>;

  return (
    <div className="md-source-preview">
      <div className="md-source-preview-brand">
        <span className="md-source-preview-brand-main">
          <SourceBrandIcon source={source} />
          <span>{getSourceBrandName(source)}</span>
        </span>
        {hasMultipleSources && (
          <span className="md-source-preview-navigation">
            <button
              type="button"
              aria-label="Previous source"
              disabled={activeIndex === 0}
              onClick={() => setActiveIndex((index) => Math.max(0, index - 1))}
            >
              ‹
            </button>
            <span>{activeIndex + 1}/{sources.length}</span>
            <button
              type="button"
              aria-label="Next source"
              disabled={activeIndex === sources.length - 1}
              onClick={() => setActiveIndex((index) => Math.min(sources.length - 1, index + 1))}
            >
              ›
            </button>
          </span>
        )}
      </div>
      {sourceHref ? <ExternalLink
        className="md-source-preview-link"
        href={sourceHref}
        target="_blank"
        rel="noopener noreferrer"
      >
        {preview}
      </ExternalLink> : <div className="md-source-preview-link">{preview}</div>}
      <SourceImportActions source={source} inline />
    </div>
  );
}

function normalizeBoldBareUrls(content: string) {
  return content.replace(BOLD_BARE_URL_PATTERN, (match, url) => {
    if (url.includes("](")) {
      return match;
    }
    const href = url.startsWith("www.") ? `https://${url}` : url;
    return `**[${url}](${href})**`;
  });
}

/**
 * Wraps bare URLs in Markdown link syntax and strips trailing fullwidth/CJK
 * punctuation (e.g. Chinese parentheses, periods) that should not be part of
 * the URL but would otherwise be picked up by remark-gfm's autolink detection.
 */
function normalizeBareUrls(content: string) {
  return content.replace(BARE_URL_PATTERN, (url) => {
    const cleanUrl = url.replace(TRAILING_FULLWIDTH_PUNCT, "");
    if (!cleanUrl) return url;
    const suffix = url.slice(cleanUrl.length);
    return `[${cleanUrl}](${cleanUrl})${suffix}`;
  });
}

function normalizeMarkdownForDisplay(content: string) {
  const normalizeFragment = (fragment: string) =>
    normalizeBoldBareUrls(
      normalizeBareUrls(
        normalizeArtifactFileLinks(
          stripRedundantSourceUrls(normalizeSourceMarkers(fragment)),
        ),
      ),
    );
  let result = "";
  let cursor = 0;
  let openFence = "";
  // Preserve code verbatim, including partial fences while a reply streams.
  // Rewriting a URL in a script also invalidates its content-security hash.
  for (const match of content.matchAll(FENCE_LINE)) {
    const [line, marker, info] = match;
    const index = match.index!;
    if (!openFence) {
      if (marker[0] === "`" && info.includes("`")) continue;
      result += normalizeFragment(content.slice(cursor, index));
      cursor = index;
      openFence = marker;
    } else if (marker.startsWith(openFence) && !info.trim()) {
      result += content.slice(cursor, index + line.length);
      cursor = index + line.length;
      openFence = "";
    }
  }
  const tail = content.slice(cursor);
  return result + (openFence ? tail : normalizeFragment(tail));
}

const ImageComponent = (props: any) => {
  const { t } = useTranslation();
  const { resolveImageUrl, previewArtifacts, conversationId } = useContext(MarkdownRenderContext);
  const sharedPreview = useArtifactPreview();
  const [resolvedSrc, setResolvedSrc] = useState(() =>
    resolveCoreAssetUrl(props.src || ""),
  );
  // Cross-origin images can render without CORS, but the shared file preview
  // fetches their bytes. Keep the direct image preview for those URLs.
  let sameOrigin = false;
  try { sameOrigin = new URL(resolvedSrc, window.location.origin).origin === window.location.origin; } catch { /* Invalid image URL. */ }
  const useShared = previewArtifacts && sharedPreview && sameOrigin;
  const openImage = () => {
    if (!useShared) { setPreviewVisible(true); return; }
    const name = basenameFromPath(props.src || '') || 'image.png';
    sharedPreview.open(urlPreviewTarget(resolvedSrc, /\.[a-z0-9]+$/i.test(name) ? name : 'image.png', conversationId));
  };
  const [imageLoadError, setImageLoadError] = useState(false);
  const [previewVisible, setPreviewVisible] = useState(false);

  useEffect(() => {
    let cancelled = false;
    const rawSrc = props.src || "";
    setImageLoadError(false);
    setResolvedSrc(resolveCoreAssetUrl(rawSrc));

    (resolveImageUrl ?? resolveMarkdownImageUrlAsync)(rawSrc)
      .then((url) => {
        if (!cancelled && url) {
          setImageLoadError(false);
          setResolvedSrc(url);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setResolvedSrc(resolveCoreAssetUrl(rawSrc));
        }
      });

    return () => {
      cancelled = true;
    };
  }, [props.src, resolveImageUrl]);

  if (imageLoadError || !resolvedSrc) {
    return useShared ? <button type="button" className="md-file-link md-file-link--preview" onClick={openImage}>
      {props.alt || t("chat.previewImage")}
    </button> : null;
  }

  const { node: _node, src: _src, ...imageProps } = props;

  return (
    <figure className="md-image-figure" data-image-source={props.src}>
      <Image
        {...imageProps}
        src={resolvedSrc}
        preview={useShared ? false : {
          visible: previewVisible,
          onVisibleChange: setPreviewVisible,
        }}
        onClick={useShared ? openImage : undefined}
        role="button"
        tabIndex={0}
        aria-label={props.alt || t("chat.previewImage")}
        onKeyDown={(event) => {
          if (event.key === "Enter" || event.key === " ") {
            event.preventDefault();
            openImage();
          }
        }}
        onError={() => setImageLoadError(true)}
        onLoad={() => setImageLoadError(false)}
      />
    </figure>
  );
};

const CodeComponent = (props: any) => {
  const { children, className, inline, ...rest } = props;
  const code = String(children ?? "").replace(/\n$/, "");
  const language = getLanguageFromClassName(className);
  const highlighted = useMemo(
    () => (!inline ? highlightCode(code, language) : ""),
    [code, inline, language],
  );

  if (inline || !highlighted) {
    return (
      <code {...rest} className={className}>
        {children}
      </code>
    );
  }

  return (
    <code
      {...rest}
      className={classnames(className, `language-${language}`)}
      data-language={language}
      dangerouslySetInnerHTML={{ __html: highlighted }}
    />
  );
};

function LegacyPaperList({ code, isStreaming }: { code: string; isStreaming: boolean }) {
  let data: unknown;
  try { data = JSON.parse(code); } catch {
    return isStreaming ? null : <pre>{code}</pre>;
  }
  if (!Array.isArray(data) || data.length === 0 || data.length > 500 ||
      data.some(row => typeof row?.title !== "string" || !row.title.trim())) {
    return <pre>{code}</pre>;
  }
  const rows = data as { title: string; authors?: string[]; year?: number; doi?: string; arxiv_id?: string }[];
  return <ol>{rows.map((row, index) => {
    const details = [
      Array.isArray(row.authors) ? row.authors.filter(name => typeof name === "string").join(", ") : "",
      typeof row.year === "number" && row.year ? String(row.year) : "",
      typeof row.doi === "string" ? row.doi : "",
      typeof row.arxiv_id === "string" ? row.arxiv_id : "",
    ].filter(Boolean).join(" · ");
    return <li key={index}>{row.title}{details && <small> · {details}</small>}</li>;
  })}</ol>;
}

const PreComponent = (props: any) => {
  const {
    isStreaming,
    markSources,
    conversationId,
    historyId,
    onCiteMessage,
  } = useContext(MarkdownRenderContext);
  const child = Array.isArray(props.children) ? props.children[0] : props.children;

  if (isValidElement(child)) {
    const childProps = child.props as {
      children?: unknown;
      className?: string;
    };
    const rawLanguage = getRawLanguageFromClassName(childProps.className);
    const language = getLanguageFromClassName(childProps.className);
    const code = String(childProps.children ?? "").replace(/\n$/, "");

    if (rawLanguage === "paper-list") {
      // Previously saved answers may contain this block.
      return <LegacyPaperList code={code} isStreaming={isStreaming} />;
    }

    if (rawLanguage === "editable" && !isStreaming && conversationId && historyId) {
      return (
        <EditableBlock
          key={`${conversationId}:${historyId}`}
          value={code}
          conversationId={conversationId}
          historyId={historyId}
          sources={markSources}
          onCiteSelection={onCiteMessage}
        />
      );
    }

    if (rawLanguage === "html" || rawLanguage === "htm") {
      return <HtmlBlock code={code} isStreaming={isStreaming} />;
    }

    if (language === "mermaid") {
      return <MermaidBlock code={code} isStreaming={isStreaming} />;
    }
  }

  return <pre {...props} />;
};

function inlineArtifactBlobType(artifact: ConversationArtifact): string {
  return artifact.content_type === "json"
    ? "application/json"
    : "text/plain;charset=utf-8";
}

function ArtifactFileLink({
  children,
  href,
  filename,
  source,
  pending,
  target,
}: {
  children: ReactNode;
  href: string;
  filename: string;
  source?: string;
  pending?: boolean;
  target?: ArtifactPreviewTarget;
}) {
  const { t } = useTranslation();
  const preview = useArtifactPreview();
  const { previewArtifacts } = useContext(MarkdownRenderContext);
  const useShared = Boolean(previewArtifacts && preview && target);
  const desktop = hasDesktopFileBridge();
  const ready = Boolean(href) && !pending;

  const runAction = useCallback(
    async (action: () => Promise<unknown>, failedKey: string) => {
      try {
        await action();
      } catch (error) {
        console.error(error);
        message.error(t(failedKey));
      }
    },
    [t],
  );

  const items = useMemo<MenuProps["items"]>(() => {
    const fileActions: MenuProps["items"] = [
      {
        key: "saveAs",
        disabled: !ready,
        label: t("chat.fileSaveAs"),
        onClick: () => {
          void runAction(
            () => saveArtifactFileAs(href, filename),
            "chat.fileSaveFailed",
          );
        },
      },
      {
        key: "download",
        disabled: !ready,
        label: t("chat.fileDownload"),
        onClick: () => {
          void runAction(
            () => downloadArtifactFile(href, filename),
            "chat.fileDownloadFailed",
          );
        },
      },
    ];
    if (!desktop) {
      return fileActions;
    }
    return [
      {
        key: "reveal",
        disabled: !ready,
        label: isAppleDesktopPlatform()
          ? t("chat.fileShowInFinder")
          : t("chat.fileShowInFolder"),
        onClick: () => {
          void runAction(
            () => revealArtifactFile(href, filename),
            "chat.fileRevealFailed",
          );
        },
      },
      { type: "divider" },
      ...(fileActions ?? []),
    ];
  }, [desktop, filename, href, ready, runAction, t]);

  const content = useShared ? (
    <button type="button" className="md-file-link md-file-link--preview" onClick={() => preview!.open(target!)}>{children}</button>
  ) : pending || !href ? (
    <span className="md-file-link md-file-link--pending">{children}</span>
  ) : (
    <a
      className="md-file-link"
      href={href}
      download={filename || undefined}
      rel="noreferrer"
      onClick={(event: MouseEvent<HTMLAnchorElement>) => {
        event.preventDefault();
        void runAction(
          () => downloadArtifactFile(href, filename),
          "chat.fileDownloadFailed",
        );
      }}
    >
      {children}
    </a>
  );

  return (
    <Tooltip title={source || href || undefined} mouseEnterDelay={1.5}>
    <span className="md-file-actions">
    <Dropdown
      trigger={["contextMenu"]}
      menu={{ items }}
      overlayClassName="md-file-link-dropdown"
    >
      {content}
    </Dropdown>
    {useShared && <button type="button" className="md-file-download" disabled={!ready}
      aria-label={t('chat.preview.download', { name: filename })}
      onClick={() => void runAction(() => downloadArtifactFile(href, filename), 'chat.fileDownloadFailed')}>
      {t('chat.fileDownload')}
    </button>}
    </span>
    </Tooltip>
  );
}

function LocalFileLink({ path, children }: { path: string; children: ReactNode }) {
  const { t } = useTranslation();
  const run = async (action: "open" | "reveal") => {
    try { await actOnLocalChatFile(path, action); }
    catch { message.error(t(action === "reveal" ? "chat.fileRevealFailed" : "chat.fileOpenFailed")); }
  };
  return <Dropdown trigger={["contextMenu"]} menu={{ items: [{
    key: "reveal", label: t(isAppleDesktopPlatform() ? "chat.fileShowInFinder" : "chat.fileShowInFolder"),
    onClick: () => void run("reveal"),
  }] }}>
    <a href="#" title={path} onClick={event => { event.preventDefault(); void run("open"); }}>{children}</a>
  </Dropdown>;
}

const LinkComponent = (props: any) => {
  const navigatePaper = useContext(PaperCitationNavigation);
  const { t } = useTranslation();
  const { isStreaming, markSources, artifacts, conversationId } = useContext(
    MarkdownRenderContext,
  );
  const href = typeof props.href === "string" ? props.href : "";
  const managedFile = href.includes("/static-files/");
  const artifactFileId = getFileIdFromHref(href);
  const linkedArtifact = artifactFileId
    ? findArtifactByFileId(artifacts, artifactFileId)
    : undefined;
  const artifactFilename = linkedArtifact
    ? getArtifactFilename(linkedArtifact)
    : "";
  const artifactSignSource = linkedArtifact
    ? getArtifactSignSource(linkedArtifact)
    : "";
  const inlineArtifact = Boolean(
    linkedArtifact && isInlineDownloadableArtifact(linkedArtifact),
  );
  const inlineText =
    inlineArtifact && linkedArtifact
      ? getArtifactTextContent(linkedArtifact)
      : "";
  const inlineBlobType =
    inlineArtifact && linkedArtifact
      ? inlineArtifactBlobType(linkedArtifact)
      : "";
  const [resolvedHref, setResolvedHref] = useState(() =>
    managedFile || artifactFileId ? "" : href,
  );
  useEffect(() => {
    let cancelled = false;
    if (artifactFileId) {
      if (inlineArtifact) {
        const blob = new Blob([inlineText], { type: inlineBlobType });
        const objectUrl = URL.createObjectURL(blob);
        setResolvedHref(objectUrl);
        return () => {
          cancelled = true;
          URL.revokeObjectURL(objectUrl);
        };
      }
      if (!artifactSignSource) {
        setResolvedHref("");
        return () => {
          cancelled = true;
        };
      }
      setResolvedHref("");
      const applySignedUrl = (url: string) => {
        if (cancelled) return;
        setResolvedHref(isBrowserDownloadHref(url) ? url : "");
      };
      resolveMarkdownImageUrlAsync(artifactSignSource)
        .then(applySignedUrl)
        .catch(() => {
          applySignedUrl(resolveCoreAssetUrl(artifactSignSource));
        });
      return () => {
        cancelled = true;
      };
    }
    if (!managedFile) {
      setResolvedHref(href);
      return () => {
        cancelled = true;
      };
    }
    setResolvedHref("");
    resolveMarkdownImageUrlAsync(href).then((url) => {
      if (!cancelled) setResolvedHref(url);
    }).catch(() => {
      if (!cancelled) setResolvedHref("");
    });
    return () => {
      cancelled = true;
    };
  }, [
    href,
    managedFile,
    artifactFileId,
    artifactSignSource,
    inlineArtifact,
    inlineText,
    inlineBlobType,
  ]);
  const paperCitation = parsePaperCitation(href);
  if (paperCitation) {
    return navigatePaper ? (
      <button type="button" className="paper-answer-citation" onClick={() => navigatePaper(paperCitation)}>
        {props.children}
      </button>
    ) : <span>{props.children}</span>;
  }
  const localPath = localFilePath(href);
  if (localPath) return <LocalFileLink path={localPath}>{props.children}</LocalFileLink>;

  const sourceCitationIds = parseSourceCitationIds(href);

  if (sourceCitationIds.length) {
    const sources = sourceCitationIds.map((citationId) =>
      findSourceByCitationId(markSources, citationId),
    );
    const source = sources[0];
    const resolvedSources = sources.filter((item): item is ChatSource => Boolean(item));
    const overflowCount = sourceCitationIds.length - 1;
    const sourceHref = source ? getSourceOriginalHref(source) : null;
    const chipLabel = source
      ? getSourceBrandName(source)
      : "Source";
    const chipContent = (
      <>
        {source && <SourceBrandIcon source={source} />}
        <span className="md-source-chip-label">{chipLabel}</span>
        {overflowCount > 0 && (
          <span className="md-source-chip-overflow">+{overflowCount}</span>
        )}
      </>
    );
    const chip = sourceHref ? (
      <ExternalLink
        className={classnames("md-source-chip", {
          "md-source-chip--pending": isStreaming,
          "md-source-chip--clickable": true,
        })}
        href={sourceHref}
        target="_blank"
        rel="noopener noreferrer"
        aria-label={chipLabel}
        title={chipLabel}
      >
        {chipContent}
      </ExternalLink>
    ) : (
      <span className={classnames("md-source-chip", { "md-source-chip--pending": !source || isStreaming })}
        tabIndex={source && !isStreaming ? 0 : undefined}>
        {chipContent}
      </span>
    );

    if (isStreaming || !source) {
      return chip;
    }

    return (
      <Popover
        trigger={["hover", "focus"]}
        mouseEnterDelay={0.2}
        placement="top"
        classNames={{ root: "md-source-popover md-source-popover--interactive" }}
        content={<SourcePreview sources={resolvedSources} />}
      >
        {chip}
      </Popover>
    );
  }

  if (artifactFileId) {
    return (
      <ArtifactFileLink
        href={resolvedHref}
        filename={artifactFilename}
        source={typeof linkedArtifact?.value?.path === 'string'
          ? linkedArtifact.value.path.trim() || artifactSignSource
          : artifactSignSource}
        target={linkedArtifact && toArtifactFiles([linkedArtifact])[0]
          ? filePreviewTarget(toArtifactFiles([linkedArtifact])[0])
          : urlPreviewTarget(resolvedHref, artifactFilename || String(props.children || 'file'), conversationId)}
        pending={!resolvedHref}
      >
        {props.children}
      </ArtifactFileLink>
    );
  }

  if (managedFile) {
    return (
      <ArtifactFileLink
        href={resolvedHref}
        filename={basenameFromPath(href)}
        source={href}
        target={urlPreviewTarget(resolvedHref || href, basenameFromPath(href), conversationId)}
        pending={!resolvedHref}
      >
        {props.children}
      </ArtifactFileLink>
    );
  }

  return (
    <ExternalLink
      href={resolvedHref || undefined}
      onClick={event => {
        if (/^https?:/i.test(resolvedHref) && getExternalBrowserBridge()) return;
        if (!/^(https?:|mailto:)/i.test(resolvedHref)) return;
        const opened = openChatExternal(resolvedHref);
        if (opened) {
          event.preventDefault();
          void opened.catch(() => message.error(t("chat.linkOpenFailed")));
        }
      }}
      target="_blank"
      rel="noreferrer"
    >
      {props.children}
    </ExternalLink>
  );
};

const ScriptComponent = () => null;

const LiComponent = (props: any) => {
  const children = Array.isArray(props.children)
    ? props.children.filter((item: any) => item !== "\n")
    : props.children;

  return <li>{children}</li>;
};

/**
 * antd Image renders a <div>, but react-markdown wraps standalone images in <p>.
 * Use a <div> for paragraphs that contain images to avoid invalid <p><div> nesting.
 */
const ParagraphComponent = (props: any) => {
  const { node: _node, children, ...rest } = props;
  const childList = Array.isArray(children) ? children : children != null ? [children] : [];
  const hasBlockImage = childList.some(
    (child) => isValidElement(child) && child.type === ImageComponent,
  );

  if (hasBlockImage) {
    return (
      <div className="md-paragraph md-paragraph--with-image" {...rest}>
        {children}
      </div>
    );
  }

  return <p {...rest}>{children}</p>;
};

const defaultMarkdownComponents = {
  a: LinkComponent,
  script: ScriptComponent,
  li: LiComponent,
  p: ParagraphComponent,
  img: ImageComponent,
  pre: PreComponent,
  code: CodeComponent,
};

const MarkdownViewer = memo((props: any) => {
  const {
    children,
    className = "",
    components: customComponents,
    sources = [],
    IS_STREAMING,
    conversationId: conversationIdProp,
    historyId,
    onCiteMessage,
    resolveImageUrl,
    previewArtifacts = false,
    ...markdownProps
  } = props;
  const normalizedChildren =
    typeof children === "string"
      ? normalizeMarkdownForDisplay(children)
      : children;

  const activeConversationId = useTaskCenterStore(
    (state) => state.activeConversationId,
  );
  const conversationId = conversationIdProp ?? activeConversationId;
  const deliveries = useTaskCenterStore((state) =>
    conversationId
      ? (state.deliveriesByConversation?.[conversationId] ?? state.artifactsByConversation[conversationId] ??
        EMPTY_CONVERSATION_ARTIFACTS)
      : EMPTY_CONVERSATION_ARTIFACTS,
  );
  const historyOrder = useTaskCenterStore(state => conversationId
    ? state.artifactHistoryOrderByConversation?.[conversationId] : undefined);
  const artifacts = useMemo(() => deliveriesForHistory(deliveries, historyId, historyOrder), [deliveries, historyId, historyOrder]);
  const loadConversationArtifacts = useTaskCenterStore(
    (state) => state.loadConversationArtifacts,
  );
  const hasFileIdLink =
    typeof children === "string" && conversationHasFileIdLink(children);

  useEffect(() => {
    if (!conversationId || !hasFileIdLink) return;
    const existing =
      useTaskCenterStore.getState().deliveriesByConversation?.[conversationId];
    if (existing && existing.length > 0) return;
    void loadConversationArtifacts(conversationId);
  }, [conversationId, hasFileIdLink, loadConversationArtifacts]);

  const markSources = useMemo(() => getCitationSources(sources), [sources]);

  const markdownRemarkWorkflows = useMemo(() => [
    [remarkGfm, { singleTilde: false }],
    ...(markSources.some(source => !isExternalSource(source)) ? [remarkDocumentEmphasis] : []),
    [remarkSourceCitations, new Set(markSources.map(getSourceCitationId)),
      new Set(markSources.filter(source => !isExternalSource(source) && source.document_id).map(getSourceCitationId))],
    remarkMath,
    remarkTexDelimiters,
    remarkLocalFiles,
  ], [markSources]);

  const renderContextValue = useMemo(
    () => ({
      isStreaming: Boolean(IS_STREAMING),
      previewArtifacts,
      markSources,
      artifacts,
      conversationId,
      historyId,
      onCiteMessage,
      resolveImageUrl,
    }),
    [
      IS_STREAMING,
      previewArtifacts,
      markSources,
      artifacts,
      conversationId,
      historyId,
      onCiteMessage,
      resolveImageUrl,
    ],
  );

  const markdownComponents = useMemo(
    () => ({
      ...defaultMarkdownComponents,
      ...customComponents,
    }),
    [customComponents],
  );

  return (
    <div
      className={classnames("rag-markdown", {
        [className]: !!className,
      })}
    >
      <MarkdownRenderContext.Provider value={renderContextValue}>
        <Markdown
          {...markdownProps}
          urlTransform={markdownProps.urlTransform ?? markdownUrlTransform}
          remarkPlugins={markdownRemarkWorkflows}
          rehypePlugins={markdownRehypeWorkflows}
          components={markdownComponents}
        >
          {normalizedChildren || ""}
        </Markdown>
      </MarkdownRenderContext.Provider>
    </div>
  );
});

export default MarkdownViewer;
