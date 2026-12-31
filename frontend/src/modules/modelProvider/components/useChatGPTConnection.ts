import { useCallback, useEffect, useState } from "react";
import { useLatest } from "ahooks";
import type { ChatGPTProviderAction, ChatGPTProviderActionResponse, ChatGPTProviderStatus } from "@/api/generated/core-client";
import {
  closeCloudLoginPopup,
  getExternalBrowserBridge,
  reserveCloudLoginPopup,
  type ReservedCloudLoginPopup,
} from "@/runtime/desktopBridge";
import { modelProvidersApi, unwrapModelProviderData, withModelProviderJsonOptions } from "../api";

type ConnectionAction = "signin" | "activate" | "refresh" | "signout" | "cancel";
type ModelAction = "add_models" | "remove_models";
type LoginLink = { attempt?: string; href: string; blocked?: boolean };

function loginLink(data: ChatGPTProviderActionResponse): LoginLink {
  const url = new URL(data.authorization_url || "");
  if (url.origin !== "https://auth.openai.com" || url.pathname !== "/api/accounts/authorize" ||
    url.username || url.password || url.hash || !url.searchParams.get("state")) {
    throw new Error("Invalid ChatGPT authorization URL");
  }
  return { attempt: data.attempt_id, href: url.href };
}

async function requestStatus(signal?: AbortSignal) {
  const response = await modelProvidersApi.apiCoreModelProvidersChatgptPlanGet(
    withModelProviderJsonOptions({ signal, silentError: true, timeout: 6000 }),
  );
  return unwrapModelProviderData<ChatGPTProviderStatus>(response.data);
}

async function postAction(action: ChatGPTProviderAction, signal?: AbortSignal) {
  const timeout = ["resume", "signin", "cancel"].includes(action.action) ? 8000 : 35000;
  const response = await modelProvidersApi.apiCoreModelProvidersChatgptPlanPost(
    { chatGPTProviderAction: action }, withModelProviderJsonOptions({ signal, silentError: true, timeout }),
  );
  return unwrapModelProviderData<ChatGPTProviderActionResponse>(response.data);
}

