import OverflowTooltip from "@/modules/knowledge/components/OverflowTooltip";
import { useCallback, useEffect, useId, useRef, useState, type CSSProperties } from "react";
import { FileTextOutlined } from "@ant-design/icons";
import { Alert, Button, Modal, Space, Spin, Tooltip, theme } from "antd";
import { isAxiosError } from "axios";
import { useTranslation } from "react-i18next";
import type { PrebuiltUpdatePreview } from "@/api/generated/core-client";
import { getLocalizedErrorMessage } from "@/components/request";
import { formatBytes } from "@/modules/dataSource/utils/format";
import { getKnowledgeMarketUpdatePreview } from "@/modules/knowledge/api/knowledgeMarket";
import type { OfficialKnowledgeBase } from "./knowledgeSquareData";
import "./KnowledgeMarketUpdateModal.scss";

interface Props {
  item: OfficialKnowledgeBase;
  onClose: () => void;
  onUpdate: (item: OfficialKnowledgeBase, previewDigest: string) => Promise<void>;
}

export default function KnowledgeMarketUpdateModal({ item, onClose, onUpdate }: Props) {
  const { t } = useTranslation();
  const { token } = theme.useToken();
  const changesHeading = useId();
  const [preview, setPreview] = useState<PrebuiltUpdatePreview>();
  const [loading, setLoading] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [needsConfirmation, setNeedsConfirmation] = useState(false);
  const [error, setError] = useState<{ phase: "preview" | "submit"; message?: string }>();
  const request = useRef<AbortController>();
  const submitInFlight = useRef(false);

  const loadPreview = useCallback(async (signal: AbortSignal, keepPreview = false) => {
    setLoading(true);
    if (!keepPreview) setPreview(undefined);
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

  function retryPreview() {
    if (request.current) void loadPreview(request.current.signal, Boolean(preview));
  }

  const previewFailed = error?.phase === "preview";
  const canSubmit = !loading && !previewFailed && Boolean(preview?.has_update && preview.preview_digest);

  async function submit() {
    const signal = request.current?.signal;
    if (!signal || signal.aborted || !canSubmit || !preview?.preview_digest || submitInFlight.current) return;
    submitInFlight.current = true;
    setSubmitting(true);
    setNeedsConfirmation(false);
    setError(undefined);
    try {
      await onUpdate(item, preview.preview_digest);
      if (!signal.aborted) onClose();
    } catch (failure) {
      if (signal.aborted) return;
      if (isAxiosError<{ data?: { reason?: string } }>(failure) && failure.response?.status === 409 &&
          failure.response.data?.data?.reason === "KNOWLEDGE_MARKET_UPDATE_PREVIEW_STALE") {
        setNeedsConfirmation(true);
        await loadPreview(signal, true);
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
  ].filter(({ ids }) => ids.length > 0) : [];

  let feedback = "";
  if (preview) {
    if (loading) feedback = t("knowledge.marketUpdateLoading");
    else if (previewFailed) feedback = t("knowledge.marketUpdatePreviewFailed");
    else if (error?.phase === "submit") feedback = error.message || t("knowledge.marketUpdateSubmitFailed");
    else if (needsConfirmation && preview.has_update) feedback = t("knowledge.marketUpdateReconfirm");
  }

  return <Modal
    title={<div className="market-update-heading">
      <span>{t("knowledge.marketUpdateTitle")}</span>{" "}
      <span className="market-update-library">{item.name}</span>
    </div>}
    className="knowledge-market-update-modal"
    style={{
      "--market-update-secondary": token.colorTextSecondary,
      "--market-update-border": token.colorBorderSecondary,
      "--market-update-scroll-thumb": token.colorTextQuaternary,
      "--market-update-focus": token.colorPrimary,
      "--market-update-error": token.colorErrorText,
    } as CSSProperties}
    open
    width={544}
    centered
    okText={t("knowledge.marketUpdateConfirm")}
    cancelText={t("common.cancel")}
    footer={(buttons) => <div className="market-update-footer-row">
      <div className="market-update-feedback">
        {feedback && <Tooltip title={feedback} trigger={["hover", "focus"]}>
          <span className="market-update-feedback-text" role={error ? "alert" : "status"} tabIndex={0}>{feedback}</span>
        </Tooltip>}
        {preview && previewFailed && <Button type="link" size="small" onClick={retryPreview}>{t("common.retry")}</Button>}
      </div>
      <div className="market-update-actions">
        {preview?.has_update === false ? <Button onClick={close}>{t("common.close")}</Button> : buttons}
      </div>
    </div>}
    confirmLoading={submitting}
    okButtonProps={{ disabled: !canSubmit, "aria-label": t("knowledge.marketUpdateConfirm") }}
    cancelButtonProps={{ disabled: submitting }}
    closable={!submitting}
    keyboard={!submitting}
    maskClosable={!submitting}
    onOk={() => void submit()}
    onCancel={close}
  >
    {loading && !preview && <Space role="status"><Spin size="small" />{t("knowledge.marketUpdateLoading")}</Space>}
    {previewFailed && !preview && <Alert type="error" showIcon message={t("knowledge.marketUpdatePreviewFailed")}
      action={<Button size="small" onClick={retryPreview}>{t("common.retry")}</Button>} />}
    {preview && <>
      {preview.has_update ? groups.length > 0 && <section className="market-update-documents">
        <h3 id={changesHeading}>{groups.length === 1 ? groups[0].label : t("knowledge.marketUpdateChanges")}</h3>
        <div className="market-update-document-list" role="region" aria-labelledby={changesHeading} tabIndex={0}>
          {groups.map(({ key, label, ids }) => <div key={key} className="market-update-document-group">
            {groups.length > 1 && <h4>{label}</h4>}
            <ul>
              {ids.map((id) => {
                const title = preview.document_titles?.[id];
                return <li key={id}>
                  <FileTextOutlined aria-hidden="true" />
                  <span>{typeof title === "string" && title ? title : id}</span>
                </li>;
              })}
            </ul>
          </div>)}
        </div>
      </section> : <Alert type="info" showIcon message={t("knowledge.marketUpdateNoUpdate")} />}
      <div className="market-update-impact">
        <span>{t("knowledge.marketUpdateUnchanged", { count: preview.unchanged_count })}</span>
        <span>{t("knowledge.marketUpdateDownloadSize")} <span>{formatBytes(preview.download_bytes)}</span></span>
      </div>
      <dl className="market-update-versions">
        <div>
          <dt>{t("knowledge.marketUpdateInstalledVersion")}</dt>
          <dd><OverflowTooltip title={preview.installed_version}><code>{preview.installed_version}</code></OverflowTooltip></dd>
        </div>
        <div>
          <dt>{t("knowledge.marketUpdateTargetVersion")}</dt>
          <dd><OverflowTooltip title={preview.target_version}><code>{preview.target_version}</code></OverflowTooltip></dd>
        </div>
      </dl>
    </>}
  </Modal>;
}
