import { describe, expect, it } from "vitest";
import type { SubAgentTask, TaskStatus } from "@/modules/chat/store/taskCenter";
import type { WorkflowSessionStep } from "@/modules/chat/store/workflowPanel";
import {
  buildOrdinaryTaskTimeline,
  taskCenterDisplayCount,
  ordinaryTaskDurationSeconds,
} from "./taskTimeline";

import { ordinary } from "./ordinaryTestFixtures";

const BASE_TIME = Date.parse("2026-08-20T06:00:00.000Z");

function iso(offsetSeconds: number) {
  return new Date(BASE_TIME + offsetSeconds * 1000).toISOString();
}

function task(
  id: string,
  seq: number,
  status: TaskStatus,
  start: number,
  end: number,
  overrides: Partial<SubAgentTask> = {},
): SubAgentTask {
  return {
    task_id: id,
    conversation_id: "conversation-1",
    trigger_history_id: "history-1",
    seq_in_conversation: seq,
    created_at: iso(start),
    updated_at: iso(end),
    title: id,
    agent_type: "workflow_step",
    mode: "manual",
    status,
    progress_pct: status === "succeeded" ? 100 : 0,
    artifacts: [],
    sources: [],
    artifact_streams: [],
    execution_log: [],
    ordinary: ordinary(id, { order: seq, status, run_id: overrides.trigger_history_id ?? "history-1",
      timing: { started_at: iso(start), finished_at: status === "running" ? null : iso(end),
        execution_elapsed_ms: status === "pending" ? null : (end - start) * 1000,
        thinking_elapsed_ms: null, measured_at: iso(end) } }),
    ...overrides,
  };
}

function step(
  taskId: string,
  stepId: string,
  attempt: number,
  validity: "effective" | "stale",
  start: number,
  end: number,
): WorkflowSessionStep {
  return {
    id: `${taskId}-attempt`,
    session_id: "session-1",
    step_id: stepId,
    attempt,
    task_id: taskId,
    status: validity === "effective" ? "succeeded" : "failed",
    validity,
    created_at: iso(start),
    updated_at: iso(end),
  };
}

