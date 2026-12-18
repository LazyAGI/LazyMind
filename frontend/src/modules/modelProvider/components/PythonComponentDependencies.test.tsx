import { RAGComponentProvider } from "../contexts/RAGComponentContext";
import i18n from "@/i18n";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { ConfigProvider, message } from "antd";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
const mocks = vi.hoisted(() => ({ get: vi.fn(), install: vi.fn(), restart: vi.fn(), suppress: vi.fn() }));
vi.mock("../api/systemDependencies", () => ({ getPythonComponents: mocks.get, installPythonComponent: mocks.install }));
vi.mock("@/runtime/desktopBridge", () => ({ restartRuntime: mocks.restart }));
vi.mock("@/components/request", () => ({ setTransientRequestErrorsSuppressed: mocks.suppress }));
import PythonComponentDependencies, { RAGComponentNotice } from "./PythonComponentDependencies";
import { runPythonComponentTask, usePythonComponentTask } from "../store/pythonComponentTask";
const missing = { id: "rag", installed: false, active: false, restartRequired: false,
  installSupported: true, installing: false, filename: "rag-test.zip", url: "https://modelscope.cn/datasets/test/resolve/master/rag-test.zip", sizeBytes: 1048576 };
const installed = { ...missing, installed: true, restartRequired: true };
const enabled = { ...installed, active: true, restartRequired: false };
const mount = () => render(<ConfigProvider theme={{ token: { motion: false } }}><MemoryRouter><PythonComponentDependencies /></MemoryRouter></ConfigProvider>);
async function begin() {
  fireEvent.click(await screen.findByRole("button", { name: "安装组件" }));
  fireEvent.click(screen.getByRole("button", { name: /下载并安装/ }));
}
beforeEach(async () => {
  await i18n.changeLanguage("zh-CN");
  vi.resetAllMocks();
  usePythonComponentTask.setState({ phase: "idle", id: null, error: "", installFailed: false, verification: undefined });
  mocks.get.mockResolvedValue([missing]);
  mocks.install.mockResolvedValue(installed);
  mocks.restart.mockImplementation(async () => { mocks.get.mockResolvedValue([enabled]); return { ok: true }; });
  vi.spyOn(message, "success");
  vi.spyOn(message, "error");
});
afterEach(() => { cleanup(); message.destroy(); vi.restoreAllMocks(); });

it("localizes the installed component and its source instructions", async () => {
  await i18n.changeLanguage("en-US");
  mocks.get.mockResolvedValue([{ ...enabled, installMethod: "source" }]);
  mount();
  expect(await screen.findByRole("heading", { name: "Local knowledge base (RAG)" })).toBeVisible();
  expect(screen.getByText("Enabled")).toBeVisible();
  expect(screen.getByText("Install dependencies from the local source configuration")).toBeVisible();
});

it("installs Skill Clustering independently of RAG", async () => {
  const cluster = { ...missing, id: "cluster", filename: "cluster.zip", url: "https://modelscope.cn/cluster.zip" };
  mocks.get.mockResolvedValue([enabled, cluster]);
  mocks.install.mockResolvedValue({ ...cluster, installed: true, restartRequired: true });
  mocks.restart.mockImplementation(async () => {
    mocks.get.mockResolvedValue([enabled, { ...cluster, installed: true, active: true }]);
    return { ok: true };
  });

  const view = mount();
  expect(await screen.findByRole("heading", { name: "技能聚类" })).toBeVisible();
  const row = view.container.querySelector<HTMLElement>("#python-cluster-dependency")!;
  const rag = view.container.querySelector<HTMLElement>("#python-rag-dependency")!;
  fireEvent.click(within(row).getByRole("button", { name: "安装组件" }));
  await waitFor(() => expect(screen.getByRole("dialog", { name: "安装技能聚类" })).toBeVisible());
  expect(screen.getByLabelText("组件下载来源")).toHaveTextContent(cluster.url);
  fireEvent.click(screen.getByRole("button", { name: /下载并安装/ }));
  await waitFor(() => expect(within(row).getByText("已启用")).toBeVisible());
  expect(within(rag).getByText("已启用")).toBeVisible();
  expect(mocks.install).toHaveBeenCalledOnce();
  expect(mocks.install).toHaveBeenCalledWith("cluster", expect.any(AbortSignal));
});

