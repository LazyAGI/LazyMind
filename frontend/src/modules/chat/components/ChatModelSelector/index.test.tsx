import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { message } from "antd";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CHAT_OPEN_MODEL_SELECTOR_EVENT } from "@/modules/chat/constants/chat";
import {
  NEW_CHAT_MODEL_SELECTION_KEY,
  useModelSelectionStore,
  type ChatModelCatalog,
} from "@/modules/chat/store/modelSelection";
import ChatModelSelector from ".";
import {
  fetchChatModelCatalog,
  updateConversationChatModel,
  updateDefaultChatModel,
} from "./api";

const LAZYMIND_CLOUD_SESSION_CHANGED_EVENT = "lazymind:cloud-session-changed";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    i18n: { language: "zh-CN" },
    t: (key: string, params?: Record<string, string>) => {
      const labels: Record<string, string> = {
        "chat.modelSelectorDialogLabel": "对话模型选择",
        "chat.modelSelectorLoading": "模型信息加载中",
        "chat.modelSelectorLoadFailed": "模型信息加载失败，请重试",
        "chat.modelSelectorRetry": "重试",
        "chat.modelSelectorReload": "重新加载",
        "chat.modelSelectorUnavailable": "模型不可用",
        "chat.modelSelectorChoose": "选择模型",
        "chat.modelSelectorBusy": "当前任务执行中，暂时无法切换模型",
        "chat.modelSelectorGenerating": "正在生成回复，暂时无法切换模型",
        "chat.modelSelectorWorkflowRunning": "Workflow 正在执行，暂时无法切换模型",
        "chat.modelSelectorBackgroundTaskRunning": "后台任务正在执行，暂时无法切换模型",
        "chat.modelSelectorSearchLabel": "搜索对话模型",
        "chat.modelSelectorSearchPlaceholder": "搜索模型",
        "chat.modelSelectorSearchEmpty": "没有匹配的模型",
        "chat.modelSelectorAutoDescription": "自动选择",
        "chat.modelSelectorCurrent": "当前使用",
        "chat.modelSelectorDefault": "默认",
        "chat.modelSelectorRecommended": "推荐",
        "chat.modelSelectorLowCost": "低成本",
        "chat.modelSelectorShared": "共享",
        "chat.modelSelectorDeprecated": "即将下线",
        "chat.modelSelectorRetired": "已下线",
        "chat.modelSelectorCapabilityChat": "对话",
        "chat.modelSelectorProviderEmpty": "该供应商暂无可用的对话模型",
        "chat.modelSelectorEmpty": "暂无可用的对话模型",
        "chat.modelSelectorSwitching": "正在切换模型",
        "chat.modelSelectorSwitchFailed": "模型切换失败，请重新加载后再试",
      };
      if (key === "chat.modelSelectorTriggerLabel") {
        return `当前模型：${params?.model}`;
      }
      if (key === "chat.modelSelectorSwitched") {
        return `已切换至${params?.model}，将从下一条消息开始使用`;
      }
      return labels[key] ?? key;
    },
  }),
}));

vi.mock("@/runtime/cloud/session", () => ({
  LAZYMIND_CLOUD_SESSION_CHANGED_EVENT: "lazymind:cloud-session-changed",
}));

vi.mock("./api", () => ({
  fetchChatModelCatalog: vi.fn(),
  updateConversationChatModel: vi.fn(),
  updateDefaultChatModel: vi.fn().mockResolvedValue(undefined),
}));

const fetchCatalogMock = vi.mocked(fetchChatModelCatalog);
const updateSelectionMock = vi.mocked(updateConversationChatModel);

function catalog(modelName = "DeepSeek-V3", version = 3): ChatModelCatalog {
  return {
    selection: {
      mode: "fixed",
      model_id: "deepseek-v3",
      provider_name: "DeepSeek",
      model_name: modelName,
      group_name: "默认连接",
      source: "own",
      version,
    },
    default_selection: {
      mode: "fixed",
      model_id: "deepseek-v3",
      provider_name: "DeepSeek",
      model_name: modelName,
      version: 0,
    },
    providers: [
      {
        id: "deepseek",
        name: "DeepSeek",
        models: [
          {
            id: "deepseek-v3",
            name: modelName,
            group_name: "默认连接",
            current: true,
            default: true,
            badges: ["default"],
            availability: "available",
            capabilities: ["chat"],
          },
        ],
      },
      {
        id: "openai",
        name: "OpenAI",
        models: [
          {
            id: "gpt-4o",
            name: "GPT-4o",
            group_name: "团队连接",
            shared: true,
            badges: ["shared"],
            availability: "available",
          },
        ],
      },
    ],
    switch_allowed: true,
    auto_available: true,
  };
}

