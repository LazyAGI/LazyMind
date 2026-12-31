import { useState } from "react";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { ConfigProvider, message } from "antd";
import { createMemoryRouter, RouterProvider } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SettingsNavigationGuard } from "@/modules/settings/SettingsNavigationGuard";
import { ProviderWorkspace } from "./ProviderWorkspace";
import type { AddedProvider } from "../pages/ModelProvidersPage";

const mocks = vi.hoisted(() => ({
  i18n: { resolvedLanguage: "en-US" },
  chatGPTStatus: vi.fn(),
  chatGPTAction: vi.fn(),
  addKey: vi.fn(),
  deleteKey: vi.fn(),
  updateEndpoint: vi.fn(),
  setActiveKey: vi.fn(),
  createGroup: vi.fn(),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(),
  resetProvider: vi.fn(),
  getModels: vi.fn(),
  getRequestConfig: vi.fn(),
  updateRequestConfig: vi.fn(),
  probe: vi.fn(),
  logoObservers: [] as Array<(busy: boolean) => void>,
}));
vi.mock("../modelProbe", () => ({ probeModel: mocks.probe, probeFailureCode: () => "connection_error" }));
vi.mock("./CustomLogoPicker", () => ({
  CustomLogoPicker: ({ value, onChange, onBusyChange }: { value?: string; onChange: (value: string) => void; onBusyChange: (busy: boolean) => void }) => {
    mocks.logoObservers.push(onBusyChange);
    return <input aria-label="Test supplier logo" value={value || ""} onChange={(event) => onChange(event.target.value)} />;
  },
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    i18n: mocks.i18n,
    t: (key: string) => key,
  }),
}));
vi.mock("@/components/request", () => ({
  getLocalizedErrorMessage: (error: Error) => error.message,
}));
vi.mock("../api", () => ({
  modelProvidersApi: {
    apiCoreModelProvidersChatgptPlanGet: mocks.chatGPTStatus,
    apiCoreModelProvidersChatgptPlanPost: mocks.chatGPTAction,
    apiCoreModelProvidersModelProviderIdGroupsGroupIdModelsGet: mocks.getModels,
    apiCoreModelProvidersModelProviderIdGroupsPost: mocks.createGroup,
  },
  createCustomProvider: mocks.createProvider,
  updateCustomProviderName: mocks.updateProvider,
  deleteCustomProvider: mocks.deleteProvider,
  resetProvider: mocks.resetProvider,
  unwrapModelProviderData: (data: unknown) => data,
  modelProvidersDefaultApi: {
    apiCoreModelProvidersModelProviderIdGroupsGroupIdKeysPost: mocks.addKey,
    apiCoreModelProvidersModelProviderIdGroupsGroupIdKeysDelete:
      mocks.deleteKey,
  },
  updateProviderEndpoint: mocks.updateEndpoint,
  setProviderActiveKey: mocks.setActiveKey,
  withModelProviderJsonOptions: (value: unknown) => value,
  getProviderRequestConfig: mocks.getRequestConfig,
  updateProviderRequestConfig: mocks.updateRequestConfig,
}));
const provider: AddedProvider = {
  id: "openai",
  name: "OpenAI",
  source: "OpenAI",
  brand: "OpenAI",
  headline: "",
  baseUrl: "https://api.example.test/v1",
  capabilities: ["LLM_CHAT"],
  models: [],
  groups: [
    {
      id: "primary",
      name: "Primary",
      source: "OpenAI",
      baseUrl: "https://api.example.test/v1",
      apiKeyConfigured: true,
      verified: true,
      keys: [{ id: "opaque-primary", masked: "********1234", enabled: true }],
      models: [
        {
          id: "model-id",
          name: "fixture-model",
          capability: "LLM_CHAT",
          builtIn: true,
          enabled: true,
          maxInputTokens: "128K",
        },
      ],
    },
  ],
};
const standardInformationProvider: AddedProvider = {
  ...provider,
  id: "ark-standard",
  name: "Doubao",
  brand: "Doubao",
  source: "Doubao",
  brandKey: "Doubao",
  serviceKey: "standard",
  groups: [{ ...provider.groups[0], source: "Doubao" }],
};
const codingInformationProvider: AddedProvider = {
  ...standardInformationProvider,
  id: "ark-coding",
  name: "DoubaoCodingPlan",
  serviceKey: "coding",
  baseUrl: "https://coding.example.test/v1",
  groups: [],
};
function setup(
  overrides: Partial<React.ComponentProps<typeof ProviderWorkspace>> = {},
  guarded = false,
) {
  let updateConfiguredProviders: (
    providers: AddedProvider[],
  ) => void = () => {};
  const callbacks = {
    setProvider: (next: AddedProvider) => updateConfiguredProviders([next]),
    onReload: vi.fn().mockResolvedValue(undefined),
    onDeleteModel: vi.fn(),
    onRetry: vi.fn(),
  };
  function Harness() {
    const [drawer, setDrawer] = useState(false);
    const [configuredProviders, setConfiguredProviders] = useState([provider]);
    updateConfiguredProviders = setConfiguredProviders;
    return (
      <>
        <ProviderWorkspace
          providers={[provider]}
          configuredProviders={configuredProviders}
          loading={false}
          loadError={false}
          onRetry={callbacks.onRetry}
          capabilityLabel={(type) => type}
          onLoadModels={vi.fn()}
          modelsLoading={{}}
          onAddModel={vi.fn()}
          onSyncModels={vi.fn()}
          onEditModel={vi.fn()}
          onDeleteModel={callbacks.onDeleteModel}
          onCheck={vi.fn()}
          checking={{}}
          onReload={callbacks.onReload}
          cloudContent={<p>Cloud login</p>}
          onBack={() => setDrawer(true)}
          {...overrides}
        />
        {drawer ? <p>Settings overview open</p> : null}
      </>
    );
  }
  if (guarded) {
    const router = createMemoryRouter(
      [
        {
          path: "/settings",
          element: (
            <SettingsNavigationGuard>
              <Harness />
            </SettingsNavigationGuard>
          ),
        },
      ],
      { initialEntries: ["/settings"] },
    );
    render(
      <ConfigProvider theme={{ token: { motion: false } }}>
        <RouterProvider router={router} />
      </ConfigProvider>,
    );
  } else
    render(
      <ConfigProvider theme={{ token: { motion: false } }}>
        <Harness />
      </ConfigProvider>,
    );
  return callbacks;
}
function openInlineKeyForm() {
  fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addKey" }));
}
beforeEach(() => {
  vi.clearAllMocks();
  mocks.i18n.resolvedLanguage = "en-US";
  mocks.logoObservers = [];
  mocks.getRequestConfig.mockResolvedValue({ default_protocol: "openai", protocols: [{ protocol: "openai", name: "OpenAI", base_url: provider.baseUrl, default_base_url: provider.baseUrl, supported: true }], advanced: {} });
  mocks.updateRequestConfig.mockResolvedValue({});
  mocks.probe.mockResolvedValue({ status: "passed", code: "ok", model_type: "llm", elapsed_ms: 12 });
  mocks.addKey.mockResolvedValue({ data: { success: true } });
  mocks.deleteKey.mockResolvedValue({ data: { success: true } });
  mocks.createGroup.mockResolvedValue({
    data: { id: "new-private-record", is_verified: true },
  });
  mocks.createProvider.mockResolvedValue({
    id: "created-supplier",
    group_id: "created-private-record",
  });
  mocks.updateProvider.mockResolvedValue({ id: "custom" });
  mocks.deleteProvider.mockResolvedValue({ id: "custom" });
  mocks.getModels.mockResolvedValue({ data: { models: [] } });
  mocks.setActiveKey.mockResolvedValue({
    group_id: "backup",
    key_id: "opaque-backup",
  });
});

