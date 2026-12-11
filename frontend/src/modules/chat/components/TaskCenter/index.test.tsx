import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { TFunction } from "i18next";
import type { SubAgentTask } from "@/modules/chat/store/taskCenter";
import { useTaskCenterStore } from "@/modules/chat/store/taskCenter";
import { useWorkflowStore, type WorkflowSession, type WorkflowSessionStep } from "@/modules/chat/store/workflowPanel";
import TaskCenter from "./index";
import type { OrdinaryTaskView } from "@/modules/chat/types/ordinaryTask";
import { ordinary } from "./ordinaryTestFixtures";
import type { ChatModelSwitchRecord } from "@/api/generated/core-client";
import { workflowUICacheKey } from '@/modules/chat/utils/workflowUIIdentity';

vi.mock("@/modules/knowledge/components/FileViewer", () => ({ default: () => <div>File viewer</div> }));

vi.mock("react-i18next", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-i18next")>()),
  useTranslation: () => ({
    i18n: { language: "en-US" },
    t: ((key: string, values?: Record<string, unknown>) => {
      if (key === "taskCenter.ordinaryTaskLabel") {
        return `Subtask ${values?.index}`;
      }
      if (key === "taskCenter.ordinaryRetryCount") {
        return `${values?.count} retries`;
      }
      if (key === "taskCenter.ordinaryArtifactCount") {
        return `${values?.count} artifacts`;
      }
      if (key === "taskCenter.durationSeconds") {
        return `${values?.seconds}s`;
      }
      if (key === "taskCenter.ordinaryTotalDuration") {
        return `Elapsed ${values?.duration}`;
      }
      if (key === "taskCenter.ordinaryExecutionDuration") {
        return `Subtasks ${values?.duration}`;
      }
      if (key === "taskCenter.ordinaryCompletedSummary") {
        return `Completed ${values?.completed}/${values?.total}`;
      }
      if (key === "taskCenter.ordinaryIncompleteSummary") {
        return `${values?.count} remaining`;
      }
      if (key === "taskCenter.writingSubtaskSummary") {
        return `${values?.total} total · ${values?.completed} completed · ${values?.failed} failed`;
      }
      return key;
    }) as TFunction,
  }),
}));

const start = Date.parse("2026-08-20T06:00:00.000Z");
const iso = (seconds: number) => new Date(start + seconds * 1000).toISOString();

function task(
  id: string,
  seq: number,
  status: SubAgentTask["status"],
): SubAgentTask {
  return {
    task_id: id,
    conversation_id: "conversation-1",
    trigger_history_id: "history-1",
    seq_in_conversation: seq,
    created_at: iso(seq * 10),
    updated_at: iso(seq * 10 + 5),
    title: `image-workflow:${id}`,
    agent_type: "workflow_step",
    mode: "manual",
    status,
    progress_pct: status === "succeeded" ? 100 : 0,
    artifacts: [],
    sources: [],
    artifact_streams: [],
    execution_log: [{ type: "think", content: `raw trace ${id}` }],
  };
}

function step(
  taskId: string,
  stepId: string,
  attempt: number,
  validity: "effective" | "stale",
): WorkflowSessionStep {
  return {
    id: `${taskId}-attempt`,
    session_id: "session-1",
    step_id: stepId,
    attempt,
    task_id: taskId,
    status: validity === "effective" ? "succeeded" : "failed",
    validity,
    created_at: iso(attempt * 10),
    updated_at: iso(attempt * 10 + 5),
  };
}

const tasks = [
  task("analyze", 1, "succeeded"),
  task("collect-1", 2, "failed"),
  task("collect-2", 3, "failed"),
  task("collect-3", 4, "succeeded"),
];

const workflowSteps = [
  step("analyze", "analyze", 1, "effective"),
  step("collect-1", "collect", 1, "stale"),
  step("collect-2", "collect", 2, "stale"),
  step("collect-3", "collect", 3, "effective"),
];

