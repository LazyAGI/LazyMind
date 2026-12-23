import { useEffect, useState } from "react";
import { Alert, Button, List, Modal, Select, Spin } from "antd";
import { CheckCircleFilled, CheckOutlined, ClockCircleOutlined, CopyOutlined, LoadingOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import ExternalLink from "@/components/ExternalLink";
import { getProviderLogoUrl } from "../providerBranding";
import { useChatGPTConnection } from "./useChatGPTConnection";

const logo = getProviderLogoUrl("ChatGPT Plan");

function AuthorizationActions({ url, expiresAt, exchanging, linkFailed, busy, onCancel, onRestart }: {
  url?: string;
  expiresAt?: string;
  exchanging: boolean;
  linkFailed: boolean;
  busy: boolean;
  onCancel: () => void;
  onRestart: () => void;
}) {
  const { t } = useTranslation();
  const label = (key: string) => t(`modelProvider.chatgptPlan.${key}`);
  const [copy, setCopy] = useState<"idle" | "copied" | "manual">("idle");
  const [now, setNow] = useState(Date.now);
  const expires = Date.parse(expiresAt || "");
  const seconds = Math.max(0, Math.ceil((expires - now) / 1000));
  const expired = seconds === 0;
  useEffect(() => {
    if (!Number.isFinite(expires) || expired || exchanging) return;
    const tick = () => setNow(Date.now());
    const timer = setInterval(tick, 1000);
    window.addEventListener("focus", tick);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", tick);
    };
  }, [expires, expired, exchanging]);

  useEffect(() => {
    if (copy !== "copied") return;
    const timer = setTimeout(() => setCopy("idle"), 2400);
    return () => clearTimeout(timer);
  }, [copy]);

  async function copyLink() {
    if (!url || Date.now() >= expires) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      // A successful execCommand can still leave the clipboard empty.
      // Only report success when the browser confirms the actual write.
      await Promise.race([
        navigator.clipboard.writeText(url),
        new Promise<never>((_, reject) => { timer = setTimeout(reject, 2000); }),
      ]);
      setCopy("copied");
    } catch {
      setCopy("manual");
    } finally {
      clearTimeout(timer);
    }
  }

  const unavailable = expired || (!url && linkFailed);
  const title = exchanging ? "exchanging" : expired ? "expiredTitle" : unavailable ? "linkUnavailable" : "pending";
  const detail = exchanging ? "exchangeHelp" : unavailable ? "restartHelp" : "pendingHelp";
  return <div className="provider-chatgpt-authorization">
    {!exchanging && !unavailable && (
      <svg aria-hidden="true" className="provider-chatgpt-window" viewBox="0 0 136 94" fill="none">
        <g strokeLinecap="round" strokeLinejoin="round" strokeWidth="1.5">
          <rect x="6" y="26" width="90" height="60" rx="7" fill="#f8faff" stroke="#c8d9fa" />
          <path d="M7 41h32M18 33h1m5 0h1m5 0h1" stroke="#b6caf1" />
          <rect x="39" y="7" width="90" height="62" rx="7" fill="white" stroke="#8fb2f8" />
          <path d="M40 22h88M50 15h1m5 0h1m5 0h1" stroke="#8fb2f8" />
          <image href={logo} x="70" y="32" width="28" height="28" />
          <circle cx="113" cy="69" r="14" fill="white" stroke="var(--provider-blue)" />
          <path d="M113 61v8l5 3" stroke="var(--provider-blue)" />
        </g>
      </svg>
    )}
    <div className="provider-chatgpt-title">
      <h3>{label(title)}</h3>
      {exchanging ? <LoadingOutlined aria-hidden="true" /> : !unavailable && Number.isFinite(seconds) && (
        <span className="provider-chatgpt-countdown" role="timer">
          <ClockCircleOutlined aria-hidden="true" />
          {t("modelProvider.chatgptPlan.remaining", {
            time: [Math.floor(seconds / 60), seconds % 60].map(n => String(n).padStart(2, "0")).join(":"),
          })}
        </span>
      )}
    </div>
    <p>{label(detail)}</p>
    <div className="provider-chatgpt-actions">
      {!exchanging && (unavailable ? (
        <Button type="primary" disabled={busy} onClick={onRestart}>{label("restart")}</Button>
      ) : url ? (
        <>
          <ExternalLink className="provider-chatgpt-open" href={url} data-oai-siwc-button>
            {label("openBrowser")}
          </ExternalLink>
          <Button onClick={() => void copyLink()} icon={copy === "copied" ? <CheckOutlined aria-hidden="true" /> : <CopyOutlined aria-hidden="true" />}>
            <span aria-live="polite">{label(copy === "copied" ? "copied" : "copyLink")}</span>
          </Button>
        </>
      ) : <span className="provider-chatgpt-restoring"><LoadingOutlined /> {label("restoring")}</span>)}
      <Button type="text" loading={busy} onClick={onCancel}>{label("cancel")}</Button>
    </div>
    {copy === "manual" && url && !expired && !exchanging && (
      <label className="provider-chatgpt-manual">
        {label("copyManually")}
        <input readOnly value={url} onFocus={event => event.currentTarget.select()} onClick={event => event.currentTarget.select()} />
      </label>
    )}
  </div>;
}

