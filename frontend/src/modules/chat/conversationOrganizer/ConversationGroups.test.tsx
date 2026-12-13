import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { setupAntdStaticCleanup } from "@/test/antdStatic";
import ConversationGroups from "./ConversationGroups";
import * as api from "./api";
setupAntdStaticCleanup();
const tr = (key: string, options?: { current?: number; total?: number; defaultValue?: string }) => key.endsWith("preparationProgress") ? `${key} ${options?.current}/${options?.total}` : key.endsWith("callError.unknown_internal") ? options?.defaultValue || key : key;
vi.mock("react-i18next", () => ({ useTranslation: () => ({ t: tr }) }));
vi.mock("@/components/request", () => ({ getLocalizedErrorMessage: () => "已有同名会话组或目录项目，请更换名称" }));
vi.mock("./ProjectDirectoryField", async () => {
 const { Form } = await import("antd");
 return { default: () => { const form = Form.useFormInstance(); return <Form.Item name="workspace_id"><button onClick={() => form.setFieldValue("workspace_id", "workspace")}>Choose folder</button></Form.Item>; } };
});
vi.mock("./SidebarGroups", () => ({ default: ({ onEdit }: any) => <button onClick={() => onEdit("new-project")}>New project</button> }));
vi.mock("./api", () => ({
  CONVERSATION_GROUPS_CHANGED_EVENT: "groups-changed",
  listConversationGroups: vi.fn(async () => []), getLatestOrganizerState: vi.fn(), getOrganizerRun: vi.fn(), startOrganizerRun: vi.fn(), runAction: vi.fn(), getLatestSuccessfulOrganizerRun: vi.fn(), emitConversationGroupsChanged: vi.fn(), correctOrganizerItem: vi.fn(), createConversationGroup: vi.fn(), deleteConversationGroup: vi.fn(), updateConversationGroup: vi.fn(),
}));
const running: api.OrganizerRun = { created_at: "2026-09-09T00:00:00Z", updated_at: "2026-09-09T00:00:00Z", free_count: 2, organized_count: 0, skipped_count: 0, id: "r", status: "running", stage: "organizing", progress: { current: 0, total: 2, batch_current: 1, batch_total: 1 }, can_cancel: true, can_retry: false, can_undo: false, items: [] };
beforeEach(() => { vi.clearAllMocks(); vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: null, latest_successful_run_id: null, free_conversation_count: 2 }); vi.mocked(api.getOrganizerRun).mockResolvedValue(running); });
async function openRecentRunDetails() {
  fireEvent.click(await screen.findByRole("button", { name: "conversationOrganizer.more" }));
  fireEvent.click(await screen.findByRole("menuitem", { name: /conversationOrganizer.recentResult/ }));
}
describe("organizer entry", () => {
 it("shows preparation batches rather than conversation counts", async () => {
  const preparing: api.OrganizerRun = { ...running, stage: "preparing", progress: { current: 0, total: 41, preparation_current: 20, preparation_total: 41, preparation_batch_current: 2, preparation_batch_completed: 1, preparation_batch_total: 3 } };
  vi.mocked(api.getOrganizerRun).mockResolvedValue(preparing);
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: preparing, latest_successful_run_id: null, free_conversation_count: 41 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  expect(await screen.findByRole("button", { name: /preparationProgress 2\/3/ })).toBeTruthy();
  unmount();
 });
 it("opens active progress without treating the entry click or close as cancellation", async () => {
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: running, latest_successful_run_id: null, free_conversation_count: 2 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  await waitFor(() => expect(screen.getByRole("button", { name: /batchProgress/ })).toBeTruthy());
  fireEvent.click(screen.getByRole("button", { name: /batchProgress/ }));
  expect(await screen.findByRole("dialog")).toBeTruthy();
  expect(screen.getByText("conversationOrganizer.runningSubtitle")).toBeTruthy();
  expect(screen.queryByText("conversationOrganizer.resultSubtitle")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: /close/i }));
  expect(api.runAction).not.toHaveBeenCalled(); unmount();
 });
 it("disables empty-scope starts", async () => {
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: null, latest_successful_run_id: null, free_conversation_count: 0 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  await waitFor(() => expect((screen.getByRole("button", { name: /conversationOrganizer.organize/ }) as HTMLButtonElement).disabled).toBe(true));
  expect(api.startOrganizerRun).not.toHaveBeenCalled(); unmount();
 });
 it("starts with a progress drawer and retains unconfirmed results behind the same entry", async () => {
  vi.mocked(api.startOrganizerRun).mockResolvedValue(running);
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  await act(async () => { fireEvent.click(screen.getByRole("button", { name: /conversationOrganizer.organize/ })); });
  expect(await screen.findByRole("dialog")).toBeTruthy();
  expect(api.startOrganizerRun).toHaveBeenCalledTimes(1);
  unmount();
  const result: api.OrganizerRun = { ...running, status: "succeeded", can_cancel: false, can_undo: true, items: [
    { conversation_id: "grouped", title: "Grouped conversation", summary: "", group_id: "g", state: "grouped", corrected: false },
    { conversation_id: "free", title: "Free conversation", summary: "", group_id: null, state: "free", corrected: false },
  ] };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: result, latest_successful_run_id: "r", free_conversation_count: 2 });
  vi.mocked(api.getLatestSuccessfulOrganizerRun).mockResolvedValue(result);
  const second = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /viewResult/ }));
  expect(await screen.findByRole("button", { name: "conversationOrganizer.confirmResult" })).toBeTruthy();
  expect(screen.getByText("conversationOrganizer.resultSubtitle")).toBeTruthy();
  const summary = screen.getByLabelText("conversationOrganizer.resultSummaryLabel");
  expect(summary.textContent).toContain("2");
  expect(summary.textContent).toContain("conversationOrganizer.resultStats.included");
  expect(summary.textContent).toContain("conversationOrganizer.resultStats.assigned");
  expect(summary.textContent).toContain("conversationOrganizer.resultStats.free");
  expect(api.startOrganizerRun).toHaveBeenCalledTimes(1); second.unmount();
 });
 it("shows failure on the entry and opens the failure details without restarting", async () => {
  const failed: api.OrganizerRun = { ...running, status: "failed", can_cancel: false, can_retry: true };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: failed, latest_successful_run_id: null, free_conversation_count: 2 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /failedEntry/ }));
  expect(await screen.findByRole("button", { name: "conversationOrganizer.retry" })).toBeTruthy();
  expect(api.startOrganizerRun).not.toHaveBeenCalled();
  expect(api.runAction).not.toHaveBeenCalled();
  unmount();
 });

});

