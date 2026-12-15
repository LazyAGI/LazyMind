import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { message } from "antd";
import { createRef } from "react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import ChatSelector, { type ChatSelectorImperativeProps } from ".";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}));
const requests = vi.hoisted(() => ({ list: vi.fn(), identity: "user-a" }));
vi.mock("@/components/auth", () => ({
  AUTH_USER_CHANGE_EVENT: "selector:user",
  AUTH_LOGOUT_EVENT: "selector:logout",
  AgentAppsAuth: { getSessionIdentity: () => requests.identity, getUserInfo: () => ({ role: "system-admin" }) },
}));
vi.mock("@/modules/chat/utils/request", () => ({
  KnowledgeBaseServiceApi: () => ({
    datasetServiceListDatasets: requests.list,
  }),
}));

describe("ChatSelector", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("reports why the selector cannot open instead of failing silently", () => {
    const ref = createRef<ChatSelectorImperativeProps>();
    const warning = vi.spyOn(message, "warning").mockImplementation(() => undefined as never);

    render(
      <MemoryRouter>
        <ChatSelector
          ref={ref}
          chatConfig={{}}
          disabled
          disabledReason="Knowledge unavailable"
        />
      </MemoryRouter>,
    );

    act(() => ref.current?.open(document.body));

    expect(warning).toHaveBeenCalledWith("Knowledge unavailable");
    expect(screen.queryByPlaceholderText("chat.searchKnowledge")).not.toBeInTheDocument();
  });
});

describe("ChatSelector model requirements", () => {
  it.each([
    { embeddingReady: false, multimodalEmbeddingReady: true },
    { embeddingReady: true, multimodalEmbeddingReady: false },
  ])("still blocks selection when required embedding is unavailable: %j", (readiness) => {
    const { container } = render(<MemoryRouter><ChatSelector chatConfig={{}} {...readiness} /></MemoryRouter>);
    expect(container.querySelector('[aria-disabled="true"]')).not.toBeNull();
    expect(screen.queryByPlaceholderText("chat.searchKnowledge")).not.toBeInTheDocument();
  });
});

describe("ChatSelector catalog paging", () => {
  afterEach(() => { requests.list.mockReset(); requests.identity = "user-a"; });

  const first = { dataset_id: "ds_first", display_name: "First", default_dataset: true };
  const last = { dataset_id: "ds_last", display_name: "Last", default_dataset: true };
  const page = (datasets: typeof first[], next_page_token = "") => ({ data: { datasets, next_page_token } });

  it("shows retained capabilities independent of the configured processing level", async () => {
    const capabilities = { read: true, search: false, retrieve: false };
    requests.list.mockResolvedValueOnce({ data: { datasets: [
      { ...first, processing_level: "parsed", capabilities: { ...capabilities, retrieve: true } },
      { ...last, capabilities },
      { dataset_id: "words", display_name: "Words", capabilities: { ...capabilities, search: true } },
      { dataset_id: "old", display_name: "Legacy" },
    ] } });
    render(<MemoryRouter><ChatSelector chatConfig={{ knowledgeBaseId: ["ds_first"] }} /></MemoryRouter>);
    fireEvent.click(screen.getByRole("button", { name: /common.loading/ }));
    expect(await screen.findByRole("button", { name: /^First\s*chat\.librarySemantic$/ })).toBeEnabled();
    expect(screen.getByRole("button", { name: /^Last\s*chat\.libraryRead$/ })).toBeEnabled();
    expect(screen.getByRole("button", { name: /^Words\s*chat\.libraryKeyword$/ })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Legacy" })).toBeEnabled();
  });

  it("follows page tokens and deduplicates overlapping pinned rows before applying defaults", async () => {
    const update = vi.fn();
    requests.list.mockResolvedValueOnce(page([first], "page-two")).mockResolvedValueOnce(page([first, last]));
    render(<MemoryRouter><ChatSelector chatConfig={{}} onChange={update} /></MemoryRouter>);
    await waitFor(() => expect(update).toHaveBeenCalledWith(["ds_first", "ds_last"], [], []));
    expect(update).toHaveBeenCalledTimes(1);
    expect(requests.list.mock.calls.map(([params]) => params)).toEqual([
      { pageSize: 100, pageToken: undefined }, { pageSize: 100, pageToken: "page-two" },
    ]);
  });

  it.each(["network", "cycle"])("fails closed and retries a partial catalog (%s)", async failure => {
    const update = vi.fn();
    requests.list.mockResolvedValueOnce(page([first], "next"));
    if (failure === "cycle") requests.list.mockResolvedValueOnce(page([last], "next"));
    else requests.list.mockRejectedValueOnce(new Error("offline"));
    render(<MemoryRouter><ChatSelector chatConfig={{ knowledgeBaseId: ["ds_last"] }} onChange={update} /></MemoryRouter>);
    const summary = screen.getByRole("button", { name: /common.loading/ });
    expect(summary).not.toHaveTextContent("ds_last");
    expect(summary.title).not.toContain("ds_last");
    fireEvent.click(summary);
    const retry = await screen.findByRole("button", { name: "common.retry" });
    expect(requests.list).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("button", { name: "chat.selectAll" })).toBeDisabled();
    expect(screen.queryByText("First")).toBeNull();
    requests.list.mockResolvedValueOnce(page([first], "next")).mockResolvedValueOnce(page([last]));
    fireEvent.click(retry);
    expect(await screen.findByRole("button", { name: "Last", pressed: true })).toBeEnabled();
    expect(summary).toHaveTextContent("Last");
    expect(update).not.toHaveBeenCalled();
  });

  it.each(["conversation", "account"])("discards late pages after changing %s", async scope => {
    const update = vi.fn();
    let finish!: (value: ReturnType<typeof page>) => void;
    requests.list.mockResolvedValueOnce(page([first], "next"))
      .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }))
      .mockResolvedValueOnce(page([last]));
    const ui = (sessionId: string) => <MemoryRouter><ChatSelector sessionId={sessionId} chatConfig={{}} onChange={update} /></MemoryRouter>;
    const view = render(ui("one"));
    await waitFor(() => expect(requests.list).toHaveBeenCalledTimes(2));
    if (scope === "conversation") view.rerender(ui("two"));
    else act(() => { requests.identity = "user-b"; window.dispatchEvent(new Event("selector:user")); });
    await waitFor(() => expect(update).toHaveBeenCalledWith(["ds_last"], [], []));
    expect(requests.list.mock.calls[1][1].signal.aborted).toBe(true);
    await act(async () => finish(page([first], "stale-page")));
    expect(update).toHaveBeenCalledTimes(1);
    expect(requests.list).toHaveBeenCalledTimes(3);
  });
});