it("offers source RAG installation without a bundle URL", async () => {
  mocks.get.mockResolvedValue([{ ...missing, url: undefined, installMethod: "source" }]);
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "安装组件" }));
  expect(screen.getByLabelText("组件下载来源")).toHaveTextContent("当前本地 Python 包源");
  expect(screen.getByRole("button", { name: /下载并安装/ })).toBeEnabled();
});

it("uses a backend-approved loopback source and submits only the component ID", async () => {
  const url = "http://127.0.0.1:18765/rag/fixture.zip";
  mocks.get.mockResolvedValue([{ ...missing, url }]);
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "安装组件" }));
  expect(screen.getByLabelText("组件下载来源")).toHaveTextContent(url);
  expect(screen.getByRole("button", { name: /下载并安装/ })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: /下载并安装/ }));
  await waitFor(() => expect(usePythonComponentTask.getState().phase).toBe("success"));
  expect(mocks.install).toHaveBeenCalledWith("rag", expect.any(AbortSignal));
  expect(mocks.install.mock.calls[0]).toHaveLength(2);
});

it("keeps source installation available for manual restart outside desktop", async () => {
  mocks.install.mockResolvedValue({ ...installed, installMethod: "source" });
  mocks.restart.mockResolvedValue({ ok: false, reason: "unavailable" });
  await act(async () => { await runPythonComponentTask("rag"); });
  expect(usePythonComponentTask.getState().phase).toBe("idle");
  expect(message.error).not.toHaveBeenCalled();
  expect(message.success).not.toHaveBeenCalled();
});

it("downloads in the background across navigation, deduplicates clicks, and waits for restart plus activation", async () => {
  let finishDownload!: () => void;
  let finishRestart!: () => void;
  mocks.install.mockImplementation(() => new Promise(resolve => {
    finishDownload = () => { mocks.get.mockResolvedValue([installed]); resolve(installed); };
  }));
  mocks.restart.mockImplementation(() => new Promise(resolve => {
    finishRestart = () => { mocks.get.mockResolvedValue([enabled]); resolve({ ok: true }); };
  }));
  const view = mount();
  fireEvent.click(await screen.findByRole("button", { name: "安装组件" }));
  expect(screen.getByLabelText("组件下载来源")).toHaveTextContent(missing.url);
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /下载并安装/ }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  const task = runPythonComponentTask("rag");
  expect(mocks.install).toHaveBeenCalledOnce();
  expect(screen.getByRole("button", { name: /后台安装中/ })).toBeDisabled();
  view.unmount();
  expect(mocks.install.mock.calls[0][1].aborted).toBe(false);
  mount();
  expect(await screen.findByRole("button", { name: /后台安装中/ })).toBeDisabled();
  await act(async () => finishDownload());
  await waitFor(() => expect(mocks.restart).toHaveBeenCalledWith({ reload: false }));
  expect(screen.getByRole("button", { name: /正在重启服务/ })).toBeDisabled();
  expect(message.success).not.toHaveBeenCalled();
  expect(mocks.suppress).toHaveBeenCalledWith(true);
  await act(async () => { finishRestart(); await task; });
  expect(await screen.findByText("已启用")).toBeInTheDocument();
  expect(message.success).toHaveBeenCalledOnce();
  expect(mocks.suppress).toHaveBeenLastCalledWith(false);
});

const readyRAG = {
  overallStatus: "ready", ragDisabled: false,
  services: Object.fromEntries(["core", "lazyllm-doc-server", "lazyllm-parse-server", "lazyllm-parse-worker", "lazyllm-algo"]
    .map(name => [name, { status: "running" }])),
};

it("uses one post-restart read and clears uncertainty only when the installed RAG revision is active", async () => {
  mocks.install.mockResolvedValue({ ...installed, installedRevision: "target" });
  mocks.restart.mockImplementation(async () => {
    mocks.get.mockClear().mockResolvedValue([{ ...installed, installedRevision: "target" }]);
    return { ok: true, runtime: readyRAG };
  });
  const view = render(<MemoryRouter><RAGComponentProvider><PythonComponentDependencies /></RAGComponentProvider></MemoryRouter>);
  await begin();
  await waitFor(() => expect(mocks.suppress).toHaveBeenLastCalledWith(false));
  expect(mocks.get).toHaveBeenCalledOnce();
  expect(mocks.restart).toHaveBeenCalledOnce();
  expect(message.error).not.toHaveBeenCalled();
  expect(message.success).not.toHaveBeenCalled();
  expect(usePythonComponentTask.getState().phase).toBe("unconfirmed");
  expect(screen.queryByText("组件未完成启用")).not.toBeInTheDocument();
  view.unmount();
  mocks.get.mockResolvedValue([{ ...enabled, installedRevision: "old" }]);
  const stale = mount();
  await screen.findByRole("heading");
  expect(usePythonComponentTask.getState().phase).toBe("unconfirmed");
  stale.unmount();
  mocks.get.mockResolvedValue([{ ...enabled, installedRevision: "target" }]);
  mount();
  expect(await screen.findByText("已启用")).toBeVisible();
  await waitFor(() => expect(usePythonComponentTask.getState().phase).toBe("idle"));
  expect(mocks.restart).toHaveBeenCalledOnce();
});

