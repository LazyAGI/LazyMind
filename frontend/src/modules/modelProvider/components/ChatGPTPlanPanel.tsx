import { useEffect, useState } from "react";
import { Alert, Button, Modal, Spin } from "antd";
import { CheckCircleFilled, CheckOutlined, ClockCircleOutlined, CopyOutlined, LoadingOutlined, PlusOutlined, UserOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import ExternalLink from "@/components/ExternalLink";
import type { ChatGPTModel } from "@/api/generated/core-client";
import type { ProviderModel } from "../pages/ModelProvidersPage";
import { ModelTaskTabs, matchesModelTaskFilter, type ModelTaskFilter } from "./ModelTaskTabs";
import { ProviderModelToolbar } from "./ProviderModelToolbar";
import { ProviderModelCatalogDrawer } from "./ProviderModelCatalogDrawer";
import { SavedProviderModels } from "./SavedProviderModels";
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
    <div className="provider-chatgpt-title">
      <strong>{label(title)}</strong>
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

function ChatGPTModels({ models, hidden, waiting, busy, refreshing, error, onRefresh, onChange }: {
  models: ChatGPTModel[];
  hidden: string[];
  waiting: boolean;
  busy: boolean;
  refreshing: boolean;
  error?: string;
  onRefresh?: () => void;
  onChange: (slugs: string[], remove: boolean) => Promise<void>;
}) {
  const { t } = useTranslation();
  const [catalogOpen, setCatalogOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<ModelTaskFilter>("all");
  const query = search.trim().toLowerCase();
  const excluded = new Set(hidden);
  const saved = models.filter(model => !excluded.has(model.slug))
    .map<ProviderModel>(({ slug, display_name }) => ({
      id: slug, name: display_name || slug, capability: "LLM_CHAT", builtIn: true, enabled: true, vision: false,
    }));
  const matches = saved.filter(({ name, id }) => name.toLowerCase().includes(query) || id.toLowerCase().includes(query));
  const empty = !onRefresh
    ? t(waiting ? "modelProvider.chatgptPlan.waitingModels" : "modelProvider.chatgptPlan.connectForModels")
    : filter === "all" && !query
      ? t(models.length ? "modelProvider.chatgptPlan.allRemoved" : "modelProvider.chatgptPlan.noModels")
      : t("modelProvider.workspace.noMatchingModels");

  return (
    <section className="provider-workspace-models" aria-label={t("modelProvider.workspace.models")}>
      <ProviderModelToolbar count={saved.length} search={search} onSearch={setSearch}
        disabled={busy || waiting} loading={refreshing} onRefresh={onRefresh && (() => {
          setCatalogOpen(true);
          onRefresh();
        })} />
      <ModelTaskTabs models={matches} value={filter} onChange={setFilter} />
      <SavedProviderModels
        disabled={busy || waiting}
        onRemove={model => onChange([model.id], true)}
        providerName="ChatGPT Plan"
        providerLogoDataUrl={logo}
        models={matches.filter(model => matchesModelTaskFilter(model, filter))}
        loading={refreshing}
        emptyDescription={empty}
        capabilityLabel={() => t("modelProvider.capability.llmChat")}
      />
      {catalogOpen && onRefresh && <ProviderModelCatalogDrawer
        open
        providerName={t("modelProvider.chatgptPlan.name")}
        providerLogoDataUrl={logo}
        protocolName="ChatGPT Plan"
        models={saved.map(model => ({ ...model, name: model.id }))}
        managedCatalog={{
          models: models.map(({ slug }) => ({ id: slug, name: slug, model_type: "llm", added: !excluded.has(slug) })),
          change: onChange,
          error,
        }}
        modelsLoading={busy || waiting || refreshing}
        onRefreshModels={onRefresh}
        onClose={() => setCatalogOpen(false)}
      />}
    </section>
  );
}

export function ChatGPTPlanPanel({ onReload }: { onReload: () => Promise<void> }) {
  const { t } = useTranslation();
  const label = (name: string) => t(`modelProvider.chatgptPlan.${name}`);
  const {
    status, waiting, operation, perform, changeModels, refreshing, busy, warning, welcome, setWelcome,
    offline, retry, linkFailed, authorizationURL, error,
  } = useChatGPTConnection(onReload);
  const accounts = status?.accounts || [];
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
      <div className="provider-workspace-supplier-actions">
        <ExternalLink href="https://chatgpt.com/#settings/Usage">{label("usage")}</ExternalLink>
      </div>
    </header>
    <div className="provider-workspace-scroll provider-chatgpt-plan">
      <section className="provider-workspace-api-keys" aria-label={label("account")}>
        {offline && <Alert type="warning" showIcon message={label("offline")}
          action={<Button size="small" onClick={retry}>{label("retry")}</Button>} />}
        {error && <Alert type="error" showIcon message={label(error)} />}
        {warning && <Alert type="warning" showIcon message={label("revocationUnconfirmed")} />}
        {failure && !error && <Alert type="warning" showIcon message={label(failure)} />}
        {!status && !offline && <Spin />}
        {status && <>
          <div className="provider-workspace-key-heading">
            <h3>{label("account")}</h3>
            {!waiting && <div className="provider-workspace-key-actions">
              <Button
                className="provider-workspace-action"
                icon={accounts.length ? <PlusOutlined aria-hidden="true" /> : <img src={logo} width={16} height={16} alt="" />}
                data-oai-siwc-button
                loading={operation?.action === "signin" && !operation.accountId}
                disabled={busy}
                onClick={() => void perform("signin")}
              >{label(accounts.length ? "addAccount" : "continue")}</Button>
            </div>}
          </div>
          <div className="provider-key-field-row">
            <div className="provider-workspace-keys">
              {!accounts.length && !waiting && <p className="provider-workspace-key-empty">{label("description")}</p>}
              {accounts.map((item, index) => {
                const current = connected && item.id === status.active;
                const available = item.connected && !(item.id === status.active && result === "reauthorize");
                const name = item.email || `${label("account")} ${index + 1}`;
                const action = operation?.accountId === item.id ? operation.action : undefined;
                return (
                  <div className="provider-workspace-key provider-key-row provider-chatgpt-account" key={item.id}
                    role="group" aria-label={name}>
                    <UserOutlined aria-hidden="true" />
                    <span className="provider-chatgpt-email" title={name}>{name}</span>
                    {current && <span className="provider-workspace-key-state is-enabled">
                      <CheckCircleFilled aria-hidden="true" /> {label("active")}
                    </span>}
                    {!available && <span className="provider-workspace-key-state">{label("disconnected")}</span>}
                    <div className="provider-chatgpt-row-actions">
                      {available && !current && <Button type="link" disabled={busy || waiting} loading={action === "activate"}
                        onClick={() => void perform("activate", item.id)}>{label("activate")}</Button>}
                      <Button type={available ? "text" : "link"} data-oai-siwc-button disabled={busy || waiting}
                        loading={action === "signin"} onClick={() => void perform("signin", item.id)}>{label("reconnect")}</Button>
                      {item.connected && <Button type="text" disabled={busy || waiting} loading={action === "signout"}
                        onClick={() => void perform("signout", item.id)}>{label("signout")}</Button>}
                    </div>
                  </div>
                );
              })}
              {waiting && <AuthorizationActions
                key={status.attempt_id}
                url={authorizationURL}
                expiresAt={status.expires_at}
                exchanging={result === "exchanging"}
                linkFailed={linkFailed}
                busy={busy}
                onCancel={() => void perform("cancel")}
                onRestart={() => void perform("signin")}
              />}
            </div>
          </div>
        </>}
      </section>
      {status && <ChatGPTModels
        key={status.active}
        models={connected ? status.models || [] : []}
        hidden={status.hidden_models || []}
        onChange={changeModels}
        error={offline ? label("offline") : error ? label(error) : undefined}
        waiting={waiting}
        busy={busy}
        refreshing={operation?.action === "refresh" || (refreshing && !offline)}
        onRefresh={connected ? () => void perform("refresh") : undefined}
      />}
    </div>
    <Modal open={welcome} title={label("welcome")} onCancel={() => setWelcome(false)}
      footer={<Button type="primary" onClick={() => setWelcome(false)}>{label("gotIt")}</Button>}>
      {label("usageNotice")}
    </Modal>
  </>;
}
