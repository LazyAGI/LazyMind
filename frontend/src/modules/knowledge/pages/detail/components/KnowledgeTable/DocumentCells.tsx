import { BookOutlined, CaretDownOutlined, CaretRightOutlined, FolderOpenOutlined, FolderOutlined } from "@ant-design/icons";
import { Checkbox, Tag, Tooltip } from "antd";
import type { CheckboxChangeEvent } from "antd/es/checkbox";
import moment from "moment";
import { useTranslation } from "react-i18next";
import { DocDocumentStageEnum, DocTypeEnum } from "@/api/generated/knowledge-client";
import { TIME_FORMAT } from "@/modules/knowledge/constants/common";
import DocumentPdfParseStatus from "@/modules/knowledge/paper/DocumentPdfParseStatus";
import FileUtils from "@/modules/knowledge/utils/file";
import type { TreeNode } from "./index";

const DocumentStageEnum = {
  WAITING: "knowledge.pending",
  WORKING: "knowledge.stageParsing",
  SUCCESS: "knowledge.stageParsed",
  FAILED: "knowledge.stageFailed",
  CANCELED: "knowledge.stageCanceled",
  DELETING: "knowledge.stageDeleting",
  DELETED: "knowledge.stageDeleted",
  DOCUMENT_REPARSE_REQUIRED: "knowledge.stageReparseRequired",

  [DocDocumentStageEnum.DocumentUploaded]: "knowledge.pending",
  [DocDocumentStageEnum.DocumentQueued]: "knowledge.pending",
  [DocDocumentStageEnum.DocumentCrawlingQueued]: "knowledge.pending",
  [DocDocumentStageEnum.DocumentParsing]: "knowledge.stageParsing",
  [DocDocumentStageEnum.DocumentCrawling]: "knowledge.stageParsing",
  [DocDocumentStageEnum.DocumentParseSuccessfully]: "knowledge.stageParsed",
  [DocDocumentStageEnum.DocumentParsingFailed]: "knowledge.stageFailed",
  [DocDocumentStageEnum.DocumentCrawlingFailed]: "knowledge.stageFailed",
  [DocDocumentStageEnum.DocumentFailed]: "knowledge.stageFailed",
  [DocDocumentStageEnum.DocumentParsingCancelled]: "knowledge.stageCanceled",
} as const;

const DocumentStageTagColorMap = {
  WAITING: "default",
  WORKING: "processing",
  SUCCESS: "success",
  FAILED: "error",
  CANCELED: "warning",
  DELETING: "processing",
  DELETED: "default",
  DOCUMENT_REPARSE_REQUIRED: "warning",

  [DocDocumentStageEnum.DocumentUploaded]: "default",
  [DocDocumentStageEnum.DocumentQueued]: "default",
  [DocDocumentStageEnum.DocumentCrawlingQueued]: "default",
  [DocDocumentStageEnum.DocumentParsing]: "processing",
  [DocDocumentStageEnum.DocumentCrawling]: "processing",
  [DocDocumentStageEnum.DocumentParseSuccessfully]: "success",
  [DocDocumentStageEnum.DocumentParsingFailed]: "error",
  [DocDocumentStageEnum.DocumentCrawlingFailed]: "error",
  [DocDocumentStageEnum.DocumentFailed]: "error",
  [DocDocumentStageEnum.DocumentParsingCancelled]: "warning",
} as const;

