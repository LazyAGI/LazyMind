import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import ModelSharingSettings from "@/modules/settings/ModelSharingSettings";
import DefaultModelConfigPanel from "./DefaultModelConfigPanel";

const mocks = vi.hoisted(() => ({
  runtimeFeatures: {
    hideUserGroupSurfaces: true,
  },
  getProviders: vi.fn(),
  saveModels: vi.fn(),
  shareModel: vi.fn(),
  shareProvider: vi.fn(),
  translate: (key: string, options?: { title?: string }) => options?.title ? `${key}: ${options.title}` : key,
  getSelectedModels: vi.fn(),
  getSelectedProviders: vi.fn(),
}));

vi.mock("@/modules/knowledge/components/TextIndexManager", () => ({ default: () => null }));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    i18n: { language: "zh-CN", resolvedLanguage: "zh-CN" },
    t: mocks.translate,
  }),
}));

vi.mock("@/components/auth", () => ({
  AgentAppsAuth: {
    getUserInfo: () => ({ role: "system-admin" }),
  },
}));

vi.mock("@/hooks/useModelFeatures", () => ({
  useModelFeatures: () => ({
    status: "ready",
    features: { image_embed_enabled: true },
  }),
}));

vi.mock("@/runtime/features", () => ({
  runtimeFeatures: mocks.runtimeFeatures,
}));

vi.mock("@/runtime/cloud/session", () => ({
  LAZYMIND_CLOUD_SESSION_CHANGED_EVENT: "lazymind:cloud-session-changed",
  getCloudSession: vi.fn().mockResolvedValue({ state: "signed_out" }),
	isCloudBusinessAvailable: () => false,
}));

vi.mock("../api", () => ({
  modelProvidersApi: {
    apiCoreModelProvidersModelProviderIdGroupsGroupIdModelsModelIdProbePost: async () => ({ data: { status: "passed", code: "ok", elapsed_ms: 1 } }),
    apiCoreModelProvidersGet: mocks.getProviders,
    apiCoreModelProvidersSelectedModelsPut: mocks.saveModels,
    apiCoreModelProvidersModelsGet: vi.fn().mockResolvedValue({ data: { models: [{
      id: "model", name: "Demo model", provider_name: "SiliconFlow",
      user_model_provider_id: "provider", user_model_provider_group_id: "group", group_name: "Demo group",
    }] } }),
    apiCoreModelProvidersSelectedModelsGet: mocks.getSelectedModels,
    apiCoreModelProvidersSelectedProvidersGet: mocks.getSelectedProviders,
    apiCoreModelProvidersSelectedProvidersSharePut: mocks.shareProvider,
  },
  modelProvidersDefaultApi: { apiCoreModelProvidersSelectedModelsSharePut: mocks.shareModel },
  unwrapModelProviderData: (data: unknown) => data,
  withModelProviderJsonOptions: (options: unknown) => options,
}));

function renderPanel(highlightTarget?: "image_generator", onHighlightResolved = vi.fn()) {
  return render(
    <DefaultModelConfigPanel
      cloudServiceSetupStates={{
        cloudParsing: "empty",
        searchEngine: "empty",
      }}
      modelProviderSetupState="ready"
      onConfigureCloudService={vi.fn()}
      onConfigureProviders={vi.fn()}
      onModelSelectionChanged={vi.fn()}
      onRetrySetup={vi.fn()}
      highlightTarget={highlightTarget}
      onHighlightResolved={onHighlightResolved}
    />,
  );
}