describe("TaskCenter display modes", () => {
  it.each([false, true])('uses a gray cancellation marker instead of the pause icon (developer=%s)', developerMode => {
    useTaskCenterStore.setState({ tasksByConversation: { 'conversation-1': [task('canceled', 1, 'canceled')] } });
    const view = render(<TaskCenter sessionId='conversation-1' developerMode={developerMode} />);
    const badge = view.container.querySelector(developerMode ? '.task-status-canceled' : '.ordinary-task-card.is-canceled .ordinary-task-status');
    const marker = developerMode ? badge : view.container.querySelector('.ordinary-step-node');
    expect(badge).toHaveTextContent('taskCenter.statusCanceled');
    expect(marker?.querySelector('.anticon-stop')).toBeInTheDocument();
    expect(marker?.querySelector('.anticon-pause-circle')).not.toBeInTheDocument();
    expect(getComputedStyle(badge!).color).toBe('rgb(122, 132, 147)');
  });

  it("scopes user pauses by workflow and includes abnormal interruptions in failure results", () => {
    useWorkflowStore.setState({ sessionByConversation: { "conversation-1": {
      session_id: "session-1", conversation_id: "conversation-1", workflow_id: "writer", status: "waiting",
      workflow_mode: "dynamic", current_step_id: "write", created_at: iso(0), updated_at: iso(10),
      projection: { display: { status: "paused", reason: "user_stopped", approval_step_id: "" } },
    } } });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [
      { ...task("paused", 1, "interrupted"), ordinary: ordinary("paused", { session_id: "session-1", status: "interrupted" }) },
      { ...task("older", 2, "interrupted"), ordinary: ordinary("older", { session_id: "older-session", status: "interrupted" }) },
      task("failed", 3, "failed"),
    ] } });
    render(<TaskCenter sessionId="conversation-1" developerMode />);
    const card = (id: string) => within(screen.getByText(`image-workflow:${id}`).closest<HTMLElement>('.task-card')!);
    expect(card("paused").getByText("taskCenter.statusPaused")).toBeInTheDocument();
    expect(card("older").getByText("taskCenter.statusFailed")).toBeInTheDocument();
    expect(card("failed").getByText("taskCenter.statusFailed")).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'taskCenter.filterPaused' }));
    expect(screen.getByText('image-workflow:paused')).toBeInTheDocument();
    expect(screen.queryByText('image-workflow:older')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'taskCenter.filterFailed' }));
    expect(screen.getByText('image-workflow:failed')).toBeInTheDocument();
    expect(screen.getByText('image-workflow:older')).toBeInTheDocument();
    expect(screen.queryByText('image-workflow:paused')).not.toBeInTheDocument();
  });

  it.each([false, true])("presents an interrupted child as paused in ordinary and developer views (developer=%s)", developerMode => {
    useWorkflowStore.setState({ sessionByConversation: { "conversation-1": {
      session_id: "session-1", conversation_id: "conversation-1", workflow_id: "writer", status: "waiting",
      workflow_mode: "dynamic", current_step_id: "write", created_at: iso(0), updated_at: iso(10),
      projection: { display: { status: "paused", reason: "user_stopped", approval_step_id: "" } },
    } } });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("paused", 1, "interrupted"),
      ordinary: ordinary("paused", { session_id: "session-1", status: "interrupted", process_state: "available", process_steps: [{
        step_id: "search", revision: 1, order: 1, title: "Paused search", status: "interrupted",
        started_at: null, finished_at: null, elapsed_ms: null,
      }] }),
    }] } });

    const view = render(<TaskCenter sessionId="conversation-1" developerMode={developerMode} />);

    expect(screen.getAllByText("taskCenter.statusPaused").length).toBeGreaterThan(0);
    expect(screen.queryByText("taskCenter.statusInterrupted", { selector: ".task-status" })).not.toBeInTheDocument();
    expect(screen.queryByText("taskCenter.ordinaryFailedSummary")).not.toBeInTheDocument();
    if (!developerMode) {
      expect(view.container.querySelector('.ordinary-task-card')).toHaveClass('is-paused');
      expect(view.container.querySelector('.ordinary-thinking-item')).toHaveClass('is-paused');
      expect(view.container.querySelector('.ordinary-thinking-item')).toHaveTextContent('taskCenter.statusPaused');
    }
  });

  it("keeps developer text from separate model calls in separate visible log entries", () => {
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("model", 1, "running"), execution_log: [
      { type: "text", content: "FIRST CALL", model_output: { run_id: "execution", call_index: 1 } },
      { type: "text", content: "SECOND CALL", model_output: { run_id: "execution", call_index: 2 } },
    ] as any }] } });
    render(<TaskCenter sessionId="conversation-1" developerMode />);
    expect(screen.getByText("FIRST CALL")).toBeVisible();
    expect(screen.getByText("SECOND CALL")).toBeVisible();
  });

  it.each([
    ["rate_limited", "chat.runStatus.codes.rate_limited"],
    ["model_context_not_fit", "chat.modelFallbackReason.model_context_not_fit"],
  ])("shows structured model switches in the ordinary header and process history after reload (%s)", (reasonCode, reasonText) => {
    const record: ChatModelSwitchRecord = { event_id: "switch", switch_index: 1, reason_code: reasonCode, context_compacted: true,
      from_max_input_tokens: 131072, to_max_input_tokens: 65536,
      from: { candidate_id: "own:a", source: "own", model_id: "a", model_name: "Original A", provider_group_id: "a" },
      to: { candidate_id: "own:b", source: "own", model_id: "b", model_name: "Replacement B", provider_group_id: "b" } };
    const view = ordinary("model", { status: "succeeded", model_switch: record, process_state: "available", process_steps: [{
      step_id: "switch", revision: 1, order: 1, title: "Model switched", status: "succeeded", model_switch: record,
      started_at: null, finished_at: null, elapsed_ms: null,
    }] });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("model", 1, "succeeded"), ordinary: view }] } });
    const rendered = render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getAllByText("Original A (128K)")).toHaveLength(2);
    expect(screen.getAllByText("Replacement B (64K)")).toHaveLength(2);
    expect(screen.getAllByText(reasonText)).toHaveLength(2);
    expect(screen.getAllByText("chat.modelFallbackContextAdapted")).toHaveLength(2);
    rendered.unmount();
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getAllByText("Replacement B (64K)")).toHaveLength(2);
    expect(screen.queryByText(/raw trace/)).not.toBeInTheDocument();
  });

  it.each(["model_fallback_exhausted", "model_context_not_fit"] as const)("links %s to existing model settings without starting another task", (failure_code) => {
    const view = ordinary("model", { status: "failed", failure_code });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("model", 1, "failed"), ordinary: view }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByRole("link", { name: "chat.checkModelSettings" })).toHaveAttribute("href",
      "/settings?section=models&view=providers&return_to=%2Fagent%2Fchat%2Fhome%2Fconversation-1");
    expect(screen.getByText(`chat.runStatus.codes.${failure_code}`)).toBeVisible();
    expect(screen.queryByText("chat.continueAfterConfiguration")).not.toBeInTheDocument();
  });

  it("does not infer model recovery actions from a failed task summary", () => {
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("model", 1, "failed"),
      summary: "model_fallback_exhausted completion_evaluation_failed", ordinary: ordinary("model", { status: "failed" }) }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.queryByRole("link", { name: "chat.checkModelSettings" })).not.toBeInTheDocument();
  });
  beforeEach(() => {
    useWorkflowStore.setState({ sessionByConversation: {}, workflowUIByWorkflow: {} });
    useTaskCenterStore.setState({
      tasksByConversation: { "conversation-1": tasks },
      _loadingTasks: {},
      _taskLoadErrors: {},
      runsByConversation: {},
    });
  });

  afterEach(() => {
    cleanup();
    useWorkflowStore.setState({ sessionByConversation: {}, workflowUIByWorkflow: {} });
    useTaskCenterStore.setState({
      tasksByConversation: {},
      _loadingTasks: {},
      _taskLoadErrors: {},
      runsByConversation: {},
    });
  });

  it("labels a revision awaiting input separately from interrupted execution", () => {
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{
      ...task("revise_document", 1, "interrupted"), current_phase: "awaiting_input", progress_pct: 7,
    }] } });
    render(<TaskCenter sessionId="conversation-1" developerMode />);
    expect(screen.getByText("chat.workflowInputRequired")).toBeInTheDocument();
  });

  it("shows the public clarification question in ordinary mode", () => {
    const view = ordinary("revision", { status: "canceled", input_required: "请确认采用哪些意见" });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{
      ...task("revision", 1, "interrupted"), ordinary: view,
    }] } });
    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);
    expect(screen.getAllByText("chat.workflowInputRequired")).toHaveLength(2);
    expect(screen.getByText("请确认采用哪些意见")).toHaveAttribute("role", "status");
    expect(screen.queryByText("taskCenter.ordinaryFailedSummary")).not.toBeInTheDocument();
  });

  it('reads task presentation from the session-pinned revision rather than the workflow cache', () => {
    useTaskCenterStore.setState({ tasksByConversation: { 'conversation-1': tasks.map(value => ({
      ...value, ordinary: ordinary(value.task_id, { status: value.status }),
    })) } });
    useWorkflowStore.setState({
      sessionByConversation: { 'conversation-1': {
        session_id: 'run-1', workflow_id: 'smoke', pinned_revision_id: 'v1', conversation_id: 'conversation-1',
        workflow_mode: 'auto', status: 'active', current_step_id: '', created_at: '', updated_at: '',
      } },
      workflowUIByWorkflow: {
        'smoke:en-US': { task_presentation: { grouped: false } },
        [workflowUICacheKey('smoke', 'v1', 'en-US')]: { task_presentation: { grouped: true } },
        [workflowUICacheKey('smoke', 'v2', 'en-US')]: { task_presentation: { grouped: false } },
      },
    });
    const view = render(<TaskCenter sessionId='conversation-1' plannedCount={5} />);
    expect(view.container.querySelector('.ordinary-task-count')).toHaveTextContent('5');
    expect(screen.getByText('Completed 2/5')).toBeInTheDocument();
    const card = within(screen.getByRole('article', { name: 'Workflow task history' }));
    expect(card.getAllByRole('listitem')).toHaveLength(4);
    expect(card.getByRole('progressbar')).toHaveAttribute('max', '5');
    expect(card.getByRole('progressbar')).toHaveAttribute('value', '2');
    act(() => useWorkflowStore.setState(state => ({ sessionByConversation: {
      'conversation-1': { ...state.sessionByConversation['conversation-1']!, session_id: 'run-2', pinned_revision_id: 'v2' },
    } })));
    expect(screen.queryByRole('article', { name: 'Workflow task history' })).not.toBeInTheDocument();
    expect(view.container.querySelector('.ordinary-task-count')).toHaveTextContent('5');
  });

  it('counts only visible stages in grouped progress, including the next planned stage', () => {
    const rows = [step('prep', 'prepare', 1, 'effective'), step('a', 'analyze', 1, 'effective')];
    useTaskCenterStore.setState({ tasksByConversation: {} });
    useWorkflowStore.setState({
      sessionByConversation: { 'conversation-1': {
        session_id: 'session-1', workflow_id: 'smoke', status: 'active', steps: rows,
      } as WorkflowSession },
      workflowUIByWorkflow: { [workflowUICacheKey('smoke', undefined, 'en-US')]: { task_presentation: { grouped: true, hidden_steps: ['prepare'] } } },
    });
    const page = (steps: WorkflowSessionStep[]) => <TaskCenter sessionId="conversation-1" workflowSteps={steps} plannedCount={2} />;
    const view = render(page(rows));
    const card = within(screen.getByRole('article', { name: 'Workflow task history' }));
    expect(card.getAllByRole('listitem')).toHaveLength(1);
    expect(card.getByRole('progressbar')).toHaveAttribute('value', '1');
    expect(card.getByRole('progressbar')).toHaveAttribute('max', '2');
    view.rerender(page([{ ...rows[0], status: 'running' }, rows[1], step('b', 'report', 1, 'effective')]));
    expect(card.getAllByRole('listitem')).toHaveLength(2);
    expect(card.getByRole('progressbar')).toHaveAttribute('value', '2');
    expect(card.getByRole('progressbar')).toHaveAttribute('max', '2');
  });

  it("shows authoritative initialization timing before the first child exists", () => {
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [task("previous-turn", 1, "succeeded")] }, runsByConversation: { "conversation-1": [{
      run_id: "accepted", execution_id: "round", revision: 1, status: "waiting", final_output_refs: [],
      timing: { requested_at: iso(0), finished_at: null, measured_at: iso(10), elapsed_ms: 10000, cumulative_execution_ms: 0, running_attempt_count: 0 },
    }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByText("taskCenter.ordinaryInitializing")).toBeInTheDocument();
    expect(screen.getByText(/Elapsed 10/)).toBeInTheDocument();
    expect(screen.getByText(/Subtasks 0/)).toBeInTheDocument();
  });

  it("keeps paused workflow timing when a newer Chat turn runs, and accumulates after resume", () => {
    const frozen = {
      run_id: "session-1", execution_id: "first-interval", revision: 2, status: "stopped", final_output_refs: [],
      timing: { requested_at: iso(0), finished_at: iso(20), measured_at: iso(30), elapsed_ms: 20000, cumulative_execution_ms: 8000, running_attempt_count: 0 },
    };
    useWorkflowStore.setState({ sessionByConversation: { "conversation-1": {
      session_id: "session-1", conversation_id: "conversation-1", workflow_id: "writer-workflow", status: "waiting",
      workflow_mode: "dynamic", current_step_id: "outline", created_at: iso(0), updated_at: iso(20),
      projection: { display: { status: "paused", reason: "user_stopped", approval_step_id: "" } },
      ordinary_runs: [frozen],
    } } });
    useTaskCenterStore.setState({ runsByConversation: { "conversation-1": [{
      run_id: "new-chat", execution_id: "chat-interval", revision: 1, status: "running", final_output_refs: [],
      timing: { requested_at: iso(40), finished_at: null, measured_at: iso(45), elapsed_ms: 5000, cumulative_execution_ms: 0, running_attempt_count: 0 },
    }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByText(/Elapsed 20/)).toBeInTheDocument();
    expect(screen.getByText(/Subtasks 8/)).toBeInTheDocument();
    act(() => useTaskCenterStore.setState({ runsByConversation: { "conversation-1": [{
      ...frozen, execution_id: "resumed-interval", revision: 1, status: "active",
      timing: { ...frozen.timing, requested_at: iso(60), finished_at: null, measured_at: iso(65), elapsed_ms: 25000, cumulative_execution_ms: 11000, running_attempt_count: 1 },
    }] } }));
    expect(screen.getByText(/Elapsed 25/)).toBeInTheDocument();
    expect(screen.getByText(/Subtasks 11/)).toBeInTheDocument();
    act(() => {
      const workflow = useWorkflowStore.getState().sessionByConversation["conversation-1"]!;
      useWorkflowStore.setState({ sessionByConversation: { "conversation-1": {
        ...workflow, projection: { ...workflow.projection, display: { status: "completed", reason: "completed", approval_step_id: "" } },
      } } });
      useTaskCenterStore.setState({ runsByConversation: { "conversation-1": [
        ...useTaskCenterStore.getState().runsByConversation["conversation-1"].map(run => ({
          ...run, status: "completed", revision: 2,
          timing: { ...run.timing!, finished_at: iso(65), running_attempt_count: 0 },
        })),
        { ...frozen, run_id: "final-approval-chat", execution_id: "approval-chat", status: "running",
          timing: { ...frozen.timing, requested_at: iso(80), finished_at: null, elapsed_ms: 1000, cumulative_execution_ms: 0 } },
      ] } });
    });
    expect(screen.getByText(/Elapsed 25/)).toBeInTheDocument();
    expect(screen.getByText(/Subtasks 11/)).toBeInTheDocument();
  });

  it("shows a resumed ordinary task associated with the new chat round", () => {
    // A previous completed Workflow must not hide subsequent ordinary Chat work.
    useWorkflowStore.setState({ sessionByConversation: { "conversation-1": {
      session_id: "old-workflow", conversation_id: "conversation-1", workflow_id: "writer-workflow", status: "completed",
      workflow_mode: "dynamic", current_step_id: "", created_at: iso(0), updated_at: iso(10),
      projection: { display: { status: "completed", reason: "completed", approval_step_id: "" } },
      ordinary_runs: [{ run_id: "old-workflow", execution_id: "old", revision: 2, status: "completed", final_output_refs: [],
        timing: { requested_at: iso(0), finished_at: iso(10), measured_at: iso(10), elapsed_ms: 10000, cumulative_execution_ms: 8000, running_attempt_count: 0 } }],
    } } });
    const resumed = { ...task("resumed", 1, "running"), agent_type: "research", trigger_history_id: "new-history",
      ordinary: ordinary("resumed", { title: "Resumed research", status: "running", run_id: "new-history", execution_id: "new-attempt" }) };
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [resumed] }, runsByConversation: { "conversation-1": [{
      run_id: "new-history", execution_id: "new-root", revision: 1, status: "running", final_output_refs: [],
      timing: { requested_at: iso(20), finished_at: null, measured_at: iso(25), elapsed_ms: 5000, cumulative_execution_ms: 0, running_attempt_count: 0 },
    }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByText("Resumed research")).toBeInTheDocument();
    expect(screen.getByText(/Elapsed 5/)).toBeInTheDocument();
    expect(screen.queryByText("taskCenter.ordinaryInitializing")).not.toBeInTheDocument();
  });

  it("shows real workflow completion progress without counting retries twice", () => {
    const view = ordinary("collect-3", { session_id: "session-1", workflow_step_id: "collect", status: "failed" });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("collect-3", 1, "failed"), ordinary: view }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByRole("progressbar")).toHaveAttribute("value", "0");
    expect(screen.getByRole("progressbar")).toHaveAttribute("max", "1");
  });

  it('preserves developer task cards even when a workflow declares grouped presentation', () => {
    const visible = { ...workflowSteps[0], ordinary: ordinary('public-stage', {
      title: '文献综述', workflow_step_id: 'analyze', status: 'succeeded',
    }) };
    useWorkflowStore.setState({
      sessionByConversation: { 'conversation-1': {
        session_id: 'session-1', workflow_id: 'paper-writing', status: 'completed', steps: [visible],
      } as WorkflowSession },
      workflowUIByWorkflow: { [workflowUICacheKey('paper-writing', undefined, 'en-US')]: {
        task_presentation: { grouped: true, hidden_steps: ['prepare'] },
      } },
    });
    render(<TaskCenter sessionId="conversation-1" developerMode workflowSteps={[visible]} />);
    expect(screen.queryByRole('article', { name: '工作流任务执行记录' })).not.toBeInTheDocument();
    expect(screen.getByText('raw trace analyze')).toBeInTheDocument();
  });

  it("shows the designed progress bar and estimated timeline for a completed plan", () => {
    const planned = {
      ...task("planned", 1, "succeeded"), agent_type: "research", progress_pct: 100,
      plan_steps: ["Read sales data", "Compare quarters", "Write report"],
    };
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [planned] } });
    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);
    expect(screen.queryByText("taskCenter.ordinaryNoProcessSteps")).not.toBeInTheDocument();
    expect(screen.getByText("Read sales data")).toBeInTheDocument();
    expect(screen.getByRole("progressbar", { name: "taskCenter.ordinaryPlan" })).toHaveAttribute("value", "100");
    expect(screen.getByText("taskCenter.ordinaryPlanDescription")).toBeInTheDocument();
    expect(document.querySelectorAll(".ordinary-plan-item.is-complete")).toHaveLength(3);
    expect(document.querySelectorAll(".ordinary-process-status")).toHaveLength(0);
  });

  it("updates estimated plan progress from public snapshots and keeps failed tasks below completion", () => {
    useTaskCenterStore.setState({ tasksByConversation: {} });
    const initial = ordinary("progress-live", { agent_type: "research", conversation_id: "conversation-1",
      status: "running", progress_pct: 25, plan_steps: ["Read", "Check", "Draft", "Publish"] });
    useTaskCenterStore.getState().applyOrdinarySnapshot("conversation-1", initial);
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByRole("progressbar")).toHaveAttribute("value", "25");
    expect(screen.getByText("Check").closest("li")).toHaveAttribute("aria-current", "step");
    act(() => useTaskCenterStore.getState().applyOrdinarySnapshot("conversation-1", { ...initial, revision: 2, progress_pct: 75 }));
    expect(screen.getByRole("progressbar")).toHaveAttribute("value", "75");
    expect(screen.getByText("Publish").closest("li")).toHaveAttribute("aria-current", "step");
    act(() => useTaskCenterStore.getState().applyOrdinarySnapshot("conversation-1", { ...initial, revision: 3, status: "failed", progress_pct: 100 }));
    expect(screen.getByRole("progressbar")).toHaveAttribute("value", "99");
    expect(screen.getByText("Publish").closest("li")).toHaveClass("is-failed");
    expect(screen.queryByText("100%")).not.toBeInTheDocument();
  });

  it("shows the current public plan after live updates and drops it on a new execution", () => {
    useTaskCenterStore.setState({ tasksByConversation: {} });
    const initial = ordinary("plan-live", { agent_type: "research", conversation_id: "conversation-1", status: "running" });
    useTaskCenterStore.getState().applyOrdinarySnapshot("conversation-1", initial);
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByText("taskCenter.ordinaryNoProcessSteps")).toBeInTheDocument();
    act(() => useTaskCenterStore.getState().applyOrdinarySnapshot("conversation-1", {
      ...initial, revision: 2, plan_steps: ["Read requirements", "Check constraints", "Write brief"],
    }));
    expect(screen.getByText("Read requirements")).toBeInTheDocument();
    expect(screen.queryByText("taskCenter.ordinaryNoProcessSteps")).not.toBeInTheDocument();
    expect(document.querySelectorAll(".ordinary-thinking-item.is-complete")).toHaveLength(0);
    expect(screen.getByRole("progressbar")).not.toHaveAttribute("value");
    act(() => useTaskCenterStore.getState().applyOrdinarySnapshot("conversation-1", {
      ...initial, revision: 3, display_key: "task:plan-live:next", execution_id: "next",
    }));
    expect(screen.queryByText("Read requirements")).not.toBeInTheDocument();
    expect(screen.getByText("taskCenter.ordinaryNoProcessSteps")).toBeInTheDocument();
    expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
  });

  it("uses individual public step states regardless of the task percentage", () => {
    const process: OrdinaryTaskView = ordinary("real", {
      title: "Prepare report",
      process_state: "available",
      process_steps: [
        { step_id: "check", revision: 2, order: 2, title: "Check citations", status: "failed", started_at: null, finished_at: null, elapsed_ms: null },
        { step_id: "read", revision: 1, order: 1, title: "Read documents", status: "succeeded", started_at: null, finished_at: null, elapsed_ms: null },
      ],
    });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("real", 1, "failed"), progress_pct: 99, ordinary: process }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByText("Read documents").closest("li")).toHaveClass("is-complete");
    expect(screen.getByText("Check citations").closest("li")).toHaveClass("is-failed");
    expect([...document.querySelectorAll(".ordinary-thinking-item strong")].map(el => el.textContent)).toEqual(["Read documents", "Check citations"]);
    expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
  });

  it("retains the selected parallel task when another task receives updates", () => {
    const a = { ...task("a", 1, "running"), ordinary: ordinary("a", { title: "Task A", status: "running", parallel_group_id: "p" }) };
    const b = { ...task("b", 2, "succeeded"), ordinary: ordinary("b", { title: "Task B", parallel_group_id: "p" }) };
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [a, b] } });
    render(<TaskCenter sessionId="conversation-1" />);
    const tabB = screen.getByRole("tab", { name: /Task B/ });
    fireEvent.click(tabB);
    act(() => useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...a, progress_pct: 50 }, b] } }));
    expect(tabB).toHaveAttribute("aria-selected", "true");
  });

  it("preserves cancellation and does not turn it into a completed step", () => {
    const canceled = ordinary("cancel", { status: "canceled", process_state: "available", process_steps: [{ step_id: "s", revision: 1, order: 1, title: "Read source", status: "canceled", started_at: null, finished_at: null, elapsed_ms: null }] });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("cancel", 1, "canceled"), ordinary: canceled }] } });
    render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getByText("Read source").closest("li")).toHaveClass("is-canceled");
    expect(screen.getAllByText("taskCenter.statusCanceled").length).toBeGreaterThan(0);
  });

  it("keeps final outputs separate and includes only explicitly bound artifact references", () => {
    const artifact = (id: string) => ({ artifact_id: id, revision: 1, producer_display_key: "task:outputs:1", name: id, content_type: "text/plain", size_bytes: 4, state: "ready" as const, preview_kind: null, capabilities: { preview: false, open: false, download: false }, created_at: iso(0) });
    const view = ordinary("outputs", { stage_artifacts: [artifact("draft"), artifact("final")] });
    useTaskCenterStore.setState({ tasksByConversation: { "conversation-1": [{ ...task("outputs", 1, "succeeded"), ordinary: view }] }, runsByConversation: { "conversation-1": [{ run_id: "run-1", revision: 1, final_output_refs: ["final", "separate"], final_artifacts: [artifact("separate")] }, { run_id: "old-run", revision: 1, final_output_refs: ["old-final"], final_artifacts: [artifact("old-final")] }] } });
    const rendered = render(<TaskCenter sessionId="conversation-1" />);
    expect(screen.getAllByText("draft")).toHaveLength(1);
    expect(screen.getAllByText("final")).toHaveLength(2);
    expect(screen.getByText("separate")).toBeInTheDocument();
    expect(screen.queryByText("old-final")).not.toBeInTheDocument();
    expect(screen.getByRole("region", { name: /ordinaryFinalArtifacts/ })).toBeInTheDocument();
    rendered.rerender(<TaskCenter sessionId="conversation-1" hideFinalArtifacts />);
    expect(screen.queryByRole("region", { name: /ordinaryFinalArtifacts/ })).not.toBeInTheDocument();
    expect(screen.queryByText("separate")).not.toBeInTheDocument();
  });

  it("previews stage artifacts without reload controls and reports metadata pagination failures", async () => {
    const originalReload = useTaskCenterStore.getState().loadOrdinaryTask;
    const reload = vi.fn().mockRejectedValue(new Error("Metadata unavailable"));
    const view = ordinary("preview", { stage_artifacts: [{
      artifact_id: "report", revision: 1, producer_display_key: "task:preview:1", name: "report.md",
      content_type: "text/markdown", size_bytes: null, state: "ready", preview_kind: "text",
      capabilities: { preview: true, open: false, download: false }, inline_content: "Existing public report", created_at: iso(0),
    }] });
    view.pages.sources.next_cursor = "next-sources";
    useTaskCenterStore.setState({ loadOrdinaryTask: reload, tasksByConversation: {
      "conversation-1": [{ ...task("preview", 1, "succeeded"), ordinary: view }],
    } });
    try {
      render(<TaskCenter sessionId="conversation-1" />);
      fireEvent.click(screen.getByRole("button", { name: "report.md" }));
      const dialog = screen.getByRole("dialog");
      expect(within(dialog).queryByRole("button", { name: "taskCenter.ordinaryReload" })).not.toBeInTheDocument();
      expect(reload).not.toHaveBeenCalled();
      expect(within(dialog).getByText("Existing public report")).toBeInTheDocument();
      fireEvent.keyDown(dialog, { key: "Escape" });
      fireEvent.click(screen.getByRole("button", { name: "taskCenter.ordinaryLoadMore" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("taskCenter.ordinaryLoadError");
      expect(reload).toHaveBeenLastCalledWith("conversation-1", "preview", "sources", "next-sources");
    } finally {
      act(() => useTaskCenterStore.setState({ loadOrdinaryTask: originalReload }));
    }
  });

  it("shows a logical step axis without raw traces for ordinary users", () => {
    render(
      <TaskCenter
        sessionId="conversation-1"
        developerMode={false}
        workflowSteps={workflowSteps}
      />,
    );

    expect(document.querySelectorAll(".ordinary-task-card")).toHaveLength(2);
    expect(document.querySelectorAll(".ordinary-step-node")).toHaveLength(2);
    expect(document.querySelector(".ordinary-task-marker")).not.toBeInTheDocument();
    expect(screen.queryByText("2 retries")).not.toBeInTheDocument();
    expect(screen.queryByText("raw trace analyze")).not.toBeInTheDocument();
    expect(screen.queryByText("taskCenter.filterAll")).not.toBeInTheDocument();
    expect(screen.getByRole("region", {
      name: "taskCenter.ordinaryThinking",
    })).toBeInTheDocument();
    expect(document.querySelector(".ordinary-summary-list")).not.toBeInTheDocument();
    expect(screen.queryByText("Elapsed 25s")).not.toBeInTheDocument();
    expect(screen.queryByText("Subtasks 10s")).not.toBeInTheDocument();
  });

  it("does not expose internal workflow identifiers as public task names", () => {
    render(<TaskCenter sessionId="conversation-1" developerMode={false} workflowSteps={workflowSteps} />);
    expect(screen.queryByText("image-workflow:analyze")).not.toBeInTheDocument();
    expect(screen.getByText("Subtask 1")).toBeInTheDocument();
  });

  it("keeps every attempt and the full execution trace in developer mode", () => {
    render(
      <TaskCenter
        sessionId="conversation-1"
        developerMode
        workflowSteps={workflowSteps}
      />,
    );

    expect(document.querySelectorAll(".task-card")).toHaveLength(4);
    expect(screen.getByText("raw trace analyze")).toBeInTheDocument();
    expect(screen.getByText("taskCenter.filterAll")).toBeInTheDocument();
  });

  it("shows only the user query as the run instruction", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [{
          ...task("query-only", 1, "running"),
          query: "继续生成三页 PPT",
          objective: "SYSTEM: expanded workflow prompt that must stay hidden",
        }],
      },
    });

    render(
      <TaskCenter
        sessionId="conversation-1"
        developerMode
        workflowSteps={[]}
      />,
    );

    expect(screen.getByText("继续生成三页 PPT")).toBeInTheDocument();
    expect(screen.queryByText(/expanded workflow prompt/)).not.toBeInTheDocument();
  });

  it("renders explicitly grouped tasks as accessible tabs", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [
          {
            ...task("research-a", 1, "succeeded"),
            agent_type: "research",
            title: "Research A",
            ordinary: ordinary("research-a", { title: "Research A", parallel_group_id: "research" }),
            created_at: iso(0),
            updated_at: iso(20),
          },
          {
            ...task("research-b", 2, "succeeded"),
            agent_type: "research",
            title: "Research B",
            ordinary: ordinary("research-b", { title: "Research B", parallel_group_id: "research" }),
            created_at: iso(2),
            updated_at: iso(18),
          },
        ],
      },
    });

    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    const tabs = screen.getAllByRole("tab");
    expect(tabs).toHaveLength(2);
    expect(screen.getByRole("tabpanel")).toBeInTheDocument();
    expect(document.querySelector(".ordinary-parallel-card")).toBeInTheDocument();

    tabs[0].focus();
    fireEvent.keyDown(tabs[0], { key: "ArrowRight" });
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    expect(tabs[1]).toHaveFocus();
    fireEvent.keyDown(tabs[1], { key: "Home" });
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
    expect(tabs[0]).toHaveFocus();
    fireEvent.keyDown(tabs[0], { key: "End" });
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    expect(tabs[1]).toHaveFocus();
  });

  it("expands the active task when tasks arrive after the empty state", () => {
    useTaskCenterStore.setState({ tasksByConversation: {} });
    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    expect(screen.getByText("taskCenter.empty")).toBeInTheDocument();

    act(() => {
      useTaskCenterStore.setState({
        tasksByConversation: {
          "conversation-1": [task("late-running", 1, "running")],
        },
      });
    });

    expect(document.querySelector(".ordinary-task-trigger"))
      .toHaveAttribute("aria-expanded", "true");
  });

  it("does not describe pending work as complete", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [task("pending", 1, "pending")],
      },
    });

    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    expect(screen.getByText("1 remaining"))
      .toBeInTheDocument();
    expect(screen.queryByText("taskCenter.ordinaryAllComplete"))
      .not.toBeInTheDocument();
    expect(document.querySelector(".ordinary-task-trigger"))
      .toHaveAttribute("aria-expanded", "false");
  });

  it("uses all visible workflow milestones in the completion summary", () => {
    render(
      <TaskCenter
        sessionId="conversation-1"
        developerMode={false}
        workflowSteps={workflowSteps}
        plannedCount={3}
      />,
    );

    expect(document.querySelector(".ordinary-task-count")).toHaveTextContent("3");
    expect(document.querySelectorAll(".ordinary-task-card")).toHaveLength(2);
    expect(screen.getByText("Completed 2/3")).toBeInTheDocument();
    expect(screen.getByText("1 remaining")).toBeInTheDocument();
    expect(screen.queryByText("taskCenter.ordinaryAllComplete"))
      .not.toBeInTheDocument();
  });

  it("keeps hosted workflow attempts visible without exposing fake details", () => {
    useTaskCenterStore.setState({ tasksByConversation: {} });
    render(
      <TaskCenter
        sessionId="conversation-1"
        developerMode={false}
        workflowSteps={[
          {
            ...step("hosted-task", "hosted-step", 1, "effective"),
            status: "running",
          },
        ]}
      />,
    );

    expect(document.querySelectorAll(".ordinary-task-card")).toHaveLength(1);
    expect(document.querySelector(".ordinary-task-trigger")).not.toBeDisabled();
    expect(screen.queryByText("raw trace hosted-task")).not.toBeInTheDocument();
  });

  it("keeps tool parameters and JSON out of the ordinary process timeline", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [{
          ...task("unsafe-summary", 1, "succeeded"),
          current_phase: "KBToolkit_list_knowledge_bases",
          summary: '{"tool_call":"search","params":{"api_key":"secret"}}',
        }],
      },
    });

    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    expect(screen.queryByText(/api_key|KBToolkit|secret/)).not.toBeInTheDocument();
    expect(screen.getByText("taskCenter.ordinaryNoProcessSteps"))
      .toBeInTheDocument();
  });

  it("uses the workflow attempt state inside the public process timeline", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [task("authoritative", 1, "failed")],
      },
    });

    render(
      <TaskCenter
        sessionId="conversation-1"
        developerMode={false}
        workflowSteps={[step("authoritative", "authoritative", 1, "effective")]}
      />,
    );

    expect(document.querySelector(".ordinary-task-card")).toHaveClass("is-complete");
    expect(screen.getByText("taskCenter.ordinaryNoProcessSteps"))
      .toBeInTheDocument();
    expect(screen.queryByText("taskCenter.ordinarySummaryFailed"))
      .not.toBeInTheDocument();
  });

  it("renders running details as a static process axis without nested accordions", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [{
          ...task("running-detail", 1, "running"),
          progress_pct: 35,
          artifacts: [{ slot: "report", content_type: "text", seq: 1, value: {} }],
          sources: [{
            source_type: "external",
            title: "Example source",
            url: "https://example.com/article",
            content: "A concise public source description.",
          }],
        }],
      },
    });

    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    const panel = document.querySelector(".ordinary-task-panel");
    const trigger = document.querySelector(".ordinary-task-trigger");
    expect(panel).toHaveAttribute("role", "region");
    expect(trigger).toHaveAttribute("aria-controls", panel?.id);
    expect(panel).toHaveAttribute("aria-labelledby", trigger?.id);
    expect(panel?.querySelectorAll("button")).toHaveLength(1);
    expect(screen.getByRole("button", { name: /chat.references/ })).toBeInTheDocument();
    expect(panel?.querySelector(".ant-progress")).not.toBeInTheDocument();
    expect(panel?.querySelector(".ordinary-thinking-item.is-running")).not.toBeInTheDocument();
    expect(screen.getByText("taskCenter.ordinaryThinking")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /chat.references/ })).toBeInTheDocument();
  });

  it("does not read private task fields in the ordinary process projection", () => {
    const privateTask = task("private-fields", 1, "succeeded");
    Object.defineProperties(privateTask, {
      current_phase: { get: () => { throw new Error("current_phase read"); } },
      summary: { get: () => { throw new Error("summary read"); } },
      execution_log: { get: () => { throw new Error("execution_log read"); } },
    });
    useTaskCenterStore.setState({
      tasksByConversation: { "conversation-1": [privateTask] },
    });

    expect(() => render(
      <TaskCenter sessionId="conversation-1" developerMode={false} />,
    )).not.toThrow();
    expect(screen.getByText("taskCenter.ordinaryNoProcessSteps"))
      .toBeInTheDocument();
  });

  it("opens public sources through the shared reference panel and summarizes dependencies", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [{
          ...task("sourced", 1, "succeeded"),
          input_slots: ["prior-result"],
          sources: [{
            source_type: "external",
            title: "Example source",
            url: "https://example.com/article",
          }, {
            source_type: "external",
            title: "Unsafe source",
            url: "javascript:alert(1)",
          }],
        }],
      },
    });

    render(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    expect(screen.getByText("taskCenter.ordinaryDependencyCount"))
      .toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /chat.references/ }));
    expect(screen.getByRole("button", { name: /Example source/ })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Unsafe source/ })).not.toBeInTheDocument();
    expect(screen.getByText("Unsafe source")).toBeInTheDocument();
  });

  it("summarizes writing subtask outcomes and shows the actual search tool", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [{
          ...task("writer", 1, "succeeded"),
          writing_subtasks: [
            {
              subtask_id: "retrieve-1",
              node_id: "section-1",
              question: "Find evidence",
              subtask_type: "retrieve",
              status: "completed",
              retry_count: 0,
              tools_used: ["sciverse_search", "llm"],
            },
            {
              subtask_id: "retrieve-2",
              node_id: "section-2",
              question: "Find another source",
              subtask_type: "retrieve",
              status: "failed",
              retry_count: 1,
              tools_used: ["google_search"],
            },
          ],
        }],
      },
    });

    render(<TaskCenter sessionId="conversation-1" developerMode />);

    expect(screen.getByText(
      "taskCenter.writingSubtasks (2 total · 1 completed · 1 failed)",
    )).toBeInTheDocument();
    expect(screen.getByText(/taskCenter\.writingSubtaskTool_sciverse_search/))
      .toBeInTheDocument();
  });

  it.each(["extract", "reason"] as const)("shows %s writing tasks as reasoning", (type) => {
    useTaskCenterStore.setState({
      tasksByConversation: {
        "conversation-1": [{
          ...task("writer", 1, "succeeded"),
          writing_subtasks: [{
            subtask_id: "reason-1", node_id: "section-1", question: "Analyze supplied facts",
            subtask_type: type, status: "completed", retry_count: 0, tools_used: ["llm"],
          }],
        }],
      },
    });
    render(<TaskCenter sessionId="conversation-1" developerMode />);
    expect(screen.getByText("chat.writerIR.subtaskTypes.reason")).toBeInTheDocument();
    expect(screen.queryByText("chat.writerIR.subtaskTypes.extract")).not.toBeInTheDocument();
  });

  it("distinguishes loading and load failures from a true empty state", () => {
    useTaskCenterStore.setState({
      tasksByConversation: {},
      _loadingTasks: { "conversation-1": true },
      _taskLoadErrors: {},
      runsByConversation: {},
    });
    const { rerender } = render(
      <TaskCenter sessionId="conversation-1" developerMode={false} />,
    );

    expect(screen.getByRole("status"))
      .toHaveTextContent("taskCenter.ordinaryLoading");

    act(() => {
      useTaskCenterStore.setState({
        _loadingTasks: {},
        _taskLoadErrors: { "conversation-1": true },
      });
    });
    rerender(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    expect(screen.getByRole("alert"))
      .toHaveTextContent("taskCenter.ordinaryLoadError");
    expect(screen.getByRole("button", { name: "common.retry" }))
      .toBeInTheDocument();

    act(() => {
      useTaskCenterStore.setState({
        tasksByConversation: {
          "conversation-1": [task("cached", 1, "running")],
        },
        _taskLoadErrors: { "conversation-1": true },
      });
    });
    rerender(<TaskCenter sessionId="conversation-1" developerMode={false} />);

    expect(screen.getByRole("alert"))
      .toHaveTextContent("taskCenter.ordinaryStaleData");
    expect(document.querySelectorAll(".ordinary-task-card")).toHaveLength(1);
  });
});
