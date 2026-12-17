import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { desktopTestTranslation as t, installDesktopTestDOM } from "@/test/desktopResourceFixtures";
import type { TreeNode } from "./index";
import { DocumentName, DocumentState } from "./DocumentCells";

vi.mock("react-i18next", () => ({ useTranslation: () => ({ t, i18n: { language: "zh" } }) }));
vi.mock("@/modules/knowledge/paper/DocumentPdfParseStatus", () => ({
  default: ({ document }: { document: string }) => <button data-document={document}>已解析</button>,
}));

const record = {
  document_id: "doc", display_name: "Wu 等 - 2023 - AutoGen Enabling Next-Gen LLM Applications via Multi-Agent Conversation.pdf",
  document_stage: "SUCCESS", type: "PDF", level: 1, document_size: 1024,
  creator: "User", update_time: "2026-11-03T07:30:00Z",
} as unknown as TreeNode;

beforeEach(installDesktopTestDOM);
afterEach(cleanup);

it("separates a saved original from independently readable PDF structure", () => {
  render(<DocumentState record={record} dataset="ds" storageOnly />);
  expect(screen.getByText("原件已保存")).toBeVisible();
  expect(screen.getByText("PDF 结构")).toBeVisible();
  expect(screen.getByRole("button", { name: "已解析" })).toHaveAttribute("data-document", "doc");
  expect(screen.queryByText("解析成功")).toBeNull();
});

it("keeps an index failure and its reason even if storage is the current library default", async () => {
  render(<DocumentState record={{ ...record, processing_error: { stage: "index", message: "向量写入失败" } }} dataset="ds" storageOnly />);
  const failure = screen.getByText("索引失败");
  expect(screen.getByRole("button", { name: "已解析" })).toBeVisible();
  fireEvent.mouseEnter(failure);
  expect(await screen.findByText("向量写入失败")).toBeInTheDocument();
});

it("does not label retained documents as parsed or turn pending work into success", () => {
  const { rerender } = render(<DocumentState record={{ ...record, retained_only: true, display_name: "a.txt" }} dataset="ds" storageOnly={false} />);
  expect(screen.getByText("原件已保存")).toBeVisible();
  expect(screen.queryByText("PDF 结构")).toBeNull();
  rerender(<DocumentState record={{ ...record, document_stage: "DOCUMENT_PARSING" }} dataset="ds" storageOnly />);
  expect(screen.getByText(t("knowledge.stageParsing"))).toBeVisible();
  expect(screen.queryByText("原件已保存")).toBeNull();
});

it("makes the full long filename a distinct keyboard action and keeps secondary metadata", () => {
  const open = vi.fn(), select = vi.fn();
  render(<DocumentName record={record} expanded={false} selected={false} onSelect={select} onOpen={open} />);
  fireEvent.click(screen.getByRole("checkbox"));
  expect(select).toHaveBeenCalledWith(true);
  expect(open).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: record.display_name }));
  expect(open).toHaveBeenCalledOnce();
  for (const text of ["PDF", "1.0KB", "User", /2026-11-03/]) expect(screen.getByText(text)).toBeVisible();
});

it("keeps folders expandable and free of fictitious PDF or file processing statuses", () => {
  const folder: TreeNode = { ...record, type: "FOLDER" };
  const open = vi.fn();
  render(<><DocumentName record={folder} selected expanded onOpen={open} onSelect={vi.fn()} />
    <DocumentState record={folder} dataset="ds" storageOnly /></>);
  fireEvent.click(screen.getByRole("button", { expanded: true }));
  expect(open).toHaveBeenCalledOnce();
  expect(screen.queryByText("原件已保存")).toBeNull();
  expect(screen.queryByText("PDF 结构")).toBeNull();
});