it.each([
  { retry: false, restart: true, button: "restart", startsNew: true },
  { retry: true, restart: false, button: "retry", startsNew: false },
])("routes recovery $button with retry=$retry restart=$restart", async ({ retry, restart, button, startsNew }) => {
  const failed: api.OrganizerRun = { ...running, status: "failed", can_cancel: false, can_retry: retry, can_restart: restart };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: failed, latest_successful_run_id: null, free_conversation_count: 2 });
  vi.mocked(api.startOrganizerRun).mockResolvedValue({ ...running, id: "new-run" });
  vi.mocked(api.runAction).mockResolvedValue(running);
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /failedEntry/ }));
  expect(screen.queryByRole("button", { name: `conversationOrganizer.${button === "retry" ? "restart" : "retry"}` })).toBeNull();
  fireEvent.click(await screen.findByRole("button", { name: `conversationOrganizer.${button}` }));
  await waitFor(() => {
    if (startsNew) {
      expect(api.startOrganizerRun).toHaveBeenCalledTimes(1);
      expect(api.runAction).not.toHaveBeenCalled();
    } else {
      expect(api.runAction).toHaveBeenCalledWith("r", "retry");
      expect(api.startOrganizerRun).not.toHaveBeenCalled();
    }
  });
  unmount();
});

it("does not offer retry or restart for an unresolved error", async () => {
  const failed: api.OrganizerRun = { ...running, status: "failed", can_retry: false, can_restart: false };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: failed, latest_successful_run_id: null, free_conversation_count: 2 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /failedEntry/ }));
  expect(await screen.findByText("conversationOrganizer.blockedHint")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "conversationOrganizer.retry" })).toBeNull();
  expect(screen.queryByRole("button", { name: "conversationOrganizer.restart" })).toBeNull();
  unmount();
});

it("uses a safe default reason for a blocked unknown failure", async () => {
  const failed: api.OrganizerRun = { ...running, status: "failed", can_retry: false, can_restart: false, error: { code: "unknown_internal", message: "sensitive stack detail" } };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: failed, latest_successful_run_id: null, free_conversation_count: 2 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /failedEntry/ }));
  expect(await screen.findByText("conversationOrganizer.failedHint")).toBeTruthy();
  expect(screen.queryByText("sensitive stack detail")).toBeNull();
  expect(screen.queryByRole("button", { name: "conversationOrganizer.restart" })).toBeNull();
  unmount();
});

