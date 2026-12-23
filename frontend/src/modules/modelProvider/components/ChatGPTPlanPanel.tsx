import { useCallback, useEffect, useState } from "react";
import { useLatest } from "ahooks";
import { Alert, Button, List, Modal, Select, Space, Spin, Typography } from "antd";
import { CheckCircleFilled } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import ExternalLink from "@/components/ExternalLink";
import type { ChatGPTProviderStatus } from "@/api/generated/core-client";
import {
  closeCloudLoginPopup,
  getExternalBrowserBridge,
  reserveCloudLoginPopup,
  type ReservedCloudLoginPopup,
} from "@/runtime/desktopBridge";
import { modelProvidersApi, unwrapModelProviderData, withModelProviderJsonOptions } from "../api";
import { getProviderLogoUrl } from "../providerBranding";

type ConnectionAction = "signin" | "activate" | "refresh" | "signout" | "cancel";
const logo = getProviderLogoUrl("ChatGPT Plan");

export function ChatGPTPlanPanel({ onReload }: { onReload: () => Promise<void> }) {
  const { t } = useTranslation();
  const label = (name: string, options?: Record<string, unknown>) => t(`modelProvider.chatgptPlan.${name}`, options);
  const [status, setStatus] = useState<ChatGPTProviderStatus>();
  const [selected, setSelected] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [warning, setWarning] = useState(false);
  const [welcome, setWelcome] = useState(false);
  const [authorizationURL, setAuthorizationURL] = useState("");

  const readStatus = useCallback(async (signal?: AbortSignal) => {
    const response = await modelProvidersApi.apiCoreModelProvidersChatgptPlanGet(withModelProviderJsonOptions({ signal, silentError: true }));
    return unwrapModelProviderData<ChatGPTProviderStatus>(response.data);
  }, []);

  const reload = useCallback(async (signal?: AbortSignal) => {
    const next = await readStatus(signal);
    if (!signal?.aborted) setStatus(next);
    return next;
  }, [readStatus]);

  useEffect(() => {
    const controller = new AbortController();
    void reload(controller.signal).catch(() => {
      if (!controller.signal.aborted) setError("requestFailed");
    });
    return () => controller.abort();
  }, [reload]);

  const pending = status?.result === "pending";
  const firstConnection = !status?.accounts?.length;
  const polling = pending && !busy && error !== "requestFailed";
  const reloadProviders = useLatest(onReload);
  useEffect(() => {
    if (!polling) return;
    let failedAttempts = 0;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const next = await readStatus(controller.signal);
        if (controller.signal.aborted) return;
        if (next.result === "pending") {
          failedAttempts = 0;
          timer = setTimeout(poll, 1500);
        } else {
          setAuthorizationURL("");
          setError("");
          if (next.result === "connected") {
            if (firstConnection) setWelcome(true);
            setSelected(next.active);
            void reloadProviders.current?.().catch(() => setError("requestFailed"));
          }
        }
        setStatus(next);
      } catch {
        if (controller.signal.aborted) return;
        if (++failedAttempts >= 3) setError("requestFailed");
        else timer = setTimeout(poll, 2500);
      }
    };
    timer = setTimeout(poll, 1000);
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [polling, firstConnection, readStatus, reloadProviders]);

  const accounts = status?.accounts || [];
  const account = accounts.find((item) => item.id === selected) ?? accounts.find((item) => item.id === status?.active);
  const active = Boolean(status?.active && status.active === account?.id);
  const result = status?.result;
  const connected = result !== "reauthorize" && accounts.some((item) => item.id === status?.active && item.connected);
  const failure = result && ["failed", "expired", "denied", "catalog_failed", "plan_not_authorized", "reauthorize"].includes(result) ? result : "";

  async function perform(action: ConnectionAction, accountId?: string) {
    setBusy(true);
    setError("");
    setWarning(false);
    const openBrowser = action === "signin" ? getExternalBrowserBridge() : undefined;
    let popup: ReservedCloudLoginPopup;
    if (action === "signin" && !openBrowser) {
      // Reserve the tab in the click handler, before the sign-in request consumes the user gesture.
      try {
        popup = reserveCloudLoginPopup();
      } catch {
        popup = null;
      }
    }
    try {
      const response = await modelProvidersApi.apiCoreModelProvidersChatgptPlanPost(
        { chatGPTProviderAction: { action, account_id: accountId } },
        withModelProviderJsonOptions({ silentError: true, timeout: 35000 }),
      );
      const data = unwrapModelProviderData<{ authorization_url?: string; revocation_unconfirmed?: boolean }>(response.data);
      if (action === "signin") {
        const url = new URL(data.authorization_url || "");
        if (url.origin !== "https://auth.openai.com" || url.pathname !== "/api/accounts/authorize" || url.username || url.password) {
          throw new Error("Invalid ChatGPT authorization URL");
        }
        setAuthorizationURL(url.href);
        setStatus((current) => current && { ...current, result: "pending" });
        try {
          if (openBrowser) await openBrowser(url.href);
          else if (popup && !popup.closed) popup.location.replace(url.href);
          else setError("browserFailed");
        } catch {
          closeCloudLoginPopup(popup);
          setError("browserFailed");
        }
      } else {
        setAuthorizationURL("");
        setWarning(Boolean(data.revocation_unconfirmed));
        const next = await reload();
        setSelected(next.active || accountId || "");
        if (action !== "cancel") await onReload();
      }
    } catch (cause) {
      closeCloudLoginPopup(popup);
      const response = (cause as { response?: { status?: number } })?.response;
      setError(response?.status === 409 ? "reauthorize" : "requestFailed");
    } finally {
      setBusy(false);
    }
  }

  return <>
    <header className="provider-workspace-supplier-header">
      <div className="provider-workspace-supplier-title">
        <span className="provider-workspace-logo" aria-hidden="true"><img src={logo} alt="" /></span>
        <div className="provider-workspace-supplier-identity">
          <h2 id="chatgpt-plan-heading">{label("name")}</h2>
          {status && <span role="status" className={`provider-workspace-status${connected && !pending ? " is-ready" : ""}`}>
            {connected && !pending ? <CheckCircleFilled aria-hidden="true" /> : <span className="provider-workspace-status-dot" />}
            {label(pending ? "authorizing" : connected ? "connected" : "disconnected")}
          </span>}
        </div>
      </div>
      <ExternalLink href="https://chatgpt.com/#settings/Usage">{label("usage")}</ExternalLink>
    </header>
    <div className="provider-workspace-scroll provider-chatgpt-plan">
      <section className="provider-workspace-section" aria-labelledby="chatgpt-plan-heading">
        <Space direction="vertical" size="middle">
          <Typography.Text>{label("description")}</Typography.Text>
          {error && <Alert type="error" showIcon message={label(error)} />}
          {warning && <Alert type="warning" showIcon message={label("revocationUnconfirmed")} />}
          {failure && !error && <Alert type="warning" showIcon message={label(failure)} />}
          {pending && <Alert type="info" showIcon message={label(authorizationURL ? "pending" : "resumePending")} />}
          {pending && error === "requestFailed" && <Button onClick={() => setError("")}>{label("retry")}</Button>}
          {!status && !error && <Spin />}
          {!status && error && <Button onClick={() => {
            setError("");
            void reload().catch(() => setError("requestFailed"));
          }}>{label("retry")}</Button>}
          {accounts.length > 0 && (
            <Select
              aria-label={label("account")}
              style={{ minWidth: 280 }}
              value={account?.id}
              placeholder={label("chooseAccount")}
              disabled={busy || pending}
              onChange={setSelected}
              options={accounts.map((item, index) => ({
                value: item.id,
                label: `${item.email || label("account")} · ${index + 1}${item.id === status?.active ? ` · ${label("active")}` : ""}`,
              }))}
            />
          )}
          {status && (
            <Space wrap>
              {!pending && <Button
                className="provider-chatgpt-signin"
                icon={<img src={logo} width={19} height={19} alt="" />}
                data-oai-siwc-button
                loading={busy}
                onClick={() => void perform("signin")}
              >{label(accounts.length ? "addAccount" : "continue")}</Button>}
              {account && !pending && (
                <Button data-oai-siwc-button disabled={busy} onClick={() => void perform("signin", account.id)}>{label("reconnect")}</Button>
              )}
              {account?.connected && !pending && account.id !== status?.active && (
                <Button disabled={busy} onClick={() => void perform("activate", account.id)}>{label("activate")}</Button>
              )}
              {account?.connected && !pending && (
                <Button disabled={busy} onClick={() => void perform("signout", account.id)}>{label("signout")}</Button>
              )}
              {pending && authorizationURL && <ExternalLink href={authorizationURL} data-oai-siwc-button>{label("openBrowser")}</ExternalLink>}
              {pending && <Button disabled={busy} onClick={() => void perform("cancel")}>{label("cancel")}</Button>}
            </Space>
          )}
        </Space>
      </section>
      {active && (
        <section className="provider-workspace-section">
          <Space direction="vertical" size="middle" style={{ display: "flex" }}>
            <div className="provider-workspace-section-heading">
              <h3>{label("models")}</h3>
              <Button disabled={busy || pending} onClick={() => void perform("refresh")}>{label("refresh")}</Button>
            </div>
            <List
              size="small"
              dataSource={status?.models || []}
              locale={{ emptyText: label("noModels") }}
              rowKey="slug"
              renderItem={(model) => <List.Item>{model.display_name}</List.Item>}
            />
          </Space>
        </section>
      )}
    </div>
    <Modal open={welcome} title={label("welcome")} onCancel={() => setWelcome(false)}
      footer={<Button type="primary" onClick={() => setWelcome(false)}>{label("gotIt")}</Button>}>
      {label("usageNotice")}
    </Modal>
  </>;
}