describe("ChatModelSelector", () => {
  it("keeps model selection accessible behind an icon-only trigger", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    render(<ChatModelSelector iconOnly />);
    const trigger = await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" });
    expect(trigger).toHaveTextContent("");
    expect(trigger).toHaveAttribute("title", "DeepSeek · DeepSeek-V3");
    expect(trigger.querySelector("img")).toHaveAttribute("src", "/provider-icons/deepseek.svg");
    expect(trigger.querySelector(".anticon-setting")).toBeNull();
    fireEvent.click(trigger);
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("shows the uploaded supplier logo in the paper trigger", async () => {
    const value = catalog();
    value.providers[0].source = "own";
    value.providers[0].logo_data_url = "data:image/png;base64,uploaded-model";
    fetchCatalogMock.mockResolvedValue(value);
    render(<ChatModelSelector iconOnly />);
    const trigger = await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" });
    await waitFor(() =>
      expect(trigger.querySelector("img")).toHaveAttribute("src", value.providers[0].logo_data_url),
    );
  });

  it("shows Auto instead of a supplier when selection is automatic", async () => {
    const value = catalog();
    value.selection = { mode: "auto", provider_name: "DeepSeek", model_name: "DeepSeek-V3", version: 4 };
    fetchCatalogMock.mockResolvedValue(value);
    render(<ChatModelSelector iconOnly conversationId="conversation-1" />);
    const trigger = await screen.findByRole("button", { name: "当前模型：Auto · DeepSeek · DeepSeek-V3" });
    expect(trigger.querySelector("img")).toBeNull();
    expect(trigger.querySelector(".chat-model-selector-trigger-icon svg")).toBeInTheDocument();
    expect(trigger.querySelector(".anticon-setting")).toBeNull();
  });

  it("inherits the uploaded supplier logo in both the current trigger and chooser", async () => {
    const value = catalog();
    const logo = "data:image/png;base64,uploaded-model";
    value.providers[0].source = "own";
    value.providers[0].logo_data_url = logo;
    fetchCatalogMock.mockResolvedValue(value);
    render(<ChatModelSelector />);
    const trigger = await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" });
    expect(trigger.querySelector("img")).toHaveAttribute("src", logo);
    fireEvent.click(trigger);
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByRole("button", { name: /DeepSeek-V3/ }).querySelector("img")).toHaveAttribute("src", logo);
  });
  it("refreshes a stored selection after its supplier logo is reset", async () => {
    const value = catalog();
    value.providers[0].source = "own";
    useModelSelectionStore.getState().setSelection(NEW_CHAT_MODEL_SELECTION_KEY, {
      ...value.selection,
      logo_data_url: "data:image/png;base64,old-logo",
    });
    fetchCatalogMock.mockResolvedValue(value);
    render(<ChatModelSelector />);
    const trigger = await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" });
    expect(trigger.querySelector("img")).toHaveAttribute("src", "/provider-icons/deepseek.svg");
    expect(useModelSelectionStore.getState().selections[NEW_CHAT_MODEL_SELECTION_KEY]?.logo_data_url).toBeUndefined();
  });
  it("reloads the authoritative selection after a main conversation fallback while disabled", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    render(<ChatModelSelector conversationId="conversation-1" disabled />);
    expect(await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" })).toBeInTheDocument();
    const replacement = catalog();
    replacement.selection = { ...replacement.selection, model_id: "gpt-4o", source: "shared", provider_name: "OpenAI", model_name: "GPT-4o" };
    fetchCatalogMock.mockResolvedValue(replacement);
    act(() => window.dispatchEvent(new CustomEvent("lazymind:chat-model-selection-changed", { detail: { conversationId: "other" } })));
    expect(fetchCatalogMock).toHaveBeenCalledTimes(1);
    act(() => window.dispatchEvent(new CustomEvent("lazymind:chat-model-selection-changed", { detail: { conversationId: "conversation-1" } })));
    expect(await screen.findByRole("button", { name: "当前模型：OpenAI · GPT-4o" })).toBeInTheDocument();
    expect(useModelSelectionStore.getState().selections["conversation-1"]).toMatchObject({ model_id: "gpt-4o", source: "shared" });
    expect(updateSelectionMock).not.toHaveBeenCalled();
    expect(useModelSelectionStore.getState().selections[NEW_CHAT_MODEL_SELECTION_KEY]).toBeUndefined();
  });

  it("does not replace a newer stored selection with an older catalog response", async () => {
    let resolve!: (value: ChatModelCatalog) => void;
    fetchCatalogMock.mockImplementationOnce(() => new Promise<ChatModelCatalog>(value => { resolve = value; }));
    render(<ChatModelSelector conversationId="conversation-1" />);
    useModelSelectionStore.getState().setSelection("conversation-1", {
      ...catalog("Latest choice", 4).selection, model_id: "gpt-4o", source: "shared", provider_name: "OpenAI",
    });
    await act(async () => resolve(catalog("Stale choice", 3)));
    expect(await screen.findByRole("button", { name: "当前模型：OpenAI · Latest choice" })).toBeInTheDocument();
    expect(useModelSelectionStore.getState().selections["conversation-1"]).toMatchObject({ version: 4, model_id: "gpt-4o", source: "shared" });
  });
  it('shows the selected provider brand in the trigger and beside each model', async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    render(<ChatModelSelector />);
    expect(screen.getByRole('button', { name: '当前模型：模型信息加载中' }).querySelector('img')).toBeNull();
    const trigger = await screen.findByRole('button', { name: '当前模型：DeepSeek · DeepSeek-V3' });
    const triggerIcon = trigger.querySelector('img');
    expect(triggerIcon).toHaveAttribute('src', '/provider-icons/deepseek.svg');
    expect(triggerIcon).toHaveAttribute('alt', '');
    expect(triggerIcon?.parentElement).toHaveAttribute('aria-hidden', 'true');
    fireEvent.click(trigger);
    const dialog = within(await screen.findByRole('dialog'));
    const deepseekOption = dialog.getByRole('button', { name: /DeepSeek-V3/ });
    const openaiOption = dialog.getByRole('button', { name: /GPT-4o/ });
    const deepseekIcon = deepseekOption.querySelector('img');
    const openaiIcon = openaiOption.querySelector('img');
    expect(deepseekIcon).toHaveAttribute('src', '/provider-icons/deepseek.svg');
    expect(openaiIcon).toHaveAttribute('src', '/provider-icons/openai.svg');
    expect(deepseekIcon).toHaveAttribute('alt', '');
    expect(openaiIcon).toHaveAttribute('alt', '');
    expect(document.querySelector('.chat-model-provider-heading img')).toBeNull();
  });

  it('uses the default supplier logo for a custom supplier with a protocol brand in its name', async () => {
    const customCatalog = catalog();
    customCatalog.providers[1] = {
      ...customCatalog.providers[1],
      name: 'OpenAI compatible gateway',
      is_custom: true,
    };
    fetchCatalogMock.mockResolvedValue(customCatalog);
    render(<ChatModelSelector />);
    fireEvent.click(await screen.findByRole('button', { name: '当前模型：DeepSeek · DeepSeek-V3' }));
    const dialog = within(await screen.findByRole('dialog'));
    const customSupplier = dialog.getByRole('region', { name: 'OpenAI compatible gateway' });
    const customModel = within(customSupplier).getByRole('button', { name: /GPT-4o/ });
    expect(customModel.querySelector('img')).toHaveAttribute('src', '/provider-icons/custom.svg');
  });
  afterEach(() => {
    useModelSelectionStore.setState({ selections: {} });
    vi.clearAllMocks();
    vi.restoreAllMocks();
  });

  it("loads the historical selection and persists a provider-scoped model switch", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    updateSelectionMock.mockResolvedValue({
      mode: "fixed",
      model_id: "gpt-4o",
      provider_name: "OpenAI",
      model_name: "GPT-4o",
      group_name: "团队连接",
      source: "shared",
      version: 4,
    });
    const onSelectionChange = vi.fn();
    const onSavingChange = vi.fn();
    const success = vi
      .spyOn(message, "success")
      .mockImplementation(() => undefined as never);

    render(
      <ChatModelSelector
        conversationId="conversation-1"
        onSavingChange={onSavingChange}
        onSelectionChange={onSelectionChange}
      />,
    );

    const trigger = await screen.findByRole("button", {
      name: "当前模型：DeepSeek · DeepSeek-V3",
    });
    expect(fetchCatalogMock).toHaveBeenCalledWith(
      "conversation-1",
      expect.any(AbortSignal),
    );

    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("button", { name: /GPT-4o/ }));

    await waitFor(() =>
      expect(updateSelectionMock).toHaveBeenCalledWith(
        "conversation-1",
        { mode: "fixed", model_id: "gpt-4o" },
        3,
        expect.any(AbortSignal),
      ),
    );
    expect(
      await screen.findByRole("button", {
        name: "当前模型：OpenAI · GPT-4o",
      }),
    ).toBeInTheDocument();
    expect(success).toHaveBeenCalledWith(
      "已切换至OpenAI · GPT-4o，将从下一条消息开始使用",
    );
    expect(onSelectionChange).toHaveBeenLastCalledWith(
      { mode: "fixed", model_id: "gpt-4o", source: "shared" },
      expect.objectContaining({ model_id: "gpt-4o", version: 4 }),
    );
    expect(onSavingChange.mock.calls).toEqual([[true], [false]]);
  });

  it("focuses search and filters models without mixing provider groups", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());

    render(<ChatModelSelector conversationId="conversation-1" />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    );

    const dialog = screen.getByRole("dialog", { name: "对话模型选择" });
    const search = within(dialog).getByRole("searchbox", {
      name: "搜索对话模型",
    });
    await waitFor(() => expect(search).toHaveFocus());
    expect(
      within(dialog).getByRole("region", { name: "深度求索" }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("region", { name: "OpenAI" }),
    ).toBeInTheDocument();

    fireEvent.change(search, { target: { value: "gpt" } });
    expect(
      within(dialog).queryByRole("region", { name: "深度求索" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: /GPT-4o/ }),
    ).toBeInTheDocument();

    fireEvent.change(search, { target: { value: "not-a-model" } });
    expect(within(dialog).getByRole("status")).toHaveTextContent(
      "没有匹配的模型",
    );
  });

  it("shows an in-place load error and offers a safe retry", async () => {
    fetchCatalogMock
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(catalog());

    render(<ChatModelSelector conversationId="conversation-1" />);

    fireEvent.click(
      await screen.findByRole("button", { name: "当前模型：模型不可用" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "模型信息加载失败，请重试",
    );

    fireEvent.click(screen.getByRole("button", { name: "重试" }));

    expect(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    ).toBeInTheDocument();
    expect(fetchCatalogMock).toHaveBeenCalledTimes(2);
  });

  it("saves a fixed choice as the default only before the conversation exists", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    render(<ChatModelSelector />);
    fireEvent.click(await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" }));
    const options = screen.getAllByRole("button");
    const alternative = options.find((button) => button.textContent?.includes("GPT-4o") && button.getAttribute("role") !== "combobox");
    expect(alternative).toBeDefined();
    fireEvent.click(alternative!);
    await waitFor(() => expect(updateDefaultChatModel).toHaveBeenCalled());
    expect(updateConversationChatModel).not.toHaveBeenCalled();
  });

  it("keeps a new-chat Auto choice local for the first request", async () => {
    fetchCatalogMock.mockResolvedValue(catalog("DeepSeek-V3", 0));
    const onSelectionChange = vi.fn();
    vi.spyOn(message, "success").mockImplementation(() => undefined as never);

    render(<ChatModelSelector onSelectionChange={onSelectionChange} />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: /Auto/ }));

    expect(updateSelectionMock).not.toHaveBeenCalled();
    expect(onSelectionChange).toHaveBeenLastCalledWith(
      { mode: "auto" },
      expect.objectContaining({ mode: "auto", version: 0 }),
    );
    const trigger = await screen.findByRole("button", { name: "当前模型：Auto" });
    expect(trigger.querySelector("img")).toBeNull();
  });

  it("shows the most recently resolved model beside Auto", async () => {
    const nextCatalog = catalog();
    nextCatalog.selection = {
      mode: "auto",
      provider_name: "DeepSeek",
      model_name: "DeepSeek-V3",
      availability: "available",
      version: 4,
    };
    fetchCatalogMock.mockResolvedValue(nextCatalog);

    render(<ChatModelSelector conversationId="conversation-1" />);

    const trigger = await screen.findByRole("button", {
      name: "当前模型：Auto · DeepSeek · DeepSeek-V3",
    });
    expect(trigger.querySelector("img")).toHaveAttribute(
      "src",
      "/provider-icons/deepseek.svg",
    );
  });

  it("preserves an available new-chat choice when another selector loads", async () => {
    useModelSelectionStore.getState().setSelection(
      NEW_CHAT_MODEL_SELECTION_KEY,
      {
        mode: "fixed",
        model_id: "gpt-4o",
        provider_name: "OpenAI",
        model_name: "GPT-4o",
        version: 0,
      },
    );
    fetchCatalogMock.mockResolvedValue(catalog("DeepSeek-V3", 0));
    const onSelectionChange = vi.fn();

    render(<ChatModelSelector onSelectionChange={onSelectionChange} />);

    expect(
      await screen.findByRole("button", {
        name: "当前模型：OpenAI · GPT-4o",
      }),
    ).toBeInTheDocument();
    expect(onSelectionChange).toHaveBeenLastCalledWith(
      { mode: "fixed", model_id: "gpt-4o" },
      expect.objectContaining({
        model_id: "gpt-4o",
        availability: "available",
        version: 0,
      }),
    );
  });

  it("preserves a missing new-chat fixed choice as unavailable", async () => {
    useModelSelectionStore.getState().setSelection(
      NEW_CHAT_MODEL_SELECTION_KEY,
      {
        mode: "fixed",
        model_id: "removed-model",
        provider_name: "Removed Provider",
        model_name: "Removed Model",
        availability: "available",
        version: 0,
      },
    );
    fetchCatalogMock.mockResolvedValue(catalog("DeepSeek-V3", 0));
    const onSelectionChange = vi.fn();

    render(<ChatModelSelector onSelectionChange={onSelectionChange} />);

    const trigger = await screen.findByRole("button", {
      name: "当前模型：Removed Provider · Removed Model · 模型不可用",
    });
    expect(trigger.querySelector("img")).toBeNull();
    expect(trigger.querySelector('[data-icon="api"]')).toBeInTheDocument();
    expect(
      useModelSelectionStore.getState().selections[
        NEW_CHAT_MODEL_SELECTION_KEY
      ],
    ).toMatchObject({
      mode: "fixed",
      model_id: "removed-model",
      provider_name: "Removed Provider",
      model_name: "Removed Model",
      availability: "unavailable",
    });
    expect(onSelectionChange).toHaveBeenLastCalledWith(
      { mode: "fixed", model_id: "removed-model" },
      expect.objectContaining({
        model_id: "removed-model",
        availability: "unavailable",
      }),
    );
  });

  it("preserves a disabled new-chat fixed choice as unavailable", async () => {
    useModelSelectionStore.getState().setSelection(
      NEW_CHAT_MODEL_SELECTION_KEY,
      {
        mode: "fixed",
        model_id: "gpt-4o",
        provider_name: "OpenAI",
        model_name: "GPT-4o",
        version: 0,
      },
    );
    const nextCatalog = catalog("DeepSeek-V3", 0);
    nextCatalog.providers[1].models[0].availability = "unavailable";
    fetchCatalogMock.mockResolvedValue(nextCatalog);

    render(<ChatModelSelector />);

    const trigger = await screen.findByRole("button", {
      name: "当前模型：OpenAI · GPT-4o · 模型不可用",
    });
    expect(
      useModelSelectionStore.getState().selections[
        NEW_CHAT_MODEL_SELECTION_KEY
      ],
    ).toMatchObject({
      mode: "fixed",
      model_id: "gpt-4o",
      availability: "unavailable",
    });

    fireEvent.click(trigger);
    const currentModel = within(
      screen.getByRole("dialog", { name: "对话模型选择" }),
    ).getByRole("button", { name: /GPT-4o/ });
    expect(currentModel).toBeDisabled();
    expect(currentModel).toHaveTextContent("模型不可用");
  });

  it("preserves new-chat Auto and derives availability from the catalog", async () => {
    useModelSelectionStore.getState().setSelection(
      NEW_CHAT_MODEL_SELECTION_KEY,
      { mode: "auto", availability: "available", version: 0 },
    );
    fetchCatalogMock.mockResolvedValue({
      ...catalog("DeepSeek-V3", 0),
      auto_available: false,
    });
    const onSelectionChange = vi.fn();

    render(<ChatModelSelector onSelectionChange={onSelectionChange} />);

    const trigger = await screen.findByRole("button", {
      name: "当前模型：Auto · 模型不可用",
    });
    expect(
      useModelSelectionStore.getState().selections[
        NEW_CHAT_MODEL_SELECTION_KEY
      ],
    ).toMatchObject({ mode: "auto", availability: "unavailable" });
    expect(onSelectionChange).toHaveBeenLastCalledWith(
      { mode: "auto" },
      expect.objectContaining({ mode: "auto", availability: "unavailable" }),
    );

    fireEvent.click(trigger);
    const autoOption = within(
      screen.getByRole("dialog", { name: "对话模型选择" }),
    ).getByRole("button", { name: /Auto/ });
    expect(autoOption).toBeDisabled();
    expect(autoOption).toHaveTextContent("模型不可用");
  });

  it("sends only one persisted switch when a model is clicked twice", async () => {
    let resolveUpdate!: (selection: {
      mode: "fixed";
      model_id: string;
      provider_name: string;
      model_name: string;
      version: number;
    }) => void;
    fetchCatalogMock.mockResolvedValue(catalog());
    updateSelectionMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveUpdate = resolve;
        }),
    );
    vi.spyOn(message, "success").mockImplementation(() => undefined as never);

    render(<ChatModelSelector conversationId="conversation-1" />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    );
    const option = screen.getByRole("button", { name: /GPT-4o/ });
    fireEvent.click(option);
    fireEvent.click(option);

    expect(updateSelectionMock).toHaveBeenCalledTimes(1);
    await act(async () => {
      resolveUpdate({
        mode: "fixed",
        model_id: "gpt-4o",
        provider_name: "OpenAI",
        model_name: "GPT-4o",
        version: 4,
      });
    });
  });

  it("keeps the previous selection when a persisted switch fails", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    updateSelectionMock.mockRejectedValue(new Error("conflict"));
    const onSavingChange = vi.fn();

    render(
      <ChatModelSelector
        conversationId="conversation-1"
        onSavingChange={onSavingChange}
      />,
    );
    fireEvent.click(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: /GPT-4o/ }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "模型切换失败，请重新加载后再试",
    );
    expect(
      screen.getByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    ).toBeInTheDocument();
    expect(onSavingChange.mock.calls).toEqual([[true], [false]]);
  });

  it("releases the parent send lock when an in-flight switch unmounts", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    updateSelectionMock.mockImplementation(() => new Promise<never>(() => undefined));
    const onSavingChange = vi.fn();

    const { unmount } = render(
      <ChatModelSelector
        conversationId="conversation-1"
        onSavingChange={onSavingChange}
      />,
    );
    fireEvent.click(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: /GPT-4o/ }));

    await waitFor(() => expect(onSavingChange).toHaveBeenLastCalledWith(true));
    unmount();

    expect(onSavingChange.mock.calls).toEqual([[true], [false]]);
  });

  it("ignores a stale response after the conversation changes", async () => {
    let resolveFirst!: (value: ChatModelCatalog) => void;
    let resolveSecond!: (value: ChatModelCatalog) => void;
    fetchCatalogMock.mockImplementation(
      (conversationId) =>
        new Promise<ChatModelCatalog>((resolve) => {
          if (conversationId === "conversation-1") resolveFirst = resolve;
          else resolveSecond = resolve;
        }),
    );

    const { rerender } = render(
      <ChatModelSelector conversationId="conversation-1" />,
    );
    await waitFor(() =>
      expect(fetchCatalogMock).toHaveBeenCalledWith(
        "conversation-1",
        expect.any(AbortSignal),
      ),
    );
    rerender(<ChatModelSelector conversationId="conversation-2" />);

    await act(async () => {
      resolveSecond(catalog("DeepSeek-R1", 8));
    });
    expect(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-R1",
      }),
    ).toBeInTheDocument();

    await act(async () => {
      resolveFirst(catalog("旧模型", 2));
    });
    expect(
      screen.queryByRole("button", { name: "当前模型：DeepSeek · 旧模型" }),
    ).not.toBeInTheDocument();
  });

  it("opens from a matching recovery action and blocks switching while busy", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    const warning = vi
      .spyOn(message, "warning")
      .mockImplementation(() => undefined as never);
    const { rerender } = render(
      <ChatModelSelector conversationId="conversation-1" />,
    );
    await screen.findByRole("button", {
      name: "当前模型：DeepSeek · DeepSeek-V3",
    });

    act(() => {
      window.dispatchEvent(
        new CustomEvent(CHAT_OPEN_MODEL_SELECTOR_EVENT, {
          detail: { conversationId: "other-conversation" },
        }),
      );
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    act(() => {
      window.dispatchEvent(
        new CustomEvent(CHAT_OPEN_MODEL_SELECTOR_EVENT, {
          detail: { conversationId: "conversation-1" },
        }),
      );
    });
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("dialog")).toHaveAttribute("aria-busy", "false"));

    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(
      screen.getByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    ).toHaveAttribute("aria-expanded", "false");
    rerender(
      <ChatModelSelector
        conversationId="conversation-1"
        disabled
        disabledReason="任务执行中"
      />,
    );
    act(() => {
      window.dispatchEvent(
        new CustomEvent(CHAT_OPEN_MODEL_SELECTOR_EVENT, {
          detail: { conversationId: "conversation-1" },
        }),
      );
    });
    expect(warning).toHaveBeenCalledWith("任务执行中");
    const disabledTrigger = screen.getByRole("button", {
      name: "当前模型：DeepSeek · DeepSeek-V3",
    });
    expect(disabledTrigger).toHaveAttribute("aria-disabled", "true");
    const reasonId = disabledTrigger.getAttribute("aria-describedby");
    expect(reasonId).toBeTruthy();
    expect(document.getElementById(reasonId!)).toHaveTextContent("任务执行中");
  });

  it.each([
    ["generating", "正在生成回复，暂时无法切换模型"],
    ["workflow_running", "Workflow 正在执行，暂时无法切换模型"],
    ["background_task_running", "后台任务正在执行，暂时无法切换模型"],
  ])("keeps model choices blocked when the refreshed server state is %s", async (reason, label) => {
    fetchCatalogMock.mockResolvedValue({
      ...catalog(),
      switch_allowed: false,
      switch_blocked_reason: reason,
    });

    render(<ChatModelSelector conversationId="conversation-1" />);

    const trigger = await screen.findByRole("button", {
      name: "当前模型：DeepSeek · DeepSeek-V3",
    });
    expect(trigger).toHaveAttribute("aria-disabled", "false");

    act(() => {
      window.dispatchEvent(
        new CustomEvent(CHAT_OPEN_MODEL_SELECTOR_EVENT, {
          detail: { conversationId: "conversation-1" },
        }),
      );
    });
    const dialog = await screen.findByRole("dialog");
    await waitFor(() => expect(dialog).toHaveAttribute("aria-busy", "false"));
    expect(within(dialog).getByRole("status")).toHaveTextContent(label);
    const model = within(dialog).getByRole("button", { name: /GPT-4o/ });
    expect(model).toBeDisabled();
    fireEvent.click(model);
    expect(updateSelectionMock).not.toHaveBeenCalled();
    expect(fetchCatalogMock).toHaveBeenCalledTimes(2);

    fetchCatalogMock.mockResolvedValue(catalog());
    fireEvent.click(within(dialog).getByRole("button", { name: "重新加载" }));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: /GPT-4o/ })).toBeEnabled());
  });

  it.each([false, true])("revalidates a stale generating block from recovery (combined=%s)", async (combined) => {
    fetchCatalogMock.mockResolvedValue({
      ...catalog(),
      switch_allowed: false,
      switch_blocked_reason: "generating",
    });
    const warning = vi.spyOn(message, "warning").mockImplementation(() => undefined as never);
    const props = {
      conversationId: "conversation-1",
      ...(combined ? { thinkingDepth: "medium" as const, onThinkingDepthChange: vi.fn() } : {}),
    };
    const { rerender } = render(<ChatModelSelector {...props} disabled />);
    await screen.findByTitle("DeepSeek · DeepSeek-V3");
    // Completion can refresh the catalog before the server clears generating.
    await act(async () => rerender(<ChatModelSelector {...props} disabled={false} />));
    expect(fetchCatalogMock).toHaveBeenCalledTimes(2);
    let resolve!: (value: ChatModelCatalog) => void;
    fetchCatalogMock.mockImplementationOnce(() => new Promise<ChatModelCatalog>((done) => { resolve = done; }));
    act(() => window.dispatchEvent(new CustomEvent(CHAT_OPEN_MODEL_SELECTOR_EVENT, {
      detail: { conversationId: "conversation-1" },
    })));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveAttribute("aria-busy", "true");
    expect(within(dialog).queryByRole("button", { name: /GPT-4o/ })).not.toBeInTheDocument();
    expect(updateSelectionMock).not.toHaveBeenCalled();

    await act(async () => resolve(catalog()));
    const model = await within(dialog).findByRole("button", { name: /GPT-4o/ });
    expect(model).toBeEnabled();
    updateSelectionMock.mockResolvedValue({ ...catalog().selection, model_id: "gpt-4o", version: 4 });
    vi.spyOn(message, "success").mockImplementation(() => undefined as never);
    fireEvent.click(model);
    await waitFor(() => expect(updateSelectionMock).toHaveBeenCalledWith(
      "conversation-1", { mode: "fixed", model_id: "gpt-4o", source: undefined }, 3, expect.any(AbortSignal),
    ));
    expect(fetchCatalogMock).toHaveBeenCalledTimes(3);
    expect(warning).not.toHaveBeenCalled();
  });

  it.each([false, true])("refreshes a stale block when opening the selector directly (combined=%s)", async (combined) => {
    fetchCatalogMock.mockResolvedValue({ ...catalog(), switch_allowed: false, switch_blocked_reason: "generating" });
    render(<ChatModelSelector conversationId="conversation-1" {...(combined ? {
      thinkingDepth: "medium" as const, onThinkingDepthChange: vi.fn(),
    } : {})} />);
    const trigger = await screen.findByTitle("DeepSeek · DeepSeek-V3");
    fetchCatalogMock.mockResolvedValue(catalog());
    fireEvent.click(trigger);
    const dialog = await screen.findByRole("dialog");
    await waitFor(() => expect(dialog).toHaveAttribute("aria-busy", "false"));
    if (combined) fireEvent.click(within(dialog).getByRole("button", { name: "选择模型" }));
    expect(await within(dialog).findByRole("button", { name: /GPT-4o/ })).toBeEnabled();
    expect(fetchCatalogMock).toHaveBeenCalledTimes(2);
  });

  it("allows retrying a failed recovery refresh without using the stale catalog", async () => {
    fetchCatalogMock.mockResolvedValue({ ...catalog(), switch_allowed: false, switch_blocked_reason: "generating" });
    render(<ChatModelSelector conversationId="conversation-1" />);
    await screen.findByTitle("DeepSeek · DeepSeek-V3");
    fetchCatalogMock.mockRejectedValueOnce(new Error("offline"));
    act(() => window.dispatchEvent(new CustomEvent(CHAT_OPEN_MODEL_SELECTOR_EVENT, {
      detail: { conversationId: "conversation-1" },
    })));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("模型信息加载失败，请重试");
    expect(within(dialog).queryByRole("button", { name: /GPT-4o/ })).not.toBeInTheDocument();
    expect(updateSelectionMock).not.toHaveBeenCalled();
    fetchCatalogMock.mockResolvedValue(catalog());
    fireEvent.click(within(dialog).getByRole("button", { name: "重试" }));
    expect(await within(dialog).findByRole("button", { name: /GPT-4o/ })).toBeEnabled();
  });

  it("does not reopen a dismissed recovery menu when its refresh finishes", async () => {
    fetchCatalogMock.mockResolvedValue({ ...catalog(), switch_allowed: false, switch_blocked_reason: "generating" });
    render(<ChatModelSelector conversationId="conversation-1" />);
    await screen.findByTitle("DeepSeek · DeepSeek-V3");
    let resolve!: (value: ChatModelCatalog) => void;
    fetchCatalogMock.mockImplementationOnce(() => new Promise<ChatModelCatalog>((done) => { resolve = done; }));
    act(() => window.dispatchEvent(new CustomEvent(CHAT_OPEN_MODEL_SELECTOR_EVENT, {
      detail: { conversationId: "conversation-1" },
    })));
    fireEvent.keyDown(await screen.findByRole("dialog"), { key: "Escape" });
    await act(async () => resolve(catalog()));
    expect(await screen.findByTitle("DeepSeek · DeepSeek-V3")).toHaveAttribute("aria-expanded", "false");
    expect(updateSelectionMock).not.toHaveBeenCalled();
  });

  it("renders LazyMind Cloud as a distinct provider and persists its source", async () => {
    const nextCatalog = catalog();
    nextCatalog.providers.push({
      id: "lazymind-cloud",
      name: "LazyMind Cloud",
      source: "cloud",
      models: [
        {
          id: "lazymind-text-default",
          name: "LazyMind Text",
          source: "cloud",
          group_name: "",
          availability: "available",
          capabilities: ["chat", "stream", "tool_calls"],
          badges: ["cloud"],
        },
      ],
    } as never);
    fetchCatalogMock.mockResolvedValue(nextCatalog);
    updateSelectionMock.mockResolvedValue({
      mode: "fixed",
      model_id: "lazymind-text-default",
      provider_name: "LazyMind Cloud",
      model_name: "LazyMind Text",
      source: "cloud",
      version: 4,
    } as never);
    vi.spyOn(message, "success").mockImplementation(() => undefined as never);

    render(<ChatModelSelector conversationId="conversation-1" />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    );
    expect(
      within(screen.getByRole("dialog")).getByRole("region", {
        name: "LazyMind Cloud",
      }),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /LazyMind Text/ }));

    await waitFor(() =>
      expect(updateSelectionMock).toHaveBeenCalledWith(
        "conversation-1",
        {
          mode: "fixed",
          source: "cloud",
          model_id: "lazymind-text-default",
        },
        3,
        expect.any(AbortSignal),
      ),
    );
  });

  it("shows a deprecated Cloud model but prevents choosing it", async () => {
    const nextCatalog = catalog();
    nextCatalog.providers.push({
      id: "lazymind-cloud",
      name: "LazyMind Cloud",
      source: "cloud",
      models: [{
        id: "cloud-deprecated",
        name: "Deprecated Cloud Chat",
        source: "cloud",
        availability: "available",
        lifecycle: "deprecated",
        capabilities: ["chat"],
      }],
    } as never);
    fetchCatalogMock.mockResolvedValue(nextCatalog);

    render(<ChatModelSelector conversationId="conversation-1" />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "当前模型：DeepSeek · DeepSeek-V3",
      }),
    );

    const option = screen.getByRole("button", {
      name: /Deprecated Cloud Chat/,
    });
    expect(option).toBeDisabled();
    expect(option).toHaveTextContent("即将下线");
    fireEvent.click(option);
    expect(updateSelectionMock).not.toHaveBeenCalled();
  });

  it("reloads the catalog after the Cloud account session changes", async () => {
    fetchCatalogMock.mockResolvedValue(catalog());
    render(<ChatModelSelector conversationId="conversation-1" />);
    await screen.findByRole("button", {
      name: "当前模型：DeepSeek · DeepSeek-V3",
    });

    act(() => {
      window.dispatchEvent(
        new CustomEvent(LAZYMIND_CLOUD_SESSION_CHANGED_EVENT, {
          detail: { state: "signed_in" },
        }),
      );
    });

    await waitFor(() => expect(fetchCatalogMock).toHaveBeenCalledTimes(2));
  });

  it("uses source plus model id when local and Cloud catalogs share an id", async () => {
    const collidingCatalog = catalog();
    collidingCatalog.selection = {
      mode: "fixed",
      model_id: "same-public-id",
      source: "cloud",
      version: 2,
    } as never;
    collidingCatalog.providers = [
      {
        id: "provider-local",
        name: "Local Provider",
        source: "own",
        models: [{
          id: "same-public-id",
          name: "Local Model",
          source: "own",
          availability: "available",
        }],
      },
      {
        id: "lazymind-cloud",
        name: "LazyMind Cloud",
        source: "cloud",
        models: [{
          id: "same-public-id",
          name: "Cloud Model",
          source: "cloud",
          availability: "available",
        }],
      } as never,
    ];
    fetchCatalogMock.mockResolvedValue(collidingCatalog);

    render(<ChatModelSelector conversationId="conversation-1" />);

    expect(
      await screen.findByRole("button", {
        name: "当前模型：LazyMind Cloud · Cloud Model",
      }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", {
        name: "当前模型：Local Provider · Local Model",
      }),
    ).not.toBeInTheDocument();
  });
});

