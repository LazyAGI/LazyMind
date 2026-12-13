import { useEffect, useState } from "react";
import { Alert, Button, List, Pagination, Space, Spin, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type {
  SourceBindingResponse,
  SourceDocumentListResponse,
} from "@/api/generated/scan-client";
import { dataSourceScanApi } from "@/modules/dataSource/api/clients";
import {
  CLOUD_SYNC_POLL_INTERVAL_MS,
  CLOUD_SYNC_TIMEOUT_MS,
} from "@/modules/dataSource/constants/options";
import {
  getDocumentDisplayName,
  getDocumentPath,
  type ScanV2Summary,
} from "@/modules/dataSource/utils/scanAccessors";

const PAGE_SIZE = 20;
const SLOW_POLL_INTERVAL_MS = 15_000;

export default function LocalDirectoryDocuments({
  sourceId,
  binding,
}: {
  sourceId: string;
  binding: SourceBindingResponse;
}) {
  const { t } = useTranslation();
  const bindingId = binding.binding_id;
  const bindingStatus = binding.status;
  const [page, setPage] = useState(1);
  const [refresh, setRefresh] = useState(0);
  const [details, setDetails] = useState<{
    summary: ScanV2Summary;
    documents: SourceDocumentListResponse;
  }>();
  const [loadFailed, setLoadFailed] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    const startedAt = Date.now();
    let timer: ReturnType<typeof setTimeout>;
    const options = { signal: controller.signal, silentError: true };

    setDetails(undefined);
    setLoadFailed(false);
    const load = async () => {
      try {
        const { data: summary } = await dataSourceScanApi.getSourceSummary(
          { sourceId },
          { ...options, params: { binding_id: bindingId } },
        );
        const { data: documents } = await dataSourceScanApi.listSourceDocuments(
          { sourceId, bindingId, page, pageSize: PAGE_SIZE },
          options,
        );
        if (controller.signal.aborted) return;

        setDetails({ summary, documents });
        setLoadFailed(false);
        const status = getSyncStatus(summary, documents, bindingStatus);
        if (status !== "Complete" && status !== "Paused") {
          const interval = Date.now() - startedAt < CLOUD_SYNC_TIMEOUT_MS
            ? CLOUD_SYNC_POLL_INTERVAL_MS
            : SLOW_POLL_INTERVAL_MS;
          timer = setTimeout(load, interval);
        }
      } catch {
        if (!controller.signal.aborted) setLoadFailed(true);
      }
    };

    void load();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [sourceId, bindingId, bindingStatus, page, refresh]);

  const refreshStatus = () => setRefresh((count) => count + 1);
  if (loadFailed) {
    return (
      <Alert
        type="error"
        showIcon
        message={t("modelProvider.cloudDocuments.localDocumentsLoadFailed")}
        action={<Button size="small" onClick={refreshStatus}>{t("common.retry")}</Button>}
      />
    );
  }
  if (!details) return <Spin size="small" />;

  const { summary, documents } = details;
  const status = getSyncStatus(summary, documents, bindingStatus);
  const items = documents.items || [];
  const statusLabel = status === "Complete" && documents.total === 0
    ? "modelProvider.cloudDocuments.localDocumentsEmpty"
    : `modelProvider.cloudDocuments.localSync${status}`;
  return (
    <Space direction="vertical" size={4} style={{ width: "100%" }}>
      <Typography.Text
        type={status === "Failed" || status === "ProcessingFailed" ? "danger" : "secondary"}
        role="status"
      >
        {t(statusLabel)}
      </Typography.Text>
      {items.length > 0 && (
        <List
          size="small"
          dataSource={items}
          rowKey={(document) => document.object_key || getDocumentPath(document)}
          renderItem={(document) => (
            <List.Item title={getDocumentPath(document)}>
              {getDocumentDisplayName(document)}
            </List.Item>
          )}
        />
      )}
      {documents.total > PAGE_SIZE && (
        <Pagination
          size="small"
          current={page}
          pageSize={PAGE_SIZE}
          total={documents.total}
          showSizeChanger={false}
          onChange={setPage}
        />
      )}
      {status === "Waiting" && (
        <Button type="link" size="small" onClick={refreshStatus}>
          {t("modelProvider.cloudDocuments.localSyncRefresh")}
        </Button>
      )}
    </Space>
  );
}

function getSyncStatus(
  summary: ScanV2Summary,
  documents: SourceDocumentListResponse,
  bindingStatus?: SourceBindingResponse["status"],
) {
  if (bindingStatus === "PAUSED") return "Paused";
  if (bindingStatus === "ERROR" || Object.keys(summary.last_error || {}).length > 0) {
    return "Failed";
  }
  const items = documents.items || [];
  // The document request follows the checkpoint request and includes its own task counts.
  const tasks = documents.summary ?? summary;
  const processing = items.some((document) =>
    document.effective_parse_status === "PARSING" ||
    document.sync_state === "PENDING" ||
    document.sync_state === "RUNNING",
  );
  if (processing || tasks.pending_task_count || tasks.running_task_count || tasks.submitted_task_count) {
    return "Running";
  }
  const processingFailed = items.some((document) =>
    document.effective_parse_status === "PARSE_FAILED" || document.effective_parse_status === "FAILED",
  );
  if (processingFailed || tasks.failed_task_count) {
    return summary.last_success_at ? "ProcessingFailed" : "Failed";
  }
  // A watcher can discover an unparsed file without scheduling a parse task.
  if (items.some((document) => document.effective_parse_status === "PENDING_PARSE")) {
    return "ProcessingPending";
  }
  return summary.last_success_at ? "Complete" : "Waiting";
}