it.each([
  ["ready", readyRAG, "target", "success"],
  ["old revision", readyRAG, "old", "unconfirmed"],
  ["disabled", { ...readyRAG, ragDisabled: true }, "target", "error"],
  ["missing parser", { ...readyRAG, services: {} }, "target", "unconfirmed"],
  ["missing snapshot", undefined, "target", "unconfirmed"],
])("checks the restart snapshot and RAG revision (%s)", async (_, runtime, installedRevision, phase) => {
  mocks.install.mockResolvedValue({ ...installed, installedRevision: "target" });
  mocks.restart.mockResolvedValue({ ok: true, runtime });
  mocks.get.mockResolvedValue([{ ...enabled, installedRevision }]);
  await act(async () => { await runPythonComponentTask("rag"); });
  expect(usePythonComponentTask.getState().phase).toBe(phase);
  expect(message.success).toHaveBeenCalledTimes(phase === "success" ? 1 : 0);
  expect(message.error).toHaveBeenCalledTimes(phase === "error" ? 1 : 0);
  expect(mocks.get).toHaveBeenCalledOnce();
});

it("never offers to restart an installation rejected by the runtime", async () => {
  mocks.install.mockImplementation(async () => {
    mocks.get.mockResolvedValue([installed]);
    throw { response: { data: { data: { reason: "component_state_unknown" } } } };
  });
  mount(); await begin();
  await waitFor(() => expect(usePythonComponentTask.getState().installFailed).toBe(true));
  expect(mocks.restart).not.toHaveBeenCalled();
  expect(usePythonComponentTask.getState().error).toContain("安装记录");
  expect(screen.queryByRole("button", { name: "重试启用组件" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "安装组件" })).toBeEnabled();
});

it("recovers from an unavailable status read after navigation without another installation or restart", async () => {
  mocks.install.mockResolvedValue({ ...installed, installedRevision: "target" });
  let finish!: () => void;
  mocks.restart.mockImplementation(() => new Promise(resolve => {
    finish = () => resolve({ ok: true, runtime: readyRAG });
  }));
  const view = mount(); await begin();
  await waitFor(() => expect(mocks.restart).toHaveBeenCalledOnce());
  view.unmount();
  mount();
  mocks.get.mockClear().mockRejectedValueOnce(new Error("offline"));
  await act(async () => finish());
  const refresh = await screen.findByRole("button", { name: "刷新状态" });
  expect(mocks.get).toHaveBeenCalledOnce();
  expect(message.success).not.toHaveBeenCalled();
  expect(message.error).not.toHaveBeenCalled();
  mocks.get.mockResolvedValue([{ ...enabled, installedRevision: "target" }]);
  fireEvent.click(refresh);
  expect(await screen.findByText("已启用")).toBeVisible();
  expect(mocks.get).toHaveBeenCalledTimes(2);
  expect(mocks.install).toHaveBeenCalledOnce();
  expect(mocks.restart).toHaveBeenCalledOnce();
});

it("clears only activation errors on a fresh matching status, preserving a failed restart", async () => {
  mocks.install.mockResolvedValue({ ...installed, installedRevision: "target" });
  mocks.restart.mockResolvedValue({ ok: true, runtime: { ...readyRAG, ragDisabled: true } });
  mocks.get.mockResolvedValue([{ ...installed, installedRevision: "target" }]);
  await act(async () => { await runPythonComponentTask("rag"); });
  expect(usePythonComponentTask.getState().error).toContain("未加载 RAG");
  mocks.get.mockResolvedValue([{ ...enabled, installedRevision: "target" }]);
  const view = mount();
  await screen.findByText("已启用");
  expect(usePythonComponentTask.getState().error).toBe("");
  view.unmount();
  mocks.restart.mockResolvedValue({ ok: false, reason: "failed", error: new Error("restart failed") });
  await act(async () => { await runPythonComponentTask("rag"); });
  mount();
  await screen.findByRole("heading");
  expect(usePythonComponentTask.getState().error).toBe("restart failed");
});