it("keeps a fixed document draft choice local to that draft", async () => {
  fetchCatalogMock.mockResolvedValue(catalog());
  const view = render(<ChatModelSelector key="draft-a" draftSelectionKey="draft-a" />);
  fireEvent.click(await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" }));
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.click(dialog.getByRole("button", { name: /GPT-4o/ }));

  expect(await screen.findByRole("button", { name: /当前模型：.*GPT-4o/ })).toBeInTheDocument();
  expect(fetchCatalogMock).toHaveBeenCalledWith(undefined, expect.any(AbortSignal));
  expect(useModelSelectionStore.getState().selections["draft-a"]?.model_id).toBe("gpt-4o");
  expect(updateDefaultChatModel).not.toHaveBeenCalled();
  expect(updateConversationChatModel).not.toHaveBeenCalled();

  view.rerender(<ChatModelSelector key="draft-b" draftSelectionKey="draft-b" />);
  expect(await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" })).toBeInTheDocument();
  expect(useModelSelectionStore.getState().selections["draft-b"]?.model_id).toBe("deepseek-v3");
});


it("groups models by localized supplier and service with name-only rows", async () => {
  const value = catalog();
  value.providers.push({ id: "ark", name: "DoubaoAgentPlan", models: [{ id: "ark-model", name: "DeepSeek-V4-Flash", group_name: "Doubao", capabilities: ["chat"], badges: ["default"], availability: "available" }] });
  fetchCatalogMock.mockResolvedValue(value);
  render(<ChatModelSelector conversationId="supplier-labels" />);
  fireEvent.click(await screen.findByRole("button", { name: "当前模型：DeepSeek · DeepSeek-V3" }));
  const dialog = within(screen.getByRole("dialog"));
  const deepseek = within(dialog.getByRole("region", { name: "深度求索" }));
  expect(deepseek.getByRole("button", { name: "DeepSeek-V3" })).toHaveTextContent(/^DeepSeek-V3$/);
  const ark = within(dialog.getByRole("region", { name: "火山引擎 · Agent Plan" }));
  expect(ark.getByRole("button", { name: "DeepSeek-V4-Flash" })).toHaveTextContent(/^DeepSeek-V4-Flash$/);
  const search = dialog.getByRole("searchbox");
  fireEvent.change(search, { target: { value: "火山" } });
  expect(dialog.getByRole("button", { name: "DeepSeek-V4-Flash" })).toBeInTheDocument();
  expect(dialog.queryByRole("region", { name: "深度求索" })).not.toBeInTheDocument();
  fireEvent.change(search, { target: { value: "Doubao" } });
  expect(dialog.getByRole("button", { name: "DeepSeek-V4-Flash" })).toBeInTheDocument();
});