export function ChatGPTPlanPanel({ onReload }: { onReload: () => Promise<void> }) {
  const { t } = useTranslation();
  const label = (name: string) => t(`modelProvider.chatgptPlan.${name}`);
  const {
    status, waiting, selected, setSelected, perform, busy, warning, welcome, setWelcome,
    offline, retry, linkFailed, authorizationURL, error,
  } = useChatGPTConnection(onReload);
  const accounts = status?.accounts || [];
  const account = accounts.find(item => item.id === selected) ?? accounts.find(item => item.id === status?.active);
  const active = Boolean(status?.active && status.active === account?.id);
  const result = status?.result;
  const connected = result !== "reauthorize" && accounts.some(item => item.id === status?.active && item.connected);
  const failure = result && ["failed", "expired", "denied", "catalog_failed", "plan_not_authorized", "reauthorize"].includes(result) ? result : "";
  const state = waiting ? "authorizing" : connected ? "connected" : "disconnected";

  return <>
    <header className="provider-workspace-supplier-header">
      <div className="provider-workspace-supplier-title">
        <span className="provider-workspace-logo" aria-hidden="true"><img src={logo} alt="" /></span>
        <div className="provider-workspace-supplier-identity">
          <h2 id="chatgpt-plan-heading">{label("name")}</h2>
          {status && <span role="status" className={`provider-workspace-status${waiting ? " is-authorizing" : connected ? " is-ready" : ""}`}>
            {connected && !waiting ? <CheckCircleFilled aria-hidden="true" /> : <span className="provider-workspace-status-dot" />}
            {label(state)}
          </span>}
        </div>
      </div>
      <ExternalLink href="https://chatgpt.com/#settings/Usage">{label("usage")}</ExternalLink>
    </header>
    <div className="provider-workspace-scroll provider-chatgpt-plan">
      <section aria-labelledby="chatgpt-plan-heading">
        {offline && <Alert type="warning" showIcon message={label("offline")}
          action={<Button size="small" onClick={retry}>{label("retry")}</Button>} />}
        {error && <Alert type="error" showIcon message={label(error)} />}
        {warning && <Alert type="warning" showIcon message={label("revocationUnconfirmed")} />}
        {failure && !error && <Alert type="warning" showIcon message={label(failure)} />}
        {!status && !offline && <Spin />}
        {waiting ? (
          <AuthorizationActions
            key={status?.attempt_id}
            url={authorizationURL}
            expiresAt={status?.expires_at}
            exchanging={result === "exchanging"}
            linkFailed={linkFailed}
            busy={busy}
            onCancel={() => void perform("cancel")}
            onRestart={() => void perform("signin")}
          />
        ) : status && (
          <div className="provider-chatgpt-account">
            <div className="provider-chatgpt-title"><h3>{label(accounts.length ? "account" : "connect")}</h3></div>
            <p>{label(connected ? "connectedHelp" : "description")}</p>
            <div className="provider-chatgpt-actions">
              {accounts.length > 0 && <Select
                aria-label={label("account")}
                value={account?.id}
                placeholder={label("chooseAccount")}
                disabled={busy}
                onChange={setSelected}
                options={accounts.map((item, index) => ({
                  value: item.id,
                  label: `${item.email || label("account")} · ${index + 1}${item.id === status.active ? ` · ${label("active")}` : ""}`,
                }))}
              />}
              {!accounts.length && <Button className="provider-chatgpt-signin"
                icon={<img src={logo} width={20} height={20} alt="" />} data-oai-siwc-button
                loading={busy} onClick={() => void perform("signin")}>{label("continue")}</Button>}
              {account && (
                <Button type={account.connected ? "default" : "primary"} data-oai-siwc-button disabled={busy}
                  onClick={() => void perform("signin", account.id)}>{label("reconnect")}</Button>
              )}
              {account?.connected && !active && (
                <Button type="primary" disabled={busy} onClick={() => void perform("activate", account.id)}>{label("activate")}</Button>
              )}
              {accounts.length > 0 && <Button data-oai-siwc-button disabled={busy}
                onClick={() => void perform("signin")}>{label("addAccount")}</Button>}
              {account?.connected && (
                <Button type="text" disabled={busy} onClick={() => void perform("signout", account.id)}>{label("signout")}</Button>
              )}
            </div>
          </div>
        )}
      </section>
      {active && !waiting && (
        <section>
          <div className="provider-workspace-section-heading">
            <h3>{label("models")}</h3>
            <Button disabled={busy} onClick={() => void perform("refresh")}>{label("refresh")}</Button>
          </div>
          <List size="small" dataSource={status?.models || []} locale={{ emptyText: label("noModels") }}
            rowKey="slug" renderItem={model => <List.Item>{model.display_name}</List.Item>} />
        </section>
      )}
    </div>
    <Modal open={welcome} title={label("welcome")} onCancel={() => setWelcome(false)}
      footer={<Button type="primary" onClick={() => setWelcome(false)}>{label("gotIt")}</Button>}>
      {label("usageNotice")}
    </Modal>
  </>;
}
