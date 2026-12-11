import { act, renderHook, waitFor } from "@testing-library/react";
import { Form } from "antd";
import type { TFunction } from "i18next";
import { expect, it, vi } from "vitest";
import { chooseLocalDiscoveryRoots, discoverLocalFolders, localFolderAccessStatus } from "@/runtime/desktopBridge";
import { useLocalPathTree } from "./useLocalPathTree";

vi.mock("@/runtime/mode", async (load) => ({ ...await load<object>(), isDesktopRuntime: () => true }));
vi.mock("@/runtime/desktopBridge", async (load) => ({
  ...await load<object>(), chooseLocalDiscoveryRoots: vi.fn(), discoverLocalFolders: vi.fn(), localFolderAccessStatus: vi.fn(),
}));

it("offers a chosen directory even when discovery finds no recognized subfolders", async () => {
  const empty = { available: true, discoveryConsentGranted: false, discoveryRoots: [], allowedRoots: [] };
  const chosen = { ...empty, discoveryConsentGranted: true, discoveryRoots: ["/project/papers"] };
  vi.mocked(localFolderAccessStatus).mockResolvedValue(empty);
  vi.mocked(discoverLocalFolders).mockResolvedValue({ ...chosen, items: [] });
  const { result } = renderHook(() => {
    const [form] = Form.useForm();
    return useLocalPathTree({ t: ((key: string) => key) as TFunction, form, getPreferredLocalAgentId: () => "",
      recommendationsEnabled: true, autoPromptDiscovery: false, includeDiscoveryRoots: true });
  });
  await waitFor(() => expect(result.current.localDiscoveryAccess).toEqual(empty));
  expect(chooseLocalDiscoveryRoots).not.toHaveBeenCalled();
  vi.mocked(chooseLocalDiscoveryRoots).mockResolvedValueOnce({ ...empty, canceled: true });
  await act(() => result.current.chooseLocalDiscoveryLocations());
  expect(result.current.localPathRecommendations).toEqual([]);
  vi.mocked(chooseLocalDiscoveryRoots).mockResolvedValueOnce(chosen);
  vi.mocked(localFolderAccessStatus).mockResolvedValue(chosen);
  await act(() => result.current.chooseLocalDiscoveryLocations());
  expect(result.current.localPathRecommendations).toEqual([{
    key: "/project/papers", value: "/project/papers", path: "/project/papers", title: "papers",
  }]);
});