it("shows a localized scope audit failure and retries the saved run", async () => {
  const failed: api.OrganizerRun = { ...running, status: "failed", can_cancel: false, can_retry: true, can_restart: false, error: { code: "scope_audit_unresolved", message: "scope audit unresolved" } };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: failed, latest_successful_run_id: null, free_conversation_count: 2 });
  vi.mocked(api.runAction).mockResolvedValue({ ...running, id: "new-run" });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /failedEntry/ }));
  expect(await screen.findByText("conversationOrganizer.callError.scope_audit_unresolved")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "conversationOrganizer.retry" }));
  await waitFor(() => expect(api.runAction).toHaveBeenCalledWith("r", "retry"));
  expect(api.startOrganizerRun).not.toHaveBeenCalled();
  unmount();
});

it("restores the start entry and opens canceled details from the more menu", async () => {
  const canceled: api.OrganizerRun = { ...running, status: "canceled", can_cancel: false, can_retry: false, can_restart: true };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: canceled, latest_successful_run_id: null, free_conversation_count: 2 });
  vi.mocked(api.startOrganizerRun).mockResolvedValue({ ...running, id: "new-run" });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  expect(await screen.findByRole("button", { name: /conversationOrganizer.organize$/ })).toBeEnabled();
  expect(screen.queryByRole("button", { name: /canceledEntry/ })).toBeNull();
  await openRecentRunDetails();
  expect(await screen.findByRole("heading", { name: "conversationOrganizer.canceled" })).toBeTruthy();
  expect(api.startOrganizerRun).not.toHaveBeenCalled();
  const restart = await screen.findByRole("button", { name: "conversationOrganizer.restart" });
  expect(screen.queryByRole("button", { name: "conversationOrganizer.retry" })).toBeNull();
  fireEvent.click(restart);
  await waitFor(() => expect(api.startOrganizerRun).toHaveBeenCalledTimes(1));
  expect(api.runAction).not.toHaveBeenCalled();
  unmount();
});

it("disables canceled restart when no conversations are free", async () => {
  const canceled: api.OrganizerRun = { ...running, status: "canceled", can_cancel: false, can_retry: false, can_restart: true };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: canceled, latest_successful_run_id: null, free_conversation_count: 0 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  await waitFor(() => expect(screen.getByRole("button", { name: /conversationOrganizer.organize$/ })).toBeDisabled());
  await openRecentRunDetails();
  expect((await screen.findByRole("button", { name: "conversationOrganizer.restart" }) as HTMLButtonElement).disabled).toBe(true);
  expect(api.startOrganizerRun).not.toHaveBeenCalled();
  unmount();
});

it("keeps cancellation details accessible while a fresh start is blocked", async () => {
  const canceled: api.OrganizerRun = { ...running, status: "canceled", can_cancel: false, can_retry: false, can_restart: false };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: canceled, latest_successful_run_id: null, free_conversation_count: 2 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  await waitFor(() => expect(screen.getByRole("button", { name: /conversationOrganizer.organize$/ })).toBeDisabled());
  await openRecentRunDetails();
  expect(await screen.findByText("conversationOrganizer.blockedHint")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "conversationOrganizer.restart" })).toBeNull();
  expect(api.startOrganizerRun).not.toHaveBeenCalled();
  unmount();
});

it("settles cancellation immediately and ignores an older running poll before starting again", async () => {
  const canceled: api.OrganizerRun = { ...running, status: "canceled", stage: "canceled", can_cancel: false, can_retry: false, can_restart: true };
  const nextRun: api.OrganizerRun = { ...running, id: "next-run" };
  let resolvePoll!: (value: api.OrganizerRun) => void;
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: running, latest_successful_run_id: null, free_conversation_count: 2 });
  vi.mocked(api.getOrganizerRun).mockImplementationOnce(() => new Promise<api.OrganizerRun>(resolve => { resolvePoll = resolve; })).mockResolvedValue(nextRun);
  vi.mocked(api.runAction).mockResolvedValue(canceled);
  vi.mocked(api.startOrganizerRun).mockResolvedValue(nextRun);
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /batchProgress/ }));
  fireEvent.click(await screen.findByRole("button", { name: "conversationOrganizer.cancelRun" }));
  fireEvent.click(await screen.findByRole("button", { name: "conversationOrganizer.confirmCancel" }));
  expect(await screen.findByRole("heading", { name: "conversationOrganizer.canceled" })).toBeTruthy();
  expect(api.runAction).toHaveBeenCalledWith("r", "cancel");
  fireEvent.click(screen.getByRole("button", { name: /close/i }));
  await act(async () => { resolvePoll(running); });
  expect(await screen.findByRole("button", { name: /conversationOrganizer.organize$/ })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: /conversationOrganizer.organize$/ }));
  await waitFor(() => expect(api.startOrganizerRun).toHaveBeenCalledTimes(1));
  expect(api.runAction).toHaveBeenCalledTimes(1);
  unmount();
});

