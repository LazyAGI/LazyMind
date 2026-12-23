import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { ConfigProvider } from "antd";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ChatGPTPlanPanel } from "./ChatGPTPlanPanel";

const mocks = vi.hoisted(() => ({ status: vi.fn(), action: vi.fn(), reload: vi.fn() }));
vi.mock("react-i18next", () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock("../api", () => ({
  modelProvidersApi: {
    apiCoreModelProvidersChatgptPlanGet: mocks.status,
    apiCoreModelProvidersChatgptPlanPost: mocks.action,
  },
  unwrapModelProviderData: (data: unknown) => data,
  withModelProviderJsonOptions: (options: unknown) => options,
}));

const authorizationURL = "https://auth.openai.com/api/accounts/authorize?state=fixture";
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
  mocks.action.mockReset().mockResolvedValue({ data: { authorization_url: authorizationURL } });
  mocks.reload.mockReset().mockResolvedValue(undefined);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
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

  it("resumes an existing login, pauses on repeated errors and retries without starting another login", async () => {
    vi.useFakeTimers();
    mocks.status.mockResolvedValueOnce({ data: { result: "pending", active: "" } }).mockRejectedValue(new Error("offline"));
    await act(async () => { renderPanel(); });
    expect(screen.getByText("modelProvider.chatgptPlan.resumePending")).toBeVisible();
    await act(async () => { await vi.advanceTimersByTimeAsync(12000); });
    expect(mocks.status).toHaveBeenCalledTimes(4);
    mocks.status.mockResolvedValueOnce({ data: connected });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.chatgptPlan.retry" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(screen.getByText("First model")).toBeVisible();
    expect(mocks.reload).toHaveBeenCalledOnce();
    expect(mocks.action).not.toHaveBeenCalled();
  });

  it("only displays the models for the active account", async () => {
    mocks.status.mockResolvedValueOnce({ data: connected }).mockResolvedValueOnce({ data: {
      ...connected, active: "second", models: [{ slug: "second-model", display_name: "Second model" }],
    } });
    renderPanel();
    expect(await screen.findByText("First model")).toBeVisible();
    expect(screen.queryByText("modelProvider.chatgptPlan.usageNotice")).not.toBeInTheDocument();
    fireEvent.mouseDown(screen.getByRole("combobox"));
    fireEvent.click(await screen.findByText("second@example.test · 2"));
    expect(screen.queryByText("First model")).not.toBeInTheDocument();
    expect(screen.queryByText("modelProvider.chatgptPlan.refresh")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.chatgptPlan.activate" }));
    expect(await screen.findByText("Second model")).toBeVisible();
    expect(mocks.action).toHaveBeenCalledWith(
      { chatGPTProviderAction: { action: "activate", account_id: "second" } },
      expect.anything(),
    );
  });
});
