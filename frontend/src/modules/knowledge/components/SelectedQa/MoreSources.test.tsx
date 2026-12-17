import { ConfigProvider } from "antd";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import MoreSources from "./MoreSources";

const api = vi.hoisted(() => ({ search: vi.fn(), add: vi.fn(), denied: vi.fn() }));
vi.mock("@/components/request", () => ({ BASE_URL: "", axiosInstance: {} }));
vi.mock("@/components/auth", () => ({ AgentAppsAuth: { getSessionIdentity: () => "reader" } }));
vi.mock("@/modules/chat/utils/sse", () => ({}));
vi.mock("@/modules/chat/utils/libraryPages", () => ({ loadLibraryPages: async () =>
  ["A", "B"].map(dataset_id => ({dataset_id, display_name: "库" + dataset_id})) }));
vi.mock("../../utils/request", () => ({ DocumentServiceApi: () => ({ documentServiceSearchDocuments: api.search }) }));

beforeEach(() => {
  installDesktopTestDOM();
  const getStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation(element => getStyle(element));
  render(<ConfigProvider theme={{token:{motion:false}}}><MoreSources selected={[]} zh
    onAdd={api.add} onAccessFailure={api.denied}/></ConfigProvider>);
  fireEvent.click(screen.getByText("添加材料"));
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.resetAllMocks(); });
async function choose(id: string) {
  fireEvent.mouseDown(screen.getByRole("combobox"));
  fireEvent.click(await screen.findByText("库" + id, {selector:".ant-select-item-option-content"}));
}
const rows = (dataset_id: string) => ({data:{documents:[{dataset_id,document_id:"same",display_name:dataset_id+".md"}]}});
it("ignores a late page from a different library even with the same file id", async () => {
  let finish!: (data: unknown) => void;
  api.search.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; })).mockResolvedValue(rows("B"));
  await choose("A");
  await waitFor(() => expect(api.search).toHaveBeenCalledTimes(1));
  await choose("B");
  fireEvent.click(await screen.findByText("B.md"));
  await act(async () => finish(rows("A")));
  expect(screen.queryByText("A.md")).toBeNull();
  fireEvent.click(screen.getByText(/添加所选/));
  expect(api.add).toHaveBeenCalledWith([expect.objectContaining({dataset_id:"B",document_id:"same"})]);
});
it("closes the picker on a revoked permission", async () => {
  api.search.mockRejectedValue({response:{status:403}});
  await choose("A");
  await waitFor(() => expect(api.denied).toHaveBeenCalledOnce());
  expect(api.add).not.toHaveBeenCalled();
});
