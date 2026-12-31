import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ConfigProvider } from "antd";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ChatGPTPlanPanel } from "./ChatGPTPlanPanel";

const mocks = vi.hoisted(() => ({ status: vi.fn(), action: vi.fn(), reload: vi.fn(), copy: vi.fn() }));
const clipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
vi.mock("react-i18next", () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock("@/components/request", () => ({ getLocalizedErrorMessage: (error: Error) => error.message }));
vi.mock("../api", () => ({
  modelProvidersApi: {
    apiCoreModelProvidersChatgptPlanGet: mocks.status,
    apiCoreModelProvidersChatgptPlanPost: mocks.action,
  },
  unwrapModelProviderData: (data: unknown) => data,
  withModelProviderJsonOptions: (options: unknown) => options,
}));

const authorizationURL = "https://auth.openai.com/api/accounts/authorize?state=fixture";
const pending = () => ({
  result: "pending", active: "", attempt_id: "attempt", expires_at: new Date(Date.now() + 600000).toISOString(),
});
const connected = {
  active: "first",
  accounts: [
    { id: "first", email: "first@example.test", connected: true },
    { id: "second", email: "second@example.test", connected: true },
  ],
  models: [{ slug: "first-model", display_name: "First model" }],
  result: "connected",
};
const renderPanel = () => render(
  <ConfigProvider theme={{ token: { motion: false } }}>
    <ChatGPTPlanPanel onReload={mocks.reload} />
  </ConfigProvider>,
);
const signIn = () => screen.findByRole("button", { name: "modelProvider.chatgptPlan.continue" });
const fakePopup = () => {
  const popup = { opener: window, location: { replace: vi.fn() }, close: vi.fn(), closed: false };
  vi.spyOn(window, "open").mockReturnValue(popup as unknown as Window);
  return popup;
};

beforeEach(() => {
  mocks.status.mockReset().mockResolvedValue({ data: { result: "", active: "" } });
  mocks.action.mockReset().mockResolvedValue({ data: { ...pending(), authorization_url: authorizationURL } });
  mocks.reload.mockReset().mockResolvedValue(undefined);
  mocks.copy.mockReset().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: mocks.copy } });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  if (clipboard) Object.defineProperty(navigator, "clipboard", clipboard);
  else Reflect.deleteProperty(navigator, "clipboard");
  vi.restoreAllMocks();
});

