import { useWriterCheckpoint } from './useWriterCheckpoint';
import { writerOutlineDescription } from './writerOutlineDescription';
import { WriterImageGroupContext, writerImageGroupPlugin } from './writerImageGroupPlugin';
import { documentImageGroups, imageGroupMarkdown, stripImageGroupMarkdown } from './writerImageGroups';
import {
  BlockTypeSelect,
  BoldItalicUnderlineToggles,
  ListsToggle,
  MDXEditor,
  codeBlockPlugin,
  codeMirrorPlugin,
  frontmatterPlugin,
  headingsPlugin,
  imagePlugin,
  jsxPlugin,
  linkDialogPlugin,
  linkPlugin,
  listsPlugin,
  markdownShortcutPlugin,
  quotePlugin,
  tablePlugin,
  thematicBreakPlugin,
  toolbarPlugin,
  GenericJsxEditor,
  type MDXEditorMethods,
  type JsxEditorProps,
} from '@mdxeditor/editor';
import {
  DisconnectOutlined,
  DownOutlined,
  FontSizeOutlined,
  HighlightOutlined,
  LinkOutlined,
  CommentOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MoreOutlined,
  PictureOutlined,
} from '@ant-design/icons';
import { Dropdown, message } from 'antd';
import MarkdownIt from 'markdown-it';
import { createPortal } from 'react-dom';
import '@mdxeditor/editor/style.css';
import {
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
  type MouseEvent as ReactMouseEvent,
} from 'react';
import { useTranslation } from 'react-i18next';
import { ArtifactRewriteInlineDiff } from './ArtifactRewriteDialog';
import { ArtifactRewriteBatchPreview } from './ArtifactRewriteBatchPreview';
import { mapMarkdownRewriteRanges, mergeMarkdownRewrite } from './mergeRewritePreview';
import { markdownParagraphAtRange } from './writerMarkdownSource';
import { ArtifactRewriteSelectionHighlight } from './ArtifactRewriteSelectionHighlight';
import {
  floatingToolbarAnchor,
  selectedMarkdownParagraph,
  type FloatingToolbarAnchor,
  type MarkdownSelection,
} from './artifactRewriteSelection';
import { WorkflowPanelTabActiveContext, SlotEditingContext } from './slotEditingContext';
import { DocumentActionScope } from './DocumentActions';
import type {
  RewriteSelectionPreview,
  WriterHeadingNumberingMode,
  WriterNumberingState,
  WriterNumberingUpdate,
} from '@/modules/chat/utils/request';
import { parseSourceCitationIds } from '@/modules/chat/utils/sourceAdapter';
import {
  resolveMarkdownImageUrlAsync,
  type MarkdownImageResolver,
} from '@/modules/knowledge/utils/imageUrl';
import { WriterHeadingNumberingMenu } from './WriterHeadingNumberingMenu';
import { writerEmptyHeadingPlugin } from './writerEmptyHeadingPlugin';
import { writerColorPlugin } from './writerColorPlugin';
import { writerImageDownloadPlugin } from './writerImageDownloadPlugin';
import { writerListNumberingPlugin } from './writerListNumberingPlugin';
import {
  applyWriterMarkdownInternalReference,
  collectWriterMarkdownDomAnchors,
  collectWriterMarkdownOutline,
  collectWriterMarkdownReferenceTargets,
  protectWriterMarkdownAnchors,
  removeWriterMarkdownInternalReference,
  writerMarkdownForEditing,
  writerMarkdownPersistenceIdentity,
  writerMarkdownForSave,
  type WriterMarkdownOutlineItem,
} from './writerMarkdownAnchors';
import './MarkdownArtifactEditor.scss';
import { markdownSelectionRange, preserveMarkdownSource } from './writerMarkdownSource';
import type { DocumentRenderContext } from '@/api/generated/core-client';
import { writerLocalCodeEditor, writerLocalSourcePlugin } from './writerLocalSourcePlugin';
import { WriterCodeDisplayContext, useWriterLocalDisplayHints } from './writerLocalDisplayHints';
import { WriterDocumentOptions } from './WriterDocumentOptions';
import { useWriterPageWidth } from './useWriterPageWidth';
import { useMarkdownSectionDisclosure } from './useMarkdownSectionDisclosure';

/** Idle debounce after the latest edit before a silent draft save. */
const MARKDOWN_AUTOSAVE_IDLE_MS = 1_000;
const CHAT_PARAGRAPH_HOVER_MS = 1_000;

function isEmptyMarkdownHeading(heading: HTMLElement): boolean {
  const content = heading.cloneNode(true) as HTMLElement;
  content.querySelectorAll('[data-writer-outline-control]').forEach((control) => control.remove());
  return !content.textContent?.trim() && !content.querySelector('img, [data-lexical-decorator]');
}

function unorderedHeadingAnchor(target: EventTarget | null): string | null {
  const element = target instanceof Element ? target.closest<HTMLElement>(
    '[data-writer-heading-mode="unordered"], [data-writer-numbering-control]',
  ) : null;
  return element?.dataset.writerNumberingControl || element?.id || null;
}

function WriterAnchorEditor(props: JsxEditorProps) {
  const id = props.mdastNode.attributes.find(
    (attribute) => attribute.type === 'mdxJsxAttribute' && attribute.name === 'id',
  )?.value;
  if (
    typeof id === 'string'
    && (id.startsWith('block-') || id.startsWith('writer-page-marker-')
      || /^paper-(?:ref-[\p{L}\p{N}_.-]+|references-(?:start|end))$/u.test(id))
  ) {
    return (
      <span
        id={id}
        className='writer-markdown-editor__system-anchor'
        aria-hidden='true'
        contentEditable={false}
      />
    );
  }
  return <GenericJsxEditor {...props} />;
}

function attachOutlineDescription(heading: HTMLElement, item: WriterMarkdownOutlineItem): void {
  const description = writerOutlineDescription(item.instructions);
  // Like heading numbering and image captions, this is display metadata, not a
  // foreign DOM node for Lexical to remove or serialize into the document body.
  if (description) heading.dataset.writerOutlineDescription = description;
  else delete heading.dataset.writerOutlineDescription;
}

function internalWriterReferenceLink(target: EventTarget | null): HTMLAnchorElement | null {
  return target instanceof Element
    ? target.closest<HTMLAnchorElement>('a[href^="#block-"], a[href^="#paper-ref-"]')
    : null;
}

function sourceReferenceLink(target: EventTarget | null): HTMLAnchorElement | null {
  return target instanceof Element
    ? target.closest<HTMLAnchorElement>(
      'a[href^="#source-"], a[href^="#user-content-source-"]',
    )
    : null;
}

function sourceReferenceId(link: HTMLAnchorElement): string {
  return parseSourceCitationIds(link.getAttribute('href'))[0] ?? '';
}

interface MarkdownSelectionRestorePoint {
  paragraphIndex: number;
  startOffset: number;
  endOffset: number;
  text: string;
}

interface MarkdownEditorSelectionRestorePoint {
  startOffset: number;
  endOffset: number;
  selectedText: string;
}

function markdownEditable(root: HTMLElement): HTMLElement | null {
  return root.querySelector<HTMLElement>(
    '.mdxeditor-root-contenteditable [contenteditable="true"]',
  );
}

function markdownSelectionRestorePoint(
  root: HTMLElement,
  selection: MarkdownSelection,
): MarkdownSelectionRestorePoint | null {
  const editable = markdownEditable(root);
  const paragraph = selection.paragraph;
  const startOffset = selection.startOffset;
  if (!editable || !paragraph || startOffset === undefined || !editable.contains(paragraph)) {
    return null;
  }
  const paragraphIndex = Array.from(editable.querySelectorAll('p'))
    .findIndex((candidate) => candidate === paragraph);
  if (paragraphIndex < 0) return null;
  return {
    paragraphIndex,
    startOffset,
    endOffset: startOffset + selection.text.length,
    text: selection.text,
  };
}

function markdownTextBoundary(
  paragraph: HTMLElement,
  offset: number,
): { node: Node; offset: number } {
  const walker = globalThis.document.createTreeWalker(paragraph, NodeFilter.SHOW_TEXT);
  let remaining = Math.max(0, offset);
  let textNode = walker.nextNode();
  while (textNode) {
    const length = textNode.textContent?.length ?? 0;
    if (remaining <= length) return { node: textNode, offset: remaining };
    remaining -= length;
    textNode = walker.nextNode();
  }
  return { node: paragraph, offset: paragraph.childNodes.length };
}

function restoreMarkdownSelection(
  root: HTMLElement,
  restorePoint: MarkdownSelectionRestorePoint,
): void {
  const editable = markdownEditable(root);
  const paragraph = editable?.querySelectorAll('p')[restorePoint.paragraphIndex];
  if (
    !editable
    || !(paragraph instanceof HTMLElement)
    || (paragraph.textContent ?? '').slice(restorePoint.startOffset, restorePoint.endOffset)
      !== restorePoint.text
  ) return;

  const start = markdownTextBoundary(paragraph, restorePoint.startOffset);
  const end = markdownTextBoundary(paragraph, restorePoint.endOffset);
  const range = globalThis.document.createRange();
  range.setStart(start.node, start.offset);
  range.setEnd(end.node, end.offset);
  editable.focus({ preventScroll: true });
  const browserSelection = globalThis.getSelection();
  browserSelection?.removeAllRanges();
  browserSelection?.addRange(range);
}

function markdownEditorSelectionRestorePoint(
  editable: HTMLElement,
): MarkdownEditorSelectionRestorePoint | null {
  const selection = globalThis.getSelection();
  if (!selection || selection.rangeCount === 0) return null;
  const range = selection.getRangeAt(0);
  if (!editable.contains(range.startContainer) || !editable.contains(range.endContainer)) {
    return null;
  }
  const offsetBefore = (node: Node, offset: number) => {
    const prefix = globalThis.document.createRange();
    prefix.selectNodeContents(editable);
    prefix.setEnd(node, offset);
    return prefix.toString().length;
  };
  return {
    startOffset: offsetBefore(range.startContainer, range.startOffset),
    endOffset: offsetBefore(range.endContainer, range.endOffset),
    selectedText: range.toString(),
  };
}

function restoreMarkdownEditorSelection(
  editable: HTMLElement,
  restorePoint: MarkdownEditorSelectionRestorePoint,
): boolean {
  const text = editable.textContent ?? '';
  const startOffset = Math.min(restorePoint.startOffset, text.length);
  const endOffset = Math.min(restorePoint.endOffset, text.length);
  if (
    restorePoint.selectedText
    && text.slice(startOffset, endOffset) !== restorePoint.selectedText
  ) return false;

  const start = markdownTextBoundary(editable, startOffset);
  const end = markdownTextBoundary(editable, endOffset);
  const range = globalThis.document.createRange();
  range.setStart(start.node, start.offset);
  range.setEnd(end.node, end.offset);
  editable.focus({ preventScroll: true });
  const selection = globalThis.getSelection();
  selection?.removeAllRanges();
  selection?.addRange(range);
  return true;
}

function isEscaped(value: string, index: number): boolean {
  let backslashes = 0;
  for (let cursor = index - 1; cursor >= 0 && value[cursor] === '\\'; cursor -= 1) {
    backslashes += 1;
  }
  return backslashes % 2 === 1;
}

