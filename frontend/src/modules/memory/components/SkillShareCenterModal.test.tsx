import { act, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";

import SkillShareCenterModal from "./SkillShareCenterModal";
import { listSkillOrganizeTasks, type SkillOrganizeTaskRecord } from "../skillApi";

vi.mock("../skillApi", () => ({ listSkillOrganizeTasks: vi.fn() }));

it("keeps the restarted history request when the previous window response arrives late", async () => {
  let finishOld!: (tasks: SkillOrganizeTaskRecord[]) => void;
  const currentTask: SkillOrganizeTaskRecord = {
    task: null,
    requestId: "organize",
    status: "skipped",
    runStatus: "skipped",
    resultCount: 0,
    error: "",
    errorCode: "skill_organize_no_changes",
    failedStage: "",
    mode: "light",
    skills: [],
  };
  vi.mocked(listSkillOrganizeTasks).mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve; }))
    .mockResolvedValueOnce([currentTask]);
  const props = {
    t: (key: string) => key,
    hideShareTabs: true,
    closeSkillShareCenter: () => {},
    skillShareCenterTab: "organize" as const,
    setSkillShareCenterTab: () => {},
    incomingPendingCount: 0,
    outgoingSkillShares: [],
    skillShareCenterLoading: false,
    refreshSkillShareCenter: async () => {},
    skillShareCenterError: "",
    currentSkillShareList: [],
    skillShareActionState: {},
    getSkillShareStatusMeta: () => ({ color: "", text: "" }),
    formatDateTime: () => "",
    previewSkillShare: async () => {},
    rejectIncomingSkillShare: async () => {},
    acceptIncomingSkillShare: async () => {},
    isSkillShareActionable: () => false,
  };
  const { rerender } = render(<SkillShareCenterModal {...props} skillShareCenterOpen />);
  const oldSignal = vi.mocked(listSkillOrganizeTasks).mock.calls[0][1];
  rerender(<SkillShareCenterModal {...props} skillShareCenterOpen={false} />);
  rerender(<SkillShareCenterModal {...props} skillShareCenterOpen />);
  expect((await screen.findAllByText("admin.memorySkillOrganizeNoChanges")).length).toBeGreaterThan(0);
  expect(oldSignal?.aborted).toBe(true);

  await act(async () => finishOld([{ ...currentTask, status: "organize_plan", errorCode: "" }]));

  expect(screen.getAllByText("admin.memorySkillOrganizeNoChanges").length).toBeGreaterThan(0);
  expect(screen.queryByText("admin.memorySkillOrganizeStatusPlan")).not.toBeInTheDocument();
});
