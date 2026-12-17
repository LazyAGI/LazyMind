import { ConfigProvider, message } from "antd";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import { RecentEntry } from "./Entry";
import Recent from "./Recent";

const api = vi.hoisted(() => ({ get: vi.fn(), send: vi.fn(), deny: vi.fn() }));
vi.mock("@/components/request", () => ({ BASE_URL: "", axiosInstance: { get: api.get } }));
vi.mock("@/components/auth", () => ({
  AUTH_LOGOUT_EVENT: "logout", AUTH_USER_CHANGE_EVENT: "changed",
  AgentAppsAuth: { getSessionIdentity: () => "reader", getAuthHeaders: () => ({}) },
}));
vi.mock("@/modules/chat/components/ChatModelSelector", () => ({default: () => null}));
vi.mock("./MoreSources", () => ({ default: () => null }));
vi.mock("@/modules/chat/utils/sse", () => ({
  Method: { POST: "POST" },
  SSE: class {
    constructor(_url: string, private options: {payload: string}) {}
    stream() { api.send(JSON.parse(this.options.payload)); }
    close() {}
  },
}));

const files = ["a", "b"].map(key => ({
  dataset_id: key, document_id: "doc", file_name: key + ".pdf",
  source_sha256: key.repeat(64), dataset_name: "库" + key,
}));
const thread = {
  conversation_id: "first", summary: "两篇的结论有哪些冲突？", update_time: "2025-09-01T10:23:00Z",
  document_context: {paper_assistant: true, document_set: files},
};
const page = (conversations = [thread], next_page_token = "") => ({data: {conversations, next_page_token}});
const detail = (group = files) => ({data: {conversation: {...thread, document_context: {paper_assistant:true, document_set: group}}}});
const openFirst = async () => fireEvent.click(await screen.findByText(thread.summary));
const mount = (entry = false) => {
  const Component = entry ? RecentEntry : Recent;
  return render(<ConfigProvider theme={{token:{motion:false}}}><Component dataset="b" zh onAccessFailure={api.deny}/></ConfigProvider>);
};
beforeEach(() => {
  vi.resetAllMocks();
  installDesktopTestDOM();
  vi.spyOn(message, "warning").mockImplementation(() => undefined as never);
  const style = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation(element => style(element));
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

it("loads on demand, rechecks file bindings before reading and continues within the original ordered group", async () => {
  api.get.mockResolvedValueOnce(page()).mockResolvedValueOnce(detail())
    .mockResolvedValueOnce({data:{history:[{query:"原始问题", result:"先前结论"}]}});
  mount(true);
  expect(api.get).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", {name:"近期问答"}));
  await screen.findByText(thread.summary);
  expect(api.get.mock.calls[0][1].params).toMatchObject({dataset_id:"b", view:"document_set_recent", page_size:10});
  expect(screen.getByText(/2025-09/)).toBeVisible();
  fireEvent.click(screen.getByText(/2 份原件/));
  expect(screen.getByText("库a")).toBeVisible();
  expect(screen.getByText("库b")).toBeVisible();
  await openFirst();
  await screen.findByText("先前结论");
  expect(api.get.mock.calls.slice(1).map(call => call[0])).toEqual(["/api/core/conversations/first:detail","/api/core/conversations/first:history"]);
  expect(screen.queryByRole("checkbox")).toBeNull();
  fireEvent.change(screen.getByRole("textbox", {name:"输入问题"}), {target:{value:"为何？"}});
  fireEvent.click(screen.getByRole("button", {name:/发\s*送/}));
  expect(api.send).toHaveBeenCalledWith({
    conversation_id:"first", query:"为何？", stream:true, surface:"knowledge_document_preview",
    document_context:{paper_assistant:true,document_set:files.map(({dataset_id, document_id, source_sha256}) => ({dataset_id, document_id, source_sha256}))},
  });
  fireEvent.click(screen.getByText(/返回近期问答/));
  await waitFor(() => expect(screen.queryByText("先前结论")).toBeNull());
  expect(screen.getByText("库a")).toBeVisible();
  expect(api.get).toHaveBeenCalledTimes(3);
});

it("stops after three filtered pages, skips invalid foreign groups and accepts manual pagination", async () => {
  const invalid = [files.slice(0, 1), [files[1],files[1]], [{...files[1], source_sha256:""}]]
    .map(document_set => ({...thread, document_context:{paper_assistant:true, document_set}}));
  api.get.mockResolvedValueOnce(page(invalid, "A")).mockResolvedValueOnce(page([], "B"))
    .mockResolvedValueOnce(page([], "C")).mockResolvedValueOnce(page([thread, thread]));
  mount();
  fireEvent.click(await screen.findByText("加载更多"));
  await screen.findByText(thread.summary);
  expect(api.get.mock.calls.map(call => call[1].params.page_token)).toEqual([undefined, "A", "B", "C"]);
  expect(screen.getAllByRole("article")).toHaveLength(1);
});

it("drops sessions with swapped sources before fetching the transcript", async () => {
  api.get.mockResolvedValueOnce(page()).mockResolvedValueOnce(detail([...files].reverse()));
  mount();
  await openFirst();
  await screen.findByText(/原件或会话已变化/);
  expect(api.get).toHaveBeenCalledTimes(2);
  expect(screen.queryByText(thread.summary)).toBeNull();
});

it("clears the list and requests a permission refresh after revocation", async () => {
  api.get.mockResolvedValueOnce(page()).mockRejectedValueOnce({response:{status:403}});
  mount(true);
  fireEvent.click(screen.getByRole("button", {name:"近期问答"}));
  await openFirst();
  await waitFor(() => expect(api.deny).toHaveBeenCalledTimes(1));
  expect(screen.queryByText(thread.summary)).toBeNull();
});

it("discards late responses on logout", async () => {
  let finish!: (value: ReturnType<typeof page>) => void;
  api.get.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  mount();
  await act(async () => { window.dispatchEvent(new Event("logout")); finish(page()); });
  expect(api.deny).toHaveBeenCalledOnce();
  expect(api.get.mock.calls[0][1].signal.aborted).toBe(true);
  expect(screen.queryByText(thread.summary)).toBeNull();
});

it("explains how to start when recent chats are empty", async () => {
  api.get.mockResolvedValueOnce(page([]));
  mount();
  await screen.findByText(/勾选文件或论文/);
});