function mdxMarkupLength(line: string, start: number, literalHtml: boolean): number {
  const linkDestination = /\]\([ \t]*$/.exec(line.slice(0, start));
  if (linkDestination && !isEscaped(line, linkDestination.index)) {
    // Angle brackets delimit Markdown destinations; escaping '<' makes it
    // part of the image URL and prevents the preview resource from matching.
    const destination = line.slice(start).match(
      /^<(?:\\.|[^<>\\])*>(?=[ \t]*(?:\)|["'(]))/,
    );
    if (destination) return destination[0].length;
  }
  const markup = line.slice(start).match(
    /^(?:<(?:https?:\/\/|mailto:)[^<>\s]+>|<[^<>\s@]+@[^<>\s@]+>)/i,
  );
  if (markup) return markup[0].length;
  const tag = line.slice(start).match(/^<(\/?)([A-Za-z][A-Za-z0-9:._-]*)(?=[\s/>])[^<>]*>/);
  if (tag) {
    // Only preserve tags handled by this editor's plugins. Bare tag mentions
    // such as <spring> or <img> are text, not unclosed JSX components.
    const supportedTag = /^(?:a|u|code|sup|sub)$/.test(tag[2]);
    const imageTag = tag[2] === 'img' && (tag[1] === '/' || /\ssrc\s*=/.test(tag[0]));
    return !literalHtml && (supportedTag || imageTag) ? tag[0].length : 0;
  }
  return 0;
}

const markdownCompatibilityParser = new MarkdownIt({ html: false });

// Older PPT prompts used paragraph labels instead of Markdown headings. Project
// those labels only for display; the editable document keeps the original text.
function legacyPptPreviewMarkdown(markdown: string): string | undefined {
  const lines = markdown.split('\n');
  let changed = false;
  for (const token of markdownCompatibilityParser.parse(markdown, {})) {
    if (token.type !== 'paragraph_open' || token.level !== 0 || !token.map) continue;
    for (let index = token.map[0]; index < token.map[1]; index++) {
      const match = lines[index].match(/^\s*\*\*(.{1,48}?)\*\*\s*[：:]?\s*(.*)$/)
        ?? lines[index].match(/^\s*((?:页面|设计风格|风格|布局|页面布局|主标题|标题|内容模块|设计要求|画布与输出|字体|配色|版式|构图|技术说明|问题|方法|我的实现|结果|左[侧栏]|右[侧栏])[^：:\n]{0,24})[：:]\s*(.*)$/);
      if (!match) continue;
      lines[index] = `## ${match[1].replace(/[：:]$/, '')}\n\n${match[2]}`;
      changed = true;
    }
  }
  return changed ? lines.join('\n') : undefined;
}

function delimitedEnd(source: string, start: number, delimiter: string, limit: number): number {
  let cursor = start + delimiter.length;
  while ((cursor = source.indexOf(delimiter[0], cursor)) >= 0 && cursor < limit) {
    let end = cursor;
    while (source[end] === delimiter[0]) end++;
    if (end - cursor === delimiter.length && (delimiter[0] === '`' || !isEscaped(source, cursor))) return end;
    cursor = end;
  }
  return -1;
}

function normalizeMarkdownForMdxEditor(markdown: string, literalHtml: boolean): string {
  const sourceWithGroups = writerMarkdownForEditing(markdown);
  // Image-group metadata belongs to editor state. It is stripped separately
  // at the MDX import boundary, after the layout plugin has read it.
  const source = stripImageGroupMarkdown(sourceWithGroups);
  const imageGroupMetadata = sourceWithGroups.slice(source.length);
  const lineStarts = [0];
  for (let index = 0; index < source.length; index++) {
    if (source[index] === '\n') lineStarts.push(index + 1);
  }
  // Markdown's block parser recognizes quoted/list fences and indented code.
  // Protect those exact source spans before interpreting comments or MDX syntax.
  const tokens = markdownCompatibilityParser.parse(source, {}) as Array<{ type: string; content: string; map?: [number, number] }>;
  const codeRanges = tokens.flatMap(token => {
    if (!token.map || !['fence', 'code_block'].includes(token.type)) return [];
    const start = lineStarts[token.map[0]], end = lineStarts[token.map[1]] ?? source.length;
    let value = source.slice(start, end);
    if (token.type === 'code_block') {
      // MDX disables indented code. Use an equivalent fenced representation;
      // preserveMarkdownSource restores the user's indentation at save time.
      const content = token.content.replace(/\n$/, '');
      const firstLine = source.slice(start, lineStarts[token.map[0] + 1] ?? end);
      const prefix = firstLine.slice(0, Math.max(0, firstLine.indexOf(content.split('\n')[0])))
        .replace(/(?: {4}|\t)$/, '');
      const continuation = prefix.replace(/(?:[-+*]|\d+[.)])\s/g, marker => ' '.repeat(marker.length));
      const fence = '`'.repeat(Math.max(3, ...Array.from(content.matchAll(/`+/g), match => match[0].length + 1)));
      value = `${prefix}${fence}\n${content.split('\n').map(line => continuation + line).join('\n')}\n${continuation}${fence}\n`;
    }
    return [{ start, end, value }];
  });
  const openTags: Array<{ name: string; offset: number }> = [];
  const literalTags: number[] = [];
  let codeIndex = 0;
  let result = '';
  for (let index = 0; index < source.length;) {
    while (codeRanges[codeIndex]?.end <= index) codeIndex++;
    const code = codeRanges[codeIndex];
    if (code && index === code.start) {
      result += code.value;
      index = code.end;
      continue;
    }
    const escaped = isEscaped(source, index);
    if (!escaped && source.startsWith('<!--', index)) {
      const end = source.indexOf('-->', index + 4);
      index = end < 0 ? source.length : end + 3;
      continue;
    }
    if (!escaped && (source[index] === '`' || source[index] === '$')) {
      const delimiter = source.slice(index).match(source[index] === '`' ? /^`+/ : /^\$+/)![0];
      // Inline spans can cross soft line breaks, but not paragraph boundaries.
      const paragraphEnd = source.slice(index).search(/\n[ \t>]*\n/);
      const blockMath = delimiter[0] === '$' && delimiter.length > 1;
      const limit = blockMath ? source.length : Math.min(code?.start ?? source.length,
        paragraphEnd < 0 ? source.length : index + paragraphEnd);
      const end = delimitedEnd(source, index, delimiter, limit);
      if (end >= 0) {
        const span = source.slice(index, end);
        // CommonMark renders soft breaks inside code spans as spaces. Folding
        // them also prevents MDX from treating a following '<' as a flow tag.
        result += delimiter[0] === '`' ? span.replace(/\r?\n/g, ' ') : span;
        index = end;
        continue;
      }
      // An unmatched delimiter is ordinary text, so subsequent JSON and tags
      // still need normalization. Never discard the rest of an unfinished span.
      result += delimiter;
      index += delimiter.length;
      continue;
    }
    if (!escaped && source[index] === '<') {
      const markupLength = mdxMarkupLength(source, index, literalHtml);
      if (markupLength > 0) {
        const markup = source.slice(index, index + markupLength);
        const tag = markup.match(/^<(\/?)(a|u|code|sup|sub)(?=[\s/>])/);
        if (tag && !/\/>$/.test(markup)) {
          const offset = result.length;
          if (!tag[1]) openTags.push({ name: tag[2], offset });
          else {
            const opening = openTags.findLastIndex(item => item.name === tag[2]);
            if (opening < 0) literalTags.push(offset);
            else {
              literalTags.push(...openTags.splice(opening + 1).map(item => item.offset));
              openTags.pop();
            }
          }
        }
        result += markup;
        index += markupLength;
        continue;
      }
      result += '\\';
    }
    // Formula/code spans above keep their braces; prose JSON is literal text.
    if (!escaped && (source[index] === '{' || source[index] === '}')) result += '\\';
    result += source[index++];
  }
  // Only unmatched tags become text. Complete formatting and anchors stay intact.
  const unmatched = new Set([...literalTags, ...openTags.map(item => item.offset)]);
  return result.replace(/</g, (tag, offset: number) => unmatched.has(offset) ? `\\${tag}` : tag) + imageGroupMetadata;
}

const MARKDOWN_CODE_LANGUAGES = {
  bash: 'Shell',
  css: 'CSS',
  html: 'HTML',
  javascript: 'JavaScript',
  json: 'JSON',
  markdown: 'Markdown',
  python: 'Python',
  sql: 'SQL',
  text: 'Plain text',
  typescript: 'TypeScript',
  yaml: 'YAML',
  go: 'Go', java: 'Java', cpp: 'C++', rust: 'Rust', jsx: 'JSX', tsx: 'TSX', sh: 'Shell', powershell: 'PowerShell',
  mermaid: 'Mermaid', math: 'LaTeX',
};

export interface MarkdownRewritePreview {
  paragraphs?: HTMLElement[];
  sourceMarkdown?: string;
  paragraph: HTMLElement;
  startOffset?: number;
  sessionId: string;
  slotId: string;
  listIndex: number;
  preview: RewriteSelectionPreview;
  applyPreview?: () => Promise<number | undefined>;
}

export interface MarkdownSourceReferencePresentation {
  citationId: string;
  label: string;
  title: string;
  href: string;
  faviconUrl?: string;
}

interface MarkdownSourceReferencePopover {
  source: MarkdownSourceReferencePresentation;
  left: number;
  top: number;
  placement: 'top' | 'bottom';
}

export type MarkdownSaveMode = 'draft' | 'checkpoint';

interface MarkdownArtifactEditorProps {
  savePaused?: boolean;
  pageManaged?: boolean;
  toolbarActions?: ReactNode;
  markdown: string;
  /** Prompts keep HTML examples literal and do not acquire document navigation metadata. */
  contentKind?: 'document' | 'prompt';
  resolveImageUrl?: MarkdownImageResolver;
  disableImageSettingsButton?: boolean;
  writerCheckpoints?: boolean;
  initialWorkingDraft?: boolean;
  onDownloadImage?: (source: string) => Promise<void>;
  numbering?: WriterNumberingState;
  numberingDocument?: string;
  sourceRevision: number;
  maxHeight?: number;
  /** Compact chat presentation hides Workflow-only document chrome. */
  presentation?: 'workflow' | 'chat';
  readOnly?: boolean;
  /** Stable key used to register flush-before-retry/continue with WorkflowPanel. */
  editingKey?: string;
  onSave: (
    markdown: string,
    baseRevision: number,
    mode?: MarkdownSaveMode,
    numberingUpdate?: WriterNumberingUpdate,
  ) => Promise<number | { markdown: string; revision?: number } | undefined>;
  onRefresh?: () => void;
  onDownload?: () => void;
  /** Reports the current draft so the write-back action can compare it with its Feishu baseline. */
  onContentChange?: (markdown: string, dirty?: boolean) => void;
  /** Chat-only action that sends the current selection to the composer as a citation. */
  onCiteSelection?: (text: string) => void;
  /** Chat-only action that opens the source represented by an inline citation. */
  onOpenSourceReference?: (citationId: string) => void;
  /** Chat-only display metadata for inline source citations. */
  sourceReferences?: MarkdownSourceReferencePresentation[];
  onRewriteSelection?: (selection: MarkdownSelection) => void;
  allowMultipleParagraphs?: boolean;
  renderContext?: DocumentRenderContext;
  rewriteUnavailableReason?: string;
  rewriteDialogOpen?: boolean;
  rewritePreview?: MarkdownRewritePreview | null;
  onRewritePreviewApplied?: (revision?: number, draftVersion?: number) => void;
  onRewritePreviewRejected?: () => void;
}

function isRevisionConflict(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const response = (error as { response?: { status?: unknown } }).response;
  return response?.status === 409;
}

function isMarkdownToolbarInteractionTarget(node: Node | null | undefined): boolean {
  if (!(node instanceof Element)) return false;
  return Boolean(
    node.closest('.mdxeditor-toolbar')
    || node.closest('.mdxeditor-popup-container')
    || node.closest('.mdxeditor-select-content')
    || node.closest('.writer-markdown-editor__reference-dropdown'),
  );
}

function markdownNumberingMarkerClicked(heading: HTMLElement, clientX: number): boolean {
  if (!heading.dataset.writerNumberingLabel || heading.dataset.writerHeadingPlaceholder) return false;
  const start = markdownTextBoundary(heading, 0);
  const range = globalThis.document.createRange();
  range.setStart(start.node, start.offset);
  range.collapse(true);
  const textStart = range.getBoundingClientRect().left;
  return clientX >= heading.getBoundingClientRect().left && clientX < textStart;
}

function isMarkdownToolbarDropdownOpen(): boolean {
  return Boolean(
    document.querySelector('.mdxeditor-select-content[data-state="open"]')
    || document.querySelector('.mdxeditor-toolbar [data-state="open"]')
    || document.querySelector(
      '.writer-markdown-editor__reference-dropdown:not(.ant-dropdown-hidden)',
    ),
  );
}

export function MarkdownArtifactEditor(props: MarkdownArtifactEditorProps) {
  const { t } = useTranslation();
  const { inlineDocumentActions } = useContext(SlotEditingContext);
  const editor = <MarkdownArtifactEditorContent {...props} />;
  if (inlineDocumentActions) return editor;
  return <DocumentActionScope inline label={t(props.contentKind === 'prompt' ? 'chat.slots.pptDesignDocument' : 'chat.writerMarkdown.documentRegion')}>
    {editor}
  </DocumentActionScope>;
}

function MarkdownArtifactEditorContent({
  savePaused = false,
  pageManaged = false,
  toolbarActions,
  markdown,
  contentKind = 'document',
  renderContext,
  resolveImageUrl,
  onDownloadImage,
  disableImageSettingsButton,
  writerCheckpoints = false,
  initialWorkingDraft = false,
  numbering,
  numberingDocument,
  sourceRevision,
  maxHeight,
  presentation = 'workflow',
  readOnly: permissionReadOnly = false,
  editingKey,
  onSave,
  onRefresh,
  onDownload,
  onContentChange,
  onCiteSelection,
  onOpenSourceReference,
  sourceReferences = [],
  onRewriteSelection,
  allowMultipleParagraphs = false,
  rewriteUnavailableReason,
  rewriteDialogOpen = false,
  rewritePreview,
  onRewritePreviewApplied,
  onRewritePreviewRejected,
}: MarkdownArtifactEditorProps) {
  const { t } = useTranslation();
  const tabActive = useContext(WorkflowPanelTabActiveContext);
  const { setEditing, registerFlush, registerFooterAction, registerSnapshot, onBrowse } = useContext(SlotEditingContext);
  const chatPresentation = presentation === 'chat';
  const literalHtml = contentKind === 'prompt';
  const [editing, setDocumentEditing] = useState(false);
  const [exiting, setExiting] = useState(false);
  const readOnly = permissionReadOnly || !editing;
  const [editorMode, setEditorMode] = useState<'rich' | 'source'>('rich');
  const [baseMarkdown, setBaseMarkdown] = useState(() => normalizeMarkdownForMdxEditor(markdown, literalHtml));
  const [draftMarkdown, setDraftMarkdown] = useState(() => normalizeMarkdownForMdxEditor(markdown, literalHtml));
  const [anchorSourceMarkdown, setAnchorSourceMarkdown] = useState(markdown);
  const legacyPreview = useMemo(() => readOnly && literalHtml
    && !anchorSourceMarkdown.trimStart().startsWith('<!-- ppt-page-prompt:v1 -->')
    ? legacyPptPreviewMarkdown(draftMarkdown) : undefined, [readOnly, literalHtml, anchorSourceMarkdown, draftMarkdown]);
  const showingLegacyPreview = legacyPreview !== undefined;
  const [baseRevision, setBaseRevision] = useState(sourceRevision);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string>();
  const [renderErrorSource, setRenderErrorSource] = useState<string>();
  const [conflict, setConflict] = useState(false);
  const [outlineOpen, setOutlineOpen] = useState(false);
  const [pageWidth, setPageWidth] = useWriterPageWidth();
  const [selection, setSelection] = useState<MarkdownSelection | null>(null);
  const [selectionToolbar, setSelectionToolbar] = useState<FloatingToolbarAnchor | null>(null);
  const [emptyHeadingLevel, setEmptyHeadingLevel] = useState<string | null>(null);
  const [numberingControlHost, setNumberingControlHost] = useState<HTMLElement | null>(null);
  const revealMarkdownSection = useMarkdownSectionDisclosure(
    numberingControlHost, readOnly && editorMode === 'rich' && renderErrorSource === undefined, editingKey,
  );
  const [numberingControls, setNumberingControls] = useState<Array<{
    anchorId: string;
    top: number;
    left: number;
    width: number;
  }>>([]);
  const [hoveredNumberingId, setHoveredNumberingId] = useState<string | null>(null);
  const [numberingMenu, setNumberingMenu] = useState<{
    anchorId: string;
    x: number;
    y: number;
  } | null>(null);
  const [referenceDropdownOpen, setReferenceDropdownOpen] = useState(false);
  const [compactActionsOpen, setCompactActionsOpen] = useState(false);
  const [rewriteLayer, setRewriteLayer] = useState<HTMLDivElement | null>(null);
  const [batchTargets, setBatchTargets] = useState<Array<HTMLElement | null>>([]);
  const [rewriteSelectionPinned, setRewriteSelectionPinned] = useState(false);
  const [sourceReferencePopover, setSourceReferencePopover] = useState<
    MarkdownSourceReferencePopover | null
  >(null);
  const rootRef = useRef<HTMLElement>(null);
  const codeDisplayLanguages = useWriterLocalDisplayHints(rootRef, markdown, renderContext, resolveImageUrl);
  const editorRef = useRef<MDXEditorMethods>(null);
  const referenceSelectionRef = useRef<MarkdownSelection | null>(null);
  const capturedSelectionRangeRef = useRef<Range | null>(null);
  const toolbarInteractionRef = useRef(false);
  const paragraphHoverTimerRef = useRef<number | undefined>(undefined);
  const paragraphHoverTargetRef = useRef<HTMLElement | null>(null);
  const pinnedRewriteRangeRef = useRef<Range | null>(null);
  const selectionToolbarDismissedRef = useRef(false);
  const latestSourceRef = useRef({ markdown, revision: sourceRevision });
  const staleSourceEchoRef = useRef<{ markdown: string; revision: number }>();
  const [pendingSource, setPendingSource] = useState<{ markdown: string; revision: number }>();
  const autoSaveTimerRef = useRef<number | undefined>(undefined);
  const viewRestoreFrameRef = useRef<number | undefined>(undefined);
  const draftMarkdownRef = useRef(draftMarkdown);
  const serializedBaselineRef = useRef<string | undefined>(normalizeMarkdownForMdxEditor(markdown, literalHtml).trim());
  const sourceEditedRef = useRef(false);
  const richSourceRef = useRef<string>();
  const copySnapshotRef = useRef(markdown);
  const dirtyRef = useRef(false);
  const workingDraft = useRef(initialWorkingDraft);
  const savingRef = useRef(false);
  const savingDraftRef = useRef<string>();
  const conflictRef = useRef(false);
  const saveChangesRef = useRef<(mode?: MarkdownSaveMode) => Promise<boolean>>(async () => true);
  const outlineId = useId();
  const sourceReferenceMap = useMemo(
    () => new Map(sourceReferences.map((source) => [source.citationId, source])),
    [sourceReferences],
  );
  const sourceReferencePopoverId = useId();

  useEffect(() => {
    setDocumentEditing(false);
    setEditorMode('rich');
  }, [editingKey, permissionReadOnly]);

  // Lexical can hold a real empty paragraph even though Markdown cannot
  // persist one. Only persistable document changes participate in autosave;
  // the transient paragraph remains owned by the editor until it has content.
  const dirty = sourceEditedRef.current
    ? draftMarkdown !== anchorSourceMarkdown
    : (richSourceRef.current !== undefined && richSourceRef.current !== anchorSourceMarkdown)
      || writerMarkdownPersistenceIdentity(draftMarkdown) !== writerMarkdownPersistenceIdentity(baseMarkdown);
  const materializedDraftMarkdown = useMemo(
    () => protectWriterMarkdownAnchors(
      numberingDocument ?? anchorSourceMarkdown,
      draftMarkdown,
      false,
    ),
    [anchorSourceMarkdown, draftMarkdown, numberingDocument],
  );
  copySnapshotRef.current = dirty
    ? writerMarkdownForSave(materializedDraftMarkdown)
    : anchorSourceMarkdown;
  const markdownOutline = useMemo(
    () => collectWriterMarkdownOutline(materializedDraftMarkdown),
    [materializedDraftMarkdown],
  );
  const hasOutline = Boolean(markdownOutline.title || markdownOutline.items.length);
  const referenceTargets = useMemo(
    () => collectWriterMarkdownReferenceTargets(materializedDraftMarkdown).map((target) => {
      const numberingLabel = target.type === 'reference'
        ? undefined : numbering?.entries[target.anchorId.slice('block-'.length)]?.label;
      return numberingLabel
        ? { ...target, label: `${numberingLabel} ${target.label}` }
        : target;
    }),
    [materializedDraftMarkdown, numbering],
  );
  const outlineBaseLevel = Math.min(
    ...markdownOutline.items.map((item) => item.level),
    6,
  );
  dirtyRef.current = dirty;
  draftMarkdownRef.current = draftMarkdown;
  savingRef.current = saving;
  conflictRef.current = conflict;

  useEffect(() => {
    if (!onContentChange) return;
    const content = dirty ? writerMarkdownForSave(materializedDraftMarkdown) : anchorSourceMarkdown;
    if (pageManaged) onContentChange(content, dirty);
    else onContentChange(content);
  }, [anchorSourceMarkdown, dirty, materializedDraftMarkdown, onContentChange, pageManaged]);

  useLayoutEffect(() => {
    const root = rootRef.current;
    if (!root) return undefined;
    let frame: number | undefined;
    const applyDomAnchors = () => {
      const editable = root.querySelector<HTMLElement>('.mdxeditor-root-contenteditable');
      if (!editable) return;
      editable.querySelectorAll<HTMLElement>('[data-writer-system-anchor="true"]')
        .forEach((element) => {
          element.removeAttribute('id');
          delete element.dataset.writerSystemAnchor;
          delete element.dataset.writerHeadingMode;
          delete element.dataset.writerNumberingLabel;
          delete element.dataset.writerOutlineDescription;
        });
      editable.querySelectorAll<HTMLElement>(
        '[data-editor-block-type="image"][data-writer-image-caption]',
      ).forEach((element) => {
        delete element.dataset.writerImageCaption;
      });
      const headings = editable.querySelectorAll<HTMLElement>('h1, h2, h3, h4, h5, h6');
      headings.forEach((heading) => {
        if (isEmptyMarkdownHeading(heading)) {
          heading.dataset.writerHeadingPlaceholder = t(
            `chat.writerMarkdown.headingPlaceholders.${heading.tagName.toLowerCase()}`,
          );
        } else {
          delete heading.dataset.writerHeadingPlaceholder;
        }
      });
      const images = editable.querySelectorAll<HTMLElement>('img');
      images.forEach((image) => {
        const caption = image.getAttribute('alt') ?? '';
        if (!caption.trim()) return;
        const imageBlock = image.closest<HTMLElement>('[data-editor-block-type="image"]');
        if (imageBlock) imageBlock.dataset.writerImageCaption = caption;
      });
      collectWriterMarkdownDomAnchors(materializedDraftMarkdown).forEach((anchor) => {
        const target = anchor.type === 'heading'
          ? headings.item(anchor.targetIndex)
          : images.item(anchor.targetIndex);
        if (!target) return;
        target.id = anchor.anchorId;
        target.dataset.writerSystemAnchor = 'true';
        if (anchor.type === 'heading') {
          const nodeId = anchor.anchorId.slice('block-'.length);
          target.dataset.writerHeadingMode = numbering?.entries[nodeId]?.mode ?? 'ordered';
          const label = numbering?.entries[nodeId]?.label;
          if (label) target.dataset.writerNumberingLabel = label;
        } else {
          const label = numbering?.entries[anchor.anchorId.slice('block-'.length)]?.label;
          const caption = target.getAttribute('alt') ?? '';
          const imageBlock = target.closest<HTMLElement>('[data-editor-block-type="image"]');
          if (imageBlock && label) imageBlock.dataset.writerImageCaption = `${label} ${caption}`.trim();
        }
      });
      const surface = root.querySelector<HTMLElement>('.writer-markdown-editor__surface');
      setNumberingControlHost(surface);
      const surfaceRect = surface?.getBoundingClientRect();
      const controls = !readOnly && surface && surfaceRect ? Array.from(headings)
        .filter((heading) => heading.dataset.writerHeadingMode === 'unordered' && heading.tagName !== 'H1')
        .map((heading) => {
          const rect = heading.getBoundingClientRect();
          const headingStyle = getComputedStyle(heading);
          const lineHeight = parseFloat(headingStyle.lineHeight)
            || parseFloat(headingStyle.fontSize) * 1.4 || 22;
          // Keep the hit area connected to the heading. A gap would clear the
          // heading hover and hide the control before the pointer reaches it.
          const width = Math.min(28, Math.max(0, rect.left - surfaceRect.left));
          return {
            anchorId: heading.id,
            top: rect.top - surfaceRect.top + surface.scrollTop + Math.max(0, (lineHeight - 22) / 2),
            left: rect.left - surfaceRect.left + surface.scrollLeft - width,
            width,
          };
        }) : [];
      setNumberingControls((current) => (
        current.length === controls.length && current.every((control, index) => (
          control.anchorId === controls[index].anchorId
          && control.top === controls[index].top && control.left === controls[index].left
          && control.width === controls[index].width
        )) ? current : controls
      ));
      markdownOutline.items.forEach((item) => {
        const heading = Array.from(headings).find(
          (candidate) => candidate.id === item.anchorId,
        );
        if (!heading) return;
        attachOutlineDescription(heading, item);
      });
      if (chatPresentation) {
        editable.querySelectorAll<HTMLAnchorElement>(
          'a[href^="#source-"], a[href^="#user-content-source-"]',
        ).forEach((link) => {
          const presentation = sourceReferenceMap.get(sourceReferenceId(link));
          const fallbackLabel = link.textContent?.trim() ?? '';
          const label = presentation?.label || fallbackLabel;
          link.dataset.writerSourceCitation = 'true';
          link.dataset.writerSourceLabel = label;
          link.setAttribute('contenteditable', 'false');
          link.setAttribute('role', 'button');
          link.tabIndex = 0;
          link.removeAttribute('title');
          link.setAttribute(
            'aria-label',
            `${t('chat.references')} ${label}`.trim(),
          );
        });
      }
    };
    const scheduleDomAnchors = () => {
      if (frame !== undefined) return;
      frame = window.requestAnimationFrame(() => {
        frame = undefined;
        applyDomAnchors();
      });
    };
    const observer = new MutationObserver(scheduleDomAnchors);
    observer.observe(root, {
      childList: true,
      characterData: true,
      subtree: true,
      // Image previews resolve asynchronously. Reconcile again when the
      // editor updates the real image node after the Markdown render.
      attributes: true,
      attributeFilter: ['src', 'alt'],
    });
    const resizeObserver = typeof ResizeObserver === 'undefined'
      ? undefined : new ResizeObserver(scheduleDomAnchors);
    const content = root.querySelector('.mdxeditor-root-contenteditable');
    if (content) resizeObserver?.observe(content);
    window.addEventListener('resize', scheduleDomAnchors);
    applyDomAnchors();
    scheduleDomAnchors();
    return () => {
      observer.disconnect();
      resizeObserver?.disconnect();
      window.removeEventListener('resize', scheduleDomAnchors);
      if (frame !== undefined) window.cancelAnimationFrame(frame);
    };
  }, [
    chatPresentation,
    markdownOutline,
    materializedDraftMarkdown,
    numbering,
    readOnly,
    sourceReferenceMap,
    t,
  ]);

  const replaceMarkdownSilently = useCallback((nextMarkdown: string, establishBaseline = false) => {
    // The read-only projection is keyed by its contents and refreshes on render.
    if (showingLegacyPreview) return;
    const root = rootRef.current;
    const editor = editorRef.current;
    const surface = root?.querySelector<HTMLElement>('.writer-markdown-editor__surface');
    if (!root || !editor || !surface) return;
    const artifactBody = surface.closest<HTMLElement>('.workflow-slot__artifact-body');
    const editable = markdownEditable(root);
    const hadFocus = Boolean(editable?.contains(globalThis.document.activeElement));
    const selection = editable && hadFocus
      ? markdownEditorSelectionRestorePoint(editable)
      : null;
    const surfaceScroll = { top: surface.scrollTop, left: surface.scrollLeft };
    const artifactScroll = artifactBody
      ? { top: artifactBody.scrollTop, left: artifactBody.scrollLeft }
      : null;

    const restoreView = () => {
      if (!root.isConnected) return;
      const nextSurface = root.querySelector<HTMLElement>('.writer-markdown-editor__surface');
      const nextEditable = markdownEditable(root);
      if (hadFocus && nextEditable) {
        if (!selection || !restoreMarkdownEditorSelection(nextEditable, selection)) {
          nextEditable.focus({ preventScroll: true });
        }
      }
      if (nextSurface) {
        nextSurface.scrollTop = surfaceScroll.top;
        nextSurface.scrollLeft = surfaceScroll.left;
      }
      if (artifactBody && artifactScroll) {
        artifactBody.scrollTop = artifactScroll.top;
        artifactBody.scrollLeft = artifactScroll.left;
      }
    };

    editor.setMarkdown(stripImageGroupMarkdown(nextMarkdown));
    // Lexical commits this import in its queued update before the next browser
    // input event. Capture the export then, including muted normalization.
    if (establishBaseline) queueMicrotask(() => {
      if (rootRef.current === root && editorRef.current === editor && draftMarkdownRef.current === nextMarkdown) {
        serializedBaselineRef.current = imageGroupMarkdown(editor.getMarkdown(), documentImageGroups(nextMarkdown));
      }
    });
    restoreView();
    if (viewRestoreFrameRef.current !== undefined) {
      window.cancelAnimationFrame(viewRestoreFrameRef.current);
    }
    viewRestoreFrameRef.current = window.requestAnimationFrame(() => {
      viewRestoreFrameRef.current = undefined;
      restoreView();
    });
  }, [showingLegacyPreview]);

  useEffect(() => () => {
    if (viewRestoreFrameRef.current !== undefined) {
      window.cancelAnimationFrame(viewRestoreFrameRef.current);
    }
  }, []);

  const dismissSelectionToolbar = useCallback(() => {
    selectionToolbarDismissedRef.current = true;
    setSelectionToolbar(null);
    setEmptyHeadingLevel(null);
    setReferenceDropdownOpen(false);
    setCompactActionsOpen(false);
  }, []);

  const updateSelectionToolbar = useCallback(() => {
    if (readOnly) {
      dismissSelectionToolbar();
      return;
    }
    const root = rootRef.current;
    const surface = root?.querySelector<HTMLElement>('.writer-markdown-editor__surface');
    const editable = surface?.querySelector<HTMLElement>(
      '.mdxeditor-root-contenteditable [contenteditable="true"]',
    );
    const toolbar = surface?.querySelector<HTMLElement>('.mdxeditor-toolbar');
    const keepToolbarForInteraction = isMarkdownToolbarInteractionTarget(document.activeElement)
      || isMarkdownToolbarDropdownOpen();
    const browserSelection = globalThis.getSelection();
    const anchorNode = browserSelection?.anchorNode;
    const anchorElement = anchorNode instanceof Element ? anchorNode : anchorNode?.parentElement;
    const emptyHeading = browserSelection?.isCollapsed
      ? anchorElement?.closest<HTMLElement>('h1, h2, h3, h4, h5, h6')
      : null;
    if (
      root && surface && editable && toolbar && emptyHeading
      && editable.contains(emptyHeading) && isEmptyMarkdownHeading(emptyHeading)
    ) {
      const surfaceRect = surface.getBoundingClientRect();
      const headingRect = emptyHeading.getBoundingClientRect();
      const style = window.getComputedStyle(emptyHeading);
      const lineHeight = parseFloat(style.lineHeight) || parseFloat(style.fontSize) * 1.2;
      const headingLeft = headingRect.left - surfaceRect.left;
      const headingTop = headingRect.top - surfaceRect.top + surface.scrollTop;
      const fitsInGutter = headingLeft >= 64;
      setEmptyHeadingLevel(emptyHeading.tagName);
      setSelectionToolbar({
        top: fitsInGutter ? headingTop + (lineHeight - 26) / 2 : Math.max(surface.scrollTop, headingTop - 30),
        left: (fitsInGutter ? headingLeft - 64 : Math.max(4, headingLeft)) + surface.scrollLeft,
        maxWidth: 56,
        placement: 'above',
      });
      return;
    }
    if (keepToolbarForInteraction) return;
    setEmptyHeadingLevel(null);
    const hasValidSelection = Boolean(
      browserSelection
      && !browserSelection.isCollapsed
      && browserSelection.rangeCount > 0
      && browserSelection.toString().trim()
      && editable?.contains(browserSelection.anchorNode)
      && editable?.contains(browserSelection.focusNode),
    );
    if (
      !root
      || !surface
      || !editable
      || !toolbar
      || !hasValidSelection
    ) {
      if (keepToolbarForInteraction) return;
      dismissSelectionToolbar();
      return;
    }

    const range = browserSelection!.getRangeAt(0);
    const selectionRect = Array.from(range.getClientRects()).find(
      (rect) => rect.width > 0 || rect.height > 0,
    ) ?? range.getBoundingClientRect();
    const surfaceRect = surface.getBoundingClientRect();
    if (
      (selectionRect.width === 0 && selectionRect.height === 0)
      || selectionRect.bottom < surfaceRect.top
      || selectionRect.top > surfaceRect.bottom
    ) {
      if (keepToolbarForInteraction) return;
      dismissSelectionToolbar();
      return;
    }

    const toolbarRect = toolbar.getBoundingClientRect();
    const viewportAnchor = floatingToolbarAnchor({
      selectionRect,
      containerRect: surfaceRect,
      // The page may be zoomed or scaled. Rect dimensions match the fixed
      // toolbar's actual viewport size; offsetHeight can underestimate it and
      // let the toolbar overlap the selected line.
      toolbarWidth: toolbarRect.width || toolbar.offsetWidth,
      toolbarHeight: toolbarRect.height || toolbar.offsetHeight,
    });
    // Keep the toolbar in the scrolling surface's coordinate system. Desktop
    // Chromium otherwise resolves fixed descendants differently around named
    // containers and can shift most actions outside the clipped editor.
    const nextAnchor = {
      ...viewportAnchor,
      top: viewportAnchor.top - surfaceRect.top - surface.clientTop + surface.scrollTop,
      left: viewportAnchor.left - surfaceRect.left - surface.clientLeft + surface.scrollLeft,
    };
    setSelectionToolbar((current) => (
      current
      && current.top === nextAnchor.top
      && current.left === nextAnchor.left
      && current.maxWidth === nextAnchor.maxWidth
      && current.placement === nextAnchor.placement
        ? current
        : nextAnchor
    ));
  }, [dismissSelectionToolbar, readOnly]);

  const recordSelection = useCallback((showToolbar = true) => {
    const root = rootRef.current;
    const nextSelection = root ? selectedMarkdownParagraph(root, allowMultipleParagraphs) : null;
    if (
      !nextSelection
      && (
        toolbarInteractionRef.current
        ||
        isMarkdownToolbarInteractionTarget(document.activeElement)
        || isMarkdownToolbarDropdownOpen()
      )
    ) {
      return;
    }
    if ((nextSelection?.supported && !nextSelection.paragraphSelections?.length) || nextSelection?.internalReference) {
      referenceSelectionRef.current = nextSelection;
      const browserSelection = globalThis.getSelection();
      if (browserSelection?.rangeCount) {
        capturedSelectionRangeRef.current = browserSelection.getRangeAt(0).cloneRange();
      }
    } else {
      referenceSelectionRef.current = null;
      capturedSelectionRangeRef.current = null;
    }
    setSelection(nextSelection);
    if (!showToolbar) return;
    selectionToolbarDismissedRef.current = false;
    updateSelectionToolbar();
  }, [allowMultipleParagraphs, updateSelectionToolbar]);

  const cancelParagraphHover = useCallback(() => {
    if (paragraphHoverTimerRef.current !== undefined) {
      window.clearTimeout(paragraphHoverTimerRef.current);
      paragraphHoverTimerRef.current = undefined;
    }
    paragraphHoverTargetRef.current = null;
  }, []);

  const handleChatParagraphHover = useCallback((event: ReactMouseEvent<HTMLElement>) => {
    if (!chatPresentation || readOnly || toolbarInteractionRef.current) return;
    const root = rootRef.current;
    const editable = root?.querySelector<HTMLElement>(
      '.mdxeditor-root-contenteditable [contenteditable="true"]',
    );
    if (!editable) return;
    const editableRect = editable.getBoundingClientRect();
    const paragraph = Array.from(editable.querySelectorAll<HTMLElement>('p')).find((candidate) => {
      const rect = candidate.getBoundingClientRect();
      const inVerticalBand = event.clientY >= rect.top && event.clientY <= rect.bottom;
      const inLeadingGutter = event.clientX >= editableRect.left
        && event.clientX <= rect.left + 32;
      return inVerticalBand && inLeadingGutter;
    }) ?? null;
    if (!paragraph) {
      cancelParagraphHover();
      return;
    }
    if (paragraphHoverTargetRef.current === paragraph) return;
    cancelParagraphHover();
    paragraphHoverTargetRef.current = paragraph;
    paragraphHoverTimerRef.current = window.setTimeout(() => {
      paragraphHoverTimerRef.current = undefined;
      if (!paragraph.isConnected || paragraphHoverTargetRef.current !== paragraph) return;
      const range = document.createRange();
      range.selectNodeContents(paragraph);
      const browserSelection = globalThis.getSelection();
      browserSelection?.removeAllRanges();
      browserSelection?.addRange(range);
      recordSelection();
    }, CHAT_PARAGRAPH_HOVER_MS);
  }, [cancelParagraphHover, chatPresentation, readOnly, recordSelection]);

  useEffect(() => cancelParagraphHover, [cancelParagraphHover]);

  const editorTranslation = useCallback((
    key: string,
    defaultValue: string,
    interpolations?: Record<string, unknown>,
  ) => {
    if (key.startsWith('uploadImage.')) {
      return t(`chat.writerMarkdown.${key}`, { defaultValue, ...interpolations });
    }
    switch (key) {
      case 'dialogControls.save':
        return t('common.save');
      case 'dialogControls.cancel':
        return t('common.cancel');
      case 'toolbar.blockTypes.paragraph':
        return t('chat.writerMarkdown.blockTypes.paragraph');
      case 'toolbar.blockTypes.quote':
        return t('chat.writerMarkdown.blockTypes.quote');
      case 'toolbar.blockTypes.heading':
        return t('chat.writerMarkdown.blockTypes.heading', {
          level: interpolations?.level,
        });
      case 'toolbar.blockTypeSelect.selectBlockTypeTooltip':
        return t('chat.writerMarkdown.blockTypes.selectTooltip');
      case 'toolbar.blockTypeSelect.placeholder':
        return t('chat.writerMarkdown.blockTypes.placeholder');
      default:
        return defaultValue;
    }
  }, [t]);

  useEffect(() => {
    const handleSelectionChange = () => recordSelection(!selectionToolbarDismissedRef.current);
    document.addEventListener('selectionchange', handleSelectionChange);
    return () => document.removeEventListener('selectionchange', handleSelectionChange);
  }, [recordSelection]);

  useEffect(() => {
    const dismissOnOutsidePointerDown = (event: MouseEvent) => {
      const root = rootRef.current;
      const target = event.target instanceof Node ? event.target : null;
      const targetElement = target instanceof Element ? target : target?.parentElement;
      if (
        root
        && target
        && (
          root.contains(target)
          || targetElement?.closest('.mdxeditor-popup-container')
          || targetElement?.closest('.writer-markdown-editor__reference-dropdown')
        )
      ) return;
      dismissSelectionToolbar();
    };
    const dismissOnScroll = (event: Event) => {
      if (event.target instanceof Node && isMarkdownToolbarInteractionTarget(event.target)) return;
      const root = rootRef.current;
      const surface = root?.querySelector<HTMLElement>('.writer-markdown-editor__surface');
      if (event.target === surface || !root || !(event.target instanceof Node) || !root.contains(event.target)) {
        dismissSelectionToolbar();
      }
    };
    const dismissOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') dismissSelectionToolbar();
    };

    document.addEventListener('mousedown', dismissOnOutsidePointerDown, true);
    document.addEventListener('scroll', dismissOnScroll, true);
    window.addEventListener('resize', dismissSelectionToolbar);
    window.addEventListener('keydown', dismissOnEscape);
    return () => {
      document.removeEventListener('mousedown', dismissOnOutsidePointerDown, true);
      document.removeEventListener('scroll', dismissOnScroll, true);
      window.removeEventListener('resize', dismissSelectionToolbar);
      window.removeEventListener('keydown', dismissOnEscape);
    };
  }, [dismissSelectionToolbar]);

  useLayoutEffect(() => {
    const latestSource = latestSourceRef.current;
    if (
      sourceRevision === latestSource.revision
      && markdown === latestSource.markdown
    ) {
      staleSourceEchoRef.current = undefined;
      return;
    }
    // A save may resolve before its parent prop echo; ignore that exact stale
    // snapshot without blocking a later intentional history revision change.
    const staleSource = staleSourceEchoRef.current;
    if (
      staleSource
      && sourceRevision === staleSource.revision
      && markdown === staleSource.markdown
    ) return;
    staleSourceEchoRef.current = undefined;
    // A publication can advance the identity/version without changing the saved text.
    if (dirty && markdown === latestSource.markdown) {
      latestSourceRef.current = { markdown, revision: sourceRevision };
      setBaseRevision(sourceRevision);
      return;
    }
    // A pending remote revision must not replace the source paired with the
    // local editor's serialized baseline before the user resolves the conflict.
    if (dirty && richSourceRef.current === undefined && !sourceEditedRef.current) {
      richSourceRef.current = latestSource.markdown;
    }
    latestSourceRef.current = { markdown, revision: sourceRevision };

    if (dirty) {
      setPendingSource({ markdown, revision: sourceRevision });
      setConflict(true);
      return;
    }

    const normalizedMarkdown = normalizeMarkdownForMdxEditor(markdown, literalHtml);
    richSourceRef.current = undefined;
    sourceEditedRef.current = false;
    serializedBaselineRef.current = normalizedMarkdown.trim();
    if (normalizedMarkdown !== draftMarkdownRef.current) {
      replaceMarkdownSilently(normalizedMarkdown, true);
    }
    setBaseMarkdown(normalizedMarkdown);
    setAnchorSourceMarkdown(markdown);
    draftMarkdownRef.current = normalizedMarkdown;
    setDraftMarkdown(normalizedMarkdown);
    setBaseRevision(sourceRevision);
    setSaveError(undefined);
    setRenderErrorSource(undefined);
    setConflict(false);
    setPendingSource(undefined);
  }, [dirty, literalHtml, markdown, replaceMarkdownSilently, sourceRevision]);

  const persistMarkdown = useCallback(async (
    nextDraft: string,
    revisionBeforeSave: number,
    mode: MarkdownSaveMode = 'draft',
    numberingUpdate?: WriterNumberingUpdate,
  ): Promise<boolean> => {
    if (savingRef.current || permissionReadOnly || savePaused) return false;
    savingRef.current = true;
    savingDraftRef.current = nextDraft;
    setSaving(true);
    setSaveError(undefined);

    try {
      const sourceBeforeSave = latestSourceRef.current;
      const richSourceBeforeSave = richSourceRef.current;
      // Keep typing entirely under MDXEditor's control. Anchor repair belongs
      // at the persistence boundary so pressing Enter never reloads the whole
      // editor merely to restore hidden system metadata.
      // Recover the user's source before restoring system anchors. Otherwise
      // inserted anchor ids look like edits and can invalidate nearby mappings.
      const numberingOnly = numberingUpdate && !dirtyRef.current;
      const sourceDraft = numberingOnly
        ? sourceBeforeSave.markdown
        : serializedBaselineRef.current === undefined || sourceEditedRef.current ? nextDraft :
          preserveMarkdownSource(richSourceRef.current ?? sourceBeforeSave.markdown, serializedBaselineRef.current, nextDraft);
      const savedMarkdown = writerCheckpoints && !dirtyRef.current && mode === 'checkpoint' && !numberingUpdate
        ? sourceBeforeSave.markdown : writerMarkdownForSave(numberingOnly ? sourceDraft :
        protectWriterMarkdownAnchors(numberingDocument ?? sourceBeforeSave.markdown, sourceDraft, !literalHtml, true));
      const result = await onSave(savedMarkdown, revisionBeforeSave, mode, numberingUpdate);
      workingDraft.current = writerCheckpoints && mode === 'draft';
      const savedRevision = typeof result === 'number'
        ? result
        : result?.revision ?? revisionBeforeSave;
      const persistedMarkdown = typeof result === 'object'
        ? result.markdown
        : savedMarkdown;
      const backendMarkdown = normalizeMarkdownForMdxEditor(persistedMarkdown, literalHtml);
      // An unchanged save receipt confirms the current editor state. Reimporting
      // its source can discard transient empty paragraphs and move the caret.
      const acceptedDraft = persistedMarkdown === savedMarkdown ? nextDraft : backendMarkdown;
      const hasNewerDraft = draftMarkdownRef.current !== nextDraft;
      dirtyRef.current = hasNewerDraft;
      setBaseMarkdown(acceptedDraft);
      // Newer edits may have established a different source snapshot while
      // this request was pending. Preserve that editing baseline.
      if (!hasNewerDraft || richSourceRef.current === richSourceBeforeSave) {
        richSourceRef.current = undefined;
        serializedBaselineRef.current = persistedMarkdown === savedMarkdown ? nextDraft : backendMarkdown.trim();
      }
      if (!hasNewerDraft) {
        sourceEditedRef.current = false;
        if (acceptedDraft !== draftMarkdownRef.current) {
          replaceMarkdownSilently(acceptedDraft, persistedMarkdown !== savedMarkdown);
        }
        draftMarkdownRef.current = acceptedDraft;
        setDraftMarkdown(acceptedDraft);
      }
      setBaseRevision(savedRevision);
      setAnchorSourceMarkdown(persistedMarkdown);
      setRenderErrorSource(undefined);
      staleSourceEchoRef.current = { markdown, revision: sourceRevision };
      latestSourceRef.current = {
        markdown: persistedMarkdown,
        revision: savedRevision,
      };
      setPendingSource(undefined);
      setConflict(false);
      return true;
    } catch (error) {
      if (isRevisionConflict(error)) {
        // The version just rejected by the server is no longer a safe conflict
        // choice. Keep the local draft and request a fresh remote snapshot.
        setPendingSource((current) => (
          current?.revision === revisionBeforeSave ? undefined : current
        ));
      }
      setConflict(isRevisionConflict(error));
      setSaveError(
        isRevisionConflict(error)
          ? t('chat.writerMarkdown.revisionConflict')
          : t('chat.writerMarkdown.saveFailed'),
      );
      return false;
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  }, [literalHtml, markdown, sourceRevision, onSave, permissionReadOnly, savePaused, replaceMarkdownSilently, numberingDocument, t, writerCheckpoints]);

  const saveChanges = useCallback(async (mode: MarkdownSaveMode = 'draft'): Promise<boolean> => {
    if (!dirty || savingRef.current || permissionReadOnly) return false;
    return persistMarkdown(draftMarkdown, baseRevision, mode);
  }, [baseRevision, dirty, draftMarkdown, persistMarkdown, permissionReadOnly]);

  saveChangesRef.current = saveChanges;

  useEffect(() => {
    if (!dirty || readOnly) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ''; };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [dirty, readOnly]);

  useEffect(() => {
    if (!chatPresentation || readOnly) return undefined;
    const flush = () => {
      if (
        dirtyRef.current
        && !savingRef.current
        && !conflictRef.current
      ) {
        void saveChangesRef.current();
      }
    };
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'hidden') flush();
    };
    window.addEventListener('pagehide', flush);
    window.addEventListener('beforeunload', flush);
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      window.removeEventListener('pagehide', flush);
      window.removeEventListener('beforeunload', flush);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      flush();
    };
  }, [chatPresentation, readOnly]);

  useEffect(() => {
    if (autoSaveTimerRef.current !== undefined) {
      window.clearTimeout(autoSaveTimerRef.current);
      autoSaveTimerRef.current = undefined;
    }
    if (pageManaged || !dirty || readOnly || savePaused || saving || saveError || conflict) return undefined;

    autoSaveTimerRef.current = window.setTimeout(() => {
      autoSaveTimerRef.current = undefined;
      void saveChangesRef.current();
    }, MARKDOWN_AUTOSAVE_IDLE_MS);

    return () => {
      if (autoSaveTimerRef.current !== undefined) {
        window.clearTimeout(autoSaveTimerRef.current);
        autoSaveTimerRef.current = undefined;
      }
    };
  }, [pageManaged, conflict, dirty, draftMarkdown, readOnly, savePaused, saveError, saving]);

  const useRemoteVersion = () => {
    if (!pendingSource || savingRef.current) return;
    const nextMarkdown = normalizeMarkdownForMdxEditor(pendingSource.markdown, literalHtml);
    richSourceRef.current = undefined;
    sourceEditedRef.current = false;
    serializedBaselineRef.current = nextMarkdown.trim();
    replaceMarkdownSilently(nextMarkdown, true);
    draftMarkdownRef.current = nextMarkdown;
    setDraftMarkdown(nextMarkdown);
    setBaseMarkdown(nextMarkdown);
    setBaseRevision(pendingSource.revision);
    setAnchorSourceMarkdown(pendingSource.markdown);
    setPendingSource(undefined);
    setConflict(false);
    setSaveError(undefined);
    setRenderErrorSource(undefined);
  };

  const saveLocalVersion = () => {
    if (!pendingSource || savingRef.current) return;
    void persistMarkdown(draftMarkdownRef.current, pendingSource.revision);
  };

  const handleMarkdownChange = useCallback((
    nextDraft: string,
    initialMarkdownNormalize = false,
    groups = documentImageGroups(draftMarkdownRef.current),
  ) => {
    nextDraft = imageGroupMarkdown(nextDraft, groups);
    if (initialMarkdownNormalize) {
      if (!dirtyRef.current) serializedBaselineRef.current = nextDraft;
      return;
    }
    draftMarkdownRef.current = nextDraft;
    setDraftMarkdown(nextDraft);
    if (!conflictRef.current) setSaveError(undefined);
  }, []);

  useEffect(() => {
    if (!editingKey || readOnly) return undefined;
    setEditing(editingKey, dirty);
    return () => setEditing(editingKey, false);
  }, [dirty, editingKey, readOnly, setEditing]);

  useEffect(() => {
    if (!editingKey || !registerSnapshot) return undefined;
    return registerSnapshot(editingKey, () => copySnapshotRef.current);
  }, [editingKey, registerSnapshot]);

  const flushMarkdown = useCallback(async () => {
    if (permissionReadOnly) return true;
    while (savingRef.current) await new Promise<void>(resolve => window.setTimeout(resolve, 40));
    if (conflictRef.current) return false;
    if (dirtyRef.current) return saveChangesRef.current('checkpoint');
    if (!workingDraft.current) return true;
    return persistMarkdown(draftMarkdownRef.current, latestSourceRef.current.revision, 'checkpoint');
  }, [persistMarkdown, permissionReadOnly]);
  const flushRef = useRef(flushMarkdown);
  flushRef.current = flushMarkdown;
  useEffect(() => editingKey ? registerFlush(editingKey, () => flushRef.current()) : undefined, [editingKey, registerFlush]);
  useWriterCheckpoint(writerCheckpoints && !permissionReadOnly, draftMarkdown, dirty || initialWorkingDraft && workingDraft.current, rootRef, flushMarkdown);

  const toggleEditingRef = useRef<() => Promise<void>>();
  toggleEditingRef.current = async () => {
    if (editing) {
      setExiting(true);
      try {
        if (!await flushMarkdown() || dirtyRef.current) return;
      } finally {
        setExiting(false);
      }
    } else {
      onBrowse?.();
    }
    dismissSelectionToolbar();
    setEditorMode('rich');
    setDocumentEditing(!editing);
  };

  const editLabel = t(editing ? 'chat.writerMarkdown.exitEditing' : 'chat.slots.editText');
  const editDisabled = exiting || rewriteDialogOpen || Boolean(rewritePreview);
  useEffect(() => {
    if (permissionReadOnly) return;
    return registerFooterAction(`markdown-edit:${outlineId}`, {
      label: editLabel,
      disabled: editDisabled,
      onClick: () => { void toggleEditingRef.current?.(); },
    });
  }, [permissionReadOnly, registerFooterAction, outlineId, editLabel, editDisabled]);

  useEffect(() => {
    if (!editingKey || !onDownload || !tabActive) return undefined;
    return registerFooterAction(editingKey, {
      label: t('chat.slots.download'),
      order: 10,
      tone: 'secondary',
      icon: 'download',
      onClick: onDownload,
    });
  }, [editingKey, onDownload, registerFooterAction, t, tabActive]);

  const batchPreview = (rewritePreview?.preview.results?.length ?? 0) > 1;
  const currentRewriteMarkdown = useCallback(() => dirtyRef.current
      ? preserveMarkdownSource(richSourceRef.current ?? anchorSourceMarkdown, serializedBaselineRef.current ?? draftMarkdownRef.current, copySnapshotRef.current)
      : anchorSourceMarkdown, [anchorSourceMarkdown]);
  useLayoutEffect(() => {
    if (!batchPreview || !rewritePreview || !rootRef.current || rewritePreview.sourceMarkdown === undefined) { setBatchTargets([]); return; }
    const root = rootRef.current;
    setBatchTargets((rewritePreview.preview.results ?? []).map((result, index) => {
      if (rewritePreview.paragraphs?.[index]?.isConnected) return rewritePreview.paragraphs[index];
      try {
        const current = currentRewriteMarkdown();
        const [range] = mapMarkdownRewriteRanges(rewritePreview.sourceMarkdown!, current, { ...rewritePreview.preview, results: [result] });
        return markdownParagraphAtRange(root, current, range.start, range.end);
      } catch { return null; }
    }));
  }, [batchPreview, rewritePreview, draftMarkdown, currentRewriteMarkdown, editorMode, rewriteLayer]);
  const invalidRewriteIndices = (rewritePreview?.preview.results ?? []).flatMap((result, index) => {
    if (!rewritePreview || rewritePreview.sourceMarkdown === undefined) return [];
    try { mapMarkdownRewriteRanges(rewritePreview.sourceMarkdown, currentRewriteMarkdown(), { ...rewritePreview.preview, results: [result] }); return []; }
    catch { return [index]; }
  });
  const applyBatchPreview = async (indices: number[]) => {
    if (!rewritePreview || rewritePreview.sourceMarkdown === undefined || readOnly || savingRef.current || conflictRef.current || pendingSource) throw new Error('rewrite unavailable');
    const merged = mergeMarkdownRewrite(rewritePreview.sourceMarkdown, currentRewriteMarkdown(), {
      ...rewritePreview.preview, results: indices.map(index => rewritePreview.preview.results![index]),
    });
    sourceEditedRef.current = true;
    richSourceRef.current = merged;
    const nextDraft = normalizeMarkdownForMdxEditor(merged, literalHtml);
    replaceMarkdownSilently(nextDraft, true);
    draftMarkdownRef.current = nextDraft;
    // The checkpoint starts before React renders the accepted edits.
    dirtyRef.current = nextDraft !== anchorSourceMarkdown;
    setDraftMarkdown(nextDraft);
    // The existing save path retains typing that happens while this request runs.
    void persistMarkdown(draftMarkdownRef.current, latestSourceRef.current.revision, 'checkpoint');
  };

  const showPolishAction = Boolean(onRewriteSelection || rewriteUnavailableReason);
  const polishDisabled = !onRewriteSelection
    || !selection?.supported
    || (dirty && !chatPresentation)
    || saving
    || conflict
    || Boolean(rewriteUnavailableReason);
  const polishTitle = !selection?.supported
    ? t(allowMultipleParagraphs ? 'chat.artifactRewrite.paragraphsHint' : 'chat.artifactRewrite.singleParagraphHint')
    : dirty
      ? t('chat.artifactRewrite.saveFirstHint')
      : rewriteUnavailableReason ?? t('chat.artifactRewrite.action');
  useEffect(() => {
    if (!rewriteDialogOpen) {
      pinnedRewriteRangeRef.current = null;
      setRewriteSelectionPinned(false);
    }
  }, [rewriteDialogOpen]);
  const getPinnedRewriteRange = useCallback((): Range | null => {
    const range = pinnedRewriteRangeRef.current;
    if (!range) return null;
    try {
      return range.cloneRange();
    } catch {
      return null;
    }
  }, []);
  const requestPolish = useCallback(async () => {
    if (polishDisabled || !selection || !onRewriteSelection) return;
    if (dirtyRef.current && chatPresentation) {
      const saved = await saveChangesRef.current();
      if (!saved) return;
    }
    const browserSelection = globalThis.getSelection();
    if (browserSelection?.rangeCount && !browserSelection.isCollapsed) {
      pinnedRewriteRangeRef.current = browserSelection.getRangeAt(0).cloneRange();
    } else {
      const capturedRange = capturedSelectionRangeRef.current;
      pinnedRewriteRangeRef.current = capturedRange ? capturedRange.cloneRange() : null;
    }
    setRewriteSelectionPinned(Boolean(pinnedRewriteRangeRef.current));
    try {
      if (selection.paragraphSelections?.length) {
        const sourceRanges = selection.paragraphSelections.map((item)=>markdownSelectionRange(latestSourceRef.current.markdown,item));
        onRewriteSelection({...selection,sourceRanges});
      } else {
      const sourceRange = markdownSelectionRange(latestSourceRef.current.markdown, {
        selectedText: selection.text, paragraph: selection.paragraph, startOffset: selection.startOffset,
      });
      onRewriteSelection({ ...selection, sourceRange });
      }
    } catch {
      setSaveError(t('chat.writerSource.selectionMappingFailed'));
      setRewriteSelectionPinned(false);
      return;
    }
    dismissSelectionToolbar();
  }, [chatPresentation, dismissSelectionToolbar, onRewriteSelection, polishDisabled, selection, t]);
  const citeSelection = useCallback(() => {
    const text = selection?.text.trim();
    if (!text || !onCiteSelection) return;
    onCiteSelection(text);
    globalThis.getSelection()?.removeAllRanges();
    dismissSelectionToolbar();
  }, [dismissSelectionToolbar, onCiteSelection, selection]);
  const numberingNodeId = numberingMenu?.anchorId.slice('block-'.length);
  const currentMarkdownNumbering = numberingNodeId
    ? numbering?.entries[numberingNodeId]
    : undefined;
  const markdownNumberingMode: WriterHeadingNumberingMode =
    currentMarkdownNumbering?.mode ?? 'ordered';
  const orderedMarkdownNumberingStyle = numbering?.ordered_style ?? 'hierarchical';
  const applyMarkdownNumbering = (update: WriterNumberingUpdate) => {
    if (!numberingMenu || readOnly || savingRef.current || conflictRef.current) return;
    void persistMarkdown(draftMarkdownRef.current, baseRevision, 'draft', update);
  };
  const removableReferenceMarkdown = useMemo(() => {
    if (!selection) return null;
    const nextMarkdown = removeWriterMarkdownInternalReference(
      draftMarkdown,
      selection.paragraph?.textContent ?? '',
      selection.startOffset ?? -1,
      selection.text,
      selection.internalReference,
    );
    return nextMarkdown === draftMarkdown ? null : nextMarkdown;
  }, [draftMarkdown, selection]);
  const referenceDisabled = readOnly
    || !selection?.supported || Boolean(selection.paragraphSelections?.length)
    || selection?.paragraph?.tagName !== 'P' || Boolean(selection.paragraph?.closest('li'))
    || saving
    || conflict
    || Boolean(removableReferenceMarkdown)
    || referenceTargets.length === 0;
  const removeReferenceDisabled = readOnly
    || saving
    || conflict
    || !removableReferenceMarkdown;
  const persistReferenceEdit = useCallback((
    nextDraft: string,
    selectionToRestore: MarkdownSelection,
  ) => {
    const editor = editorRef.current;
    if (!editor) return;
    const root = rootRef.current;
    const surface = root?.querySelector<HTMLElement>('.writer-markdown-editor__surface');
    const scrollTop = surface?.scrollTop;
    const restorePoint = root
      ? markdownSelectionRestorePoint(root, selectionToRestore)
      : null;
    editor.setMarkdown(stripImageGroupMarkdown(nextDraft));
    window.requestAnimationFrame(() => {
      if (root && restorePoint) restoreMarkdownSelection(root, restorePoint);
      if (surface && scrollTop !== undefined) surface.scrollTop = scrollTop;
      draftMarkdownRef.current = nextDraft;
      setDraftMarkdown(nextDraft);
      void persistMarkdown(nextDraft, baseRevision);
    });
    dismissSelectionToolbar();
  }, [baseRevision, dismissSelectionToolbar, persistMarkdown]);
  const applyCrossReference = useCallback((anchorId: string) => {
    const editor = editorRef.current;
    const referenceSelection = referenceSelectionRef.current;
    if (
      !editor
      || !referenceSelection?.supported || Boolean(referenceSelection.paragraphSelections?.length)
      || !anchorId
      || savingRef.current
      || conflictRef.current
      || readOnly
    ) return;
    const currentMarkdown = imageGroupMarkdown(normalizeMarkdownForMdxEditor(editor.getMarkdown(), literalHtml), documentImageGroups(draftMarkdownRef.current));
    const paragraphText = referenceSelection.paragraph?.textContent ?? '';
    const nextDraft = applyWriterMarkdownInternalReference(
      currentMarkdown,
      paragraphText,
      referenceSelection.startOffset ?? -1,
      referenceSelection.text,
      anchorId,
    );
    if (nextDraft === currentMarkdown) return;
    persistReferenceEdit(nextDraft, referenceSelection);
  }, [persistReferenceEdit, readOnly]);

  const removeCrossReference = useCallback(() => {
    const editor = editorRef.current;
    const referenceSelection = referenceSelectionRef.current ?? selection;
    if (
      !editor
      || !referenceSelection
      || Boolean(referenceSelection.paragraphSelections?.length)
      || (!referenceSelection.supported && !referenceSelection.internalReference)
      || savingRef.current
      || conflictRef.current
      || readOnly
    ) return;
    const currentMarkdown = imageGroupMarkdown(normalizeMarkdownForMdxEditor(editor.getMarkdown(), literalHtml), documentImageGroups(draftMarkdownRef.current));
    const nextDraft = removeWriterMarkdownInternalReference(
      currentMarkdown,
      referenceSelection.paragraph?.textContent ?? '',
      referenceSelection.startOffset ?? -1,
      referenceSelection.text,
      referenceSelection.internalReference,
    );
    if (nextDraft === currentMarkdown) return;
    persistReferenceEdit(nextDraft, referenceSelection);
  }, [persistReferenceEdit, readOnly, selection]);

  const scrollToMarkdownTarget = useCallback((target: HTMLElement | null) => {
    const surface = rootRef.current?.querySelector<HTMLElement>(
      '.writer-markdown-editor__surface',
    );
    if (!surface || !target) return;
    revealMarkdownSection.current?.(target);
    // Workflow flow layouts delegate scrolling to the tab or composite grid;
    // dedicated document workspaces keep it inside the editor.
    let scrollContainer: HTMLElement | null = surface;
    while (scrollContainer) {
      if (/^(auto|scroll)$/.test(getComputedStyle(scrollContainer).overflowY)
        && scrollContainer.scrollHeight > scrollContainer.clientHeight + 1) break;
      scrollContainer = scrollContainer.parentElement;
    }
    if (!scrollContainer) return;
    const containerRect = scrollContainer.getBoundingClientRect();
    const targetRect = target.getBoundingClientRect();
    const reduceMotion = globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
    scrollContainer.scrollTo({
      top: Math.max(
        0,
        scrollContainer.scrollTop + targetRect.top - containerRect.top - scrollContainer.clientTop - 8,
      ),
      behavior: reduceMotion ? 'auto' : 'smooth',
    });
  }, [revealMarkdownSection]);

  const navigateToOutlineItem = useCallback((anchorId: string) => {
    const target = Array.from(
      rootRef.current?.querySelectorAll<HTMLElement>('[id]') ?? [],
    ).find((element) => element.id === anchorId) ?? null;
    if (!target) {
      void message.warning(t('chat.writerIR.referenceTargetMissing'));
      return;
    }
    scrollToMarkdownTarget(target);
  }, [scrollToMarkdownTarget, t]);

  const navigateToDocumentTitle = useCallback(() => {
    const target = rootRef.current?.querySelector<HTMLElement>(
      '.mdxeditor-root-contenteditable h1, .mdxeditor-root-contenteditable h2, '
      + '.mdxeditor-root-contenteditable h3, .mdxeditor-root-contenteditable h4, '
      + '.mdxeditor-root-contenteditable h5, .mdxeditor-root-contenteditable h6',
    ) ?? null;
    scrollToMarkdownTarget(target);
  }, [scrollToMarkdownTarget]);

  const showSourceReferencePopover = useCallback((link: HTMLAnchorElement) => {
    const source = sourceReferenceMap.get(sourceReferenceId(link));
    if (!source) return;
    const rect = link.getBoundingClientRect();
    const placement = rect.bottom + 120 <= window.innerHeight ? 'bottom' : 'top';
    const popoverHalfWidth = Math.min(180, Math.max(0, (window.innerWidth - 32) / 2));
    setSourceReferencePopover({
      source,
      left: Math.min(
        Math.max(rect.left + rect.width / 2, 16 + popoverHalfWidth),
        window.innerWidth - 16 - popoverHalfWidth,
      ),
      top: placement === 'bottom' ? rect.bottom + 8 : rect.top - 8,
      placement,
    });
  }, [sourceReferenceMap]);

  const selectionToolbarStyle = selectionToolbar
    ? {
      '--writer-markdown-selection-toolbar-top': `${selectionToolbar.top}px`,
      '--writer-markdown-selection-toolbar-left': `${selectionToolbar.left}px`,
      '--writer-markdown-selection-toolbar-max-width': `${selectionToolbar.maxWidth}px`,
      '--writer-markdown-empty-heading-level': JSON.stringify(emptyHeadingLevel),
    } as CSSProperties
    : undefined;
  const editorStyle: CSSProperties | undefined = selectionToolbarStyle || maxHeight !== undefined
    ? { ...selectionToolbarStyle, ...(maxHeight !== undefined ? { '--writer-markdown-max-height': `${maxHeight}px` } : {}) } as CSSProperties
    : undefined;

  let sourcePreview: string | undefined;
  if (editorMode === 'source') {
    try {
      sourcePreview = dirty ? writerMarkdownForSave(preserveMarkdownSource(
        richSourceRef.current ?? anchorSourceMarkdown,
        serializedBaselineRef.current ?? draftMarkdown,
        draftMarkdown,
      )) : anchorSourceMarkdown;
    } catch {
      // Keep the rich draft mounted and recoverable if safe source mapping fails.
      // The save path reports the failure and offers retry without writing it back.
      sourcePreview = undefined;
    }
  }

  return (
    <section
      className={`writer-markdown-editor writer-markdown-editor--width-${pageWidth}${
        outlineOpen && hasOutline ? ' writer-markdown-editor--outline-open' : ''
      }${
        !chatPresentation && !hasOutline ? ' writer-markdown-editor--no-outline' : ''
      }${
        selectionToolbar ? ' writer-markdown-editor--selection-toolbar-visible' : ''
      }${
        emptyHeadingLevel ? ' writer-markdown-editor--empty-heading-toolbar' : ''
      }${
        !readOnly ? ' writer-markdown-editor--editable' : ''
      }${chatPresentation ? ' writer-markdown-editor--chat' : ''}`}
      aria-label={t('chat.writerMarkdown.documentRegion')}
      ref={rootRef}
      style={editorStyle}
      onBlurCapture={() => {
        if (!chatPresentation || readOnly) return;
        window.setTimeout(() => {
          const root = rootRef.current;
          if (!root?.contains(document.activeElement)) {
            void saveChangesRef.current();
          }
        }, 0);
      }}
      onMouseDownCapture={(event) => {
        const target = event.target instanceof Element ? event.target : null;
        if (target?.closest('[data-writer-numbering-control]')) {
          event.preventDefault();
          event.stopPropagation();
          return;
        }
        if (target?.closest('.mdxeditor-toolbar')) {
          // Browsers dispatch selectionchange before toolbar focus/click. Keep
          // the editor selection alive until MDXEditor has applied its command.
          toolbarInteractionRef.current = true;
        }
        if (chatPresentation && onOpenSourceReference && sourceReferenceLink(event.target)) {
          event.preventDefault();
          event.stopPropagation();
          return;
        }
        if (!internalWriterReferenceLink(event.target)) return;
        event.preventDefault();
        event.stopPropagation();
      }}
      onMouseOverCapture={(event) => {
        setHoveredNumberingId(unorderedHeadingAnchor(event.target));
        if (!chatPresentation) return;
        const sourceLink = sourceReferenceLink(event.target);
        if (sourceLink) showSourceReferencePopover(sourceLink);
      }}
      onMouseOutCapture={(event) => {
        setHoveredNumberingId(unorderedHeadingAnchor(event.relatedTarget));
        if (!sourceReferenceLink(event.target)) return;
        const nextTarget = event.relatedTarget;
        if (nextTarget instanceof Node && sourceReferenceLink(nextTarget)) return;
        setSourceReferencePopover(null);
      }}
      onClickCapture={(event) => {
        const target = event.target instanceof Element ? event.target : null;
        const numberingControl = target?.closest<HTMLElement>('[data-writer-numbering-control]');
        if (numberingControl) {
          event.preventDefault();
          event.stopPropagation();
          const rect = numberingControl.getBoundingClientRect();
          setNumberingMenu({
            anchorId: numberingControl.dataset.writerNumberingControl!,
            x: rect.right,
            y: rect.bottom,
          });
          return;
        }
        if (target?.closest('.mdxeditor-toolbar')) {
          window.setTimeout(() => {
            toolbarInteractionRef.current = false;
          }, 0);
        }
        const sourceLink = chatPresentation ? sourceReferenceLink(event.target) : null;
        if (sourceLink && onOpenSourceReference) {
          event.preventDefault();
          event.stopPropagation();
          const citationId = sourceReferenceId(sourceLink);
          if (citationId) onOpenSourceReference(citationId);
          return;
        }
        const link = internalWriterReferenceLink(event.target);
        const heading = target?.closest<HTMLElement>('h1, h2, h3, h4, h5, h6');
        if (!readOnly && heading && /^h[2-6]$/i.test(heading.tagName)) {
          const rawAnchorId = heading.dataset.writerSystemAnchor === 'true'
            ? heading.id
            : heading.id || heading.dataset.writerSystemAnchor || '';
          const anchorId = rawAnchorId.startsWith('block-')
            ? rawAnchorId
            : rawAnchorId ? `block-${rawAnchorId}` : '';
          const numberingMarker = markdownNumberingMarkerClicked(heading, event.clientX);
          if (anchorId && numberingMarker) {
            event.preventDefault();
            event.stopPropagation();
            setNumberingMenu({
              anchorId,
              x: event.clientX,
              y: event.clientY,
            });
            return;
          }
        }
        if (!link) return;
        event.preventDefault();
        event.stopPropagation();
        const browserSelection = globalThis.getSelection();
        if (
          browserSelection
          && !browserSelection.isCollapsed
          && (
            link.contains(browserSelection.anchorNode)
            || link.contains(browserSelection.focusNode)
          )
        ) {
          recordSelection();
          return;
        }
        const anchorId = decodeURIComponent(link.hash.slice(1));
        navigateToOutlineItem(anchorId);
      }}
      onMouseDown={(event) => {
        const target = event.target instanceof Element ? event.target : null;
        if (target?.closest('.mdxeditor-toolbar')) {
          event.preventDefault();
        }
      }}
      onMouseUp={() => recordSelection()}
      onMouseMove={handleChatParagraphHover}
      onMouseLeave={(event) => {
        setSourceReferencePopover(null);
        const nextTarget = event.relatedTarget;
        if (!(nextTarget instanceof Node) || !event.currentTarget.contains(nextTarget)) {
          cancelParagraphHover();
        }
      }}
      onKeyUp={(event) => {
        if (event.key !== 'Escape') recordSelection();
      }}
      onKeyDownCapture={(event) => {
        const target = event.target instanceof Element ? event.target : null;
        if (event.altKey && event.key === 'Enter') {
          const anchor = window.getSelection()?.anchorNode;
          const element = anchor instanceof Element ? anchor : anchor?.parentElement;
          const anchorId = element?.closest('h2, h3, h4, h5, h6')?.id;
          const control = Array.from(rootRef.current?.querySelectorAll<HTMLButtonElement>(
            '[data-writer-numbering-control]',
          ) ?? []).find((candidate) => candidate.dataset.writerNumberingControl === anchorId);
          if (control) {
            event.preventDefault();
            event.stopPropagation();
            control.focus();
            control.click();
            return;
          }
        }
        if (target?.closest('[data-writer-numbering-control]') && event.key !== 'Escape') {
          // Let the native button handle Enter/Space without editing the heading.
          event.stopPropagation();
          return;
        }
        if (!chatPresentation || !onOpenSourceReference) return;
        if (event.key !== 'Enter' && event.key !== ' ') return;
        const sourceLink = sourceReferenceLink(event.target);
        if (!sourceLink) return;
        event.preventDefault();
        event.stopPropagation();
        const citationId = sourceReferenceId(sourceLink);
        if (citationId) onOpenSourceReference(citationId);
      }}
    >
      {/* Keep controls outside the editable DOM so Lexical preserves them and Markdown stays clean. */}
      {numberingControlHost && createPortal(numberingControls.map(({ anchorId, top, left, width }) => (
        <button
          key={anchorId}
          type='button'
          className='writer-markdown-editor__numbering-control'
          data-writer-numbering-control={anchorId}
          data-visible={hoveredNumberingId === anchorId}
          style={{ top, left, width }}
          title={`${t('chat.writerIR.numberingSettings')} (Alt+Enter)`}
          aria-label={t('chat.writerIR.numberingSettings')}
          aria-haspopup='dialog'
          aria-keyshortcuts='Alt+Enter'
          aria-expanded={numberingMenu?.anchorId === anchorId}
        >
          <DownOutlined aria-hidden />
        </button>
      )), numberingControlHost)}
      {numberingMenu && (
        <WriterHeadingNumberingMenu
          x={numberingMenu.x}
          y={numberingMenu.y}
          targetId={numberingNodeId ?? ''}
          mode={markdownNumberingMode}
          orderedStyle={orderedMarkdownNumberingStyle}
          restart={Boolean(currentMarkdownNumbering?.restart)}
          disabled={readOnly || saving || conflict}
          onApply={applyMarkdownNumbering}
          onClose={() => setNumberingMenu(null)}
        />
      )}
      {sourceReferencePopover && (
        <div
          id={sourceReferencePopoverId}
          className='writer-markdown-editor__source-popover'
          data-placement={sourceReferencePopover.placement}
          role='tooltip'
          style={{
            left: sourceReferencePopover.left,
            top: sourceReferencePopover.top,
          }}
        >
          <div className='writer-markdown-editor__source-popover-heading'>
            <span
              className='writer-markdown-editor__source-popover-icon'
              data-has-icon={Boolean(sourceReferencePopover.source.faviconUrl)}
              style={sourceReferencePopover.source.faviconUrl
                ? {
                  '--writer-source-popover-icon':
                    `url("${sourceReferencePopover.source.faviconUrl}")`,
                } as CSSProperties
                : undefined}
              aria-hidden='true'
            >
              {sourceReferencePopover.source.label.slice(0, 1).toUpperCase()}
            </span>
            <strong>{sourceReferencePopover.source.title}</strong>
          </div>
          <span className='writer-markdown-editor__source-popover-link'>
            {sourceReferencePopover.source.href}
          </span>
        </div>
      )}
      {conflict && (
        <div className='writer-markdown-editor__notice writer-markdown-editor__notice--warning' role='alert'>
          <span>{t('chat.writerMarkdown.externalUpdate')}</span>
          {pendingSource && !readOnly && (
            <>
              <button
                type='button'
                className='workflow-slot__file-action-btn'
                onClick={saveLocalVersion}
                disabled={saving}
              >
                {t('chat.writerMarkdown.saveLocalVersion')}
              </button>
              <button
                type='button'
                className='workflow-slot__file-action-btn'
                onClick={useRemoteVersion}
                disabled={saving}
              >
                {t('chat.writerMarkdown.useRemoteVersion')}
              </button>
            </>
          )}
          {onRefresh && (
            <button
              type='button'
              className='workflow-slot__file-action-btn'
              onClick={onRefresh}
              disabled={saving}
            >
              {t('common.refresh')}
            </button>
          )}
        </div>
      )}

      {saveError && (
        <div className='writer-markdown-editor__notice writer-markdown-editor__notice--error' role='alert'>
          <span>{saveError}</span>
          {!conflict && (
            <button
              type='button'
              className='workflow-slot__file-action-btn'
              onClick={() => void saveChanges()}
              disabled={saving || !dirty}
            >
              {t('common.retry')}
            </button>
          )}
        </div>
      )}

      <div className='writer-markdown-editor__document-layout'>
        {!chatPresentation && hasOutline && <aside
          className='writer-markdown-editor__outline-rail'
          id={outlineId}
          hidden={!outlineOpen}
          onClick={(event) => event.stopPropagation()}
        >
          {outlineOpen && (
            <nav
              className='writer-markdown-editor__outline'
              aria-label={t('chat.writerIR.outline')}
            >
              <button
                type='button'
                className='writer-markdown-editor__outline-toggle'
                title={t('chat.writerIR.collapseOutline')}
                aria-label={t('chat.writerIR.collapseOutline')}
                aria-controls={outlineId}
                aria-expanded='true'
                onClick={() => setOutlineOpen(false)}
              >
                <MenuFoldOutlined aria-hidden />
              </button>
              {markdownOutline.title && (
                <button
                  type='button'
                  className='writer-markdown-editor__outline-document-link'
                  title={markdownOutline.title}
                  aria-label={t('chat.writerIR.jumpToHeading', {
                    title: markdownOutline.title,
                  })}
                  onClick={navigateToDocumentTitle}
                >
                  {markdownOutline.title}
                </button>
              )}
              {markdownOutline.items.length > 0 ? (
                <ol className='writer-markdown-editor__outline-list'>
                  {markdownOutline.items.map((item) => {
                    const nodeId = item.anchorId.slice('block-'.length);
                    const numberingLabel = numbering?.entries[nodeId]?.label;
                    const displayLabel = numberingLabel
                      ? `${numberingLabel} ${item.label}`
                      : item.label;
                    return (
                      <li key={item.anchorId}>
                        <button
                          type='button'
                          className={
                            `writer-markdown-editor__outline-link `
                            + `writer-markdown-editor__outline-link--level-${
                              Math.max(1, item.level - outlineBaseLevel + 1)
                            }`
                          }
                          title={displayLabel}
                          aria-label={t('chat.writerIR.jumpToHeading', { title: displayLabel })}
                          onClick={() => navigateToOutlineItem(item.anchorId)}
                        >
                          {numberingLabel && (
                            <span className='writer-markdown-editor__outline-number'>
                              {numberingLabel}
                            </span>
                          )}
                          <span>{item.label}</span>
                        </button>
                      </li>
                    );
                  })}
                </ol>
              ) : (
                <div className='writer-markdown-editor__outline-empty' role='status'>
                  {t('chat.writerIR.noHeadings')}
                </div>
              )}
            </nav>
          )}
        </aside>}
        <div className={`writer-markdown-editor__main${editorMode !== 'rich' ? ' writer-markdown-editor__main--source' : ''}`}>
          <div className='writer-document-toolbar'>
            {!chatPresentation && hasOutline && !outlineOpen && (
              <button
                type='button'
                className='writer-markdown-editor__outline-toggle writer-markdown-editor__outline-toggle--collapsed'
                title={t('chat.writerIR.expandOutline')}
                aria-label={t('chat.writerIR.expandOutline')}
                aria-controls={outlineId}
                aria-expanded='false'
                onClick={(event) => { event.stopPropagation(); setOutlineOpen(true); }}
              >
                <MenuUnfoldOutlined aria-hidden />
              </button>
            )}
            <span role='status' aria-live='polite'>{permissionReadOnly ? t('chat.writerMarkdown.readOnly') : saveError ? t('chat.writerMarkdown.saveFailed') : savePaused && dirty ? t('chat.writerLocal.publishingPendingSave') : saving ? t(draftMarkdown !== savingDraftRef.current ? 'chat.writerIR.savingWithEdits' : 'chat.writerIR.saving') : dirty ? t('chat.writerLocal.pendingSave') : editing ? t('chat.writerMarkdown.saved') : null}</span>
            {toolbarActions}
            <WriterDocumentOptions width={pageWidth} onWidth={setPageWidth} sourceMode={editorMode === 'source'}
              onSourceMode={() => setEditorMode(editorMode === 'rich' ? 'source' : 'rich')} />
          </div>
          {editorMode === 'source' && (sourcePreview === undefined
            ? <div className='writer-markdown-editor__notice writer-markdown-editor__notice--error' role='alert'>
              {t('chat.writerMarkdown.saveFailed')}
            </div>
            : <textarea className='writer-source-input' aria-label={t('chat.writerSource.source')} readOnly value={sourcePreview} />)}
          {renderErrorSource !== undefined ? (
            <div
              className='writer-markdown-editor__parse-fallback'
              role='alert'
            >
              <span className='writer-markdown-editor__parse-fallback-message'>
                {t('chat.writerMarkdown.renderFallback')}
              </span>
              <button type='button' onClick={() => setEditorMode('source')}>{t('chat.writerSource.source')}</button>
              <pre>{renderErrorSource}</pre>
            </div>
          ) : <WriterCodeDisplayContext.Provider value={codeDisplayLanguages}><WriterImageGroupContext.Provider value={{
            groups: documentImageGroups(draftMarkdown),
            onChange: groups => handleMarkdownChange(editorRef.current!.getMarkdown(), false, groups),
          }}><MDXEditor
            key={legacyPreview}
            ref={editorRef}
            className='writer-markdown-editor__surface'
            contentEditableClassName='writer-markdown-editor__content'
            markdown={stripImageGroupMarkdown(normalizeMarkdownForMdxEditor(legacyPreview ?? draftMarkdown, literalHtml))}
            translation={editorTranslation}
            readOnly={readOnly}
            onChange={showingLegacyPreview ? undefined : handleMarkdownChange}
            suppressHtmlProcessing
            onError={({ source }: { source: string }) => { setRenderErrorSource(source); }}
            plugins={[
              headingsPlugin(),
              writerEmptyHeadingPlugin(),
              writerColorPlugin(),
              writerLocalSourcePlugin(),
              listsPlugin(),
              writerListNumberingPlugin(),
              quotePlugin(),
              thematicBreakPlugin(),
              // Auto-link transforms run after the import baseline and otherwise
              // turn untouched bare URLs into apparent user edits on first input.
              linkPlugin({ disableAutoLink: true }),
              linkDialogPlugin(),
              tablePlugin(),
              frontmatterPlugin(),
              writerImageGroupPlugin(),
              jsxPlugin({
                jsxComponentDescriptors: [{
                  name: 'a',
                  kind: 'flow',
                  props: [{ name: 'id', type: 'string' }],
                  hasChildren: true,
                  Editor: WriterAnchorEditor,
                }],
              }),
              imagePlugin({
                disableImageSettingsButton,
                imagePreviewHandler: resolveImageUrl ?? resolveMarkdownImageUrlAsync,
              }),
              writerImageDownloadPlugin({ onDownload: onDownloadImage }),
              codeBlockPlugin({ defaultCodeBlockLanguage: 'text', codeBlockEditorDescriptors: [writerLocalCodeEditor] }),
              codeMirrorPlugin({ codeBlockLanguages: MARKDOWN_CODE_LANGUAGES }),
              markdownShortcutPlugin(),
              toolbarPlugin({
                toolbarContents: () => (
                  <>
                    <div className='writer-markdown-editor__toolbar-group writer-markdown-editor__toolbar-group--block'>
                      <BlockTypeSelect />
                    </div>
                    <span className='writer-markdown-editor__toolbar-divider' aria-hidden='true' />
                    <div
                      className='writer-markdown-editor__toolbar-group'
                      role='group'
                      aria-label={t('chat.writerIR.formatToolbar')}
                    >
                      <BoldItalicUnderlineToggles />
                      <ListsToggle />
                    </div>
                    <span className='writer-markdown-editor__toolbar-divider' aria-hidden='true' />
                    <div className='writer-markdown-editor__toolbar-group writer-markdown-editor__toolbar-group--actions'>
                      {chatPresentation && onCiteSelection && (
                        <button
                          type='button'
                          className='writer-markdown-editor__polish-action'
                          disabled={!selection?.text.trim()}
                          title={t('chat.cite')}
                          onMouseDown={(event) => event.preventDefault()}
                          onClick={citeSelection}
                        >
                          <CommentOutlined aria-hidden />
                          <span>{t('chat.cite')}</span>
                        </button>
                      )}
                      {showPolishAction && (
                        <button
                          type='button'
                          className='writer-markdown-editor__polish-action'
                          disabled={polishDisabled}
                          title={polishTitle}
                          onMouseDown={(event) => event.preventDefault()}
                          onClick={() => void requestPolish()}
                        >
                          <HighlightOutlined aria-hidden />
                          <span>{t('chat.artifactRewrite.action')}</span>
                        </button>
                      )}
                      {!chatPresentation && <Dropdown
                        trigger={['click']}
                        placement='bottomLeft'
                        overlayClassName='writer-markdown-editor__reference-dropdown'
                        disabled={referenceDisabled}
                        open={referenceDropdownOpen}
                        onOpenChange={(open: boolean) => {
                          setReferenceDropdownOpen(open && !referenceDisabled);
                        }}
                        menu={{
                          items: referenceTargets.map((target) => ({
                            key: target.anchorId,
                            label: (
                              <span
                                className='writer-markdown-editor__reference-option'
                                title={target.label}
                              >
                                <span
                                  className='writer-markdown-editor__reference-option-icon'
                                  aria-hidden='true'
                                >
                                  {target.type === 'image'
                                    ? <PictureOutlined />
                                    : target.type === 'reference' ? <LinkOutlined />
                                    : <FontSizeOutlined />}
                                </span>
                                <span className='writer-markdown-editor__reference-option-label'>
                                  {target.label}
                                </span>
                              </span>
                            ),
                          })),
                          onClick: ({ key }: { key: string | number }) => {
                            applyCrossReference(String(key));
                          },
                        }}
                      >
                        <button
                          type='button'
                          className='writer-markdown-editor__reference-select'
                          disabled={referenceDisabled}
                          aria-label={t('chat.writerIR.crossReference')}
                          aria-haspopup='menu'
                          aria-expanded={referenceDropdownOpen}
                          title={t('chat.writerIR.crossReference')}
                          onMouseDown={(event) => {
                            event.preventDefault();
                            event.stopPropagation();
                            if (selection?.supported || selection?.internalReference) {
                              referenceSelectionRef.current = selection;
                            }
                          }}
                        >
                          <LinkOutlined aria-hidden />
                          <span>{t('chat.writerIR.crossReference')}</span>
                          <DownOutlined
                            className='writer-markdown-editor__reference-caret'
                            aria-hidden
                          />
                        </button>
                      </Dropdown>}
                      {!chatPresentation && <button
                        type='button'
                        className={
                          'writer-markdown-editor__reference-select '
                          + 'writer-markdown-editor__reference-remove'
                        }
                        disabled={removeReferenceDisabled}
                        aria-label={t('chat.writerIR.removeCrossReference')}
                        title={t('chat.writerIR.removeCrossReference')}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          event.stopPropagation();
                          if (selection?.supported || selection?.internalReference) {
                            referenceSelectionRef.current = selection;
                          }
                        }}
                        onClick={removeCrossReference}
                      >
                        <DisconnectOutlined aria-hidden />
                      </button>}
                    </div>
                    <Dropdown
                      trigger={['click']}
                      placement='bottomLeft'
                      overlayClassName='writer-markdown-editor__reference-dropdown'
                      open={compactActionsOpen}
                      onOpenChange={(open: boolean) => setCompactActionsOpen(open)}
                      menu={{
                        items: [
                          ...(chatPresentation && onCiteSelection ? [{
                            key: 'cite',
                            icon: <CommentOutlined />,
                            label: t('chat.cite'),
                            disabled: !selection?.text.trim(),
                          }] : []),
                          ...(showPolishAction ? [{
                            key: 'polish',
                            icon: <HighlightOutlined />,
                            label: t('chat.artifactRewrite.action'),
                            disabled: polishDisabled,
                          }] : []),
                          ...(!chatPresentation ? [{
                            key: 'cross-reference',
                            icon: <LinkOutlined />,
                            label: t('chat.writerIR.crossReference'),
                            disabled: referenceDisabled,
                            children: referenceTargets.map((target) => ({
                              key: `reference:${target.anchorId}`,
                              label: target.label,
                            })),
                          }, {
                            key: 'remove-reference',
                            icon: <DisconnectOutlined />,
                            label: t('chat.writerIR.removeCrossReference'),
                            disabled: removeReferenceDisabled,
                          }] : []),
                        ],
                        onClick: ({ key }: { key: string | number }) => {
                          const action = String(key);
                          setCompactActionsOpen(false);
                          if (action === 'cite') citeSelection();
                          if (action === 'polish') void requestPolish();
                          if (action === 'remove-reference') removeCrossReference();
                          if (action.startsWith('reference:')) {
                            applyCrossReference(action.slice('reference:'.length));
                          }
                        },
                      }}
                    >
                      <button
                        type='button'
                        className={
                          'writer-markdown-editor__reference-select '
                          + 'writer-markdown-editor__toolbar-more'
                        }
                        aria-label={t('chat.writerMarkdown.moreActions')}
                        aria-haspopup='menu'
                        aria-expanded={compactActionsOpen}
                        title={t('chat.writerMarkdown.moreActions')}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          event.stopPropagation();
                          if (selection?.supported || selection?.internalReference) {
                            referenceSelectionRef.current = selection;
                          }
                        }}
                      >
                        <MoreOutlined aria-hidden />
                      </button>
                    </Dropdown>
                  </>
                ),
              }),
            ]}
          /></WriterImageGroupContext.Provider></WriterCodeDisplayContext.Provider>}
        </div>
      </div>
      <div className='writer-markdown-editor__rewrite-layer' ref={setRewriteLayer} />
      {batchPreview && rewritePreview && onRewritePreviewRejected && <ArtifactRewriteBatchPreview
        preview={rewritePreview.preview} invalidIndices={invalidRewriteIndices} targets={batchTargets} layer={rewriteLayer}
        footerHost={rootRef.current?.closest<HTMLElement>('.workflow-slot__artifact-body, .md-editable-block')}
        disabled={readOnly || saving || conflict || Boolean(pendingSource)} onApply={applyBatchPreview}
        onComplete={onRewritePreviewApplied} onCancel={onRewritePreviewRejected} />}
      <ArtifactRewriteSelectionHighlight
        layer={rewriteLayer}
        getRange={getPinnedRewriteRange}
        active={rewriteSelectionPinned}
      />
      {!batchPreview && rewritePreview && rewriteLayer && onRewritePreviewApplied && onRewritePreviewRejected && (
        <ArtifactRewriteInlineDiff
          target={rewritePreview.paragraph}
          layer={rewriteLayer}
          startOffset={rewritePreview.startOffset}
          sessionId={rewritePreview.sessionId}
          slotId={rewritePreview.slotId}
          listIndex={rewritePreview.listIndex}
          preview={rewritePreview.preview}
          applyPreview={rewritePreview.applyPreview}
          onApplied={onRewritePreviewApplied}
          onReject={onRewritePreviewRejected}
        />
      )}
    </section>
  );
}