export function useChatGPTConnection(onReload: () => Promise<void>) {
  const [status, setStatus] = useState<ChatGPTProviderStatus>();
  const [operation, setOperation] = useState<{ action: ConnectionAction | ModelAction; accountId?: string }>();
  const busy = Boolean(operation);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [warning, setWarning] = useState(false);
  const [welcome, setWelcome] = useState(false);
  const [link, setLink] = useState<LoginLink>();
  const [linkFailed, setLinkFailed] = useState(false);
  const [retryCount, setRetryCount] = useState(0);
  const [offline, setOffline] = useState(false);
  const reloadProviders = useLatest(onReload);
  const firstConnection = !status?.accounts?.length;
  const pending = status?.result === "pending";
  const waiting = pending || status?.result === "exchanging";
  const attempt = status?.attempt_id;
  const currentLink = pending && link?.attempt === attempt ? link : undefined;
  const retry = useCallback(() => {
    setOffline(false);
    setLinkFailed(false);
    setRetryCount((count) => count + 1);
  }, []);

  // A remounted panel recovers only the current, unconsumed login. Never
  // persist an authorization URL in browser storage, history or the route.
  useEffect(() => {
    if (!pending || currentLink || busy) return;
    const controller = new AbortController();
    setLinkFailed(false);
    postAction({ action: "resume", attempt_id: attempt }, controller.signal).then((data) => {
      if (controller.signal.aborted) return;
      const restored = loginLink(data);
      if (restored.attempt === attempt) setLink(restored);
      else setLinkFailed(true);
    }).catch(() => {
      if (!controller.signal.aborted) setLinkFailed(true);
    });
    return () => controller.abort();
  }, [pending, currentLink, attempt, busy, retryCount]);

  // One bounded request at a time. Refocus checks immediately even if a
  // background tab's timers were throttled. Network failure backs off.
  const initialized = Boolean(status);
  useEffect(() => {
    if (busy || (initialized && !waiting && !refreshing)) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let inFlight = false;
    let failures = 0;
    const poll = async () => {
      if (inFlight || controller.signal.aborted) return;
      clearTimeout(timer);
      inFlight = true;
      try {
        const next = await requestStatus(controller.signal);
        if (controller.signal.aborted) return;
        failures = 0;
        setOffline(false);
        setLink(current => next.result === "pending" && current?.attempt === next.attempt_id ? current : undefined);
        const signedIn = waiting && next.result === "connected";
        if (signedIn) {
          setError("");
          if (firstConnection) setWelcome(true);
        }
        setStatus(next);
        setRefreshing(false);
        if (signedIn || refreshing) {
          void reloadProviders.current?.().catch(() => setError("requestFailed"));
        }
        if (waiting && (next.result === "pending" || next.result === "exchanging")) {
          timer = setTimeout(poll, 1500);
        }
      } catch {
        if (controller.signal.aborted) return;
        if (++failures >= 3 || !initialized || refreshing) setOffline(true);
        timer = setTimeout(poll, failures >= 3 ? 10000 : 2500);
      } finally {
        inFlight = false;
      }
    };
    const wake = () => { if (!document.hidden) void poll(); };
    if (initialized && !refreshing) timer = setTimeout(poll, 1000);
    else void poll();
    window.addEventListener("focus", wake);
    window.addEventListener("online", wake);
    document.addEventListener("visibilitychange", wake);
    return () => {
      controller.abort();
      clearTimeout(timer);
      window.removeEventListener("focus", wake);
      window.removeEventListener("online", wake);
      document.removeEventListener("visibilitychange", wake);
    };
  }, [initialized, waiting, busy, refreshing, firstConnection, reloadProviders, retryCount]);

  async function changeModels(slugs: string[], remove: boolean) {
    const accountId = status?.active;
    if (!accountId || busy || waiting) throw new Error("ChatGPT account unavailable");
    const action = remove ? "remove_models" : "add_models";
    setOperation({ action, accountId });
    setError("");
    try {
      await postAction({ action, account_id: accountId, model_slugs: slugs });
      // Keep the confirmed selection if the subsequent status read goes offline.
      setStatus(current => {
        if (current?.active !== accountId) return current;
        const hidden = new Set(current.hidden_models);
        for (const slug of slugs) {
          if (remove) hidden.add(slug);
          else hidden.delete(slug);
        }
        return { ...current, hidden_models: [...hidden] };
      });
    } finally {
      setOperation(undefined);
      setRefreshing(true);
    }
  }

  async function perform(action: ConnectionAction, accountId?: string) {
    if (busy) return;
    setOperation({ action, accountId });
    setError("");
    setWarning(false);
    // Keep unaffected accounts usable if the authoritative status read needs a retry.
    function refreshAccounts(reauthorize = false) {
      const affected = accountId || (action === "refresh" ? status?.active : undefined);
      const disconnected = reauthorize || action === "signout";
      setStatus(current => {
        if (!current) return current;
        const active = disconnected && affected === current.active ? ""
          : !reauthorize && action === "activate" && accountId ? accountId : current.active;
        return {
          ...current,
          active,
          accounts: current.accounts?.map(account =>
            disconnected && account.id === affected ? { ...account, connected: false } : account),
          models: active !== current.active ? [] : current.models,
        };
      });
      setRefreshing(true);
    }

    const openBrowser = action === "signin" ? getExternalBrowserBridge() : undefined;
    let popup: ReservedCloudLoginPopup;
    if (action === "signin" && !openBrowser) {
      try {
        popup = reserveCloudLoginPopup();
      } catch {
        popup = null;
      }
    }
    try {
      const data = await postAction(action === "cancel"
        ? { action, attempt_id: attempt }
        : { action, account_id: accountId });
      setOffline(false);
      if (action === "signin") {
        const login = loginLink(data);
        const markBlocked = () => setLink(current => current === login ? { ...current, blocked: true } : current);
        setLink(login);
        setStatus((current) => current && {
          ...current, result: "pending", attempt_id: login.attempt, expires_at: data.expires_at,
        });
        // Desktop shell launch may resolve only when the browser closes.
        // Polling, copying and cancellation must not wait for it.
        try {
          if (openBrowser) void openBrowser(login.href).catch(markBlocked);
          else if (popup && !popup.closed) popup.location.replace(login.href);
          else markBlocked();
        } catch {
          closeCloudLoginPopup(popup);
          markBlocked();
        }
      } else {
        setLink(undefined);
        if (action === "cancel") {
          setStatus((current) => current && { ...current, result: "", attempt_id: undefined, expires_at: undefined });
          return;
        }
        setWarning(Boolean(data.revocation_unconfirmed));
        refreshAccounts();
      }
    } catch (cause) {
      closeCloudLoginPopup(popup);
      const response = (cause as { response?: { status?: number } })?.response;
      if (action === "cancel" && response?.status === 409) {
        setLink(undefined);
        retry();
      } else if (response?.status === 409) {
        setError("reauthorize");
        refreshAccounts(true);
      } else {
        setError("requestFailed");
      }
    } finally {
      setOperation(undefined);
    }
  }

  return {
    status, waiting, operation, perform, changeModels, refreshing, busy, warning, welcome, setWelcome,
    offline, retry, linkFailed, authorizationURL: currentLink?.href,
    error: error || (currentLink?.blocked ? "browserFailed" : ""),
  };
}