it("offers installation when a failed RAG probe leaves files, never a direct restart", async () => {
  mocks.install.mockImplementation(async () => {
    mocks.get.mockResolvedValue([installed]);
    throw { response: { data: { data: { reason: "component_target_verification_failed" } } } };
  });
  mount(); await begin();
  await waitFor(() => expect(usePythonComponentTask.getState().error).toContain("Python 依赖校验"));
  expect(screen.queryByRole("button", { name: "重试启用组件" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "安装组件" })).toBeEnabled();
  expect(mocks.restart).not.toHaveBeenCalled();
});

it("reports a download failure once and allows retry without restarting", async () => {
  mocks.install.mockRejectedValue(new Error("checksum mismatch"));
  mount(); await begin();
  await waitFor(() => expect(usePythonComponentTask.getState().phase).toBe("error"));
  expect(screen.getByRole("button", { name: "安装组件" })).toBeEnabled();
  expect(mocks.restart).not.toHaveBeenCalled();
  expect(message.error).toHaveBeenCalledOnce();
  expect(message.success).not.toHaveBeenCalled();
});

it("reports restart failure once and retries activation without downloading again", async () => {
  mocks.install.mockImplementation(async () => { mocks.get.mockResolvedValue([installed]); return installed; });
  mocks.restart.mockResolvedValueOnce({ ok: false, reason: "failed", error: new Error("restart timed out") });
  mount(); await begin();
  const retry = await screen.findByRole("button", { name: "重试启用组件" });
  expect(message.error).toHaveBeenCalledOnce();
  expect(message.success).not.toHaveBeenCalled();
  expect(mocks.suppress).toHaveBeenLastCalledWith(false);
  fireEvent.click(retry);
  await waitFor(() => expect(usePythonComponentTask.getState().phase).toBe("success"));
  expect(mocks.install).toHaveBeenCalledOnce();
  expect(mocks.restart).toHaveBeenCalledTimes(2);
});

it("does not announce success if restart returns before the component is active", async () => {
  mocks.get.mockResolvedValue([installed]);
  mocks.restart.mockResolvedValue({ ok: true });
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "重试启用组件" }));
  await waitFor(() => expect(usePythonComponentTask.getState().phase).toBe("error"));
  expect(message.success).not.toHaveBeenCalled();
  expect(message.error).toHaveBeenCalledOnce();
  expect(mocks.install).not.toHaveBeenCalled();
});

it("keeps cancellation explicit after dismissing the installation modal", async () => {
  mocks.install.mockImplementation((_id, signal) => new Promise((_resolve, reject) => {
    signal.addEventListener("abort", () => reject(new Error("cancelled")));
  }));
  mount(); await begin();
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  fireEvent.keyDown(document.body, { key: "Escape" });
  expect(mocks.install.mock.calls[0][1].aborted).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: "取消下载" }));
  await waitFor(() => expect(usePythonComponentTask.getState().phase).toBe("idle"));
  expect(mocks.install.mock.calls[0][1].aborted).toBe(true);
  expect(mocks.restart).not.toHaveBeenCalled();
  expect(message.error).not.toHaveBeenCalled();
});

it("shows an install link for an unavailable knowledge component", async () => {
  render(<MemoryRouter><RAGComponentProvider><RAGComponentNotice /></RAGComponentProvider></MemoryRouter>);
  expect(await screen.findByRole("link", { name: "安装组件" })).toHaveAttribute("href", "/settings?section=system_tools#python-rag-dependency");
});
it("does not allow installing when the configured source is missing", async () => {
  mocks.get.mockResolvedValue([{ ...missing, url: undefined }]);
  mount();
  fireEvent.click(await screen.findByRole("button", { name: "安装组件" }));
  expect(screen.getByRole("button", { name: /下载并安装/ })).toBeDisabled();
});
it("does not allow a duplicate download already running on the server", async () => {
  mocks.get.mockResolvedValue([{ ...missing, installing: true }]);
  mount();
  expect(await screen.findByRole("button", { name: "安装中" })).toBeDisabled();
  expect(mocks.install).not.toHaveBeenCalled();
});
