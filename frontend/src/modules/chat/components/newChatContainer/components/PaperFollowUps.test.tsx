import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import PaperFollowUps from "./PaperFollowUps";
import { axiosInstance } from "@/components/request";

vi.mock("@/components/request", () => ({
  axiosInstance: { post: vi.fn() },
  BASE_URL: "",
}));
vi.mock("react-i18next", () => ({
  useTranslation: () => ({ i18n: { language: "zh-CN" } }),
}));
afterEach(() => { cleanup(); vi.clearAllMocks(); });

const base = {
  conversationId: "paper-1", historyId: "turn-1", completed: true,
  latest: true, busy: false, hasAnswer: true, onSelect: vi.fn(),
};
const questions = ["选材依据是什么？", "排序如何实现？", "消融实验支持哪一步？"];

it("generates three questions after a completed answer and sends the selected one", async () => {
  vi.mocked(axiosInstance.post).mockResolvedValue({ data: { questions } });
  render(<PaperFollowUps {...base} />);
  expect(await screen.findByRole("button", { name: /选材依据是什么/ })).toBeInTheDocument();
  expect(screen.getAllByRole("button")).toHaveLength(3);
  expect(axiosInstance.post).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: /排序如何实现/ }));
  expect(base.onSelect).toHaveBeenCalledWith("排序如何实现？");
});

it("does not call the model during streaming or when suggestions are saved", async () => {
  const { rerender } = render(<PaperFollowUps {...base} completed={false} />);
  expect(axiosInstance.post).not.toHaveBeenCalled();
  rerender(<PaperFollowUps {...base} questions={questions} />);
  expect(screen.getAllByRole("button")).toHaveLength(3);
  expect(axiosInstance.post).not.toHaveBeenCalled();
});

it("offers retry on generation failure", async () => {
  vi.mocked(axiosInstance.post).mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce({ data: { questions } });
  render(<PaperFollowUps {...base} historyId="retry-turn" />);
  fireEvent.click(await screen.findByRole("button", { name: /点击重试/ }));
  expect(await screen.findByRole("button", { name: /选材依据是什么/ })).toBeInTheDocument();
  expect(axiosInstance.post).toHaveBeenCalledTimes(2);
});