describe("buildOrdinaryTaskTimeline", () => {
  it("uses the panel's localized stage name only for the matching PPT run", () => {
    const stages = { sessionId: "session-1", labels: { plan_page_prompts: "每页提示词" } };
    const row = step("task-1", "plan_page_prompts", 1, "effective", 0, 10);
    expect(buildOrdinaryTaskTimeline([], [row], BASE_TIME, undefined, undefined, stages).items[0].stageLabel)
      .toBe("每页提示词");
    expect(buildOrdinaryTaskTimeline([], [{ ...row, session_id: "other" }], BASE_TIME, undefined, undefined, stages)
      .items[0].stageLabel).toBeUndefined();
  });

  it.each(['interrupted', 'canceled', 'cancelled'])("projects paused %s attempts without counting pauses as failures or changing another session", status => {
    const stopped = { ...step("stopped", "search", 1, "effective", 0, 10), status };
    const paused = buildOrdinaryTaskTimeline([], [stopped], BASE_TIME, undefined, "session-1");
    expect(paused.items[0].state).toBe("paused");
    expect(paused.failedCount).toBe(0);

    const unrelated = buildOrdinaryTaskTimeline([], [stopped], BASE_TIME, undefined, "another-session");
    expect(unrelated.items[0].state).toBe(status === 'interrupted' ? 'failed' : 'canceled');
    expect(unrelated.failedCount).toBe(status === 'interrupted' ? 1 : 0);
    expect(stopped.status).toBe(status);
  });

  it('shows a hosted user stop as paused without requiring a native subtask row', () => {
    const stopped = { ...step('hosted', 'prepare', 1, 'effective', 0, 10), status: 'canceled',
      ordinary: ordinary('hosted', { task_id: null, session_id: 'session-1', status: 'canceled' }) };
    const timeline = buildOrdinaryTaskTimeline([], [stopped], BASE_TIME, undefined, 'session-1');
    expect(timeline.items[0].state).toBe('paused');
    expect(timeline.items[0].task).toBeUndefined();
    expect(stopped.ordinary.status).toBe('canceled');
  });

  it.each(["effective", "stale"] as const)("excludes an interrupted %s old attempt from the current state and failure count", validity => {
    const previous = { ...step("previous", "search", 1, validity, 0, 10), status: "interrupted" };
    const current = { ...step("current", "search", 2, "effective", 11, 20), status: "running" };
    const timeline = buildOrdinaryTaskTimeline([], [previous, current], BASE_TIME);
    expect(timeline.items).toHaveLength(1);
    expect(timeline.items[0].state).toBe("running");
    expect(timeline.failedCount).toBe(0);
  });

  it("collapses workflow retries into one effective step", () => {
    const tasks = [
      task("analyze", 1, "succeeded", 0, 10),
      task("collect-1", 2, "failed", 10, 20),
      task("collect-2", 3, "failed", 20, 30),
      task("collect-3", 4, "succeeded", 30, 40),
      task("optimize", 5, "succeeded", 40, 50),
    ];
    const steps = [
      step("analyze", "analyze_subject", 1, "effective", 0, 10),
      step("collect-1", "collect_materials", 1, "stale", 10, 20),
      step("collect-2", "collect_materials", 2, "stale", 20, 30),
      step("collect-3", "collect_materials", 3, "effective", 30, 40),
      step("optimize", "optimize_prompt", 1, "effective", 40, 50),
    ];

    const timeline = buildOrdinaryTaskTimeline(tasks, steps, BASE_TIME + 60_000);

    expect(timeline.items).toHaveLength(3);
    expect(timeline.items.map((item) => item.task?.task_id)).toEqual([
      "analyze",
      "collect-3",
      "optimize",
    ]);
    expect(timeline.items[1]).toMatchObject({
      retryCount: 2,
      state: "complete",
      ordinal: 2,
    });
    expect(timeline.groups.map((group) => group.mode)).toEqual([
      "serial",
      "serial",
      "serial",
    ]);
  });

  it("uses explicit parallel group identifiers regardless of time proximity", () => {
    const tasks = [
      task("research-a", 1, "succeeded", 0, 12, {
        agent_type: "research", ordinary: ordinary("research-a", { parallel_group_id: "research", run_id: "history-1" }),
      }),
      task("research-b", 2, "succeeded", 2, 10, {
        agent_type: "research", ordinary: ordinary("research-b", { parallel_group_id: "research", run_id: "history-1" }),
      }),
      task("report", 3, "succeeded", 13, 20, {
        agent_type: "writer",
      }),
    ];

    const timeline = buildOrdinaryTaskTimeline(tasks, [], BASE_TIME + 30_000);

    expect(timeline.groups).toHaveLength(2);
    expect(timeline.groups[0].mode).toBe("parallel");
    expect(timeline.groups[0].items.map((item) => item.task?.task_id)).toEqual([
      "research-a",
      "research-b",
    ]);
    expect(timeline.groups[1].mode).toBe("serial");
  });

  it("keeps child intervals while leaving root totals to the server", () => {
    const serialTimeline = buildOrdinaryTaskTimeline([
      task("first", 1, "succeeded", 0, 10),
      task("second", 2, "succeeded", 20, 30),
      task("pending", 3, "pending", 31, 40),
    ]);
    const parallelTimeline = buildOrdinaryTaskTimeline([
      task("parallel-a", 1, "succeeded", 0, 20),
      task("parallel-b", 2, "succeeded", 2, 18),
    ]);

    expect(serialTimeline.items.map(ordinaryTaskDurationSeconds)).toEqual([10, 10, undefined]);
    expect(parallelTimeline.items.map(ordinaryTaskDurationSeconds)).toEqual([20, 16]);
    expect(serialTimeline.elapsedSeconds).toBeUndefined();
    expect(serialTimeline.cumulativeExecutionSeconds).toBeUndefined();
    expect(parallelTimeline.elapsedSeconds).toBeUndefined();
    expect(parallelTimeline.cumulativeExecutionSeconds).toBeUndefined();
  });

  it("ignores tasks without a complete timing interval", () => {
    const partialTimeline = buildOrdinaryTaskTimeline([
      task("missing-start", 1, "succeeded", 0, 5, { ordinary: undefined, created_at: undefined }),
      task("complete", 2, "succeeded", 10, 20),
      task("missing-end", 3, "succeeded", 25, 30, { ordinary: undefined, updated_at: undefined }),
    ]);
    const untimedTimeline = buildOrdinaryTaskTimeline([
      task("missing-start", 1, "succeeded", 0, 5, { ordinary: undefined, created_at: undefined }),
      task("missing-end", 2, "succeeded", 10, 20, { ordinary: undefined, updated_at: undefined }),
    ]);

    expect(partialTimeline.items.map(ordinaryTaskDurationSeconds)).toEqual([undefined, 10, undefined]);
    expect(partialTimeline.elapsedSeconds).toBeUndefined();
    expect(partialTimeline.cumulativeExecutionSeconds).toBeUndefined();
    expect(untimedTimeline.elapsedSeconds).toBeUndefined();
    expect(untimedTimeline.cumulativeExecutionSeconds).toBeUndefined();
  });

  it("does not infer timing or parallel grouping for legacy records", () => {
    const timeline = buildOrdinaryTaskTimeline([
      task("legacy-a", 1, "succeeded", 0, 20, { ordinary: undefined }),
      task("legacy-b", 2, "succeeded", 1, 18, { ordinary: undefined }),
    ]);
    expect(timeline.groups.map(group => group.mode)).toEqual(["serial", "serial"]);
    expect(timeline.elapsedSeconds).toBeUndefined();
    expect(timeline.cumulativeExecutionSeconds).toBeUndefined();
  });

  it("advances only running measured duration and freezes the terminal measurement", () => {
    const measured = ordinary("clock", { status: "running", timing: {
      started_at: iso(0), finished_at: null, execution_elapsed_ms: 10000,
      thinking_elapsed_ms: null, measured_at: iso(20),
    } });
    const running = task("clock", 1, "running", 0, 100, { ordinary: measured });
    expect(ordinaryTaskDurationSeconds(buildOrdinaryTaskTimeline([running], [], BASE_TIME + 25_000).items[0])).toBe(15);
    const completed = { ...running, ordinary: { ...measured, status: "succeeded", timing: { ...measured.timing, finished_at: iso(25), execution_elapsed_ms: 15000 } } };
    expect(ordinaryTaskDurationSeconds(buildOrdinaryTaskTimeline([completed], [], BASE_TIME + 99_000).items[0])).toBe(15);
  });

  it("shows only the latest execution instead of merging conversation turns", () => {
    const tasks = [
      task("first", 1, "succeeded", 0, 12, { agent_type: "research" }),
      task("second", 2, "succeeded", 2, 10, {
        agent_type: "research",
        trigger_history_id: "history-2",
      }),
    ];

    const timeline = buildOrdinaryTaskTimeline(tasks, [], BASE_TIME + 30_000);

    expect(timeline.groups.map((group) => group.mode)).toEqual(["serial"]);
    expect(timeline.items[0].task?.task_id).toBe("second");
  });

  it("does not treat a later overlapping dispatch or pending work as parallel", () => {
    const laterDispatch = buildOrdinaryTaskTimeline([
      task("long-running", 1, "succeeded", 0, 20, { agent_type: "research" }),
      task("later", 2, "succeeded", 5, 10, { agent_type: "research" }),
    ], [], BASE_TIME + 30_000);
    const pendingDispatch = buildOrdinaryTaskTimeline([
      task("active", 1, "running", 0, 20, { agent_type: "research" }),
      task("queued", 2, "pending", 1, 10, { agent_type: "research" }),
    ], [], BASE_TIME + 30_000);

    expect(laterDispatch.groups.map((group) => group.mode)).toEqual([
      "serial",
      "serial",
    ]);
    expect(pendingDispatch.groups.map((group) => group.mode)).toEqual([
      "serial",
      "serial",
    ]);
    expect(pendingDispatch.items[1]).toMatchObject({
      startedAt: undefined,
      endedAt: undefined,
    });
  });

  it("uses workflow attempt state and keeps hosted attempts without task rows", () => {
    const pendingTask = task("workflow-task", 1, "pending", 0, 10);
    const authoritativeStep = {
      ...step("workflow-task", "workflow_step", 1, "effective", 0, 10),
      status: "succeeded",
    };
    const hostedStep = {
      ...step("hosted-task", "hosted_step", 1, "effective", 11, 20),
      status: "running",
    };

    const timeline = buildOrdinaryTaskTimeline(
      [pendingTask],
      [authoritativeStep, hostedStep],
      BASE_TIME + 30_000,
    );

    expect(timeline.items).toHaveLength(2);
    expect(timeline.items[0]).toMatchObject({ state: "complete" });
    expect(timeline.items[1]).toMatchObject({ state: "running" });
    expect(timeline.items[1].task).toBeUndefined();
  });

  it("shows an invalidated downstream step as waiting without reusing its old task details", () => {
    const tasks = [task("stale-task", 1, "succeeded", 0, 10)];
    const steps = [step("stale-task", "old_branch", 1, "stale", 0, 10)];

    const timeline = buildOrdinaryTaskTimeline(tasks, steps, BASE_TIME + 20_000);

    expect(timeline.items[0]).toMatchObject({
      id: "workflow:session-1:old_branch:pending",
      state: "waiting",
    });
    expect(timeline.items[0].task).toBeUndefined();
    expect(timeline.items[0].step?.step_id).toBe('old_branch');
    expect(timeline.items[0].ordinary).toBeUndefined();
    expect(ordinaryTaskDurationSeconds(timeline.items[0])).toBeUndefined();
    expect(timeline.completedCount).toBe(0);
    expect(timeline.totalCount).toBe(1);
    expect(steps[0].validity).toBe('stale');
  });

  it('uses the pending projection after rewind and replaces it when the downstream step reruns', () => {
    const old = step('review-old', 'review', 1, 'stale', 0, 10);
    const pending = ordinary('review', { display_key: 'workflow:session-1:review:pending',
      task_id: null, session_id: 'session-1', workflow_step_id: 'review', status: 'pending' });
    old.ordinary = pending;
    const tasks = [task('review-old', 1, 'succeeded', 0, 10)];
    const before = buildOrdinaryTaskTimeline(tasks, [old]);
    expect(before.items[0]).toMatchObject({ state: 'waiting', ordinary: pending });
    expect(before.items[0].task).toBeUndefined();
    const retry = { ...step('review-new', 'review', 2, 'effective', 20, 30), status: 'running' };
    const after = buildOrdinaryTaskTimeline(tasks, [old, retry]);
    expect(after.items).toHaveLength(1);
    expect(after.items[0]).toMatchObject({ state: 'running', step: retry });
    expect(after.items[0].ordinary).toBeUndefined();
    expect(buildOrdinaryTaskTimeline(tasks, [old, { ...retry, status: 'succeeded' }]).completedCount).toBe(1);
  });

  it("uses raw attempts for developer count and logical steps for ordinary count", () => {
    const tasks = [
      task("collect-1", 1, "failed", 0, 10),
      task("collect-2", 2, "succeeded", 10, 20),
    ];
    const steps = [
      step("collect-1", "collect", 1, "stale", 0, 10),
      step("collect-2", "collect", 2, "effective", 10, 20),
    ];

    expect(taskCenterDisplayCount(tasks, steps, true)).toBe(2);
    expect(taskCenterDisplayCount(tasks, steps, false)).toBe(1);
  });

  it("counts visible workflow milestones before their task records exist", () => {
    const tasks = [
      task("prepare", 1, "succeeded", 0, 10),
      task("outline", 2, "succeeded", 10, 20),
    ];
    const steps = [
      step("prepare", "prepare", 1, "effective", 0, 10),
      step("outline", "outline", 1, "effective", 10, 20),
    ];

    const timeline = buildOrdinaryTaskTimeline(
      tasks,
      steps,
      BASE_TIME + 30_000,
      3,
    );

    expect(timeline.items).toHaveLength(2);
    expect(timeline.completedCount).toBe(2);
    expect(timeline.totalCount).toBe(3);
    expect(taskCenterDisplayCount(tasks, steps, false, 3)).toBe(3);
    expect(taskCenterDisplayCount(tasks, steps, true, 3)).toBe(2);
  });

  it("keeps the ordinary timeline scoped to the current execution turn", () => {
    const tasks = [
      task("old", 1, "succeeded", 0, 5, {
        trigger_history_id: "history-old",
      }),
      task("current-a", 2, "succeeded", 10, 15, {
        trigger_history_id: "history-current",
      }),
      task("current-b", 3, "succeeded", 15, 20, {
        trigger_history_id: "history-current",
      }),
    ];

    const plainTimeline = buildOrdinaryTaskTimeline(tasks, [], BASE_TIME + 30_000);
    const workflowTimeline = buildOrdinaryTaskTimeline(tasks, [
      step("current-a", "current-step", 1, "effective", 10, 15),
    ], BASE_TIME + 30_000);

    expect(plainTimeline.items.map((item) => item.task?.task_id)).toEqual([
      "current-a",
      "current-b",
    ]);
    expect(workflowTimeline.items.map((item) => item.task?.task_id)).toEqual([
      "current-a",
      "current-b",
    ]);
  });
});

it('excludes pruned and bypassed branches from completion progress', () => {
  const timeline = buildOrdinaryTaskTimeline([
    task('done', 1, 'succeeded', 0, 10),
    task('pruned', 2, 'pending', 0, 10, { ordinary: ordinary('pruned', { status: 'pruned', run_id: 'history-1' }) }),
    task('bypassed', 3, 'pending', 0, 10, { ordinary: ordinary('bypassed', { status: 'bypassed', run_id: 'history-1' }) }),
  ]);
  expect(timeline.totalCount).toBe(1);
  expect(timeline.completedCount).toBe(1);
});
