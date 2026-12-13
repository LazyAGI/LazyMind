import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import PaperQuestions from "./PaperQuestions";

const post = vi.hoisted(() => vi.fn());
vi.mock("@/components/request", () => ({ BASE_URL:"", axiosInstance:{post} }));
beforeEach(() => { post.mockReset(); });
afterEach(cleanup);

const base = { datasetId:"dataset", documentId:"paper", language:"zh" as const, ready:true, onPrepare:vi.fn() };
const review = { title:"图的组织方式", description:"比较不同图结构的用途", question:"作者如何比较这些图结构？", angle:"process" };

it("retains a grounded review question and fills only the complementary findings card", async () => {
  post.mockResolvedValue({data:{data:{paper_type:"review",questions:[review]}}});
  render(<PaperQuestions {...base}/>);
  fireEvent.click(await screen.findByRole("button", {name:/图的组织方式/}));
  expect(base.onPrepare).toHaveBeenCalledWith(review.question);
  expect(screen.getByRole("button",{name:/领域形成哪些判断/})).toBeInTheDocument();
  expect(screen.queryByText("研究证据如何比较")).toBeNull();
  expect(screen.getAllByRole("button")).toHaveLength(4);
});

it("ignores earlier document results and uses the current paper's type-specific fallback", async () => {
  let resolve!: (value:unknown) => void;
  post.mockImplementationOnce(() => new Promise(done => {resolve=done;}))
    .mockResolvedValueOnce({data:{data:{paper_type:"theory",questions:[]}}});
  const view=render(<PaperQuestions {...base}/>);
  view.rerender(<PaperQuestions {...base} documentId="other"/>);
  await screen.findByText("论证如何展开");
  await act(async () => resolve({data:{data:{paper_type:"review",questions:[review]}}}));
  expect(screen.queryByText(review.title)).toBeNull();
  expect(screen.getByText("观点解释了什么")).toBeInTheDocument();
});

it("leaves four available questions when the service fails", async () => {
  post.mockRejectedValue(new Error("offline"));
  render(<PaperQuestions {...base}/>);
  expect(await screen.findByText("结论依据是什么")).toBeInTheDocument();
  expect(screen.getAllByRole("button")).toHaveLength(4);
});