it.each(["confirmed", "undone"] as const)("opens the latest %s record without pending-result actions", async status => {
  const latest: api.OrganizerRun = { ...running, status, can_cancel: false, can_undo: false };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: latest, latest_successful_run_id: null, free_conversation_count: 2 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  await openRecentRunDetails();
  expect(await screen.findByLabelText("conversationOrganizer.resultSummaryLabel")).toBeTruthy();
  expect(screen.queryByText("conversationOrganizer.resultNotice")).toBeNull();
  expect(screen.queryByRole("button", { name: "conversationOrganizer.confirmResult" })).toBeNull();
  expect(api.startOrganizerRun).not.toHaveBeenCalled();
  expect(api.runAction).not.toHaveBeenCalled();
  unmount();
});

it("warns when undo leaves changes unrestored", async () => {
  const result: api.OrganizerRun = { ...running, status: "succeeded", can_undo: true };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: result, latest_successful_run_id: "r", free_conversation_count: 2 });
  vi.mocked(api.getLatestSuccessfulOrganizerRun).mockResolvedValue(result);
  vi.mocked(api.getOrganizerRun).mockResolvedValue(result);
  vi.mocked(api.runAction).mockResolvedValue({ ...result, status: "undone", skipped_count: 3 });
  const { unmount } = render(<ConversationGroups mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /viewResult/ }));
  fireEvent.click(await screen.findByRole("button", { name: /conversationOrganizer.undo$/ }));
  fireEvent.click(await screen.findByRole("button", { name: "conversationOrganizer.undoAccept" }));
  expect(await screen.findByText("conversationOrganizer.undoPartial")).toBeTruthy();
  expect(api.runAction).toHaveBeenCalledWith("r", "undo");
  unmount();
});

it("starts and restores the organizer in the task scope", async () => {
  vi.mocked(api.startOrganizerRun).mockResolvedValue(running);
  const view = render(<ConversationGroups isTaskConv mode="organizer" />);
  await waitFor(() => expect(api.getLatestOrganizerState).toHaveBeenCalledWith(true));
  fireEvent.click(screen.getByRole("button", { name: /conversationOrganizer.organize/ }));
  await waitFor(() => expect(api.startOrganizerRun).toHaveBeenCalledWith(true));
  view.unmount();

  const result = { ...running, status: "succeeded" as const };
  vi.mocked(api.getLatestOrganizerState).mockResolvedValue({ run: result, latest_successful_run_id: result.id });
  vi.mocked(api.getLatestSuccessfulOrganizerRun).mockResolvedValue(result);
  render(<ConversationGroups isTaskConv mode="organizer" />);
  fireEvent.click(await screen.findByRole("button", { name: /viewResult/ }));
  await waitFor(() => expect(api.getLatestSuccessfulOrganizerRun).toHaveBeenCalledWith(true));
  expect(api.listConversationGroups).toHaveBeenCalledWith(undefined, true, undefined);
});

 it.each([false, true])("requires a folder and preserves the project form on a save conflict (task=%s)", async isTaskConv => {
  vi.mocked(api.createConversationGroup).mockRejectedValueOnce(new Error("conflict"));
  render(<ConversationGroups isTaskConv={isTaskConv} mode="groups" />);
  fireEvent.click(screen.getByRole("button", { name: "New project" }));
  const save = screen.getByRole("button", { name: "conversationOrganizer.save" });
  expect(save).toBeDisabled();
  fireEvent.change(screen.getByRole("textbox", { name: "conversationProject.name" }), { target: { value: "Project" } });
  expect(save).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "Choose folder" }));
  await waitFor(() => expect(save).toBeEnabled());
  fireEvent.click(save);
  expect(await screen.findByRole("alert")).toHaveTextContent("已有同名会话组或目录项目，请更换名称");
  expect(screen.getByRole("textbox", { name: "conversationProject.name" })).toHaveValue("Project");
  expect(api.createConversationGroup).toHaveBeenCalledWith({ name: "Project", kind: "project", is_task_conv: isTaskConv, workspace_id: "workspace" });
 });