export function DocumentName({ record, expanded, selected, onSelect, onOpen, searching = false, partial = false }: {
  record: TreeNode;
  expanded: boolean;
  selected: boolean;
  searching?: boolean;
  partial?: boolean;
  onSelect: (checked: boolean) => void;
  onOpen: () => void;
}) {
  const { t, i18n } = useTranslation();
  const folder = record.type === DocTypeEnum.Folder;
  const name = record.display_name || record.document_id || "";
  const date = record.update_time && moment(record.update_time);
  const extension = FileUtils.getSuffix(name);
  return <div className="document-cell-name">
    {searching && folder ? <span style={{ width: 16 }} /> :
    <Checkbox indeterminate={partial} checked={selected} aria-label={(i18n.language.startsWith("zh") ? "选择 " : "Select ") + name}
      onChange={(event: CheckboxChangeEvent) => onSelect(event.target.checked)} />}
    <div className="document-cell-entry" style={{ paddingInlineStart: Math.min(record.level, 6) * 14 }}>
      <button type="button" className="document-cell-open" aria-expanded={folder && !searching ? expanded : undefined} onClick={onOpen}>
        <span className="document-cell-icon" aria-hidden="true">
          {folder ? (expanded ? <><CaretDownOutlined /><FolderOpenOutlined /></> : <><CaretRightOutlined /><FolderOutlined /></>) : <BookOutlined />}
        </span>
        <span>{name}</span>
      </button>
      <div className="document-cell-meta">
        {searching && record.rel_path && record.rel_path.endsWith("/" + name) &&
          <span className="document-cell-path">{record.rel_path.slice(0, -name.length - 1)}</span>}
        {!folder && extension && extension.length <= 12 && <span>{extension.toUpperCase()}</span>}
        {!folder && record.document_size != null && <span>{FileUtils.formatFileSize(record.document_size)}</span>}
        {date && date.isValid() && <time dateTime={date.toISOString()} title={t("knowledge.updateDate") + " " + date.format(TIME_FORMAT)}>
          {date.format("YYYY-MM-DD HH:mm")}
        </time>}
        {record.creator && <span title={t("knowledge.updater") + " " + record.creator}>{record.creator}</span>}
      </div>
    </div>
  </div>;
}

export function needsFailureReason(record: TreeNode) {
  const stage = record.document_stage as keyof typeof DocumentStageTagColorMap;
  return record.isLeaf && !record.processing_error?.message &&
    (!!record.processing_error || DocumentStageTagColorMap[stage] === "error");
}

export function DocumentState({ record, dataset, storageOnly, failureReason, disabledReason }: {
  record: TreeNode;
  dataset?: string;
  storageOnly: boolean;
  failureReason?: string;
  disabledReason?: string;
}) {
  const { t, i18n } = useTranslation();
  if (record.type === DocTypeEnum.Folder) return null;
  const zh = i18n.language.startsWith("zh");
  const stage: string = record.document_stage;
  const diagnostic = record.processing_error;
  const key = DocumentStageEnum[stage as keyof typeof DocumentStageEnum];
  const color = DocumentStageTagColorMap[stage as keyof typeof DocumentStageTagColorMap];
  // Upload success in a storage-only library says nothing about PDF structure
  // or search indexing. Failures and active jobs still need to be visible.
  const stored = (storageOnly || record.retained_only) && (
    !stage || stage === "SUCCESS" || stage === DocDocumentStageEnum.DocumentParseSuccessfully ||
    stage === DocDocumentStageEnum.DocumentUploaded || stage === DocDocumentStageEnum.DocumentStageUnspecified
  );
  const pdf = /\.pdf$/i.test(record.display_name || "");
  const issue = diagnostic?.stage === "index" ? t("knowledge.indexStageFailed")
    : diagnostic?.stage === "chunk" ? (zh ? "分段失败" : "Chunking failed")
    : diagnostic || color === "error" ? t("knowledge.stageFailed") : "";
  const text = stored ? (zh ? "原件已保存" : "Original saved")
    : stage === "SUCCESS" || stage === DocDocumentStageEnum.DocumentParseSuccessfully ? (zh ? "已处理" : "Processed")
    : key ? t(key) : stage && stage !== DocDocumentStageEnum.DocumentStageUnspecified ? stage : (zh ? "状态未知" : "Unknown");
  return <div className="document-cell-status">
    {issue ? <Tooltip title={diagnostic?.message || failureReason || t("knowledge.parseFailureReasonUnavailable")}>
      <span tabIndex={0}><Tag color="error">{issue}</Tag></span>
    </Tooltip> : stored ? <span>{text}</span> : <Tag color={color || "default"}>{text}</Tag>}
    {pdf && dataset && record.document_id && <div className="document-cell-pdf">
      <span>{zh ? "PDF 结构" : "PDF"}</span>
      <DocumentPdfParseStatus dataset={dataset} document={record.document_id} disabledReason={disabledReason} />
    </div>}
  </div>;
}
