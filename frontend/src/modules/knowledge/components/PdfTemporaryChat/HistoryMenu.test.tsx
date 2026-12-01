import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import HistoryMenu from "./HistoryMenu";
import { getDocumentConversations } from "./history";

vi.mock("./history", () => ({ getDocumentConversations: vi.fn() }));
afterEach(() => { cleanup(); vi.resetAllMocks(); });
const row = { conversation_id: "first", display_name: "注意力的分块策略", summary: "减少显存读写", update_time: "2026-12-01T00:00:00Z" };

it("loads on first click, retries failures and distinguishes empty history", async () => {
  vi.mocked(getDocumentConversations).mockRejectedValueOnce(new Error()).mockResolvedValueOnce([]);
  render(<HistoryMenu dataset="d" document="p" zh onSelect={vi.fn()} />);
  expect(getDocumentConversations).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "历史对话" }));
  expect(screen.getByRole("status")).toHaveTextContent("正在加载");
  fireEvent.click(await screen.findByRole("button", { name: "重试" }));
  expect(await screen.findByText("暂无历史对话")).toBeInTheDocument();
});

it("filters both titles and summaries and lets the reader retry a failed switch", async () => {
  const second = { ...row, conversation_id: "second", display_name: "实验设计", summary: "基线对比" };
  vi.mocked(getDocumentConversations).mockResolvedValue([row, second]);
  let finish!: (success: boolean) => void;
  const select = vi.fn().mockImplementationOnce(() => new Promise<boolean>(resolve => { finish = resolve; })).mockResolvedValueOnce(true);
  render(<HistoryMenu dataset="d" document="p" active="first" zh onSelect={select} />);
  fireEvent.click(screen.getByRole("button", { name: "历史对话" }));
  const active = await screen.findByRole("button", { name: /注意力的分块策略/ });
  expect(active).toHaveAttribute("aria-current", "true");
  const search = screen.getByRole("textbox");
  for (const term of ["实验", "基线"]) {
    fireEvent.change(search, { target: { value: term } });
    expect(screen.queryByRole("button", { name: /注意力的分块策略/ })).toBeNull();
    expect(screen.getByRole("button", { name: /实验设计/ })).toBeInTheDocument();
  }
  fireEvent.change(search, { target: { value: "other" } });
  expect(screen.getByText("未找到相关对话")).toBeInTheDocument();
  fireEvent.change(search, { target: { value: "" } });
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
