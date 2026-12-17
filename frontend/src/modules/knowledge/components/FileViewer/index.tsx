import { computeBufferSha256 } from "../../utils/fileHash";
import type { PdfScrollSyncEndpoint } from "@/components/ui/pdfScrollSync";
import {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { Spin, message, Empty } from "antd";
import { useTranslation } from "react-i18next";
import { AgentAppsAuth } from "@/components/auth";
import { localizeErrorCode } from "@/components/request";
import FileUtils from "@/modules/knowledge/utils/file";
import { Segment } from "@/api/generated/knowledge-client";
import {
  RenderHtml,
  RenderTxt,
  RenderPpt,
  RenderExcel,
  RenderWord,
  RenderMarkdown,
} from "./renderers";

import {
  RenderPdf,
  exportPdfAsImagePdf,
  isLearningActionCompatible,
  type LearningSelectionAction,
  type PdfViewPosition,
  type PdfTextSelection,
  type PdfReferenceAction,
} from "@/components/ui";
import type {PdfNoteColor,PdfNoteHighlight} from '@/components/ui/pdfNoteHighlights';
import { normalizeProxyableUrl } from "@/modules/knowledge/utils/request";
import { isSingleEnglishWord } from "@/modules/knowledge/api/translation";
import { paragraphSelectionsOverlap } from "./paragraphSelection";
import { extractPdfSelectionContext } from "@/components/ui/pdfSelectionContext";
import { normalizePdfSelectionText } from "@/components/ui/pdfSelectionText";

import "./index.scss";
import "@/components/ui/PdfPaperReader.css";
import ParsedDocumentPreview, { type ParsedPreviewTarget } from "./ParsedDocumentPreview";
import type { ExcelSelection } from "./renderers/render-excel";

export interface FileViewerRef {
  exportImagePdf: () => Promise<void>;
  getPdfData: () => ArrayBuffer | null;
  getPdfVersion: () => object | null;
}

interface FileViewerProps {
  parsedFallbackTarget?: ParsedPreviewTarget;
  paperMode?: boolean;
  pdfScrollSync?: PdfScrollSyncEndpoint;
  pdfToolbarMode?: "full" | "navigation" | "none";
  pdfSelectableText?: boolean;
  onPdfNoteSelection?: (selection: PdfTextSelection, note: string, color: PdfNoteColor, id: string) => Promise<void>;
  pdfNoteHighlights?: PdfNoteHighlight[];
  onPdfNoteHighlightClick?: (id:string) => void;
  pdfHeaderCenter?: ReactNode;
  pdfHeaderStart?: ReactNode;
  pdfHeaderEnd?: ReactNode;
  onPdfStudyOpenChange?: (open: boolean) => void;
  studyResultsHost?: HTMLElement | null;
  onOpenStudyResults?: () => void;
  onPdfIRDocumentChange?: (document: import("@/modules/knowledge/api/pdfIR").PdfIRDocument | undefined) => void;
  onPdfOutlineChange?: (outline: import("@/modules/knowledge/api/pdfOutline").PdfNativeOutlineItem[]) => void;
  pdfNavigateTo?: {id: string; requestId: number};
  pdfQuoteRequest?: {quote: string; requestId: number};
  pdfNavigateToPage?: import("@/components/ui/RenderPdf").PdfPageRequest;
  pdfNavigateToPosition?: {page:number;progress:number;requestId:number;sourceLocator?:boolean;bbox?:number[]};
  citationIRTarget?: import("@/modules/knowledge/api/pdfIR").PdfIRTarget;
  pdfIRTarget?: import("@/modules/knowledge/api/pdfIR").PdfIRTarget;
  renderMarkdown?: (markdown: string) => ReactNode;
  data?: ArrayBuffer;
  onPreviewError?: () => void;
  file?: string;
  fileName: string;
  originalExtension?: "pdf" | "md" | "markdown" | "txt";
  expectedSha256?: string;
  segment?: Segment;
  onExportReadyChange?: (ready: boolean) => void;
  onPdfKindDetected?: (kind: "image_only" | "native_text" | "mixed") => void;
  onImportReferenceSelection?: (selection: PdfTextSelection) => void;
  referenceActions?: PdfReferenceAction[];
  selectedFigureId?: string;
  onPdfSelection?: (selection: PdfTextSelection) => void;
  onPdfTranslateSelection?: (selection: PdfTextSelection) => void;
  onPdfRetranslateSelection?: (selection: PdfTextSelection) => void;
  onAddVocabularySelection?: (selection: PdfTextSelection) => void;
  translationConfigured?: boolean;
  learningSelectionActions?: LearningSelectionAction[];
  onLearningSelection?: (key:string, selection:PdfTextSelection)=>void;
  paragraphSelectionMode?: boolean;
  onParagraphSelectionConfirm?: (selections:PdfTextSelection[])=>void;
  onParagraphSelectionCancel?: ()=>void;
  pdfViewPosition?: PdfViewPosition;
  onPdfViewPositionChange?: (position: PdfViewPosition) => void;
}

const IMAGE_FILE_TYPES = [
  "jpg",
  "jpeg",
  "png",
  "gif",
  "bmp",
  "webp",
  "tiff",
  "tif",
];

const VIDEO_FILE_TYPES = ["mp4", "webm", "ogg", "ogv", "mov", "m4v"];
const AUDIO_FILE_TYPES = ["mp3", "wav", "m4a", "aac", "flac"];

const MEDIA_MIME_TYPES: Record<string, string> = {
  aac: "audio/aac",
  bmp: "image/bmp",
  flac: "audio/flac",
  gif: "image/gif",
  jpeg: "image/jpeg",
  jpg: "image/jpeg",
  m4a: "audio/mp4",
  m4v: "video/mp4",
  mov: "video/quicktime",
  mp3: "audio/mpeg",
  mp4: "video/mp4",
  ogg: "video/ogg",
  ogv: "video/ogg",
  png: "image/png",
  tif: "image/tiff",
  tiff: "image/tiff",
  wav: "audio/wav",
  webm: "video/webm",
  webp: "image/webp",
};

const FileViewer = forwardRef<FileViewerRef, FileViewerProps>((props, ref) => {
  const { t, i18n } = useTranslation();
  const { file, segment, onExportReadyChange } = props;
  const resolvedFileUrl = useMemo(() => normalizeProxyableUrl(file), [file]);
  const errorCallback = useRef(props.onPreviewError);
  errorCallback.current = props.onPreviewError;
  const onPreviewError = useCallback(() => errorCallback.current?.(), []);
  const [loading, setLoading] = useState(false);
  const [loadedData, setFileData] = useState<ArrayBuffer | null>(null);
  const [pdfFingerprint, setPdfFingerprint] = useState<{data: ArrayBuffer; hash: string}>();
  const fileData = !props.expectedSha256 || (pdfFingerprint?.data === loadedData && pdfFingerprint.hash === props.expectedSha256)
    ? loadedData : null;
  const [meta, setMeta] = useState<Record<string, unknown> | null>(null);
  const [content, setContent] = useState<string | null>(null);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [mediaObjectUrl, setMediaObjectUrl] = useState("");
  const [textSelectionAction, setTextSelectionAction] = useState<{ text: string; context: string; page?: number; left: number; top: number } | null>(null);
  const [paragraphSelections, setParagraphSelections] = useState<PdfTextSelection[]>([]);
  const textSelectionActionRef = useRef<HTMLSpanElement>(null);
  const previewRef = useRef<HTMLDivElement>(null);

  const handleExcelSelection = useCallback((selection: ExcelSelection | null, point: Pick<MouseEvent, "clientX" | "clientY">) => {
    if (props.paragraphSelectionMode || (!props.onPdfSelection && !props.onPdfTranslateSelection)) return;
    const container = previewRef.current;
    if (!selection || !container) { setTextSelectionAction(null); return; }
    const rect = container.getBoundingClientRect();
    setTextSelectionAction({ ...selection,
      left: Math.min(Math.max(point.clientX - rect.left, 52), rect.width - 52),
      top: Math.max(point.clientY - rect.top - 42, 8),
    });
  }, [props.onPdfSelection, props.onPdfTranslateSelection, props.paragraphSelectionMode]);

  useLayoutEffect(() => {
    const toolbar = textSelectionActionRef.current;
    if (!textSelectionAction || !toolbar || !toolbar.parentElement?.clientWidth) return;
    const halfWidth = toolbar.offsetWidth / 2;
    const left = Math.max(halfWidth, Math.min(textSelectionAction.left, toolbar.parentElement.clientWidth - halfWidth));
    if (left !== textSelectionAction.left) setTextSelectionAction({ ...textSelectionAction, left });
  }, [textSelectionAction]);

  useEffect(()=>{if(props.paragraphSelectionMode){setTextSelectionAction(null);setParagraphSelections([])}},[props.paragraphSelectionMode]);

  useEffect(() => {
    if (!segment) {
      setMeta(null);
      setContent(null);
      return;
    }
    if (segment?.meta) {
      try {
        const parsedMeta = JSON.parse(segment.meta);
        setMeta(parsedMeta);
      } catch {
        const uiMessage = localizeErrorCode("2000509");
        message.error(uiMessage);
        setMeta(null);
      }
    } else {
      setMeta(null);
    }

    if (segment?.content) {
      setContent(segment.content);
    } else {
      setContent(null);
    }
  }, [segment?.meta, segment?.content]);

  const fileSuffix = useMemo(() => {
    if (props.originalExtension) return props.originalExtension;
    const suffixFromUrl = FileUtils.getFileTypeFromURI(resolvedFileUrl || (file as string));
    const suffixFromName = FileUtils.getFileTypeFromURI(props.fileName || "");
    return suffixFromUrl || suffixFromName;
  }, [file, props.fileName, props.originalExtension, resolvedFileUrl]);

  const fileType = useMemo(() => {
    if (["md", "markdown"].includes(fileSuffix)) {
      return "markdown";
    }
    if (["txt", "json", "log", "csv"].includes(fileSuffix)) {
      return "text";
    }
    if (["html", "xml", "svg"].includes(fileSuffix)) {
      return "html";
    }
    if (["pdf"].includes(fileSuffix)) {
      return "pdf";
    }
    if (["pptx", "ppt", "pptm"].includes(fileSuffix)) {
      return "pptx";
    }
    if (["docx", "doc"].includes(fileSuffix)) {
      return "docx";
    }
    if (["xlsx", "xls"].includes(fileSuffix)) {
      return "excel";
    }
    if (IMAGE_FILE_TYPES.includes(fileSuffix)) {
      return "image";
    }
    if (VIDEO_FILE_TYPES.includes(fileSuffix)) {
      return "video";
    }
    if (AUDIO_FILE_TYPES.includes(fileSuffix)) {
      return "audio";
    }
    return "unknown";
  }, [fileSuffix]);

  const useParsedFallback = fileType === "unknown" && !!props.parsedFallbackTarget;

  const handlePreviewSelection = useCallback((event: React.MouseEvent<HTMLDivElement>) => {
    if (event.target instanceof Node && textSelectionActionRef.current?.contains(event.target)) return;
    if (props.paragraphSelectionMode) {
      const selection=window.getSelection();
      const text=normalizePdfSelectionText(selection?.toString()||"");
      if(!selection||selection.isCollapsed||!text)return;
      const anchor=selection.anchorNode instanceof Element?selection.anchorNode:selection.anchorNode?.parentElement;
      const pageElement=anchor?.closest<HTMLElement>("[data-pdf-page-index]");
      const page=Number(pageElement?.dataset.pdfPageIndex??0)+1;
      const selectionRect=selection.getRangeAt(0).getBoundingClientRect();
      const pageRect=pageElement?.getBoundingClientRect();
      const bbox:PdfTextSelection["bbox"]=pageRect?[selectionRect.left-pageRect.left,selectionRect.top-pageRect.top,selectionRect.right-pageRect.left,selectionRect.bottom-pageRect.top]:undefined;
      const next={text,context:text,page,bbox};
      setParagraphSelections(current=>{
        if(current.some(item=>paragraphSelectionsOverlap(item,next))){message.warning(t("learning.paragraphSelectionOverlap"));return current}
        return [...current,next];
      });
      selection.removeAllRanges();
      return;
    }
    if (fileType === "pdf" || (!props.onPdfSelection && !props.onPdfTranslateSelection)) return;
    if (fileType === "excel" && event.target instanceof Element && event.target.closest(".vue-office-excel")) return;
    const selection = window.getSelection();
    const text = selection?.toString().trim() || "";
    if (!selection || selection.rangeCount === 0 || selection.isCollapsed || !text) {
      setTextSelectionAction(null);
      return;
    }
    const container = event.currentTarget;
    if (!container.contains(selection.anchorNode) || !container.contains(selection.focusNode)) return;
    const ancestor = selection.getRangeAt(0).commonAncestorContainer;
    const element = ancestor instanceof Element ? ancestor : ancestor.parentElement;
    const contextElement = element?.closest("p, li, pre, td, th, blockquote") || element;
    const rect = container.getBoundingClientRect();
    setTextSelectionAction({
      text,
      context: extractPdfSelectionContext(contextElement?.textContent || "", text),
      left: Math.min(Math.max(event.clientX - rect.left, 52), rect.width - 52),
      top: Math.max(event.clientY - rect.top - 42, 8),
    });
  }, [fileType, props.onPdfSelection, props.onPdfTranslateSelection, props.paragraphSelectionMode, t]);

  const getFileData = useCallback(
    async (
      fileInput: string | ArrayBuffer | File | Blob,
    ): Promise<ArrayBuffer> => {
      try {
        if (fileInput instanceof ArrayBuffer) {
          return Promise.resolve(fileInput);
        }
        if (fileInput instanceof File || fileInput instanceof Blob) {
          return await fileInput.arrayBuffer();
        }
        if (typeof fileInput === "string") {
          const authHeaders = AgentAppsAuth.getAuthHeaders();
          const headers = new Headers();

          Object.entries(authHeaders).forEach(([key, value]) => {
            if (value) {
              headers.set(key, value);
            }
          });

          const response = await fetch(fileInput, {
            headers: headers.keys().next().done ? undefined : headers,
            signal: FileUtils.timeoutSignal(5 * 60 * 1000),
          });
          if (!response.ok) {
            throw new Error(localizeErrorCode("2000509"));
          }
          return await response.arrayBuffer();
        }
        throw new Error("Unsupported file input type");
      } catch (err) {
        throw new Error(localizeErrorCode("2000509"));
      }
    },
    [],
  );

  useEffect(() => {
    if (useParsedFallback) {
      setFileData(null); setLoading(false); setPreviewError(null);
      return;
    }
    if (props.data !== undefined && !props.expectedSha256) {
      setFileData(props.data); setLoading(false); setPreviewError(null);
      return;
    }
    if (!resolvedFileUrl && props.data === undefined) {
      setFileData(null);
      setPreviewError(null);
      return;
    }
    let cancelled = false;
    setLoading(true);
    setFileData(null);
    setPreviewError(null);
    getFileData(props.data ?? (resolvedFileUrl as string | ArrayBuffer | File | Blob))
      .then(async (data) => {
        if (cancelled) return;
        if (props.expectedSha256) {
          // Bind the actual bytes before any renderer, export or PDF selection
          // sees them. :detail and the original download are separate reads.
          const hash = await computeBufferSha256(data);
          if (cancelled) return;
          if (hash !== props.expectedSha256) {
            onPreviewError();
            setPreviewError(i18n?.language?.startsWith("en")
              ? "Original changed. This version was not opened."
              : "原件版本与问答记录不一致，已停止打开。");
            setLoading(false);
            return;
          }
          setPdfFingerprint({data, hash});
        }
        setFileData(data);
        setLoading(false);
      })
      .catch(() => {
        if (cancelled) return;
        onPreviewError();
        const uiMessage = localizeErrorCode("2000509");
        message.error(uiMessage);
        setPreviewError(uiMessage);
        setLoading(false);
        setFileData(null);
      });
    return () => { cancelled = true; };
  }, [resolvedFileUrl, getFileData, props.data, props.expectedSha256, i18n?.language, onPreviewError, useParsedFallback]);

  useEffect(() => {
    if (!fileData || (fileType !== "image" && fileType !== "video" && fileType !== "audio")) {
      setMediaObjectUrl("");
      return;
    }

    const objectUrl = URL.createObjectURL(
      new Blob([fileData], {
        type: MEDIA_MIME_TYPES[fileSuffix] || undefined,
      }),
    );
    setMediaObjectUrl(objectUrl);

    return () => {
      URL.revokeObjectURL(objectUrl);
    };
  }, [fileData, fileSuffix, fileType]);

  const renderLoading = useMemo(() => {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-2">
        <Spin spinning={loading} />
        <p className="text-gray-500">{t("knowledge.dataLoading")}</p>
      </div>
    );
  }, [loading]);

  const renderEmpty = useMemo(() => {
    return <Empty description={previewError || t("common.noData")} />;
  }, [previewError]);

  // pdf.js transfers/detaches the buffer it receives; keep a dedicated copy for preview.
  const pdfPreviewData = useMemo(() => {
    if (!fileData || fileType !== "pdf") {
      return null;
    }
    try {
      const copy = new ArrayBuffer(fileData.byteLength);
      new Uint8Array(copy).set(new Uint8Array(fileData));
      return copy;
    } catch {
      return null;
    }
  }, [fileData, fileType]);

  useEffect(() => {
    if (props.expectedSha256) return;
    let cancelled = false;
    if ((props.pdfIRTarget || props.citationIRTarget) && fileType === "pdf" && fileData && globalThis.crypto?.subtle) {
      const source = fileData;
      void crypto.subtle.digest("SHA-256", source.slice(0)).then(digest => {
        if (!cancelled) setPdfFingerprint({data: source, hash: Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, "0")).join("")});
      }).catch(() => { if (!cancelled) setPdfFingerprint(undefined); });
    }
    return () => { cancelled = true; };
  }, [fileData, fileType, props.expectedSha256, props.pdfIRTarget?.dataset, props.pdfIRTarget?.document, props.citationIRTarget?.dataset, props.citationIRTarget?.document]);

  const renderFile = useMemo(() => {
    if (!fileData) {
      return null;
    }
    switch (fileType) {
      case "markdown":
        return <RenderMarkdown fileData={fileData} renderMarkdown={props.renderMarkdown} />;
      case "text":
        return <RenderTxt fileData={fileData} content={content} />;
      case "html":
        return <RenderHtml fileData={fileData} content={content} />;
      case "pdf":
        return pdfPreviewData ? (
          <RenderPdf
            pdfScrollSync={props.pdfScrollSync}
            paperMode={props.paperMode}
            pdfToolbarMode={props.pdfToolbarMode}
            pdfSelectableText={props.pdfSelectableText}
            pdfHeaderStart={props.pdfHeaderStart}
            pdfHeaderCenter={props.pdfHeaderCenter}
            pdfHeaderEnd={props.pdfHeaderEnd}
            key={`${props.pdfIRTarget?.dataset || ""}:${props.pdfIRTarget?.document || ""}:${props.file || ""}`}
            onStudyOpenChange={props.onPdfStudyOpenChange}
            pdfIRTarget={props.pdfIRTarget}
            citationIRTarget={props.citationIRTarget}
            studyResultsHost={props.studyResultsHost} onOpenStudyResults={props.onOpenStudyResults}
            onPdfIRDocumentChange={props.onPdfIRDocumentChange}
            onPdfOutlineChange={props.onPdfOutlineChange}
            pdfNavigateTo={props.pdfNavigateTo}
            pdfQuoteRequest={props.pdfQuoteRequest}
            pdfNavigateToPage={props.pdfNavigateToPage}
            pdfNavigateToPosition={props.pdfNavigateToPosition}
            savedNoteHighlights={props.pdfNoteHighlights}
            onNoteHighlightClick={props.onPdfNoteHighlightClick}
            pdfSourceHash={pdfFingerprint?.data === fileData ? pdfFingerprint?.hash : undefined}
            className="scroll-container"
            style={{
              height: "100%",
            }}
            onPreviewError={props.onPreviewError ? onPreviewError : undefined}
            fileData={pdfPreviewData}
            metadata={meta}
            content={content}
            selectedFigureId={props.selectedFigureId}
            onAskSelection={props.onPdfSelection}
            onNoteSelection={props.onPdfNoteSelection}
            askSelectionLabel={t("knowledge.askPdfSelection")}
            onTranslateSelection={props.onPdfTranslateSelection}
            onRetranslateSelection={props.onPdfRetranslateSelection}
            retranslateSelectionLabel="重译此段"
            onAddVocabularySelection={props.onAddVocabularySelection}
            addVocabularySelectionLabel="加入生词"
            translateSelectionLabel={t("knowledge.translateSelection")}
            translateSelectionDisabled={!props.translationConfigured}
            translateSelectionDisabledTip={t("knowledge.translationConfigureTip")}
            learningSelectionActions={props.learningSelectionActions}
            onLearningSelection={props.onLearningSelection}
            onPdfKindDetected={props.onPdfKindDetected}
            onImportReferenceSelection={props.onImportReferenceSelection}
            referenceActions={props.referenceActions}
            viewPosition={props.pdfViewPosition}
            onViewPositionChange={props.onPdfViewPositionChange}
          />
        ) : null;
      case "docx":
        return (
          <RenderWord
            onPreviewError={props.onPreviewError ? onPreviewError : undefined}
            fileData={fileData}
            content={content}
          />
        );
      case "excel":
        return (
          <RenderExcel
            onPreviewError={props.onPreviewError ? onPreviewError : undefined}
            fileData={fileData}
            fileType={fileType}
            metadata={meta}
            content={content}
            onSelection={handleExcelSelection}
          />
        );
      case "pptx":
        return <RenderPpt fileData={fileData} onPreviewError={props.onPreviewError ? onPreviewError : undefined} />;
      case "image":
        return mediaObjectUrl ? (
          <div className="file-viewer-media-container">
            <img
              alt={props.fileName}
              className="file-viewer-media file-viewer-image"
              onError={onPreviewError}
              src={mediaObjectUrl}
            />
          </div>
        ) : null;
      case "video":
        return mediaObjectUrl ? (
          <div className="file-viewer-media-container">
            <video
              className="file-viewer-media file-viewer-video"
              controls
              preload="metadata"
              onError={onPreviewError}
              src={mediaObjectUrl}
              title={props.fileName}
            />
          </div>
        ) : null;
      case "audio":
        return mediaObjectUrl ? (
          <div className="file-viewer-media-container">
            <audio
              className="file-viewer-media file-viewer-audio"
              controls
              preload="metadata"
              onError={onPreviewError}
              src={mediaObjectUrl}
              title={props.fileName}
            />
          </div>
        ) : null;
      case "unknown":
      default:
        return (
          <div
            style={{
              display: "flex",
              justifyContent: "center",
              alignItems: "center",
              height: "200px",
              color: "#ff4d4f",
              fontSize: "14px",
            }}
          >
            {t("knowledge.previewUnsupported")}
          </div>
        );
      }
  }, [
    content,
    handleExcelSelection,
    fileData,
    fileType,
    mediaObjectUrl,
    meta,
    pdfPreviewData,
    pdfFingerprint,
    props.pdfIRTarget,
    props.citationIRTarget,
    props.pdfScrollSync,
    props.pdfToolbarMode,
    props.pdfSelectableText,
    props.paperMode,
    props.studyResultsHost, props.onOpenStudyResults,
    props.onPdfIRDocumentChange,
    props.onPdfOutlineChange,
    props.pdfNavigateTo,
    props.pdfNavigateToPage,
    props.pdfQuoteRequest,
    props.pdfNavigateToPosition,
    props.pdfNoteHighlights,
    props.onPdfNoteHighlightClick,
    props.pdfHeaderStart,
    props.pdfHeaderCenter,
    props.pdfHeaderEnd,
    props.file,
    props.fileName,
    props.renderMarkdown,
    props.onPreviewError,
    onPreviewError,
    props.selectedFigureId,
    props.onPdfSelection,
    props.onPdfNoteSelection,
    props.onPdfKindDetected,
    props.onPdfTranslateSelection,
    props.onPdfViewPositionChange,
    props.pdfViewPosition,
    props.translationConfigured,
    t,
  ]);

  const canExportImagePdf =
    fileType === "pdf" && !!fileData && !loading && !previewError;

  useEffect(() => {
    onExportReadyChange?.(canExportImagePdf);
    return () => {
      onExportReadyChange?.(false);
    };
  }, [canExportImagePdf, onExportReadyChange]);

  const exportImagePdf = useCallback(async () => {
    if (!fileData || fileType !== "pdf") {
      throw new Error("PDF is not ready for export");
    }
    const authHeaders = AgentAppsAuth.getAuthHeaders();
    const headers = new Headers();
    Object.entries(authHeaders).forEach(([key, value]) => {
      if (value) {
        headers.set(key, value);
      }
    });
    await exportPdfAsImagePdf(fileData, {
      fileName: props.fileName,
      fetchUrl: resolvedFileUrl || undefined,
      fetchHeaders: headers.keys().next().done ? undefined : headers,
    });
  }, [fileData, fileType, props.fileName, resolvedFileUrl]);

  useImperativeHandle(
    ref,
    () => ({
      exportImagePdf,
      getPdfData: () => fileData && fileType === "pdf" ? fileData.slice(0) : null,
      getPdfVersion: () => fileType === "pdf" ? fileData ?? null : null,
    }),
    [exportImagePdf, fileData, fileType],
  );

  return (
    <div className={`file-viewer-container${props.paragraphSelectionMode?" is-paragraph-selecting":""}`}>
      {fileType === "pdf" && (loading || !fileData || !pdfPreviewData) && (props.pdfHeaderStart || props.pdfHeaderEnd) && <div className="pdf-reader-workspace" style={{flexShrink:0}}>
        <nav className="pdf-reader-modebar pdf-reader-header" aria-label={t("pdfReader.reading")}>
          <div className="pdf-reader-header-start">{props.pdfHeaderStart}</div>
          {props.pdfHeaderCenter && <div className="paper-mode-switch-slot">{props.pdfHeaderCenter}</div>}
          <div />
          <div className="pdf-reader-header-end">{props.pdfHeaderEnd}</div>
        </nav>
      </div>}
      {props.paragraphSelectionMode?<div className="file-viewer-paragraph-selection-panel"><div className="file-viewer-paragraph-selection-bar"><span>{t("learning.paragraphSelectionInstruction")}</span><strong>{t("learning.paragraphSelectionCount",{count:paragraphSelections.length})}</strong>{paragraphSelections.length?<button type="button" onClick={()=>setParagraphSelections([])}>{t("learning.clearParagraphSelections")}</button>:null}<button type="button" onClick={props.onParagraphSelectionCancel}>{t("learning.exitParagraphSelection")}</button><button type="button" disabled={!paragraphSelections.length} onClick={()=>props.onParagraphSelectionConfirm?.(paragraphSelections)}>{t("common.confirm")}</button></div>{paragraphSelections.length?<div className="file-viewer-paragraph-selection-list">{paragraphSelections.map((item,index)=><div key={`${item.page}-${item.text}-${index}`} title={item.text}><span>{index+1}. {item.text}</span><button type="button" aria-label={t("learning.removeSelectedParagraph",{index:index+1})} onClick={()=>setParagraphSelections(current=>current.filter((_,currentIndex)=>currentIndex!==index))}>×</button></div>)}</div>:null}</div>:null}
      <div ref={previewRef} className="file-viewer-content" onMouseUp={handlePreviewSelection}>
        {textSelectionAction&&!props.paragraphSelectionMode ? (
          <span
            ref={textSelectionActionRef}
            className="file-viewer-selection-translate-wrap"
            style={{ left: textSelectionAction.left, top: textSelectionAction.top }}
          >
            {props.onPdfSelection ? <button
              type="button"
              className="file-viewer-selection-translate"
              onMouseDown={(event) => event.preventDefault()}
              onClick={() => {
                props.onPdfSelection?.({ text: textSelectionAction.text, context: textSelectionAction.context, page: textSelectionAction.page ?? 1 });
                window.getSelection()?.removeAllRanges();
                setTextSelectionAction(null);
              }}
            >
              {t("knowledge.askPdfSelection")}
            </button> : null}
            {props.onPdfTranslateSelection ? <button
              type="button"
              className="file-viewer-selection-translate"
              disabled={!props.translationConfigured&&!isSingleEnglishWord(textSelectionAction.text)}
              title={!props.translationConfigured&&!isSingleEnglishWord(textSelectionAction.text) ? t("knowledge.translationConfigureTip") : undefined}
              onMouseDown={(event) => event.preventDefault()}
              onClick={() => {
                props.onPdfTranslateSelection?.({ text: textSelectionAction.text, page: textSelectionAction.page ?? 1 });
                window.getSelection()?.removeAllRanges();
                setTextSelectionAction(null);
              }}
            >
              {t("knowledge.translateSelection")}
            </button> : null}
            {props.onAddVocabularySelection && /[A-Za-z]/.test(textSelectionAction.text) ? <button
              type="button"
              className="file-viewer-selection-translate"
              onMouseDown={(event) => event.preventDefault()}
              onClick={(event) => {
                props.onAddVocabularySelection?.({
                  text: textSelectionAction.text,
                  page: 1,
                  context: event.currentTarget.closest(".file-viewer")?.textContent?.trim() || textSelectionAction.text,
                });
                window.getSelection()?.removeAllRanges();
                setTextSelectionAction(null);
              }}
            >加入生词</button> : null}
            {props.learningSelectionActions?.filter((action) => isLearningActionCompatible(action, textSelectionAction.text) && !(props.onPdfTranslateSelection && action.key === "translation")).map((action) => <button
              key={action.key}
              type="button"
              className="file-viewer-selection-translate"
              disabled={action.disabled}
              title={action.disabled ? action.disabledTip : undefined}
              onMouseDown={(event) => event.preventDefault()}
              onClick={(event) => {
                props.onLearningSelection?.(action.key, {
                  text: textSelectionAction.text,
                  page: 1,
                  context: event.currentTarget.closest(".file-viewer")?.textContent?.trim() || textSelectionAction.text,
                });
                window.getSelection()?.removeAllRanges();
                setTextSelectionAction(null);
              }}
            >{action.label}</button>)}
          </span>
        ) : null}
        {useParsedFallback && props.parsedFallbackTarget ? <ParsedDocumentPreview
          key={`${props.parsedFallbackTarget.dataset}/${props.parsedFallbackTarget.document}`}
          {...props.parsedFallbackTarget}
        /> : <>
          {loading && renderLoading}
          {!loading && !fileData && renderEmpty}
          {!loading && fileData && renderFile}
        </>}
      </div>
    </div>
  );
});

FileViewer.displayName = "FileViewer";

export default FileViewer;
