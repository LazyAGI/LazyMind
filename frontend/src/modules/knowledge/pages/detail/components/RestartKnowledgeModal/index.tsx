import {
  Ref,
  forwardRef,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from "react";
import { Alert, Modal, Form, message, TreeSelect, Select, Popover } from "antd";
import { QuestionCircleOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import "./index.scss";
import type { ParserConfig } from "@/api/generated/knowledge-client";
import { TaskServiceApi } from "@/modules/knowledge/utils/request";
import { localizeErrorCode } from "@/components/request";
import { useRAGComponent } from "@/modules/modelProvider/contexts/RAGComponentContext";
import { getImportErrorMessage, ImportTaskStartError } from "@/modules/knowledge/utils/importError";
import {
  waitForRuntimeCapability,
} from "@/runtime/readiness";

export const DOC_SUMMARY_GROUP = "doc-summary";

interface IData {
  dataset: string;
  ids: string[];
  names?: string[];
  title: string;
  processingLevel?: "stored" | "parsed" | "chunked" | "indexed";
  ingest?: boolean;
}

export interface IRestartKnowledgeProps {
  onOpen: (data: IData) => void;
}

interface IProps {
  parsers?: Array<ParserConfig>;
  onFinish: (documentIds?: string[]) => void;
  onError?: (error: unknown, documentIds: string[]) => void;
}

const allParseList = ["all", "document"];
const allSegmentValue = "all";
const documentSegmentValue = "document";
const documentSegmentValues = ["block", "line", DOC_SUMMARY_GROUP];

export const REPARSE_SCOPE_SLICE_MISSING = "slice_missing";
export const REPARSE_SCOPE_SLICE_AND_EMBED = "slice_and_embed";
export const REPARSE_SCOPE_REBUILD = "rebuild";

export function supportsVectorReparse(processingLevel?: string) {
  return (processingLevel || "indexed") === "indexed";
}

export function supportsSegmentReparse(processingLevel?: string) {
  return ["chunked", "indexed"].includes(processingLevel || "indexed");
}

const RestartKnowledgeModal = (
  props: IProps,
  ref: Ref<unknown> | undefined,
) => {
  const { parsers, onFinish, onError } = props;
  const { t } = useTranslation();
  const { availability } = useRAGComponent();
  const [visible, setVisible] = useState(false);
  const [loading, setLoading] = useState(false);
  const [runtimeWaiting, setRuntimeWaiting] = useState(false);
  const [submissionFailed, setSubmissionFailed] = useState(false);
  const [modalInfo, setModalInfo] = useState<IData>();
  const ingestNeedsProcessing = modalInfo?.ingest && modalInfo.processingLevel === "stored";
  const runtimeWaitAbortRef = useRef<AbortController | null>(null);
  const [form] = Form.useForm();

  useEffect(() => {
    return () => runtimeWaitAbortRef.current?.abort();
  }, []);

  useImperativeHandle(ref, () => ({
    onOpen,
  }));

  const onOpen = (data: IData) => {
    setSubmissionFailed(false);
    setVisible(true);
    setModalInfo(data);
    form.setFieldsValue({
      reparse_groups: [allSegmentValue],
      reparse_scope: REPARSE_SCOPE_SLICE_MISSING,
    });
  };

  const onCancel = () => {
    runtimeWaitAbortRef.current?.abort();
    runtimeWaitAbortRef.current = null;
    setVisible(false);
    setRuntimeWaiting(false);
    form.resetFields();
  };

  const onOk = async () => {
    if (!modalInfo || ingestNeedsProcessing) {
      return;
    }
    setLoading(true);
    try {
      const { dataset, ids } = modalInfo;
      const { reparse_groups, reparse_scope } = (await form.validateFields()) || {};
      const normalizedReparseGroups = normalizeReparseGroups(
        reparse_groups || [],
        (parsers || [])
          .map((parser) => parser.name)
          .filter((name): name is string => !!name),
      );
      const scope = supportsSegments
        ? reparse_scope || REPARSE_SCOPE_SLICE_MISSING
        : REPARSE_SCOPE_REBUILD;
      const isFullRebuild =
        normalizedReparseGroups.includes(allSegmentValue) &&
        scope === REPARSE_SCOPE_REBUILD;
      const reparseGroups = !supportsSegments || isFullRebuild
        ? []
        : expandReparseGroupsForSubmit(normalizedReparseGroups).filter(
            (v: string) => !allParseList.includes(v),
          );
      if (supportsSegments && !isFullRebuild && !reparseGroups.length) {
        message.error(t("knowledge.selectReparseTarget"));
        return;
      }

      const controller = new AbortController();
      runtimeWaitAbortRef.current = controller;
      if (availability === "ready") {
        await waitForRuntimeCapability("parser", {
          signal: controller.signal,
          onWaiting: () => setRuntimeWaiting(true),
        });
      }
      setRuntimeWaiting(false);

      const docNames = (modalInfo.names || []).filter(Boolean);
      const displayName = modalInfo.ingest
        ? t("knowledge.ingestRetained")
        : docNames.length === 1
          ? t("knowledge.reparseTaskNameSingle", { name: docNames[0] })
          : docNames.length > 1
            ? t("knowledge.reparseTaskNameMulti", { name: docNames[0], count: ids.length })
            : t("knowledge.reparseTaskName", { count: ids.length });

      const createRes = await TaskServiceApi().createTasks(dataset, {
        parent: `datasets/${dataset}`,
        items: [
          {
            upload_file_id: "",
            task: {
              task_type: modalInfo.ingest ? "TASK_TYPE_PARSE_UPLOADED" : "TASK_TYPE_REPARSE",
              document_ids: ids.filter((i: string) => !!i),
              display_name: displayName,
              reparse_groups: modalInfo.ingest ? undefined : reparseGroups,
              reparse_mode: modalInfo.ingest ? undefined : scope,
            },
          },
        ],
      }, { silentError: !!onError } as never);

      const tasks = createRes.data.tasks || [];
      const taskIds = tasks
        .map((task: { task_id?: string }) => task.task_id)
        .filter((taskId: string | undefined): taskId is string => !!taskId);
      if (!taskIds.length) {
        throw new Error(localizeErrorCode("2000509"));
      }

      const startRes = await TaskServiceApi().startTasks(dataset, { task_ids: taskIds }, { silentError: !!onError } as never);
      const startedCount = startRes.data.started_count ?? 0;
      if (startedCount <= 0) {
        throw new Error(localizeErrorCode("2000509"));
      }
      message.success(t("knowledge.createReparseTaskSuccess"));
      onFinish?.(ids);
      onCancel();
    } catch (error) {
      if ((error as Error)?.name === "AbortError") {
        return;
      }
      if (error && typeof error === 'object' && 'errorFields' in error) return;
      if (error instanceof ImportTaskStartError && error.acceptedDocumentIds.length > 0) {
        message.warning(<div>
          <div>{t("knowledge.reparseTaskPartial", {
            started: error.acceptedDocumentIds.length,
            failed: error.rejectedTaskIds.length,
          })}</div>
          <div style={{ whiteSpace: "pre-line" }}>{error.message}</div>
        </div>);
        onFinish?.([...error.acceptedDocumentIds]);
        onCancel();
        return;
      }
      console.error(error);
      if (onError) {
        setSubmissionFailed(true);
        onError(error, modalInfo.ids);
      } else message.error(getImportErrorMessage(error));
    } finally {
      runtimeWaitAbortRef.current = null;
      setRuntimeWaiting(false);
      setLoading(false);
    }
  };

  const scopeOptions = [
    {
      value: REPARSE_SCOPE_SLICE_MISSING,
      label: t("knowledge.reparseStrategyFillGaps"),
    },
    {
      value: REPARSE_SCOPE_SLICE_AND_EMBED,
      label: t("knowledge.reparseStrategyRebuildVectors"),
    },
    {
      value: REPARSE_SCOPE_REBUILD,
      label: t("knowledge.reparseStrategyFullReparse"),
    },
  ].filter((option) =>
    (availability === "ready" && supportsVectorReparse(modalInfo?.processingLevel)) ||
    option.value !== REPARSE_SCOPE_SLICE_AND_EMBED,
  );
  const supportsSegments = availability === "ready" && !modalInfo?.ingest &&
    supportsSegmentReparse(modalInfo?.processingLevel);

  const reparseStrategyLabel = (
    <span className="reparse-strategy-label">
      {t("knowledge.reparseStrategy")}
      <Popover
        trigger={["hover", "click"]}
        placement="rightTop"
        overlayClassName="reparse-strategy-popover"
        styles={{
          body: {
            maxWidth: 360,
            whiteSpace: "pre-wrap",
            wordBreak: "break-word",
          },
        }}
        content={
          <div className="reparse-strategy-help">
            {t("knowledge.reparseStrategyHelp")}
          </div>
        }
      >
        <span className="reparse-strategy-help-trigger">
          <QuestionCircleOutlined className="reparse-strategy-help-icon" />
        </span>
      </Popover>
    </span>
  );

  return (
    <Modal
      open={visible}
      destroyOnHidden
      title={modalInfo?.title}
      centered
      onCancel={onCancel}
      onOk={onOk}
      width={459}
      okButtonProps={{ disabled: loading || ingestNeedsProcessing }}
    >
      {runtimeWaiting && (
        <Alert
          message={t("runtime.aiServiceInitializingDocument")}
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
        />
      )}
      <Form form={form} layout="vertical">
        {submissionFailed && <p role="status">解析任务尚未提交，请重试或查看通知。</p>}
        {modalInfo?.ingest && <Alert type={ingestNeedsProcessing ? "warning" : "info"} showIcon message={t(ingestNeedsProcessing ? "knowledge.ingestRetainedRequiresProcessing" : "knowledge.ingestRetainedHint")} />}
        {supportsSegments && (
          <>
            <Form.Item
              name="reparse_groups"
              label={t("knowledge.reparseTarget")}
              rules={[{ required: true, message: t("knowledge.selectReparseTarget") }]}
              getValueFromEvent={(value: Array<string | undefined>) =>
                normalizeReparseGroups(
                  value || [],
                  (parsers || [])
                    .map((parser) => parser.name)
                    .filter((name): name is string => !!name),
                )
              }
              required
            >
              <TreeSelect multiple treeData={formatOptions(t)} />
            </Form.Item>
            <Form.Item
              name="reparse_scope"
              label={reparseStrategyLabel}
              rules={[{ required: true, message: t("knowledge.selectReparseStrategy") }]}
            >
              <Select options={scopeOptions} />
            </Form.Item>
          </>
        )}
      </Form>
    </Modal>
  );
};

function expandReparseGroupsForSubmit(groups: string[]) {
  if (groups.includes(allSegmentValue)) {
    return [...documentSegmentValues];
  }
  return groups;
}

function normalizeReparseGroups(
  value: Array<string | undefined>,
  extraValues: string[] = [],
) {
  const selectableValues = new Set([
    allSegmentValue,
    ...documentSegmentValues,
    ...extraValues,
  ]);
  const normalizedValue = value.filter(
    (v): v is string => !!v && selectableValues.has(v),
  );
  const hasAllSegment = normalizedValue.includes(allSegmentValue);
  const documentGroupValues = normalizedValue.filter((v) => v !== allSegmentValue);

  if (!hasAllSegment || !documentGroupValues.length) {
    return normalizedValue;
  }

  const latestValue = normalizedValue[normalizedValue.length - 1];
  return latestValue === allSegmentValue ? [allSegmentValue] : documentGroupValues;
}

function formatOptions(t: (key: string, options?: any) => string) {
  const segmentLabel: Record<string, string> = {
    block: t("knowledge.segmentBlock"),
    line: t("knowledge.segmentLine"),
    [DOC_SUMMARY_GROUP]: t("knowledge.segmentSummaryShort"),
  };
  const documentChild = documentSegmentValues.map((name) => ({
    title: segmentLabel[name] || name,
    value: name,
  }));

  return [
    { title: t("knowledge.segmentAll"), value: allSegmentValue },
    {
      title: t("knowledge.segmentDocument"),
      value: documentSegmentValue,
      disabled: true,
      children: documentChild,
    },
  ];
}

export default forwardRef(RestartKnowledgeModal);
