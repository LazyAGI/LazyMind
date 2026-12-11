import { expect, it, vi } from "vitest";
import { getLatestOrganizerState, getLatestSuccessfulOrganizerRun } from "./api";

const request = vi.hoisted(() => vi.fn());
vi.mock("@/components/request", () => ({ axiosInstance: { request, defaults: {} }, BASE_URL: "/base" }));

it("ignores a quick-chat result when an older server ignores the task filter", async () => {
  const data = { run: { id: "quick" }, latest_successful_run_id: "quick", free_conversation_count: 4 };
  request.mockResolvedValue({ data });
  expect(await getLatestSuccessfulOrganizerRun(true)).toBeNull();
  expect(request).toHaveBeenCalledTimes(1);
  expect(request).toHaveBeenCalledWith(expect.objectContaining({ url: expect.stringContaining("is_task_conv=true") }));
  expect(await getLatestOrganizerState(false)).toEqual(data);
});