describe("ChatGPT sign-in in a browser", () => {
  it("reserves a tab during the click, severs its opener and navigates after validation", async () => {
    const popup = fakePopup();
    renderPanel();
    fireEvent.click(await signIn());
    expect(window.open).toHaveBeenCalledWith("about:blank", "_blank");
    expect(popup.opener).toBeNull();
    expect(popup.location.replace).not.toHaveBeenCalled();
    const link = await screen.findByRole("link", { name: "modelProvider.chatgptPlan.openBrowser" });
    expect(link).toHaveAttribute("href", authorizationURL);
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(popup.location.replace).toHaveBeenCalledWith(authorizationURL);
    expect(popup.close).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.chatgptPlan.copyLink" }));
    expect(await screen.findByText("modelProvider.chatgptPlan.copied")).toBeVisible();
    expect(mocks.copy).toHaveBeenCalledWith(authorizationURL);
    expect(mocks.action).toHaveBeenCalledOnce();
  });

  it.each(["request", "untrusted URL"])("closes the blank tab on a failed %s", async (failure) => {
    const popup = fakePopup();
    if (failure === "request") mocks.action.mockRejectedValueOnce(new Error("offline"));
    else mocks.action.mockResolvedValueOnce({ data: { authorization_url: "https://example.test/api/accounts/authorize" } });
    renderPanel();
    fireEvent.click(await signIn());
    expect(await screen.findByText("modelProvider.chatgptPlan.requestFailed")).toBeVisible();
    expect(popup.close).toHaveBeenCalledOnce();
    expect(popup.location.replace).not.toHaveBeenCalled();
    expect(screen.queryByText("modelProvider.chatgptPlan.openBrowser")).not.toBeInTheDocument();
  });

  it("keeps the manual link after a blocked popup and clears the warning when signed in", async () => {
    vi.spyOn(window, "open").mockReturnValue(null);
    renderPanel();
    const button = await signIn();
    expect(screen.getByRole("status")).toHaveTextContent("modelProvider.chatgptPlan.disconnected");
    vi.useFakeTimers();
    mocks.status.mockResolvedValueOnce({ data: connected });
    await act(async () => { fireEvent.click(button); });
    expect(screen.getByRole("status")).toHaveTextContent("modelProvider.chatgptPlan.authorizing");
    expect(screen.getByText("modelProvider.chatgptPlan.browserFailed")).toBeVisible();
    expect(screen.getByRole("link", { name: "modelProvider.chatgptPlan.openBrowser" })).toHaveAttribute("href", authorizationURL);
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(screen.getByText("First model")).toBeVisible();
    expect(screen.getByRole("status")).toHaveTextContent("modelProvider.chatgptPlan.connected");
    await act(async () => { await vi.advanceTimersByTimeAsync(500); });
    expect(screen.getByText("modelProvider.chatgptPlan.usageNotice")).toBeVisible();
    expect(screen.queryByText("modelProvider.chatgptPlan.browserFailed")).not.toBeInTheDocument();
    expect(screen.queryByText("modelProvider.chatgptPlan.openBrowser")).not.toBeInTheDocument();
    expect(mocks.reload).toHaveBeenCalledOnce();
  });

  it("recovers the same authorization after leaving the panel, then retries polling without starting a new login", async () => {
    vi.useFakeTimers();
    mocks.status.mockResolvedValueOnce({ data: pending() }).mockRejectedValue(new Error("offline"));
    await act(async () => { renderPanel(); });
    expect(screen.getByRole("link", { name: "modelProvider.chatgptPlan.openBrowser" })).toHaveAttribute("href", authorizationURL);
    expect(mocks.action).toHaveBeenCalledWith(
      { chatGPTProviderAction: { action: "resume", attempt_id: "attempt" } }, expect.anything(),
    );
    await act(async () => { await vi.advanceTimersByTimeAsync(12000); });
    expect(mocks.status).toHaveBeenCalledTimes(4);
    expect(screen.getByRole("button", { name: "modelProvider.chatgptPlan.copyLink" })).toBeEnabled();
    mocks.status.mockResolvedValueOnce({ data: connected });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.chatgptPlan.retry" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(screen.getByText("First model")).toBeVisible();
    expect(mocks.reload).toHaveBeenCalledOnce();
    expect(mocks.action).toHaveBeenCalledOnce();
    expect(screen.queryByText("modelProvider.chatgptPlan.copyLink")).not.toBeInTheDocument();
  });

  it("keeps cancellation usable when opening the desktop browser never resolves", async () => {
    vi.stubGlobal("lazymindDesktop", { openExternal: vi.fn(() => new Promise(() => {})) });
    renderPanel();
    fireEvent.click(await signIn());
    const cancel = await screen.findByRole("button", { name: "modelProvider.chatgptPlan.cancel" });
    expect(cancel).toBeEnabled();
    fireEvent.click(cancel);
    expect(await signIn()).toBeEnabled();
    expect(mocks.action).toHaveBeenLastCalledWith(
      { chatGPTProviderAction: { action: "cancel", attempt_id: "attempt" } }, expect.anything(),
    );
    expect(screen.queryByText("modelProvider.chatgptPlan.copyLink")).not.toBeInTheDocument();
  });

  it("supports manual copy after a denied write and hides the URL once the callback starts", async () => {
    mocks.status.mockResolvedValueOnce({ data: pending() })
      .mockResolvedValueOnce({ data: { ...pending(), result: "exchanging" } });
    mocks.copy.mockRejectedValueOnce(new Error("denied"));
    renderPanel();
    fireEvent.click(await screen.findByText("modelProvider.chatgptPlan.copyLink"));
    const field = await screen.findByLabelText("modelProvider.chatgptPlan.copyManually");
    expect(field).toHaveValue(authorizationURL);
    expect(field).toHaveAttribute("readonly");
    fireEvent(window, new Event("focus"));
    expect(await screen.findByText("modelProvider.chatgptPlan.exchanging")).toBeVisible();
    expect(screen.queryByText("modelProvider.chatgptPlan.copyLink")).not.toBeInTheDocument();
    expect(screen.queryByDisplayValue(authorizationURL)).not.toBeInTheDocument();
    expect(screen.getByText("modelProvider.chatgptPlan.cancel")).toBeVisible();
  });

  it("never exposes the previous link if a new attempt replaces it", async () => {
    mocks.status.mockResolvedValueOnce({ data: pending() })
      .mockResolvedValueOnce({ data: { ...pending(), attempt_id: "other" } });
    renderPanel();
    expect(await screen.findByText("modelProvider.chatgptPlan.copyLink")).toBeVisible();
    fireEvent(window, new Event("focus"));
    expect(await screen.findByText("modelProvider.chatgptPlan.restart")).toBeVisible();
    expect(screen.queryByText("modelProvider.chatgptPlan.copyLink")).not.toBeInTheDocument();
  });

  it("allows manual copy if the browser never answers the clipboard request", async () => {
    vi.useFakeTimers();
    mocks.status.mockResolvedValue({ data: pending() });
    mocks.copy.mockReturnValueOnce(new Promise(() => {}));
    await act(async () => { renderPanel(); });
    fireEvent.click(screen.getByText("modelProvider.chatgptPlan.copyLink"));
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(screen.getByLabelText("modelProvider.chatgptPlan.copyManually")).toHaveValue(authorizationURL);
    expect(screen.getByRole("button", { name: "modelProvider.chatgptPlan.cancel" })).toBeEnabled();
  });

  it("removes a stale link at its deadline even if polling is unavailable", async () => {
    vi.useFakeTimers();
    mocks.status.mockResolvedValueOnce({ data: { ...pending(), expires_at: new Date(Date.now() + 1500).toISOString() } })
      .mockRejectedValue(new Error("offline"));
    await act(async () => { renderPanel(); });
    expect(screen.getByText("modelProvider.chatgptPlan.copyLink")).toBeVisible();
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(screen.queryByText("modelProvider.chatgptPlan.copyLink")).not.toBeInTheDocument();
    expect(screen.getByText("modelProvider.chatgptPlan.restart")).toBeVisible();
  });

  it("shows the supplier workspace without API key fields or unavailable model actions before sign-in", async () => {
    renderPanel();
    expect(await signIn()).toHaveAttribute("data-oai-siwc-button");
    expect(screen.getByRole("heading", { name: "modelProvider.chatgptPlan.account" })).toBeVisible();
    expect(screen.getByText("modelProvider.chatgptPlan.connectForModels")).toBeVisible();
    expect(screen.getByRole("button", { name: "modelProvider.workspace.getModelList" })).toBeDisabled();
    expect(screen.getByRole("textbox", { name: "modelProvider.workspace.searchModel" })).toBeDisabled();
    expect(screen.queryByText("modelProvider.apiKeyLabel")).not.toBeInTheDocument();
    expect(screen.queryByText("modelProvider.customModel")).not.toBeInTheDocument();
  });

  it("uses the regular model list with search, filters, removal and catalog refresh", async () => {
    mocks.status.mockResolvedValueOnce({ data: {
      ...connected,
      models: [...connected.models, { slug: "other-id", display_name: "Another model" }],
    } }).mockResolvedValueOnce({ data: connected });
    renderPanel();
    const section = await screen.findByRole("region", { name: "modelProvider.workspace.models" });
    expect(within(section).getByRole("heading")).toHaveTextContent("modelProvider.workspace.models 2");
    const row = within(section).getByRole("listitem", { name: "First model" });
    expect(row).toHaveClass("saved-provider-model-row");
    expect(row.querySelector(".model-type-badge")).toHaveAttribute("data-model-type", "chat");
    expect(within(row).getByRole("button", { name: "modelProvider.deleteModelAria" })).toBeEnabled();
    expect(within(row).queryByRole("button", { name: "modelProvider.editModelAria" })).not.toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "First model" })).toBeVisible();
    expect(within(section).queryByText("modelProvider.customModel")).not.toBeInTheDocument();
    const input = within(section).getByRole("textbox", { name: "modelProvider.workspace.searchModel" });
    fireEvent.change(input, { target: { value: " OTHER-id " } });
    expect(within(section).queryByText("First model")).not.toBeInTheDocument();
    expect(within(section).getByText("Another model")).toBeVisible();
    fireEvent.click(within(section).getByText("modelProvider.taskTab.image"));
    expect(within(section).getByText("modelProvider.workspace.noMatchingModels")).toBeVisible();
    fireEvent.click(within(section).getByText("modelProvider.taskTab.chat"));
    expect(within(section).getByText("Another model")).toBeVisible();
    fireEvent.change(input, { target: { value: "" } });
    fireEvent.click(within(section).getByRole("button", { name: "modelProvider.workspace.getModelList" }));
    await waitFor(() => expect(mocks.reload).toHaveBeenCalledOnce());
    expect(mocks.action).toHaveBeenCalledWith(
      { chatGPTProviderAction: { action: "refresh" } }, expect.anything(),
    );
    expect(within(section).getByText("First model")).toBeVisible();
    expect(within(section).queryByText("Another model")).not.toBeInTheDocument();
    expect(await screen.findByRole("dialog")).toBeVisible();
  });

  it("keeps removed models out of the saved list until explicitly restored from the catalog", async () => {
    let hidden: string[] = [];
    mocks.status.mockImplementation(async () => ({ data: { ...connected, hidden_models: hidden } }));
    mocks.action.mockImplementation(async ({ chatGPTProviderAction: request }) => {
      if (request.action === "remove_models") hidden = request.model_slugs;
      if (request.action === "add_models") hidden = [];
      return { data: {} };
    });
    renderPanel();
    const section = within(await screen.findByRole("region", { name: "modelProvider.workspace.models" }));
    fireEvent.click(section.getByRole("button", { name: "modelProvider.deleteModelAria" }));
    expect(await section.findByText("modelProvider.chatgptPlan.allRemoved")).toBeVisible();
    expect(mocks.action).toHaveBeenCalledWith(
      { chatGPTProviderAction: { action: "remove_models", account_id: "first", model_slugs: ["first-model"] } },
      expect.anything(),
    );
    const fetch = section.getByRole("button", { name: "modelProvider.workspace.getModelList" });
    await waitFor(() => expect(fetch).toBeEnabled());
    fireEvent.click(fetch);
    const drawer = within(await screen.findByRole("dialog"));
    const add = await drawer.findByRole("button", { name: "modelProvider.catalog.addModel" });
    await waitFor(() => expect(add).toBeEnabled());
    expect(section.queryByText("First model")).not.toBeInTheDocument();
    fireEvent.click(add);
    expect(await section.findByText("First model")).toBeVisible();
    expect(mocks.action).toHaveBeenLastCalledWith(
      { chatGPTProviderAction: { action: "add_models", account_id: "first", model_slugs: ["first-model"] } },
      expect.anything(),
    );
    expect(await drawer.findByRole("button", { name: "modelProvider.catalog.removeModel" })).toBeEnabled();
  });

  it("reconnects a disconnected account from its own row", async () => {
    const popup = fakePopup();
    mocks.status.mockResolvedValueOnce({ data: { ...connected, active: "", accounts: [
      { ...connected.accounts[1], connected: false },
    ] } });
    renderPanel();
    const row = await screen.findByRole("group", { name: "second@example.test" });
    expect(within(row).getByText("modelProvider.chatgptPlan.disconnected")).toBeVisible();
    expect(within(row).queryByRole("button", { name: "modelProvider.chatgptPlan.signout" })).not.toBeInTheDocument();
    expect(screen.queryByText("First model")).not.toBeInTheDocument();
    fireEvent.click(within(row).getByRole("button", { name: "modelProvider.chatgptPlan.reconnect" }));
    expect(await screen.findByText("modelProvider.chatgptPlan.copyLink")).toBeVisible();
    expect(mocks.action).toHaveBeenCalledWith(
      { chatGPTProviderAction: { action: "signin", account_id: "second" } }, expect.anything(),
    );
    expect(popup.location.replace).toHaveBeenCalledWith(authorizationURL);
    expect(screen.getByRole("button", { name: "modelProvider.chatgptPlan.cancel" })).toBeEnabled();
  });

  it("clears the active model list after disconnecting and keeps the account available to reconnect", async () => {
    mocks.status.mockResolvedValueOnce({ data: connected }).mockResolvedValueOnce({ data: {
      result: "", active: "", accounts: [{ ...connected.accounts[0], connected: false }], models: [],
    } });
    mocks.action.mockResolvedValueOnce({ data: { revocation_unconfirmed: true } });
    renderPanel();
    const first = await screen.findByRole("group", { name: "first@example.test" });
    fireEvent.click(within(first).getByRole("button", { name: "modelProvider.chatgptPlan.signout" }));
    expect(await screen.findByText("modelProvider.chatgptPlan.revocationUnconfirmed")).toBeVisible();
    expect(mocks.action).toHaveBeenCalledWith(
      { chatGPTProviderAction: { action: "signout", account_id: "first" } }, expect.anything(),
    );
    expect(screen.queryByText("First model")).not.toBeInTheDocument();
    expect(within(first).getByRole("button", { name: "modelProvider.chatgptPlan.reconnect" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "modelProvider.workspace.getModelList" })).toBeDisabled();
  });

  it("rechecks a successful account switch after a failed status request without repeating the action", async () => {
    mocks.status.mockResolvedValueOnce({ data: connected })
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ data: {
        ...connected, active: "second", models: [{ slug: "second-model", display_name: "Second model" }],
      } });
    mocks.reload.mockReturnValueOnce(new Promise(() => {}));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "modelProvider.chatgptPlan.activate" }));
    expect(await screen.findByText("modelProvider.chatgptPlan.offline")).toBeVisible();
    expect(screen.queryByText("First model")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "modelProvider.chatgptPlan.addAccount" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.chatgptPlan.retry" }));
    expect(await screen.findByText("Second model")).toBeVisible();
    expect(screen.queryByText("modelProvider.chatgptPlan.offline")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "modelProvider.workspace.getModelList" })).toBeEnabled();
    expect(mocks.action).toHaveBeenCalledOnce();
    expect(mocks.reload).toHaveBeenCalledOnce();
  });

  it("removes disconnected models immediately and automatically reloads the account list when back online", async () => {
    vi.useFakeTimers();
    mocks.status.mockResolvedValueOnce({ data: connected })
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ data: {
        result: "", active: "", accounts: [connected.accounts[1]], models: [],
      } });
    await act(async () => { renderPanel(); });
    const first = screen.getByRole("group", { name: "first@example.test" });
    await act(async () => { fireEvent.click(within(first).getByText("modelProvider.chatgptPlan.signout")); });
    expect(screen.getByText("modelProvider.chatgptPlan.offline")).toBeVisible();
    expect(screen.queryByText("First model")).not.toBeInTheDocument();
    expect(within(first).getByRole("button", { name: "modelProvider.chatgptPlan.reconnect" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "modelProvider.chatgptPlan.activate" })).toBeEnabled();
    await act(async () => { await vi.advanceTimersByTimeAsync(2500); });
    expect(screen.queryByText("modelProvider.chatgptPlan.offline")).not.toBeInTheDocument();
    expect(screen.queryByText("first@example.test")).not.toBeInTheDocument();
    expect(screen.getByRole("group", { name: "second@example.test" })).toBeVisible();
    expect(mocks.action).toHaveBeenCalledOnce();
    expect(mocks.reload).toHaveBeenCalledOnce();
  });

  it.each(["refresh", "activate"])("revalidates a 409 on %s without disconnecting other accounts", async action => {
    const refresh = action === "refresh";
    const affected = refresh ? "first" : "second";
    mocks.action.mockRejectedValueOnce({ response: { status: 409 } });
    mocks.status.mockResolvedValueOnce({ data: connected }).mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ data: {
        ...connected,
        accounts: connected.accounts.map(item => ({ ...item, connected: item.id !== affected })),
        result: refresh ? "reauthorize" : "connected",
        models: refresh ? [] : connected.models,
      } });
    renderPanel();
    fireEvent.click(await screen.findByRole("button", {
      name: refresh ? "modelProvider.workspace.getModelList" : "modelProvider.chatgptPlan.activate",
    }));
    expect(await screen.findByText("modelProvider.chatgptPlan.offline")).toBeVisible();
    expect(screen.getByText("modelProvider.chatgptPlan.reauthorize")).toBeVisible();
    const target = screen.getByRole("group", { name: `${affected}@example.test` });
    expect(within(target).getByText("modelProvider.chatgptPlan.disconnected")).toBeVisible();
    expect(within(target).getByRole("button", { name: "modelProvider.chatgptPlan.reconnect" })).toBeEnabled();
    if (refresh) {
      expect(screen.queryByText("First model")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "modelProvider.chatgptPlan.activate" })).toBeEnabled();
    } else {
      expect(screen.getByText("First model")).toBeVisible();
      expect(screen.getByRole("status")).toHaveTextContent("modelProvider.chatgptPlan.connected");
    }
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.chatgptPlan.retry" }));
    await waitFor(() => expect(mocks.reload).toHaveBeenCalledOnce());
    expect(screen.queryByText("modelProvider.chatgptPlan.offline")).not.toBeInTheDocument();
    expect(mocks.action).toHaveBeenCalledOnce();
  });

  it("shows the active account inline and switches its models in one action", async () => {
    mocks.status.mockResolvedValueOnce({ data: connected }).mockResolvedValueOnce({ data: {
      ...connected, active: "second", models: [{ slug: "second-model", display_name: "Second model" }],
    } });
    renderPanel();
    expect(await screen.findByText("First model")).toBeVisible();
    expect(screen.queryByText("modelProvider.chatgptPlan.usageNotice")).not.toBeInTheDocument();
    const first = screen.getByRole("group", { name: "first@example.test" });
    const second = screen.getByRole("group", { name: "second@example.test" });
    expect(within(first).getByText("modelProvider.chatgptPlan.active")).toBeVisible();
    expect(within(first).queryByText("modelProvider.chatgptPlan.activate")).not.toBeInTheDocument();
    fireEvent.click(within(second).getByRole("button", { name: "modelProvider.chatgptPlan.activate" }));
    expect(await screen.findByText("Second model")).toBeVisible();
    expect(within(second).getByText("modelProvider.chatgptPlan.active")).toBeVisible();
    expect(screen.queryByText("First model")).not.toBeInTheDocument();
    expect(mocks.action).toHaveBeenCalledWith(
      { chatGPTProviderAction: { action: "activate", account_id: "second" } },
      expect.anything(),
    );
  });
});
