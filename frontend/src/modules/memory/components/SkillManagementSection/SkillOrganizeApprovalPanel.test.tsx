import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const api = vi.hoisted(() => ({
  listSkillOrganizeApprovals: vi.fn(),
  resolveSkillOrganizeApprovals: vi.fn(),
}));

vi.mock("../../skillApi", () => api);

import SkillOrganizeApprovalPanel from "./SkillOrganizeApprovalPanel";

const t = (key: string, options?: Record<string, unknown>) => options ? `${key}:${JSON.stringify(options)}` : key;

const merge = {
  id: "0",
  type: "merge",
  status: "pending",
  sourceKeys: ["research/论文精读", "research/论文阅读"],
  targetSourceKey: "research/论文精读",
  targetName: "论文精读",
  sourceSkillIds: ["skill1", "skill2"],
  targetSkillId: "skill1",
  deleteKeys: ["research/论文阅读"],
  dependsOn: [],
  content: "merged body",
};
const meeting = { ...merge, id: "1", type: "refactor", targetName: "会议纪要", sourceKeys: ["research/会议纪要"], targetSourceKey: "", targetSkillId: "skill3", sourceSkillIds: ["skill3"], deleteKeys: [], content: "notes" };
const accepted = { ...meeting, id: "2", status: "accepted", targetName: "已接受项", content: "" };

describe("SkillOrganizeApprovalPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    api.listSkillOrganizeApprovals.mockResolvedValue([
      { requestId: "running-task", items: [merge], error: "" },
      { requestId: "finished-task", items: [merge, meeting, accepted], error: "" },
    ]);
    api.resolveSkillOrganizeApprovals.mockResolvedValue([{ id: "0", status: "accepted", error: "" }]);
  });

  it("only reports the pending count while the review page is closed", async () => {
    const onPendingCountChange = vi.fn();
    render(<SkillOrganizeApprovalPanel t={t} expanded={false} refreshToken={1}
      hiddenRequestId="running-task" onExpandedChange={vi.fn()} onPendingCountChange={onPendingCountChange} />);
    await waitFor(() => expect(onPendingCountChange).toHaveBeenLastCalledWith(2));
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByText("merged body")).toBeNull();
  });

  it("folds each proposal independently without changing approval selections", async () => {
    render(<SkillOrganizeApprovalPanel t={t} expanded refreshToken={1}
      hiddenRequestId="running-task" onExpandedChange={vi.fn()} />);
    const first = await screen.findByRole("button", { name: "common.expand 论文精读" });
    const checkbox = screen.getByRole("checkbox", { name: "论文精读" });
    expect(first).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("merged body")).toBeNull();
    expect(screen.queryByRole("button", { name: /已接受项/ })).toBeNull();
    fireEvent.click(first);
    expect(screen.getByText("merged body")).toBeVisible();
    expect(screen.queryByText("notes")).toBeNull();
    expect(checkbox).not.toBeChecked();
    fireEvent.click(checkbox);
    fireEvent.click(screen.getByRole("button", { name: "common.expand 会议纪要" }));
    expect(screen.getByText("notes")).toBeVisible();
    expect(screen.getByText("merged body")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "common.collapse 论文精读" }));
    expect(screen.queryByText("merged body")).toBeNull();
    expect(screen.getByText("notes")).toBeVisible();
    expect(checkbox).toBeChecked();
    expect(api.resolveSkillOrganizeApprovals).not.toHaveBeenCalled();
  });

  it("hides the running task and applies one merge item without the independent change", async () => {
    const onApplied = vi.fn();
    render(
      <SkillOrganizeApprovalPanel
        t={t}
        hiddenRequestId="running-task"
        expanded
        refreshToken={1}
        onExpandedChange={() => undefined}
        onApplied={onApplied}
      />,
    );
    expect(await screen.findByText("论文精读")).toBeVisible();
    expect(screen.queryByText("admin.memorySkillOrganizeApprovalTask:{\"id\":\"running-task\"}")).toBeNull();
    expect(screen.getByText("会议纪要")).toBeVisible();
    fireEvent.click(screen.getByRole("checkbox", { name: "论文精读" }));
    fireEvent.click(screen.getByRole("button", { name: /memorySkillOrganizeApprovalAccept/ }));
    await waitFor(() => expect(api.resolveSkillOrganizeApprovals).toHaveBeenCalledWith("finished-task", ["0"], "accept"));
    expect(onApplied).toHaveBeenCalled();
  });

  it("keeps mixed results by batch and only retains actionable selections after reload", async () => {
    const stale = { ...meeting, id: "3", targetName: "过期提案" };
    const other = { ...meeting, targetName: "另一批次的提案" };
    const initial = [
      { requestId: "first", items: [merge, meeting, stale], error: "" },
      { requestId: "other", items: [other], error: "" },
    ];
    const refreshed = [
      { requestId: "first", items: [
        { ...merge, status: "accepted" },
        { ...meeting, error: "先处理草稿" },
        { ...stale, status: "stale" },
      ], error: "" },
      { requestId: "other", items: [{ ...other, status: "accepted" }], error: "" },
    ];
    api.listSkillOrganizeApprovals.mockResolvedValueOnce(initial).mockResolvedValue(refreshed);
    api.resolveSkillOrganizeApprovals
      .mockResolvedValueOnce([
        { id: "0", status: "accepted", error: "" },
        { id: "1", status: "failed", error: "先处理草稿" },
        { id: "3", status: "stale", error: "版本已变化" },
      ])
      .mockResolvedValueOnce([{ id: "1", status: "accepted", error: "" }]);
    render(<SkillOrganizeApprovalPanel t={t} expanded refreshToken={1} onExpandedChange={vi.fn()} />);

    await screen.findByText("过期提案");
    fireEvent.click(screen.getByRole("checkbox", { name: "admin.memorySkillOrganizeApprovalSelectAll" }));
    fireEvent.click(screen.getByRole("button", { name: /memorySkillOrganizeApprovalAccept/ }));

    await waitFor(() => expect(screen.getByText(/"succeeded":2,"failed":2/).parentElement).toHaveClass("is-warning"));
    expect(screen.getByRole("button", { name: /memorySkillOrganizeApprovalAccept.*"count":1/ })).toBeEnabled();
    expect(screen.getByRole("checkbox", { name: "过期提案" })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "论文精读" })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "另一批次的提案" })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "会议纪要" })).toBeChecked();
    expect(screen.getByText("先处理草稿").closest("article")).toHaveTextContent("会议纪要");
    expect(screen.getByText("admin.memorySkillOrganizeApprovalStaleHint").closest("article")).toHaveTextContent("过期提案");

    fireEvent.click(screen.getByRole("button", { name: "admin.memorySkillOrganizeApprovalReload" }));
    await waitFor(() => expect(api.listSkillOrganizeApprovals).toHaveBeenCalledTimes(3));
    expect(screen.getByText("先处理草稿")).toBeVisible();
    expect(screen.getByText(/"succeeded":2,"failed":2/).parentElement).toHaveClass("is-warning");

    api.listSkillOrganizeApprovals.mockResolvedValue([
      { ...refreshed[0], items: [{ ...meeting, error: "整理项没有待审批正文" }] },
      refreshed[1],
    ]);
    fireEvent.click(screen.getByRole("button", { name: "admin.memorySkillOrganizeApprovalReload" }));
    expect(await screen.findByText("整理项没有待审批正文")).toBeVisible();
    expect(screen.queryByText("先处理草稿")).not.toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "会议纪要" })).toBeChecked();
    expect(screen.getByRole("button", { name: /memorySkillOrganizeApprovalAccept.*"count":1/ })).toBeEnabled();
  });

  it("revokes accepted items separately from pending approval", async () => {
    api.resolveSkillOrganizeApprovals.mockResolvedValue([{ id: "2", status: "pending", error: "" }]);
    render(
      <SkillOrganizeApprovalPanel
        t={t}
        expanded
        refreshToken={1}
        onExpandedChange={() => undefined}
      />,
    );
    expect(await screen.findByText("已接受项")).toBeVisible();
    fireEvent.click(screen.getByRole("checkbox", { name: "已接受项" }));
    fireEvent.click(screen.getByRole("button", { name: /memorySkillOrganizeApprovalRevoke/ }));
    await waitFor(() => expect(api.resolveSkillOrganizeApprovals).toHaveBeenCalledWith("finished-task", ["2"], "revoke"));
    expect(api.resolveSkillOrganizeApprovals).not.toHaveBeenCalledWith("running-task", expect.anything(), expect.anything());
  });
});