describe("DefaultModelConfigPanel collaboration visibility", () => {
  beforeEach(() => {
    Object.defineProperty(Element.prototype, "scrollIntoView", {
      configurable: true,
      value: vi.fn(),
    });
    mocks.runtimeFeatures.hideUserGroupSurfaces = true;
    mocks.saveModels.mockReset().mockResolvedValue({ data: { selections: [] } });
    mocks.getProviders.mockReset().mockResolvedValue({ data: { providers: [] } });
    mocks.getSelectedModels.mockReset().mockResolvedValue({ data: { selections: [] } });
    mocks.getSelectedProviders.mockReset().mockResolvedValue({ data: { selections: [] } });
  });

  it("hides model sharing controls when user/group surfaces are disabled", async () => {
    renderPanel();

    expect(screen.queryAllByRole("switch")).toHaveLength(0);
    await waitFor(() => expect(mocks.getSelectedModels).toHaveBeenCalled());
  });

  it("keeps model sharing out of defaults for cloud administrators", async () => {
    mocks.runtimeFeatures.hideUserGroupSurfaces = false;
    mocks.getSelectedModels.mockResolvedValue({ data: { selections: [{
      model_key: "llm", model_id: "model", name: "Demo model", provider_name: "SiliconFlow",
      user_model_provider_id: "provider", user_model_provider_group_id: "group", group_name: "Demo group",
    }] } });
    renderPanel();

    await screen.findByRole("group", { name: "modelProvider.module.llmChatTitle" });
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    await waitFor(() => expect(mocks.getSelectedModels).toHaveBeenCalled());
  });

  it("changes saved model and search sharing in organization settings", async () => {
    mocks.shareModel.mockReset().mockResolvedValue({});
    mocks.shareProvider.mockReset().mockResolvedValue({});
    const own = {
      model_key: "llm", model_id: "model", name: "Demo model", provider_name: "SiliconFlow",
      user_model_provider_id: "provider", user_model_provider_group_id: "group", group_name: "Demo group",
      share: true,
    };
    mocks.getSelectedModels.mockResolvedValue({ data: { selections: [
      own,
      { ...own, model_key: "embed_main", model_id: "embedding", name: "Demo embedding" },
      { ...own, model_key: "vlm", model_id: "cloud", name: "Cloud vision", source: "cloud" },
    ] } });
    mocks.getSelectedProviders.mockResolvedValue({ data: { selections: [
      { category: "search", group_id: "search-group", provider_name: "Demo search", share: false },
    ] } });
    render(<ModelSharingSettings />);

    const model = await screen.findByRole("switch", { name: "modelProvider.shareToggleAria: modelProvider.module.llmChatTitle" });
    const search = await screen.findByRole("switch", { name: "modelProvider.shareToggleAria: modelProvider.module.searchEngineServiceTitle" });
    expect(model).toBeChecked();
    expect(search).not.toBeChecked();
    expect(screen.getByText("settingsPage.organization.embeddingSharingStatus")).toBeVisible();
    expect(screen.getAllByRole("switch")).toHaveLength(2);

    fireEvent.click(model);
    fireEvent.click(search);
    await waitFor(() => {
      expect(model).not.toBeChecked();
      expect(search).toBeChecked();
    });
    expect(mocks.shareModel).toHaveBeenCalledWith({ data: { model_id: "model", model_key: "llm", share: false } });
    expect(mocks.shareProvider).toHaveBeenCalledWith({
      setSharedProviderOpenAPIRequest: { group_id: "search-group", share: true },
    });
  });

  it("highlights the requested model capability", async () => {
    const { container } = renderPanel("image_generator");

    await waitFor(() => {
      expect(
        container.querySelector(
          ".model-provider-default-row.is-config-highlighted",
        ),
      ).toBeInTheDocument();
    });
  });
  it("clears the target highlight only after a successful model selection save", async () => {
    let finishSave!: (value: unknown) => void;
    mocks.saveModels.mockImplementation(() => new Promise((resolve) => { finishSave = resolve; }));
    const resolved = vi.fn();
    renderPanel("image_generator", resolved);
    await waitFor(() => expect(mocks.getSelectedModels).toHaveBeenCalled());
    fireEvent.mouseDown(await screen.findByRole("combobox", { name: "modelProvider.module.textToImageTitle" }));
    fireEvent.click(await screen.findByText("Demo model", { selector: "strong" }));
    await waitFor(() => expect(mocks.saveModels).toHaveBeenCalled());
    expect(resolved).not.toHaveBeenCalled();
    finishSave({ data: { selections: [{ model_key: "text2image", model_id: "model", availability: "available" }] } });
    await waitFor(() => expect(resolved).toHaveBeenCalledTimes(1));
  });

  it("keeps the target highlight when saving fails", async () => {
    mocks.saveModels.mockRejectedValue(new Error("save failed"));
    const resolved = vi.fn();
    renderPanel("image_generator", resolved);
    await waitFor(() => expect(mocks.getSelectedModels).toHaveBeenCalled());
    fireEvent.mouseDown(await screen.findByRole("combobox", { name: "modelProvider.module.textToImageTitle" }));
    fireEvent.click(await screen.findByText("Demo model", { selector: "strong" }));
    await waitFor(() => expect(mocks.saveModels).toHaveBeenCalled());
    expect(resolved).not.toHaveBeenCalled();
  });

});
