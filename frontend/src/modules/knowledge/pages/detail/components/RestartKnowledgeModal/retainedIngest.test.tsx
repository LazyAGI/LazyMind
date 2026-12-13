import { createRef } from "react";
import { assertImportTasksStarted } from "@/modules/knowledge/utils/importError";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import RestartKnowledgeModal, { type IRestartKnowledgeProps } from "./index";

const mocks = vi.hoisted(() => ({
  wait: vi.fn().mockResolvedValue(undefined),
  create: vi.fn().mockResolvedValue({ data: { tasks: [{ task_id: "task-1" }] } }),
  start: vi.fn().mockResolvedValue({ data: { started_count: 1 } }),
}));
vi.mock("react-i18next", () => ({ useTranslation: () => ({ t: (key: string, values?: { started?: number; failed?: number }) => values?.started === undefined ? key : `${key}: ${values.started}/${values.failed}` }) }));
vi.mock("@/modules/modelProvider/contexts/RAGComponentContext", () => ({ useRAGComponent: () => ({ availability: "ready" }) }));
vi.mock("@/runtime/readiness", () => ({ waitForRuntimeCapability: mocks.wait }));
vi.mock("@/components/request", () => ({ localizeErrorCode: (code: string) => code }));
vi.mock("@/modules/knowledge/utils/request", () => ({ TaskServiceApi: () => ({ createTasks: mocks.create, startTasks: mocks.start }) }));
afterEach(() => { cleanup(); vi.clearAllMocks(); });

describe("retained file ingestion", () => {
  it("explains the stored processing level and prevents submitting an invalid ingestion", async () => {
    const ref = createRef<IRestartKnowledgeProps>();
    render(<RestartKnowledgeModal ref={ref} onFinish={vi.fn()} />);
    await act(async () => ref.current!.onOpen({ dataset: "library", ids: ["doc"], title: "Ingest", processingLevel: "stored", ingest: true }));
    expect(screen.getByText("knowledge.ingestRetainedRequiresProcessing")).toBeInTheDocument();
    const confirm = screen.getByRole("button", { name: "OK" });
    expect(confirm).toBeDisabled();
    fireEvent.click(confirm);
    expect(mocks.wait).not.toHaveBeenCalled();
    expect(mocks.create).not.toHaveBeenCalled();
    expect(mocks.start).not.toHaveBeenCalled();
  });

  it.each(["parsed", "chunked", "indexed", undefined] as const)("allows retained ingestion at %s level", async processingLevel => {
    const ref = createRef<IRestartKnowledgeProps>();
    const onFinish = vi.fn();
    render(<RestartKnowledgeModal ref={ref} onFinish={onFinish} />);
    await act(async () => ref.current!.onOpen({ dataset: "library", ids: ["doc"], title: "Ingest", processingLevel, ingest: true }));
    expect(screen.queryByText("knowledge.ingestRetainedRequiresProcessing")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "OK" }));
    await waitFor(() => expect(onFinish).toHaveBeenCalledWith(["doc"]));
    expect(mocks.create).toHaveBeenCalledWith("library", expect.objectContaining({ items: [expect.objectContaining({ task: expect.objectContaining({ task_type: "TASK_TYPE_PARSE_UPLOADED", document_ids: ["doc"] }) })] }), expect.anything());
  });
});

describe("reparse submission", () => {
  it.each([0, 1])("shows the rejection and handles %i accepted tasks", async (started) => {
    const ref = createRef<IRestartKnowledgeProps>();
    const onFinish = vi.fn();
    const reason = "broken.pdf：Missing knowledge-base algorithm binding";
    const failed = { task_id: "bad", document_id: "broken", display_name: "broken.pdf", status: "FAILED",
      submit_status: "REJECTED", message: "Missing knowledge-base algorithm binding" };
    const tasks = started ? [{ task_id: "ok", document_id: "good", status: "STARTED" }, failed] : [failed];
    mocks.create.mockResolvedValueOnce({ data: { tasks } });
    mocks.start.mockImplementationOnce(async () => {
      const data = { tasks, started_count: started, failed_count: 1, requested_count: tasks.length };
      assertImportTasksStarted(data, tasks.length);
      return { data };
    });
    render(<RestartKnowledgeModal ref={ref} onFinish={onFinish} />);
    await act(async () => ref.current!.onOpen({ dataset: "library", ids: tasks.map(task => task.document_id), title: "Reparse", processingLevel: "parsed" }));
    fireEvent.click(screen.getByRole("button", { name: "OK" }));
    if (started) {
      await screen.findByText("knowledge.reparseTaskPartial: 1/1");
      expect(screen.getAllByText(reason).length).toBeGreaterThan(0);
      expect(onFinish).toHaveBeenCalledWith(["good"]);
      expect(screen.getByRole("dialog", { hidden: true })).toHaveClass("ant-zoom-leave");
    } else {
      await screen.findByText(reason);
      expect(onFinish).not.toHaveBeenCalled();
      expect(screen.getByRole("dialog")).toBeInTheDocument();
    }
  });
});
