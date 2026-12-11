import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import HistoryMenu from "./HistoryMenu";
import { getDocumentConversationsPage } from "./history";

vi.mock("./history", () => ({ getDocumentConversationsPage: vi.fn() }));
afterEach(() => { cleanup(); vi.resetAllMocks(); });
const row = { conversation_id: "first", display_name: "注意力的分块策略", summary: "减少显存读写", update_time: "2026-12-01T00:00:00Z" };

it("prefetches history, opens without a search box, retries failures and distinguishes empty history", async () => {
  vi.mocked(getDocumentConversationsPage).mockRejectedValueOnce(new Error()).mockResolvedValueOnce({ rows: [], nextPageToken: undefined });
  render(<HistoryMenu dataset="d" document="p" zh onSelect={vi.fn()} />);
  expect(getDocumentConversationsPage).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: "历史对话" }));
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  fireEvent.click(await screen.findByRole("button", { name: "重试" }));
  expect(await screen.findByText("暂无历史对话")).toBeInTheDocument();
});

it("shows readable summaries and lets the reader retry a failed switch", async () => {
  const second = { ...row, conversation_id: "second", display_name: "实验设计", summary: "基线对比" };
  vi.mocked(getDocumentConversationsPage).mockResolvedValue({ rows: [row, second], nextPageToken: undefined });
  let finish!: (success: boolean) => void;
  const select = vi.fn().mockImplementationOnce(() => new Promise<boolean>(resolve => { finish = resolve; })).mockResolvedValueOnce(true);
  render(<HistoryMenu dataset="d" document="p" active="first" zh onSelect={select} />);
  fireEvent.click(screen.getByRole("button", { name: "历史对话" }));
  const active = await screen.findByRole("button", { name: /注意力的分块策略/ });
  expect(active).toHaveAttribute("aria-current", "true");
  expect(screen.getByText("减少显存读写")).toBeInTheDocument();
  expect(screen.getByText("基线对比")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /实验设计/ }));
  expect(screen.getByRole("status")).toHaveTextContent("正在打开");
  await act(async () => finish(false));
  expect(screen.getByRole("alert")).toHaveTextContent("打开失败，请重试");
  expect(screen.getByRole("button", { name: /注意力的分块策略/ })).toHaveAttribute("aria-current", "true");
  fireEvent.click(screen.getByRole("button", { name: /实验设计/ }));
  await act(async () => {});
  expect(select).toHaveBeenLastCalledWith(second);
  expect(screen.getByRole("button", { name: "历史对话" })).toHaveAttribute("aria-expanded", "false");
});

it("loads older conversations only when requested", async () => {
  const second = { ...row, conversation_id: "second", display_name: "较早对话" };
  vi.mocked(getDocumentConversationsPage)
    .mockResolvedValueOnce({ rows: [row], nextPageToken: "25" })
    .mockResolvedValueOnce({ rows: [second], nextPageToken: undefined });
  render(<HistoryMenu dataset="d" document="p" zh onSelect={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "历史对话" }));
  expect(await screen.findByRole("button", { name: /注意力的分块策略/ })).toBeInTheDocument();
  expect(getDocumentConversationsPage).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: "加载更早的对话" }));
  expect(await screen.findByRole("button", { name: /较早对话/ })).toBeInTheDocument();
  expect(getDocumentConversationsPage).toHaveBeenLastCalledWith("d", "p", expect.any(AbortSignal), "25");
});