describe("supplier navigation accessibility", () => {
  afterEach(() => vi.restoreAllMocks());

  function narrowViewport() {
    const original = window.matchMedia;
    vi.spyOn(window, "matchMedia").mockImplementation((query) => ({
      ...original(query), matches: query === "(max-width: 800px)",
    }));
  }

  it("announces the pressed supplier filter", () => {
    setup();
    const all = screen.getByRole("button", { name: "modelProvider.workspace.all" });
    const configured = screen.getByRole("button", { name: "modelProvider.workspace.configured" });
    expect(all).toHaveAttribute("aria-pressed", "true");
    expect(configured).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(configured);
    expect(all).toHaveAttribute("aria-pressed", "false");
    expect(configured).toHaveAttribute("aria-pressed", "true");
  });

  it("moves narrow-screen focus into detail and back to the selected supplier", () => {
    narrowViewport();
    setup();
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    const supplier = navigation.getByRole("button", { name: "OpenAI" });
    supplier.focus();
    fireEvent.click(supplier);
    const title = within(screen.getByRole("heading", { name: "OpenAI", level: 2 })).getByRole("button");
    expect(title).toHaveFocus();
    const back = screen.getByRole("button", { name: "modelProvider.workspace.suppliers" });
    expect(back).toHaveTextContent("modelProvider.workspace.suppliers");
    back.focus();
    fireEvent.click(back);
    expect(supplier).toHaveFocus();
    expect(document.querySelector(".provider-workspace")).not.toHaveClass("is-mobile-detail");
  });

  it("restores focus to a nested service after returning from narrow-screen detail", () => {
    narrowViewport();
    const services = [provider, standardInformationProvider, codingInformationProvider];
    setup({ providers: services, configuredProviders: services });
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    fireEvent.click(navigation.getByRole("button", { name: "Volcengine" }));
    const supplier = navigation.getByRole("button", { name: "Coding Plan" });
    supplier.focus();
    fireEvent.click(supplier);
    expect(within(screen.getByRole("heading", { name: "Volcengine · Coding Plan", level: 2 })).getByRole("button")).toHaveFocus();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.suppliers" }));
    expect(supplier).toHaveFocus();
  });

  it("preserves desktop navigation focus when selecting a supplier", () => {
    setup();
    const supplier = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" })).getByRole("button", { name: "OpenAI" });
    supplier.focus();
    fireEvent.click(supplier);
    expect(supplier).toHaveFocus();
  });

  it("returns to search when supplier buttons are temporarily disabled", async () => {
    narrowViewport();
    const unconfigured = { ...provider, groups: [] };
    let finishCreate!: (result: unknown) => void;
    mocks.createGroup.mockImplementationOnce(() => new Promise((resolve) => { finishCreate = resolve; }));
    setup({ providers: [unconfigured], configuredProviders: [unconfigured] });
    fireEvent.click(within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" })).getByRole("button", { name: "OpenAI" }));
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.getModelList" }));
    await waitFor(() => expect(mocks.createGroup).toHaveBeenCalledOnce());
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.suppliers" }));
    expect(screen.getByRole("textbox", { name: "modelProvider.searchAria" })).toHaveFocus();
    await act(async () => finishCreate({ data: { id: "new-private-record" } }));
  });

  it("moves focus out of a sidebar that becomes hidden at the narrow breakpoint", () => {
    let narrow = false;
    let onChange: ((event: MediaQueryListEvent) => void) | undefined;
    const original = window.matchMedia;
    vi.spyOn(window, "matchMedia").mockImplementation((query) => query === "(max-width: 800px)" ? {
      ...original(query),
      get matches() { return narrow; },
      addEventListener: (_type, listener) => { onChange = listener as (event: MediaQueryListEvent) => void; },
      removeEventListener: () => { onChange = undefined; },
    } : original(query));
    setup();
    const supplier = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" })).getByRole("button", { name: "OpenAI" });
    supplier.focus();
    fireEvent.click(supplier);
    expect(supplier).toHaveFocus();
    act(() => {
      narrow = true;
      onChange?.({ matches: true } as MediaQueryListEvent);
    });
    expect(within(screen.getByRole("heading", { name: "OpenAI", level: 2 })).getByRole("button")).toHaveFocus();
  });

  it("leaves narrow-screen focus in detail when unsaved navigation is cancelled", async () => {
    narrowViewport();
    setup({}, true);
    const supplier = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" })).getByRole("button", { name: "OpenAI" });
    fireEvent.click(supplier);
    fireEvent.change(screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" }), { target: { value: "https://draft.example.test/v1" } });
    const back = screen.getByRole("button", { name: "modelProvider.workspace.suppliers" });
    back.focus();
    fireEvent.click(back);
    fireEvent.click(await screen.findByRole("button", { name: "settingsPage.unsaved.stay" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(document.querySelector(".provider-workspace")).toHaveClass("is-mobile-detail");
    expect(back).toHaveFocus();
    expect(screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" })).toHaveValue("https://draft.example.test/v1");
  });
});

it("clears an old probe result when only advanced request options are saved", async () => {
  const callbacks = setup();
  fireEvent.click(screen.getByRole("button", { name: "modelProvider.probe.action" }));
  expect(await screen.findByRole("button", { name: "modelProvider.probe.passed" })).toHaveAttribute("data-probe-status", "passed");
  fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.advancedSettings" }));
  await waitFor(() => expect(mocks.getRequestConfig).toHaveBeenCalledWith("openai"));
  fireEvent.click(await screen.findByText("modelProvider.requestConfig.advanced"));
  fireEvent.change(await screen.findByRole("textbox", { name: "modelProvider.requestConfig.query" }), { target: { value: '{"api-version":"preview"}' } });
  fireEvent.click(screen.getByRole("button", { name: "modelProvider.requestConfig.save" }));
  await waitFor(() => expect(callbacks.onReload).toHaveBeenCalledOnce());
  await waitFor(() => expect(screen.getByRole("button", { name: "modelProvider.probe.action" })).not.toHaveAttribute("data-probe-status"));
});

describe("compact provider workspace", () => {
  it.each([
    ["en-US", "ChatGPT Plan"],
    ["zh-CN", "ChatGPT 套餐"],
  ])("marks only the ChatGPT plan as NEW and keeps its connection dot in %s", (language, name) => {
    mocks.i18n.resolvedLanguage = language;
    const chatGPT = { ...provider, id: "chatgpt-plan-fixture", name: "ChatGPT Plan" };
    const suppliers = [provider, chatGPT];
    setup({ providers: suppliers, configuredProviders: suppliers, highlightProviderId: provider.id });
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    const button = navigation.getByRole("button", { name });
    const badge = navigation.getByText("NEW");

    expect(within(button).getByText(name).nextElementSibling).toBe(badge);
    expect(badge).toHaveAttribute("aria-hidden", "true");
    expect(button.querySelector("i")).toHaveClass("is-ready");
  });

  it("connects a ChatGPT account from the supplier list and reloads its models", async () => {
    const chatGPT: AddedProvider = { ...provider, id: "chatgpt-plan-fixture", name: "ChatGPT Plan", groups: [] };
    const authorizationURL = "https://auth.openai.com/api/accounts/authorize?state=fixture";
    const openExternal = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("lazymindDesktop", { openExternal });
    mocks.chatGPTStatus
      .mockResolvedValueOnce({ data: { active: "", accounts: [], models: [], result: "" } })
      .mockResolvedValueOnce({ data: { active: "", accounts: [], models: [], result: "pending" } })
      .mockResolvedValue({ data: {
        active: "account",
        accounts: [{ id: "account", email: "user@example.test", connected: true }],
        models: [{ slug: "model-slug", display_name: "ChatGPT Test Model" }],
        result: "connected",
      } });
    mocks.chatGPTAction.mockResolvedValue({ data: { authorization_url: authorizationURL } });
    try {
      const callbacks = setup({ providers: [provider, chatGPT] });
      fireEvent.click(screen.getByRole("button", { name: "ChatGPT Plan" }));
      const signIn = await screen.findByRole("button", { name: "modelProvider.chatgptPlan.continue" });
      expect(signIn).toHaveAttribute("data-oai-siwc-button");
      fireEvent.click(signIn);
      await waitFor(() => expect(openExternal).toHaveBeenCalledWith(authorizationURL));
      expect(mocks.chatGPTAction).toHaveBeenCalledWith(
        { chatGPTProviderAction: { action: "signin" } },
        expect.objectContaining({ silentError: true }),
      );
      expect(await screen.findByText("ChatGPT Test Model", {}, { timeout: 3500 })).toBeVisible();
      await waitFor(() => expect(callbacks.onReload).toHaveBeenCalledOnce());
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("opens provider information from the existing right header name", async () => {
    setup();
    const heading = screen.getByRole("heading", { name: "OpenAI", level: 2 });
    const trigger = within(heading).getByRole("button", { name: "OpenAI" });

    expect(trigger).toHaveAttribute("aria-haspopup", "dialog");
    expect(trigger).toHaveAttribute("title", "View provider information");
    expect(trigger.querySelector(".anticon-info-circle")).toHaveAttribute("aria-hidden", "true");
    fireEvent.click(trigger);

    expect(await screen.findByRole("dialog")).toBeVisible();
  });

  it("keeps information controls out of supplier navigation while service selection still works", () => {
    const services = [provider, standardInformationProvider, codingInformationProvider];
    setup({ providers: services, configuredProviders: services, highlightProviderId: provider.id });
    const navigation = screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" });
    const nav = within(navigation);

    expect(nav.queryByTitle("View provider information")).not.toBeInTheDocument();
    expect(nav.queryByRole("button", { name: /information/i })).not.toBeInTheDocument();
    expect(navigation.querySelector(".anticon-info-circle")).not.toBeInTheDocument();
    fireEvent.click(nav.getByRole("button", { name: "Volcengine" }));
    expect(screen.getByRole("heading", { name: "OpenAI", level: 2 })).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    fireEvent.click(nav.getByRole("button", { name: "Coding Plan" }));
    expect(screen.getByRole("heading", { name: "Volcengine · Coding Plan", level: 2 })).toBeInTheDocument();
    expect(nav.getByRole("button", { name: "Coding Plan" })).toHaveAttribute("aria-current", "page");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("preserves a dirty API address when information opens and closes without a leave guard", async () => {
    setup({}, true);
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    const draft = "https://unsaved.example.test/v1";
    fireEvent.change(endpoint, { target: { value: draft } });
    const trigger = within(screen.getByRole("heading", { name: "OpenAI", level: 2 }))
      .getByRole("button", { name: "OpenAI" });
    trigger.focus();
    fireEvent.click(trigger);

    const dialog = within(await screen.findByRole("dialog"));
    expect(screen.queryByText("settingsPage.unsaved.title")).not.toBeInTheDocument();
    expect(endpoint).toHaveValue(draft);
    fireEvent.click(dialog.getByRole("button", { name: "Connection help" }));
    expect(dialog.getByText(provider.baseUrl)).toBeVisible();
    expect(dialog.queryByText(draft)).not.toBeInTheDocument();
    fireEvent.click(dialog.getByRole("button", { name: "Return to configuration" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByText("settingsPage.unsaved.title")).not.toBeInTheDocument();
    expect(endpoint).toHaveValue(draft);
    expect(screen.getByRole("heading", { name: "OpenAI", level: 2 })).toBeInTheDocument();
    expect(trigger).toHaveFocus();
    expect(mocks.updateEndpoint).not.toHaveBeenCalled();
  });

  it("shows the latest saved API address in information before provider data refreshes", async () => {
    const saved = "https://canonical.example.test/v1/";
    const draft = "https://second-draft.example.test/v1";
    mocks.updateEndpoint.mockResolvedValueOnce({ id: provider.id, base_url: saved });
    const callbacks = setup({}, true);
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    fireEvent.change(endpoint, { target: { value: "https://canonical.example.test" } });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.saveEndpoint" }));
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalledOnce());
    await waitFor(() => expect(endpoint).toHaveValue(saved));
    fireEvent.change(endpoint, { target: { value: draft } });
    fireEvent.click(within(screen.getByRole("heading", { name: "OpenAI", level: 2 }))
      .getByRole("button", { name: "OpenAI" }));

    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.click(dialog.getByRole("button", { name: "Connection help" }));
    expect(dialog.getByText(saved)).toBeVisible();
    expect(dialog.queryByText(provider.baseUrl)).not.toBeInTheDocument();
    expect(dialog.queryByText(draft)).not.toBeInTheDocument();
    expect(endpoint).toHaveValue(draft);
    expect(screen.queryByText("settingsPage.unsaved.title")).not.toBeInTheDocument();
    expect(mocks.updateEndpoint).toHaveBeenCalledOnce();
  });

  it("browses a sibling information guide without selecting it or changing the endpoint draft", async () => {
    const services = [standardInformationProvider, codingInformationProvider];
    const onLoadModels = vi.fn();
    setup({ providers: services, configuredProviders: services, highlightProviderId: standardInformationProvider.id, onLoadModels }, true);
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    const draft = "https://draft-standard.example.test/v1";
    fireEvent.change(endpoint, { target: { value: draft } });
    onLoadModels.mockClear();
    const heading = screen.getByRole("heading", { name: "Volcengine · Standard API", level: 2 });
    fireEvent.click(within(heading).getByRole("button", { name: "Volcengine · Standard API" }));
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.click(dialog.getByRole("button", { name: "Read Volcengine · Coding Plan" }));

    expect(dialog.getByRole("button", { name: "Read Volcengine · Coding Plan" })).toHaveAttribute("aria-current", "page");
    fireEvent.click(dialog.getByRole("button", { name: "Connection help" }));
    expect(dialog.getByText(codingInformationProvider.baseUrl)).toBeVisible();
    expect(heading).toHaveTextContent("Volcengine · Standard API");
    const nav = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    expect(nav.getByRole("button", { name: "Standard API" })).toHaveAttribute("aria-current", "page");
    expect(nav.getByRole("button", { name: "Coding Plan" })).not.toHaveAttribute("aria-current");
    expect(endpoint).toHaveValue(draft);
    expect(screen.queryByText("settingsPage.unsaved.title")).not.toBeInTheDocument();
    expect(onLoadModels).not.toHaveBeenCalled();
    expect(mocks.updateEndpoint).not.toHaveBeenCalled();
    fireEvent.click(dialog.getByRole("button", { name: "Return to configuration" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(endpoint).toHaveValue(draft);
    expect(nav.getByRole("button", { name: "Standard API" })).toHaveAttribute("aria-current", "page");
  });

  it("guards an explicit sibling configuration and keeps its guide and draft when staying", async () => {
    const services = [standardInformationProvider, codingInformationProvider];
    setup({ providers: services, configuredProviders: services, highlightProviderId: standardInformationProvider.id }, true);
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    const draft = "https://unsaved-standard.example.test/v1";
    fireEvent.change(endpoint, { target: { value: draft } });
    fireEvent.click(within(screen.getByRole("heading", { name: "Volcengine · Standard API", level: 2 }))
      .getByRole("button", { name: "Volcengine · Standard API" }));
    const information = await screen.findByRole("dialog");
    const dialog = within(information);
    fireEvent.click(dialog.getByRole("button", { name: "Read Volcengine · Coding Plan" }));
    fireEvent.click(dialog.getByRole("button", { name: "Configure this service" }));

    const guardTitle = await screen.findByText("settingsPage.unsaved.title");
    // rc-util uses the same "test-id" title id for stacked dialogs in test mode.
    const guardElement = guardTitle.closest<HTMLElement>('[role="dialog"]')!;
    expect(screen.getAllByRole("dialog")).toContain(guardElement);
    const guard = within(guardElement);
    expect(endpoint).toHaveValue(draft);
    fireEvent.click(guard.getByRole("button", { name: "settingsPage.unsaved.stay" }));
    await waitFor(() => expect(guardElement).not.toBeVisible());
    expect(screen.getAllByRole("dialog")).not.toContain(guardElement);
    expect(information).toBeVisible();
    expect(dialog.getByRole("button", { name: "Read Volcengine · Coding Plan" })).toHaveAttribute("aria-current", "page");
    expect(endpoint).toHaveValue(draft);
    const nav = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    expect(nav.getByRole("button", { name: "Standard API" })).toHaveAttribute("aria-current", "page");
    expect(nav.getByRole("button", { name: "Coding Plan" })).not.toHaveAttribute("aria-current");

    fireEvent.click(dialog.getByRole("button", { name: "Configure this service" }));
    fireEvent.click(await screen.findByRole("button", { name: "settingsPage.unsaved.discard" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.getByRole("heading", { name: "Volcengine · Coding Plan", level: 2 })).toBeInTheDocument();
    expect(nav.getByRole("button", { name: "Coding Plan" })).toHaveAttribute("aria-current", "page");
    expect(endpoint).toHaveValue(codingInformationProvider.baseUrl);
    expect(mocks.updateEndpoint).not.toHaveBeenCalled();
  });

  it("keeps uploaded supplier artwork in a failed create draft and retries it", async () => {
    mocks.createProvider.mockRejectedValueOnce(new Error("Create failed"));
    setup();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.change(dialog.getByLabelText("modelProvider.workspace.supplierName"), { target: { value: "My gateway" } });
    fireEvent.change(dialog.getByRole("textbox", { name: "Test supplier logo" }), { target: { value: "supplier-logo" } });
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(mocks.createProvider).toHaveBeenCalledTimes(1));
    expect(mocks.createProvider).toHaveBeenLastCalledWith({ name: "My gateway", source_provider_id: "openai", base_url: provider.baseUrl, logo_data_url: "supplier-logo" });
    expect(dialog.getByRole("textbox", { name: "Test supplier logo" })).toHaveValue("supplier-logo");
    await waitFor(() => expect(dialog.getByRole("button", { name: "common.save" })).toBeEnabled());
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(mocks.createProvider).toHaveBeenCalledTimes(2));
    expect(mocks.createProvider.mock.calls[1][0].logo_data_url).toBe("supplier-logo");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it.each(["preserve", "reset", "replace"])("%s supplier artwork when saving its edit", async (mode) => {
    const custom = { ...provider, id: "custom", name: "Private proxy", isCustom: true, logoDataUrl: "saved-logo" };
    setup({ providers: [custom], configuredProviders: [custom] });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.editSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByRole("textbox", { name: "Test supplier logo" })).toHaveValue("saved-logo");
    if (mode !== "preserve") fireEvent.change(dialog.getByRole("textbox", { name: "Test supplier logo" }), { target: { value: mode === "reset" ? "" : "new-logo" } });
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(mocks.updateProvider).toHaveBeenCalledTimes(1));
    expect(mocks.updateProvider.mock.calls[0]).toEqual(mode === "preserve" ? ["custom", "Private proxy"] : ["custom", "Private proxy", mode === "reset" ? "" : "new-logo"]);
  });

  it("locks supplier submission and dismissal during image reads and ignores an older session observer", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
    const first = await screen.findByRole("dialog");
    const oldObserver = mocks.logoObservers[mocks.logoObservers.length - 1]!;
    act(() => oldObserver(true));
    expect(within(first).getByRole("button", { name: "common.save" })).toBeDisabled();
    expect(within(first).getByRole("button", { name: "Cancel" })).toBeDisabled();
    fireEvent.submit(first.querySelector("form")!);
    expect(mocks.createProvider).not.toHaveBeenCalled();
    act(() => oldObserver(false));
    fireEvent.click(within(first).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
    const second = within(await screen.findByRole("dialog"));
    const current = mocks.logoObservers[mocks.logoObservers.length - 1]!;
    act(() => current(true));
    act(() => oldObserver(false));
    expect(second.getByRole("button", { name: "common.save" })).toBeDisabled();
    act(() => current(false));
    expect(second.getByRole("button", { name: "common.save" })).toBeEnabled();
  });

  it("inherits supplier artwork in its sidebar, heading and saved models", () => {
    const logoDataUrl = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg==";
    const custom = { ...provider, id: "custom", name: "Private proxy", isCustom: true, logoDataUrl };
    setup({ providers: [custom], configuredProviders: [custom] });
    for (const selector of [".provider-workspace-provider img", ".provider-workspace-supplier-title img", ".saved-provider-model-row img"]) {
      expect(document.querySelector(selector)).toHaveAttribute("src", logoDataUrl);
    }
  });

  it("allows only one supplier save while its request is pending", async () => {
    let finish!: (value: { id: string; group_id: string }) => void;
    mocks.createProvider.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    setup();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
    const dialogElement = await screen.findByRole("dialog");
    const dialog = within(dialogElement);
    fireEvent.change(dialog.getByLabelText("modelProvider.workspace.supplierName"), { target: { value: "My gateway" } });
    fireEvent.change(dialog.getByRole("textbox", { name: "Test supplier logo" }), { target: { value: "supplier-logo" } });
    fireEvent.submit(dialogElement.querySelector("form")!);
    fireEvent.submit(dialogElement.querySelector("form")!);
    await waitFor(() => expect(mocks.createProvider).toHaveBeenCalledTimes(1));
    expect(dialog.getByRole("button", { name: /common.save/ })).toBeDisabled();
    expect(dialog.getByRole("button", { name: "Cancel" })).toBeDisabled();
    await act(async () => finish({ id: "created-supplier", group_id: "created-group" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(mocks.createProvider).toHaveBeenCalledTimes(1);
  });

  it("keeps an edit bound to its original supplier when selection changes", async () => {
    const original = { ...provider, id: "custom-a", name: "Gateway A", isCustom: true, logoDataUrl: "logo-a" };
    const other = { ...provider, id: "custom-b", name: "Gateway B", isCustom: true, logoDataUrl: "logo-b" };
    setup({ providers: [original, other], configuredProviders: [original, other] });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.editSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.change(dialog.getByRole("textbox", { name: "Test supplier logo" }), { target: { value: "replacement-a" } });
    fireEvent.click(screen.getByRole("button", { name: "Gateway B" }));
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(mocks.updateProvider).toHaveBeenCalledWith("custom-a", "Gateway A", "replacement-a"));
  });

  it("expands a brand without selecting it and configures only an independent service leaf", () => {
    const standard = { ...provider, id: "ark-standard", name: "Doubao", brandKey: "Doubao", serviceKey: "standard", groups: [] };
    const coding = { ...provider, id: "ark-coding", name: "DoubaoCodingPlan", brandKey: "Doubao", serviceKey: "coding", groups: [] };
    const onLoadModels = vi.fn();
    setup({
      providers: [provider, standard, coding],
      configuredProviders: [provider, standard, coding],
      onLoadModels,
      highlightProviderId: "openai",
      highlightedSupplierIds: new Set([standard.id]),
    });
    const nav = screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" });
    const brand = within(nav).getByRole("button", { name: "Volcengine" });
    expect(brand).toHaveAttribute("aria-expanded", "false");
    expect(brand).toHaveClass("is-capability-match");
    fireEvent.click(brand);
    expect(brand).toHaveAttribute("aria-expanded", "true");
    expect(brand).not.toHaveClass("is-capability-match");
    expect(within(nav).getByRole("button", { name: "Standard API" })).toHaveClass("is-capability-match");
    expect(within(nav).getByRole("button", { name: "Coding Plan" })).not.toHaveClass("is-capability-match");
    expect(screen.getByRole("heading", { name: "OpenAI" })).toBeInTheDocument();
    fireEvent.click(within(nav).getByRole("button", { name: "Coding Plan" }));
    expect(screen.getByRole("heading", { name: "Volcengine · Coding Plan" })).toBeInTheDocument();
    expect(within(nav).getByRole("button", { name: "Coding Plan" })).toHaveAttribute("aria-current", "page");
  });

  it("searches services under their parent and never groups custom protocol-compatible suppliers", () => {
    const standard = { ...provider, id: "ark-standard", name: "Doubao", brandKey: "Doubao", serviceKey: "standard", groups: [] };
    const coding = { ...provider, id: "ark-coding", name: "DoubaoCodingPlan", brandKey: "Doubao", serviceKey: "coding", groups: [] };
    const custom = { ...provider, id: "aihubmix", name: "AIhubmix", isCustom: true, protocolName: "Doubao", source: "Doubao", groups: [] };
    setup({ providers: [standard, coding, custom], configuredProviders: [standard, coding, custom] });
    const nav = screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" });
    expect(within(nav).getByRole("button", { name: "AIhubmix" })).not.toHaveAttribute("aria-expanded");
    fireEvent.change(screen.getByRole("textbox", { name: "modelProvider.searchAria" }), { target: { value: "Coding Plan" } });
    expect(within(nav).getByRole("button", { name: "Volcengine" })).toHaveAttribute("aria-expanded", "true");
    expect(within(nav).getByRole("button", { name: "Coding Plan" })).toBeInTheDocument();
    expect(within(nav).queryByRole("button", { name: "Standard API" })).not.toBeInTheDocument();
    expect(within(nav).queryByRole("button", { name: "AIhubmix" })).not.toBeInTheDocument();
  });

  it("opens the selected service ancestor and filters configured services at the leaf", () => {
    const standard = { ...provider, id: "ark-standard", name: "Doubao", brandKey: "Doubao", serviceKey: "standard", groups: [] };
    const coding = { ...provider, id: "ark-coding", name: "DoubaoCodingPlan", brandKey: "Doubao", serviceKey: "coding" };
    setup({ providers: [standard, coding], configuredProviders: [standard, coding], highlightProviderId: "ark-coding" });
    const nav = screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" });
    expect(within(nav).getByRole("button", { name: "Volcengine" })).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(screen.getByRole("button", { name: /modelProvider.workspace.configured/ }));
    expect(within(nav).getByRole("button", { name: "Coding Plan" })).toBeInTheDocument();
    expect(within(nav).queryByRole("button", { name: "Standard API" })).not.toBeInTheDocument();
  });

  it("keeps mobile navigation on the brand list until a service is chosen", () => {
    const standard = { ...provider, id: "ark-standard", name: "Doubao", brandKey: "Doubao", serviceKey: "standard", groups: [] };
    const coding = { ...provider, id: "ark-coding", name: "DoubaoCodingPlan", brandKey: "Doubao", serviceKey: "coding", groups: [] };
    setup({ providers: [provider, standard, coding], configuredProviders: [provider, standard, coding] });
    const workspace = document.querySelector(".provider-workspace");
    const nav = screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" });
    fireEvent.click(within(nav).getByRole("button", { name: "Volcengine" }));
    expect(workspace).not.toHaveClass("is-mobile-detail");
    fireEvent.click(within(nav).getByRole("button", { name: "Coding Plan" }));
    expect(workspace).toHaveClass("is-mobile-detail");
  });

  it("shows a plan's official usage scope without blocking an empty model inventory", () => {
    const coding = { ...provider, id: "qwen-coding", name: "QwenCodingPlan", brandKey: "Qwen", serviceKey: "coding", groups: [] };
    setup({ providers: [coding], configuredProviders: [coding] });
    const notice = screen.getByRole("alert");
    expect(notice).toHaveTextContent("modelProvider.workspace.serviceScopeQwen");
    expect(within(notice).getByRole("link")).toHaveAttribute("href", "https://help.aliyun.com/zh/model-studio/more-tools");
    expect(screen.getByRole("button", { name: "modelProvider.workspace.getModelList" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "modelProvider.customModel" })).toBeEnabled();
  });

  it("renders an empty supplier list before loading without treating it as a saved endpoint", () => {
    setup({ providers: [], configuredProviders: [] });
    expect(screen.getAllByText("modelProvider.noMatchedProviders").length).toBeGreaterThan(0);
    expect(screen.queryByRole("textbox", { name: "modelProvider.apiAddressLabel" })).not.toBeInTheDocument();
  });

  it.each([
    ["阿斯顿", "baseUrlInvalid"],
    ["/v1", "baseUrlInvalid"],
    ["ftp://api.example.test/v1", "baseUrlInvalid"],
    ["https://user:password@api.example.test/v1", "baseUrlInvalid"],
    ["https://api.example.test/v1?query=test", "baseUrlInvalid"],
    ["https://api.example.test/v1#fragment", "baseUrlInvalid"],
    ["", "baseUrlRequired"],
    [`https://api.example.test/${"a".repeat(512)}`, "baseUrlMax"],
  ])("shows one endpoint validation error and allows correction: %s", async (value, error) => {
    const callbacks = setup();
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    fireEvent.change(endpoint, { target: { value } });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.saveEndpoint" }));

    expect(await screen.findAllByText(`modelProvider.validation.${error}`)).toHaveLength(1);
    expect(endpoint).toHaveAttribute("aria-invalid", "true");
    expect(mocks.updateEndpoint).not.toHaveBeenCalled();

    fireEvent.change(endpoint, { target: { value: "https://valid.example.test/v1" } });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.saveEndpoint" }));
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalledOnce());
    expect(mocks.updateEndpoint).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByText(`modelProvider.validation.${error}`)).not.toBeInTheDocument());
    expect(endpoint).not.toHaveAttribute("aria-invalid", "true");
  });

  it("shows one save error and preserves the endpoint draft for retry", async () => {
    const errorText = "Clear the old text vectors before editing the active embedding model";
    mocks.updateEndpoint.mockRejectedValueOnce(new Error(errorText));
    const errorMessage = vi.spyOn(message, "error").mockImplementation(() => null as never);
    const successMessage = vi.spyOn(message, "success").mockImplementation(() => null as never);
    try {
      const callbacks = setup();
      const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
      const draft = "https://new.example.test/v1";
      fireEvent.change(endpoint, { target: { value: draft } });
      fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.saveEndpoint" }));

      await waitFor(() => expect(errorMessage).toHaveBeenCalledOnce());
      expect(errorMessage).toHaveBeenCalledWith(errorText);
      expect(mocks.updateEndpoint).toHaveBeenCalledOnce();
      expect(mocks.updateEndpoint).toHaveBeenCalledWith(provider.id, draft);
      expect(endpoint).toHaveValue(draft);
      expect(callbacks.onReload).not.toHaveBeenCalled();
      expect(successMessage).not.toHaveBeenCalled();
      await waitFor(() => expect(screen.getByRole("button", { name: "modelProvider.workspace.saveEndpoint" })).toBeEnabled());

      mocks.updateEndpoint.mockResolvedValueOnce({ id: provider.id, base_url: draft });
      fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.saveEndpoint" }));
      await waitFor(() => expect(callbacks.onReload).toHaveBeenCalledOnce());
      await waitFor(() => expect(successMessage).toHaveBeenCalledOnce());
      expect(successMessage).toHaveBeenCalledWith("modelProvider.workspace.endpointSaved");
      expect(errorMessage).toHaveBeenCalledOnce();
    } finally {
      errorMessage.mockRestore();
      successMessage.mockRestore();
    }
  });

  it.each([
    ["https://api.example.test/", provider.baseUrl],
    ["https://new.example.test", "https://new.example.test/v1/"],
  ])("accepts the server's normalized endpoint after saving %s even before a provider refresh", async (entered, canonical) => {
    mocks.updateEndpoint.mockResolvedValueOnce({ id: provider.id, base_url: canonical });
    const callbacks = setup({}, true);
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    fireEvent.change(endpoint, { target: { value: entered } });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.saveEndpoint" }));
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalledOnce());
    await waitFor(() => expect(endpoint).toHaveValue(canonical));
    expect(screen.queryByRole("button", { name: "modelProvider.workspace.saveEndpoint" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "modelProvider.workspace.getModelList" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.back" }));
    expect(await screen.findByText("Settings overview open")).toBeInTheDocument();
    expect(screen.queryByText("settingsPage.unsaved.title")).not.toBeInTheDocument();
  });

  it("shows a verified keyless custom supplier as connected with a green sidebar dot", () => {
    const custom = { ...provider, id: "custom", name: "Local models", isCustom: true, groups: [{ ...provider.groups[0], keys: [], apiKeyConfigured: false, verified: true }] };
    setup({ providers: [custom], configuredProviders: [custom] });
    expect(document.querySelector(".provider-workspace-status")).toHaveTextContent("modelProvider.workspace.connected");
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    expect(navigation.getByRole("button", { name: /Local models/ }).querySelector("i")).toHaveClass("is-ready");
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.configured" }));
    expect(navigation.getByRole("button", { name: /Local models/ })).toBeInTheDocument();
  });

  it("shows a verified keyless built-in supplier at a custom endpoint as connected", () => {
    const keyless = { ...provider, groups: [{ ...provider.groups[0], keys: [], apiKeyConfigured: false, verified: true, models: [], modelCount: 0 }] };
    setup({ providers: [keyless], configuredProviders: [keyless] });
    expect(document.querySelector(".provider-workspace-status")).toHaveTextContent("modelProvider.workspace.connected");
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    expect(navigation.getByRole("button", { name: "OpenAI" }).querySelector("i")).toHaveClass("is-ready");
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.configured" }));
    expect(navigation.getByRole("button", { name: "OpenAI" })).toBeInTheDocument();
  });

  it("does not show a green dot for a saved but disabled key", () => {
    const disabled = { ...provider, groups: [{ ...provider.groups[0], keys: [{ ...provider.groups[0].keys[0], enabled: false }], verified: true }] };
    setup({ providers: [disabled], configuredProviders: [disabled] });
    expect(document.querySelector(".provider-workspace-status")).not.toHaveTextContent("modelProvider.workspace.connected");
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    expect(navigation.getByRole("button", { name: "OpenAI" }).querySelector("i")).not.toHaveClass("is-ready");
  });

  it("does not mark an unverified keyless supplier as connected", () => {
    const custom = { ...provider, id: "custom", name: "Local models", isCustom: true, groups: [{ ...provider.groups[0], keys: [], apiKeyConfigured: false, verified: false }] };
    setup({ providers: [custom], configuredProviders: [custom] });
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    expect(navigation.getByRole("button", { name: /Local models/ }).querySelector("i")).not.toBeInTheDocument();
  });

  it.each(["vLLM", "LMDeploy"])("shows a verified keyless %s preset with a green sidebar dot", (name) => {
    const local = { ...provider, id: name.toLowerCase(), name, source: name,
      groups: [{ ...provider.groups[0], baseUrl: "http://localhost:8000/v1/", keys: [], apiKeyConfigured: false, verified: true }] };
    setup({ providers: [local], configuredProviders: [local] });
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    expect(navigation.getByRole("button", { name }).querySelector("i")).toHaveClass("is-ready");
  });

  it("separates pointer focus from keyboard navigation without removing focused controls", () => {
    setup();
    const workspace = document.querySelector(".provider-workspace");
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    fireEvent.keyDown(document, { key: "Tab" });
    expect(workspace).toHaveAttribute("data-focus-modality", "keyboard");
    endpoint.focus();
    expect(endpoint).toHaveFocus();
    fireEvent.pointerDown(endpoint);
    expect(workspace).toHaveAttribute("data-focus-modality", "pointer");
    expect(endpoint).toHaveFocus();
  });

  it("keeps all task filters visible and combines image tasks while searching a flat list", () => {
    const imageModels = [
      { ...provider.groups[0].models[0], id: "paint", name: "paint-model", capability: "TEXT_TO_IMAGE" as const },
      { ...provider.groups[0].models[0], id: "edit", name: "edit-model", capability: "IMAGE_EDITING" as const },
    ];
    const mixed = { ...provider, groups: [{ ...provider.groups[0], models: [...provider.groups[0].models, ...imageModels] }] };
    setup({ providers: [mixed], configuredProviders: [mixed] });
    const filters = within(screen.getByRole("group", { name: "modelProvider.workspace.modelType" }));
    const images = filters.getByRole("button", { name: /modelProvider.taskTab.image/ });
    expect(filters.getAllByRole("button")).toHaveLength(9);
    expect(images).toHaveTextContent("2");
    fireEvent.click(images);
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
    fireEvent.change(screen.getByRole("textbox", { name: "modelProvider.workspace.searchModel" }), { target: { value: "paint" } });
    expect(images).toHaveTextContent("1");
    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    expect(filters.getByRole("button", { name: /modelProvider.taskTab.video/ })).toHaveTextContent("0");
  });
  it("puts search, the labeled model fetch action, custom model and working overflow actions together", async () => {
    const onSyncModels = vi.fn();
    const onAddModel = vi.fn();
    const onLoadModels = vi.fn();
    setup({ onSyncModels, onAddModel, onLoadModels });
    const toolbar = document.querySelector(".provider-workspace-model-toolbar")!;
    const sync = screen.getByRole("button", { name: "modelProvider.workspace.getModelList" });
    const add = screen.getByRole("button", { name: "modelProvider.customModel" });
    expect(toolbar).toContainElement(screen.getByRole("textbox", { name: "modelProvider.workspace.searchModel" }));
    expect(toolbar).toContainElement(sync);
    expect(toolbar).toContainElement(add);
    expect(sync).toHaveTextContent("modelProvider.workspace.getModelList");
    expect(add).toHaveTextContent(/^$/);
    fireEvent.click(sync);
    expect(onSyncModels).toHaveBeenCalledTimes(1);
    expect(onSyncModels).toHaveBeenCalledWith(provider, provider.groups[0], expect.any(Function));
    fireEvent.click(add);
    expect(onAddModel).toHaveBeenCalledTimes(1);
    expect(onAddModel).toHaveBeenCalledWith(provider, provider.groups[0]);
    onLoadModels.mockClear();
    expect(screen.queryByRole("button", { name: "modelProvider.workspace.moreModelActions" })).not.toBeInTheDocument();
  });
  it("hides and restores a supplier from its handle without deleting configuration", async () => {
    const callbacks = setup();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.reorderSupplier" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "modelProvider.workspace.hideSupplier" }));
    const nav = screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" });
    expect(within(nav).queryByRole("button", { name: "OpenAI" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.hiddenSuppliers" }));
    expect(within(nav).getByRole("button", { name: "OpenAI" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.reorderSupplier" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "modelProvider.workspace.restoreSupplier" }));
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.all" }));
    expect(within(nav).getByRole("button", { name: "OpenAI" })).toBeInTheDocument();
    expect(callbacks.onReload).not.toHaveBeenCalled();
  });

  it("keeps supplier order when a connection becomes verified", async () => {
    const sense = { ...provider, id: "sense", name: "SenseNova" };
    const callbacks = setup({ providers: [sense, provider] });
    const order = () => [...document.querySelectorAll('.provider-workspace-sortable-row')].map(row => row.getAttribute('data-provider-id'));
    expect(order()).toEqual(["sense", "openai"]);
    await act(async () => callbacks.setProvider({ ...provider, groups: [{ ...provider.groups[0], verified: false }] }));
    await act(async () => callbacks.setProvider(provider));
    expect(order()).toEqual(["sense", "openai"]);
  });

  it("keeps a supplier logo when its request protocol changes", () => {
    const supplier = { ...provider, name: "DeepSeek", protocolName: "Claude", source: "Claude" };
    setup({ providers: [supplier], configuredProviders: [supplier] });
    expect(document.querySelector(".provider-workspace-supplier-title img")).toHaveAttribute("src", "/provider-icons/deepseek.svg");
  });
  it("shows a retryable model-load failure while retaining the last saved models", () => {
    const onLoadModels = vi.fn();
    setup({
      onLoadModels,
      modelsError: { "openai:primary": "Temporary model service error" },
    });
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("modelProvider.workspace.modelsLoadFailed");
    expect(alert).toHaveTextContent("Temporary model service error");
    expect(screen.getByRole("listitem", { name: "fixture-model" })).toBeInTheDocument();
    onLoadModels.mockClear();
    fireEvent.click(within(alert).getByRole("button", { name: "modelProvider.workspace.retry" }));
    expect(onLoadModels).toHaveBeenCalledWith(provider, provider.groups[0]);
  });

  it("keeps load errors actionable and explains how to fetch an empty all-model list", () => {
    const empty = { ...provider, groups: [{ ...provider.groups[0], models: [] }] };
    setup({
      providers: [empty],
      configuredProviders: [empty],
      modelsError: { "openai:primary": "Service unavailable" },
    });
    expect(screen.getByRole("alert")).toHaveTextContent("modelProvider.workspace.modelsLoadFailed");
    expect(screen.queryByText("modelProvider.noModels")).not.toBeInTheDocument();
    expect(screen.getByText("modelProvider.workspace.syncModelsEmpty")).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "modelProvider.workspace.searchModel" }), { target: { value: "missing" } });
    expect(screen.queryByText("modelProvider.workspace.syncModelsEmpty")).not.toBeInTheDocument();
    expect(screen.getByText("modelProvider.workspace.noMatchingModels")).toBeInTheDocument();
  });

  it("protects endpoint edits when returning to the mobile supplier list", async () => {
    setup({}, true);
    fireEvent.click(document.querySelector(".provider-workspace-provider")!);
    const workspace = document.querySelector(".provider-workspace");
    expect(workspace).toHaveClass("is-mobile-detail");
    const endpoint = screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
    fireEvent.change(endpoint, { target: { value: "https://unsaved.example.test/v1" } });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.suppliers" }));
    expect(await screen.findByText("settingsPage.unsaved.title")).toBeInTheDocument();
    expect(workspace).toHaveClass("is-mobile-detail");
    fireEvent.click(screen.getByText("settingsPage.unsaved.stay"));
    expect(endpoint).toHaveValue("https://unsaved.example.test/v1");
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.suppliers" }));
    fireEvent.click(await screen.findByText("settingsPage.unsaved.discard"));
    await waitFor(() => expect(workspace).not.toHaveClass("is-mobile-detail"));
    expect(endpoint).toHaveValue(provider.baseUrl);
  });

  it("counts keys, models or configured credentials rather than empty compatibility groups", () => {
    const variants = [
      { id: "empty", name: "Empty supplier", keys: [], models: [], apiKeyConfigured: false },
      { id: "keys", name: "Keys supplier", keys: provider.groups[0].keys, models: [], apiKeyConfigured: false },
      { id: "models", name: "Models supplier", keys: [], models: provider.groups[0].models, apiKeyConfigured: false },
      { id: "stored-models", name: "Stored-only supplier", keys: [], models: [], modelCount: 2, apiKeyConfigured: false },
      { id: "credentials", name: "Credentials supplier", keys: [], models: [], apiKeyConfigured: true },
    ].map(({ id, name, ...state }) => ({
      ...provider,
      id,
      name,
      groups: [{ ...provider.groups[0], ...state, id: `${id}-group`, verified: false }],
    }));
    setup({ providers: variants, configuredProviders: variants });
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    const emptyButton = navigation.getByRole("button", { name: /Empty supplier/ });
    expect(emptyButton.querySelector("i")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.configured" }));
    expect(navigation.queryByRole("button", { name: /Empty supplier/ })).not.toBeInTheDocument();
    for (const name of ["Keys supplier", "Models supplier", "Stored-only supplier", "Credentials supplier"]) {
      expect(navigation.getByRole("button", { name: new RegExp(name) })).toBeInTheDocument();
    }
  });

  it("validates custom supplier names against the backend UTF-8 byte limit", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    const name = dialog.getByLabelText("modelProvider.workspace.supplierName");
    fireEvent.change(name, { target: { value: "中".repeat(86) } });
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    expect(await screen.findByText("modelProvider.workspace.supplierNameBytes")).toBeInTheDocument();
    expect(mocks.createProvider).not.toHaveBeenCalled();
    fireEvent.change(name, { target: { value: ` ${"中".repeat(85)} ` } });
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(mocks.createProvider).toHaveBeenCalledWith({
      name: "中".repeat(85),
      source_provider_id: "openai",
      base_url: provider.baseUrl,
    }));
  });

  it("rejects a new supplier name that matches an existing supplier", async () => {
    setup();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.change(dialog.getByLabelText("modelProvider.workspace.supplierName"), {
      target: { value: "  openai  " },
    });
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    expect(await dialog.findByText("modelProvider.workspace.supplierNameDuplicate")).toBeInTheDocument();
    expect(mocks.createProvider).not.toHaveBeenCalled();
  });

  it("keeps the name editor open when the server reports a duplicate", async () => {
    const custom = { ...provider, id: "custom", name: "Private proxy", isCustom: true };
    mocks.updateProvider.mockRejectedValueOnce({ response: { data: { code: 2005082 } } });
    setup({ providers: [custom], configuredProviders: [custom] });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.editSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.change(dialog.getByLabelText("modelProvider.workspace.supplierName"), {
      target: { value: "New proxy" },
    });
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    expect(await dialog.findByText("modelProvider.workspace.supplierNameDuplicate")).toBeInTheDocument();
    expect(dialog.getByLabelText("modelProvider.workspace.supplierName")).toHaveValue("New proxy");
  });

  it.each(["custom", "default", "empty"] as const)(
    "keeps or updates a %s API address when changing supplier templates",
    async (mode) => {
      const deepseek = { ...provider, id: "deepseek", name: "DeepSeek", source: "DeepSeek", baseUrl: "https://api.deepseek.example/v1", groups: [] };
      setup({ providers: [provider, deepseek], configuredProviders: [provider] });
      fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
      const dialog = within(await screen.findByRole("dialog"));
      const endpoint = dialog.getByRole("textbox", { name: "modelProvider.apiAddressLabel" });
      if (mode !== "default") {
        fireEvent.change(endpoint, { target: { value: mode === "custom" ? "https://private.example.test/v1" : "" } });
      }
      fireEvent.mouseDown(dialog.getByRole("combobox"));
      fireEvent.click(await screen.findByText("DeepSeek", { selector: ".ant-select-item-option-content" }));
      expect(endpoint).toHaveValue(mode === "custom" ? "https://private.example.test/v1" : deepseek.baseUrl);
    },
  );

  it("filters task types without splitting dialogue or vector models by modality", async () => {
    const capabilities = [
      "LLM_CHAT",
      "VLM",
      "EMBEDDING",
      "MULTIMODAL_EMBEDDING",
      "RERANK",
    ] as const;
    const models = capabilities.map((capability) => ({
      ...provider.groups[0].models[0],
      id: capability,
      name: `fixture-${capability}`,
      capability,
      builtIn: false,
    }));
    const mixed = {
      ...provider,
      groups: [{ ...provider.groups[0], models }],
    };
    setup({ providers: [mixed], configuredProviders: [mixed] });
    const filters = within(screen.getByRole("group", { name: "modelProvider.workspace.modelType" }));
    const vectors = filters.getByRole("button", { name: /modelProvider.taskTab.embedding/ });
    expect(vectors).toHaveTextContent("2");
    expect(filters.getByRole("button", { name: /modelProvider.taskTab.image/ })).toHaveTextContent("0");
    fireEvent.click(vectors);
    expect(vectors).toHaveAttribute("aria-pressed", "true");
    await waitFor(() =>
      expect(
        document.querySelectorAll(".saved-provider-model-row"),
      ).toHaveLength(2),
    );
    expect(
      screen.getByRole("listitem", { name: "fixture-EMBEDDING" }),
    ).toBeVisible();
    expect(
      screen.getByRole("listitem", { name: "fixture-MULTIMODAL_EMBEDDING" }),
    ).toBeVisible();
    expect(
      screen.queryByRole("listitem", { name: "fixture-RERANK" }),
    ).not.toBeInTheDocument();
  });
  it("places key controls before the API address and only shows save for an address draft", () => {
    setup();
    const keys = document.querySelector(".provider-workspace-api-keys")!;
    const endpoint = document.querySelector(".provider-workspace-endpoint")!;
    expect(
      keys.compareDocumentPosition(endpoint) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(
      screen.queryByRole("button", {
        name: "modelProvider.workspace.saveEndpoint",
      }),
    ).not.toBeInTheDocument();
    fireEvent.change(
      screen.getByRole("textbox", { name: "modelProvider.apiAddressLabel" }),
      {
        target: { value: "https://api.example.test/v2" },
      },
    );
    expect(
      screen.getByRole("button", {
        name: "modelProvider.workspace.saveEndpoint",
      }),
    ).toBeEnabled();
  });
  it("allows a normal initial supplier order while retaining manually added model priority", () => {
    const custom = {
      ...provider,
      id: "custom-supplier",
      name: "Zulu Custom",
      isCustom: true,
      groups: [
        {
          ...provider.groups[0],
          models: [
            ...provider.groups[0].models,
            {
              id: "custom-model",
              name: "zulu-custom-model",
              capability: "LLM_CHAT" as const,
              builtIn: false,
              enabled: true,
            },
          ],
        },
      ],
    };
    setup({
      providers: [provider, custom],
      configuredProviders: [provider, custom],
      highlightProviderId: custom.id,
    });
    const suppliers = document.querySelectorAll(".provider-workspace-provider");
    expect(suppliers[0]).toHaveTextContent("OpenAI");
    const rows = document.querySelectorAll(".saved-provider-model-row");
    expect(rows[0]).toHaveTextContent("zulu-custom-model");
  });
  it("shows supplier settings directly without instance controls or explanatory clutter", () => {
    setup();
    expect(screen.getByText("****1234")).toBeInTheDocument();
    for (const key of [
      "selectConnection",
      "addConnection",
      "connections",
      "supplierNote",
      "endpointShared",
      "activeKeyConnection",
      "saved",
    ]) {
      expect(
        screen.queryByText(`modelProvider.workspace.${key}`),
      ).not.toBeInTheDocument();
      expect(
        screen.queryByRole("button", {
          name: `modelProvider.workspace.${key}`,
        }),
      ).not.toBeInTheDocument();
    }
    expect(
      screen.getByRole("button", {
        name: "modelProvider.workspace.addSupplier",
      }),
    ).toBeInTheDocument();
  });
  it("switches the single enabled key while retaining other saved keys", async () => {
    const onCheck = vi.fn();
    const callbacks = setup({ onCheck });
    const next = {
      ...provider,
      groups: [
        {
          ...provider.groups[0],
          keys: [
            ...provider.groups[0].keys,
            { id: "opaque-backup", masked: "********5678", enabled: false },
          ],
        },
      ],
    };
    await act(async () => callbacks.setProvider(next));
    const switches = screen.getAllByRole("switch");
    expect(switches[0]).toBeChecked();
    expect(switches[1]).not.toBeChecked();
    fireEvent.click(switches[1]);
    await waitFor(() =>
      expect(mocks.setActiveKey).toHaveBeenCalledWith(
        "openai",
        "primary",
        "opaque-backup",
      ),
    );
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalled());
    await waitFor(() => expect(onCheck).toHaveBeenCalledWith(next, next.groups[0]));
    await act(async () =>
      callbacks.setProvider({
        ...next,
        groups: [
          {
            ...next.groups[0],
            keys: next.groups[0].keys.map((key) => ({
              ...key,
              enabled: key.id === "opaque-backup",
            })),
          },
        ],
      }),
    );
    expect(screen.getAllByRole("switch")[0]).not.toBeChecked();
    expect(screen.getAllByRole("switch")[1]).toBeChecked();
    expect(screen.getByText("****1234")).toBeInTheDocument();
    expect(screen.getByText("****5678")).toBeInTheDocument();
  });
  it("allows disabling the only active key while retaining all saved keys", async () => {
    const callbacks = setup();
    fireEvent.click(
      screen.getByRole("switch", {
        name: "modelProvider.workspace.useKeyNumber",
      }),
    );
    await waitFor(() =>
      expect(mocks.setActiveKey).toHaveBeenCalledWith("openai", "", ""),
    );
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalled());
    await act(async () =>
      callbacks.setProvider({
        ...provider,
        groups: provider.groups.map((connection) => ({
          ...connection,
          keys: connection.keys.map((key) => ({ ...key, enabled: false })),
        })),
      }),
    );
    expect(
      screen.getByRole("switch", {
        name: "modelProvider.workspace.useKeyNumber",
      }),
    ).not.toBeChecked();
    expect(screen.getByText("****1234")).toBeInTheDocument();
    expect(mocks.deleteKey).not.toHaveBeenCalled();
  });

  it("retains the previous selection when a new key fails verification", async () => {
    const callbacks = setup();
    await act(async () =>
      callbacks.setProvider({
        ...provider,
        groups: [
          {
            ...provider.groups[0],
            keys: [
              ...provider.groups[0].keys,
              { id: "opaque-backup", masked: "********5678", enabled: false },
            ],
          },
        ],
      }),
    );
    mocks.setActiveKey.mockRejectedValueOnce(
      new Error("key verification failed"),
    );
    fireEvent.click(screen.getAllByRole("switch")[1]);
    expect(
      await screen.findByText("key verification failed"),
    ).toBeInTheDocument();
    expect(screen.getAllByRole("switch")[0]).toBeChecked();
    expect(screen.getAllByRole("switch")[1]).not.toBeChecked();
    expect(callbacks.onReload).not.toHaveBeenCalled();
  });
  it("adds a supplier key and clears the secret after success", async () => {
    const onKeySaved = vi.fn().mockResolvedValue(undefined);
    const callbacks = setup({ onKeySaved });
    openInlineKeyForm();
    fireEvent.change(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" }), {
      target: { value: "secret-new-5678" },
    });
    fireEvent.click(
      screen.getByRole("button", {
        name: "common.confirm",
      }),
    );
    await waitFor(() =>
      expect(mocks.addKey).toHaveBeenCalledWith(
        { modelProviderId: "openai", groupId: "primary" },
        { data: { api_key: "secret-new-5678", activate: true }, timeout: 180000, silentError: true },
      ),
    );
    await waitFor(() => expect(screen.queryByDisplayValue("secret-new-5678")).not.toBeInTheDocument());
    expect(callbacks.onReload).toHaveBeenCalled();
    await waitFor(() => expect(onKeySaved).toHaveBeenCalledWith(provider, "primary", expect.any(Function)));
    expect(onKeySaved.mock.calls[0][2]()).toBe(true);
    expect(mocks.setActiveKey).not.toHaveBeenCalled();
    expect(
      screen.queryByDisplayValue("secret-new-5678"),
    ).not.toBeInTheDocument();
  });
  it("shows one error when an already saved key is submitted again", async () => {
    const toast = vi.spyOn(message, "error").mockImplementation(() => null as never);
    try {
      mocks.addKey.mockRejectedValueOnce(new Error("api_key already exists"));
      setup();
      openInlineKeyForm();
      fireEvent.change(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" }), {
        target: { value: "already-saved-key" },
      });
      fireEvent.click(screen.getByRole("button", { name: "common.confirm" }));
      await waitFor(() => expect(mocks.addKey).toHaveBeenCalledWith(
        { modelProviderId: "openai", groupId: "primary" },
        { data: { api_key: "already-saved-key", activate: true }, timeout: 180000, silentError: true },
      ));
      await waitFor(() => expect(toast).toHaveBeenCalledOnce());
      expect(screen.getByDisplayValue("already-saved-key")).toBeVisible();
    } finally {
      toast.mockRestore();
    }
  });
  it("creates the first private credential storage directly from the empty key field", async () => {
    const onKeySaved = vi.fn().mockResolvedValue(undefined);
    const callbacks = setup({ onKeySaved });
    await act(async () => callbacks.setProvider({ ...provider, groups: [] }));
    const input = screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" });
    fireEvent.change(input, { target: { value: "  fixture-first-key  " } });
    fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
    fireEvent.blur(input);
    await waitFor(() => expect(mocks.createGroup).toHaveBeenCalledTimes(1));
    expect(mocks.createGroup).toHaveBeenCalledWith({
      modelProviderId: "openai",
      createModelProviderGroupOpenAPIRequest: { name: "OpenAI", api_key: "fixture-first-key", verify: false },
    }, { timeout: 180000, silentError: true });
    await waitFor(() => expect(input).toHaveValue(""));
    expect(mocks.addKey).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await waitFor(() => expect(onKeySaved).toHaveBeenCalledWith(expect.objectContaining({ id: "openai" }), "new-private-record", expect.any(Function)));
  });
  it("releases key editing after saving while a separate connection check is still running", async () => {
    let finish!: () => void;
    const onKeySaved = vi.fn().mockReturnValue(new Promise<void>((resolve) => { finish = resolve; }));
    const callbacks = setup({ onKeySaved });
    await act(async () => callbacks.setProvider({ ...provider, groups: [] }));
    const input = screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" });
    fireEvent.change(input, { target: { value: "saved-before-check" } });
    fireEvent.blur(input);
    await waitFor(() => expect(onKeySaved).toHaveBeenCalledOnce());
    await waitFor(() => expect(input).toBeEnabled());
    expect(input).toHaveValue("");
    await act(async () => finish());
  });
  it("clears a persisted inline key when refreshing fails instead of allowing a duplicate retry", async () => {
    const onReload = vi.fn().mockRejectedValue(new Error("Refresh unavailable"));
    const onKeySaved = vi.fn().mockResolvedValue(undefined);
    const callbacks = setup({ onReload, onKeySaved });
    await act(async () => callbacks.setProvider({ ...provider, groups: [{ ...provider.groups[0], keys: [], apiKeyConfigured: false }] }));
    const input = screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" });
    fireEvent.change(input, { target: { value: "fixture-first-key" } });
    fireEvent.blur(input);
    await waitFor(() => expect(input).toHaveValue(""));
    expect(await screen.findByText("modelProvider.workspace.savedRefreshFailed")).toBeVisible();
    fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
    fireEvent.blur(input);
    expect(mocks.addKey).toHaveBeenCalledTimes(1);
    expect(onKeySaved).not.toHaveBeenCalled();
  });
  it("keeps an in-flight inline key attached to its original supplier after selection changes", async () => {
    let finish!: (value: unknown) => void;
    mocks.addKey.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    const other = { ...provider, id: "other", name: "Other supplier", isCustom: true, groups: [] };
    const onKeySaved = vi.fn().mockResolvedValue(undefined);
    const callbacks = setup({ providers: [provider, other], onKeySaved });
    await act(async () => callbacks.setProvider({ ...provider, groups: [{ ...provider.groups[0], keys: [], apiKeyConfigured: false }] }));
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    fireEvent.click(navigation.getByRole("button", { name: /^OpenAI/ }));
    const input = screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" });
    fireEvent.change(input, { target: { value: "fixture-original-key" } });
    fireEvent.blur(input);
    await waitFor(() => expect(mocks.addKey).toHaveBeenCalledTimes(1));
    fireEvent.click(navigation.getByRole("button", { name: "Other supplier" }));
    await act(async () => finish({ data: { success: true } }));
    expect(mocks.addKey).toHaveBeenCalledWith({ modelProviderId: "openai", groupId: "primary" }, { data: { api_key: "fixture-original-key", activate: true }, timeout: 180000, silentError: true });
    expect(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" })).toHaveValue("");
    expect(mocks.createGroup).not.toHaveBeenCalled();
    expect(onKeySaved).not.toHaveBeenCalled();
  });
  it("reports a failed inline save for the original supplier after switching away", async () => {
    let fail!: (error: Error) => void;
    mocks.addKey.mockReturnValueOnce(new Promise((_resolve, reject) => { fail = reject; }));
    const other = { ...provider, id: "other", name: "Other supplier", isCustom: true, groups: [] };
    const callbacks = setup({ providers: [provider, other] });
    await act(async () => callbacks.setProvider({ ...provider, groups: [{ ...provider.groups[0], keys: [], apiKeyConfigured: false }] }));
    const navigation = within(screen.getByRole("navigation", { name: "modelProvider.workspace.suppliers" }));
    fireEvent.click(navigation.getByRole("button", { name: /^OpenAI/ }));
    fireEvent.change(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" }), { target: { value: "fixture-original-key" } });
    fireEvent.blur(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" }));
    await waitFor(() => expect(mocks.addKey).toHaveBeenCalledTimes(1));
    fireEvent.click(navigation.getByRole("button", { name: "Other supplier" }));
    await act(async () => fail(new Error("Fixture key rejected")));
    expect(await screen.findByText("OpenAI: Fixture key rejected")).toBeVisible();
    expect(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" })).toHaveValue("");
    expect(screen.queryByDisplayValue("fixture-original-key")).not.toBeInTheDocument();
    expect(callbacks.onReload).not.toHaveBeenCalled();
  });
  it.each([
    ["secret with spaces", "apiKeyNoSpaces"],
    ["x".repeat(513), "apiKeyMax"],
  ])("blocks an invalid supplier key before submitting: %s", async (apiKey, error) => {
    setup();
    openInlineKeyForm();
    fireEvent.change(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" }), {
      target: { value: apiKey },
    });
    fireEvent.click(
      screen.getByRole("button", {
        name: "common.confirm",
      }),
    );
    expect(
      (await screen.findAllByText(`modelProvider.validation.${error}`)).length,
    ).toBeGreaterThan(0);
    expect(mocks.addKey).not.toHaveBeenCalled();
    expect(mocks.createGroup).not.toHaveBeenCalled();
  });
  it.each([
    ["OpenAI", false, "deleteKeyModelsHint"],
    ["vLLM", false, "deleteKeyHint"],
    ["LMDeploy", false, "deleteKeyHint"],
    ["Custom", true, "deleteKeyHint"],
  ])("explains key deletion for %s", async (name, isCustom, hint) => {
    const callbacks = setup();
    await act(async () => callbacks.setProvider({ ...provider, name, isCustom }));
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.deleteKeyNumber" }));
    await waitFor(() => expect(screen.getByText(`modelProvider.workspace.${hint}`)).toBeVisible());
    expect(mocks.deleteKey).not.toHaveBeenCalled();
  });
  it("deletes a saved key by opaque ID without submitting masked text", async () => {
    setup();
    fireEvent.click(
      screen.getByRole("button", {
        name: "modelProvider.workspace.deleteKeyNumber",
      }),
    );
    fireEvent.click(
      await screen.findByRole("button", { name: "common.delete" }),
    );
    await waitFor(() =>
      expect(mocks.deleteKey).toHaveBeenCalledWith(
        { modelProviderId: "openai", groupId: "primary" },
        { data: { key_id: "opaque-primary" } },
      ),
    );
  });
  it("resets a discarded endpoint before leaving supplier settings", async () => {
    setup({}, true);
    const endpoint = screen.getByRole("textbox", {
      name: "modelProvider.apiAddressLabel",
    });
    fireEvent.change(endpoint, {
      target: { value: "https://unsaved.example.test/v1" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "modelProvider.workspace.back" }),
    );
    fireEvent.click(await screen.findByText("settingsPage.unsaved.stay"));
    expect(endpoint).toHaveValue("https://unsaved.example.test/v1");
    expect(
      screen.queryByText("Settings overview open"),
    ).not.toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: "modelProvider.workspace.back" }),
    );
    fireEvent.click(await screen.findByText("settingsPage.unsaved.discard"));
    expect(
      await screen.findByText("Settings overview open"),
    ).toBeInTheDocument();
    expect(endpoint).toHaveValue(provider.baseUrl);
    fireEvent.change(endpoint, {
      target: { value: "https://second-unsaved.example.test" },
    });
    fireEvent.click(
      screen.getByRole("button", { name: "modelProvider.workspace.back" }),
    );
    expect(
      await screen.findByText("settingsPage.unsaved.title"),
    ).toBeInTheDocument();
  });
  it("offers loading retry without the cloud footer button", async () => {
    const callbacks = setup({ loadError: true });
    expect(screen.getByRole("alert")).toHaveTextContent(
      "modelProvider.workspace.loadFailed",
    );
    fireEvent.click(
      screen.getByRole("button", { name: "modelProvider.workspace.retry" }),
    );
    expect(callbacks.onRetry).toHaveBeenCalledOnce();
    expect(screen.queryByRole("button", { name: "modelProvider.workspace.cloud" })).not.toBeInTheDocument();
  });
  it("removes a catalog model directly without confirmation", () => {
    const callbacks = setup();
    fireEvent.click(
      screen.getByRole("button", { name: "modelProvider.deleteModelAria" }),
    );
    expect(screen.queryByRole("button", { name: "common.delete" })).not.toBeInTheDocument();
    expect(callbacks.onDeleteModel).toHaveBeenCalledWith(
      provider,
      provider.groups[0],
      provider.groups[0].models[0],
    );
  });
  it("defaults to the OpenAI supplier when a plan shares its runtime protocol", async () => {
    setup({
      providers: [
        {
          ...provider,
          id: "sense-token",
          name: "SenseNovaTokenPlan",
          brandKey: "SenseNova",
          serviceKey: "token",
          protocolName: "OpenAI",
          baseUrl: "https://token.sensenova.cn/v1/",
          groups: [],
        },
        provider,
      ],
    });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.addSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByRole("textbox", { name: "modelProvider.apiAddressLabel" })).toHaveValue(provider.baseUrl);
    fireEvent.change(dialog.getByLabelText("modelProvider.workspace.supplierName"), { target: { value: "My gateway" } });
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() => expect(mocks.createProvider).toHaveBeenCalledWith({
      name: "My gateway",
      source_provider_id: "openai",
      base_url: provider.baseUrl,
    }));
  });

  it("creates a custom supplier using a built-in API protocol", async () => {
    setup({
      providers: [
        provider,
        { ...provider, id: "custom", name: "Private proxy", isCustom: true },
      ],
      configuredProviders: [provider],
    });
    fireEvent.click(
      screen.getByRole("button", {
        name: "modelProvider.workspace.addSupplier",
      }),
    );
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.change(
      dialog.getByLabelText("modelProvider.workspace.supplierName"),
      { target: { value: "My gateway" } },
    );
    fireEvent.change(
      dialog.getByRole("textbox", { name: "modelProvider.apiAddressLabel" }),
      {
        target: { value: "https://custom.example.test/v1" },
      },
    );
    fireEvent.mouseDown(dialog.getByRole("combobox"));
    expect(
      screen.queryByText("Private proxy", {
        selector: ".ant-select-item-option-content",
      }),
    ).not.toBeInTheDocument();
    fireEvent.click(
      await screen.findByText("OpenAI", {
        selector: ".ant-select-item-option-content",
      }),
    );
    fireEvent.change(
      dialog.getByRole("textbox", { name: "modelProvider.apiAddressLabel" }),
      {
        target: { value: "https://custom.example.test/v1" },
      },
    );
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() =>
      expect(mocks.createProvider).toHaveBeenCalledWith({
        name: "My gateway",
        source_provider_id: "openai",
        base_url: "https://custom.example.test/v1",
      }),
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );
  });
  it("edits a custom supplier's name without changing its protocol", async () => {
    const custom = {
      ...provider,
      id: "custom",
      name: "Private proxy",
      isCustom: true,
      protocolName: "OpenAI",
    };
    setup({ providers: [custom], configuredProviders: [custom] });
    fireEvent.click(
      screen.getByRole("button", {
        name: "modelProvider.workspace.editSupplier",
      }),
    );
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.queryByRole("combobox")).not.toBeInTheDocument();
    fireEvent.change(
      dialog.getByLabelText("modelProvider.workspace.supplierName"),
      { target: { value: "Renamed gateway" } },
    );
    fireEvent.click(dialog.getByRole("button", { name: "common.save" }));
    await waitFor(() =>
      expect(mocks.updateProvider).toHaveBeenCalledWith(
        "custom",
        "Renamed gateway",
      ),
    );
  });
  it("asks once before custom supplier deletion without requesting indexed downgrade", async () => {
    const custom = {
      ...provider,
      id: "custom",
      name: "Private proxy",
      isCustom: true,
    };
    setup({ providers: [custom], configuredProviders: [custom] });
    mocks.getModels.mockResolvedValue({
      data: { models: [{ model_type: "embed" }] },
    });
    fireEvent.click(
      screen.getByRole("button", {
        name: "modelProvider.workspace.deleteSupplier",
      }),
    );
    expect(
      await screen.findByText("modelProvider.workspace.deleteSupplierHint"),
    ).toBeInTheDocument();
    expect(mocks.deleteProvider).not.toHaveBeenCalled();
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "modelProvider.workspace.deleteSupplier" }));
    await waitFor(() =>
      expect(mocks.deleteProvider).toHaveBeenCalledWith("custom"),
    );
  });
  it("keeps a supplier whose active embedding model needs vector cleanup", async () => {
    const custom = { ...provider, id: "custom", name: "Private proxy", isCustom: true };
    const callbacks = setup({ providers: [custom], configuredProviders: [custom] });
    mocks.deleteProvider.mockRejectedValue({
      response: { status: 409, data: { code: 2005089, message: "Clear the old text vectors before changing the embedding model" } },
    });
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.deleteSupplier" }));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "modelProvider.workspace.deleteSupplier" }));
    expect(await screen.findByText("modelProvider.embeddingInUse")).toBeInTheDocument();
    expect(callbacks.onReload).not.toHaveBeenCalled();
  });
  describe.each(["deleteSupplier", "resetSupplier"] as const)("%s embedding recovery", (action) => {
    afterEach(() => message.destroy());

    it.each([
      ["active_index_owner", "modelProvider.embeddingInUse"],
      ["legacy_selected_owner", "modelProvider.embeddingDeletionLegacyOwner"],
      ["index_identity_unverified", "modelProvider.embeddingDeletionUnverified"],
    ])("explains %s without removing the supplier", async (reason, label) => {
      const target = action === "deleteSupplier"
        ? { ...provider, id: "custom", name: "Private proxy", isCustom: true }
        : provider;
      const callbacks = setup({ providers: [target], configuredProviders: [target] });
      const request = action === "deleteSupplier" ? mocks.deleteProvider : mocks.resetProvider;
      request.mockRejectedValueOnce({ response: { status: 409, data: {
        code: 2005089, message: "raw diagnostic canary",
        data: { reason, recovery: "offline_vector_cleanup", credential: "secret-canary" },
      } } });
      const actionLabel = `modelProvider.workspace.${action}`;
      fireEvent.click(screen.getByRole("button", { name: actionLabel }));
      fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: actionLabel }));

      const warning = await screen.findByText((text) => text.startsWith(label) && text.includes("modelProvider.embeddingOfflineMaintenance"));
      expect(warning).not.toHaveTextContent(/raw diagnostic canary|secret-canary/);
      expect(request).toHaveBeenCalledOnce();
      expect(request).toHaveBeenCalledWith(target.id);
      expect(callbacks.onReload).not.toHaveBeenCalled();
      expect(screen.getByRole("button", { name: actionLabel })).toBeEnabled();
    });
  });
  it("resets a built-in supplier while keeping its entry", async () => {
    const callbacks = setup();
    fireEvent.click(screen.getByRole("button", { name: "modelProvider.workspace.resetSupplier" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText("modelProvider.workspace.resetSupplierHint")).toBeInTheDocument();
    fireEvent.click(dialog.getByRole("button", { name: "modelProvider.workspace.resetSupplier" }));
    await waitFor(() => expect(mocks.resetProvider).toHaveBeenCalledWith(provider.id));
    expect(mocks.deleteProvider).not.toHaveBeenCalled();
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalled());
  });
  it("configures the first key inline for an unconfigured supplier", async () => {
    const callbacks = setup({ configuredProviders: [] });
    openInlineKeyForm();
    expect(
      screen.queryByLabelText("modelProvider.groupName"),
    ).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" }), {
      target: { value: "first-key" },
    });
    fireEvent.click(
      screen.getByRole("button", {
        name: "common.confirm",
      }),
    );
    await waitFor(() =>
      expect(mocks.createGroup).toHaveBeenCalledWith(
        {
          modelProviderId: "openai",
          createModelProviderGroupOpenAPIRequest: {
            name: "OpenAI",
            api_key: "first-key",
            verify: false,
          },
        },
        { timeout: 180000, silentError: true },
      ),
    );
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalled());
    expect(mocks.addKey).not.toHaveBeenCalled();
  });
  it("starts the separate check workflow after saving an unverified first key", async () => {
    mocks.createGroup.mockResolvedValueOnce({ data: { id: "new-private-record", is_verified: false } });
    const onKeySaved = vi.fn().mockResolvedValue(undefined);
    const callbacks = setup({ onKeySaved });
    await act(async () => callbacks.setProvider({ ...provider, groups: [] }));
    const input = screen.getByLabelText("modelProvider.apiKeyLabel", { selector: "input" });
    fireEvent.change(input, { target: { value: "fixture-first-key" } });
    fireEvent.blur(input);
    await waitFor(() => expect(callbacks.onReload).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(input).toHaveValue(""));
    await waitFor(() => expect(onKeySaved).toHaveBeenCalledWith(expect.objectContaining({ id: "openai" }), "new-private-record", expect.any(Function)));
  });
});
