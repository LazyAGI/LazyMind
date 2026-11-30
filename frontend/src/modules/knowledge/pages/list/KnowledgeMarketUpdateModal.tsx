import { useCallback, useEffect, useRef, useState } from "react";
import { Alert, Button, Descriptions, Modal, Space, Spin, Typography } from "antd";
import { isAxiosError } from "axios";
import { useTranslation } from "react-i18next";
import type { PrebuiltUpdatePreview } from "@/api/generated/core-client";
import { getLocalizedErrorMessage } from "@/components/request";
import { formatBytes } from "@/modules/dataSource/utils/format";
import { getKnowledgeMarketUpdatePreview } from "@/modules/knowledge/api/knowledgeMarket";
import type { OfficialKnowledgeBase } from "./knowledgeSquareData";

interface Props {
  item: OfficialKnowledgeBase;
  onClose: () => void;
  onUpdate: (item: OfficialKnowledgeBase, previewDigest: string) => Promise<void>;
}

export default function KnowledgeMarketUpdateModal({ item, onClose, onUpdate }: Props) {
  const { t } = useTranslation();
  const [preview, setPreview] = useState<PrebuiltUpdatePreview>();
  const [loading, setLoading] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [needsConfirmation, setNeedsConfirmation] = useState(false);
  const [error, setError] = useState<{ phase: "preview" | "submit"; message?: string }>();
  const request = useRef<AbortController>();
  const submitInFlight = useRef(false);

  const loadPreview = useCallback(async (signal: AbortSignal) => {
    setLoading(true);
    setPreview(undefined);
    setError(undefined);
    try {
      const next = await getKnowledgeMarketUpdatePreview(item.id, { signal, silentError: true });
      if (signal.aborted) return;
      if (next.has_update && !next.preview_digest) {
        setError({ phase: "preview" });
        return;
      }
      setPreview(next);
    } catch {
      if (!signal.aborted) setError({ phase: "preview" });
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [item.id]);

  useEffect(() => {
    const controller = new AbortController();
    request.current = controller;
    void loadPreview(controller.signal);
    return () => controller.abort();
  }, [loadPreview]);

  function close() {
    if (submitInFlight.current) return;
    request.current?.abort();
    onClose();
  }

  async function submit() {
    const signal = request.current?.signal;
    if (!signal || signal.aborted || !preview?.has_update || !preview.preview_digest || submitInFlight.current) return;
    submitInFlight.current = true;
    setSubmitting(true);
    setError(undefined);
    try {
      await onUpdate(item, preview.preview_digest);
      if (!signal.aborted) onClose();
    } catch (failure) {
      if (signal.aborted) return;
      if (isAxiosError<{ data?: { reason?: string } }>(failure) && failure.response?.status === 409 &&
          failure.response.data?.data?.reason === "KNOWLEDGE_MARKET_UPDATE_PREVIEW_STALE") {
        setNeedsConfirmation(true);
        await loadPreview(signal);
      } else {
        setError({ phase: "submit", message: getLocalizedErrorMessage(failure) });
      }
    } finally {
      submitInFlight.current = false;
      if (!signal.aborted) setSubmitting(false);
    }
  }

  const groups = preview ? [
    { key: "added", label: t("knowledge.marketUpdateAdded", { count: preview.added.length }), ids: preview.added },
    { key: "changed", label: t("knowledge.marketUpdateChanged", { count: preview.changed.length }), ids: preview.changed },
    { key: "removed", label: t("knowledge.marketUpdateRetained", { count: preview.removed.length }), ids: preview.removed },
  ] : [];

  return <Modal
    title={t("knowledge.marketUpdateTitle", { name: item.name })}
    open
    width={600}
    centered
    okText={t("knowledge.marketUpdateConfirm")}
    cancelText={t("common.cancel")}
    footer={preview?.has_update === false ? <Button onClick={close}>{t("common.close")}</Button> : undefined}
    confirmLoading={submitting}
    okButtonProps={{ disabled: loading || !preview?.has_update }}
    cancelButtonProps={{ disabled: submitting }}
    closable={!submitting}
    keyboard={!submitting}
    maskClosable={!submitting}
    onOk={() => void submit()}
    onCancel={close}
  >
    <Space direction="vertical" size="middle" style={{ width: "100%" }}>
      {needsConfirmation && <Alert type="warning" showIcon message={t("knowledge.marketUpdateReconfirm")} />}
      {loading && <Space role="status"><Spin size="small" />{t("knowledge.marketUpdateLoading")}</Space>}
      {error?.phase === "preview" && <Alert type="error" showIcon message={t("knowledge.marketUpdatePreviewFailed")}
        action={<Button size="small" onClick={() => {
          if (request.current) void loadPreview(request.current.signal);
        }}>{t("common.retry")}</Button>} />}
      {error?.phase === "submit" && <Alert type="error" showIcon message={error.message || t("knowledge.marketUpdateSubmitFailed")} />}
      {preview && <>
        <Descriptions size="small" column={2} items={[
          { key: "installed", label: t("knowledge.marketUpdateInstalledVersion"), children: preview.installed_version },
          { key: "target", label: t("knowledge.marketUpdateTargetVersion"), children: preview.target_version },
          { key: "unchanged", label: t("knowledge.marketUpdateUnchanged"), children: preview.unchanged_count },
          { key: "size", label: t("knowledge.marketUpdateDownloadSize"), children: formatBytes(preview.download_bytes) },
        ]} />
        {preview.has_update ? <div style={{ maxHeight: "42vh", overflowY: "auto" }}>
          {groups.map(({ key, label, ids }) => <section key={key}>
            <Typography.Title level={5}>{label}</Typography.Title>
            {ids.length > 0 && <ul>
              {ids.map((id) => {
                const title = preview.document_titles?.[id];
                return <li key={id} title={id}>{typeof title === "string" && title ? title : id}</li>;
              })}
            </ul>}
          </section>)}
        </div> : <Alert type="info" showIcon message={t("knowledge.marketUpdateNoUpdate")} />}
      </>}
    </Space>
  </Modal>;
}
