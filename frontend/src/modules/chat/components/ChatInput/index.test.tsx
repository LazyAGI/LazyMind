import { act, fireEvent, render as renderComponent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { getRuntimeMode } from "@/runtime/mode";
import {
  NEW_CHAT_MODEL_SELECTION_KEY,
  useModelSelectionStore,
  type ChatModelSelection,
  type ChatModelSelectionRequest,
} from "@/modules/chat/store/modelSelection";
import ChatInput from ".";
import { createRef, Profiler, useState, type ReactNode } from "react";
import { useChatInputStore, type ChatModeDraft } from "../../store/chatInput";
import { useChatMessageStore } from "../../store/chatMessage";
import { useWorkflowStore } from "../../store/workflowPanel";
import type { ChatFileList, ChatInputImperativeProps } from "./types";
import type { ChatMention } from "./MentionEditor";
import { listSkillLinkedWorkflows } from "@/modules/workflow/workflowDraftApi";
import { message } from "antd";
import { MemoryRouter } from "react-router-dom";

const render = (ui: ReactNode) => renderComponent(ui, { wrapper: MemoryRouter });

vi.mock("@/runtime/mode", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/runtime/mode")>()),
  getRuntimeMode: vi.fn(() => "local"),
}));

vi.mock("../SkillRecording", () => ({ default: () => null }));

const promptMocks = vi.hoisted(() => ({ polish: vi.fn() }));
const editorFocus = vi.hoisted(() => ({ atEnd: vi.fn(), draftWithoutMentions: vi.fn(), restoreMentionsOnValueChange: false }));
const rag = vi.hoisted(() => ({ availability: "ready" }));
const uploadCompletion = vi.hoisted(() => ({ deferred: false, finish: undefined as undefined | (() => void) }));
vi.mock("@/modules/modelProvider/contexts/RAGComponentContext", () => ({
  useRAGComponent: () => ({ availability: rag.availability }),
}));
afterEach(() => { rag.availability = "ready"; });
const datasets = vi.hoisted(() => ({ list: vi.fn(() => new Promise(() => undefined)) }));
vi.mock("@/modules/chat/utils/request", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/modules/chat/utils/request")>()),
  PromptServiceApi: () => ({ promptServicePolishPrompt: promptMocks.polish }),
  KnowledgeBaseServiceApi: () => ({
    datasetServiceListDatasets: datasets.list,
  }),
}));

vi.mock("@/modules/workflow/workflowDraftApi", () => ({
  listSkillLinkedWorkflows: vi.fn().mockResolvedValue({ workflows: [] }),
}));

vi.mock("react-i18next", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-i18next")>()),
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock("../ChatModelSelector", () => ({
  default: ({
    onSavingChange,
    disabled,
  }: {
    onSavingChange?: (saving: boolean) => void;
    disabled?: boolean;
  }) => (
    <>
      <button type="button" aria-label="model selection" disabled={disabled}>model selection</button>
      <button type="button" onClick={() => onSavingChange?.(true)}>
        begin model save
      </button>
      <button type="button" onClick={() => onSavingChange?.(false)}>
        finish model save
      </button>
    </>
  ),
}));

vi.mock("./MentionEditor", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  return {
    default: React.forwardRef(function MockMentionEditor(
      props: { value?: string; onSend?: () => void; initialMentions?: ChatMention[]; onMentionsChange?: (mentions: ChatMention[]) => void;
        runInBackground?: boolean; onEntryModeChange?: (mode: 'chat' | 'work', draft: { text: string; mentions: ChatMention[]; featuredSelection: { caseId: string } }) => void },
      ref,
    ) {
      React.useImperativeHandle(ref, () => ({ focus: vi.fn(), focusAtEnd: editorFocus.atEnd,
        selectWorkflow: async (workflow: { workflowRef: string; name: string }) => props.onMentionsChange?.([
          { mention_id: 'list-selection', type: 'workflow', resource_id: workflow.workflowRef, display_name: workflow.name },
        ]),
        selectSkill: async (skill: { skillId: string; name: string }) => props.onMentionsChange?.([
          { mention_id: 'list-selection', type: 'skill', resource_id: skill.skillId, display_name: skill.name },
        ]),
        getDraftWithoutMentions: (excluded: ChatMention[]) => editorFocus.draftWithoutMentions(excluded) ?? { text: props.value || '', mentions: props.initialMentions || [] },
        setPlainText: () => props.onMentionsChange?.([]) }));
      React.useEffect(() => { if (props.initialMentions?.length) props.onMentionsChange?.(props.initialMentions); }, []);
      React.useEffect(() => {
        if (editorFocus.restoreMentionsOnValueChange) props.onMentionsChange?.(props.initialMentions || []);
      }, [props.value]);
      return (
        <><textarea
          aria-label="message editor"
          onKeyDown={(event) => {
            if (event.key === "Enter") props.onSend?.();
          }}
        />
        <button onClick={() => props.onMentionsChange?.([])}>remove selected workflow</button>
        {props.onEntryModeChange && <button onClick={() => props.onEntryModeChange?.(props.runInBackground ? 'chat' : 'work', {
          text: 'Keep Chosen', mentions: [{ mention_id: 'chosen', type: 'skill', resource_id: 'chosen', display_name: 'Chosen', start: 5, end: 11 }],
          featuredSelection: { caseId: 'chosen-case' },
        })}>switch capability mode</button>}</>
      );
    }),
  };
});

vi.mock("../ImageUpload", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  return {
    allowedImageTypes: [".png"],
    allowedSpreadsheetTypes: [".csv", ".tsv", ".xls", ".xlsx"],
    allowedFileTypes: [".pdf", ".csv", ".tsv", ".xls", ".xlsx"],
    allowedTextTypes: [".txt"],
    allowedUploadTypes: [".png", ".pdf", ".csv", ".tsv", ".xls", ".xlsx", ".txt"],
    EXAMPLE_FILE_UID_PREFIX: "example-upload-",
    default: React.forwardRef(function MockImageUpload(props: {
      types: string[];
      max: number;
      listNum: number;
      updateFiles: (files: (File & { uid: string; uri: string })[]) => void;
      onBeforeAddFiles?: (incoming: File[], current: File[]) => { filesToAdd: File[]; clearFirst: boolean; toasts: string[] } | null;
      onFilesAdded?: (files: File[]) => void;
    }, ref) {
      const files = React.useRef<(File & { uid: string; uri: string })[]>([]);
      React.useImperativeHandle(ref, () => ({
        clear: () => { files.current = []; props.updateFiles([]); },
        getFiles: () => files.current,
        getUploadingCount: () => 0,
        openFileDialog: vi.fn(),
        removeFile: (uid: string) => {
          files.current = files.current.filter(file => file.uid !== uid);
          props.updateFiles(files.current);
        },
        uploadExampleFiles: async (incoming: File[], signal: AbortSignal) => {
          const examples = incoming.map(file => Object.assign(file, {
            uid: `example-upload-${file.name}`,
            uri: `/uploads/${file.name}`,
          }));
          files.current.push(...examples);
          props.updateFiles(files.current);
          signal.addEventListener("abort", () => {
            files.current = files.current.filter(file => !examples.includes(file));
            props.updateFiles(files.current);
          }, { once: true });
          return [];
        },
        uploadFiles: (incoming: File[]) => {
          const result = props.onBeforeAddFiles?.(incoming, files.current);
          if (result?.clearFirst) files.current = [];
          const accepted: File[] = [];
          for (const file of result?.filesToAdd ?? incoming) {
            if (files.current.length >= props.max) break;
            if (!props.types.some(type => file.name.toLowerCase().endsWith(type))) continue;
            if (file.type.startsWith("image/") && file.size > 5 * 1024 * 1024) continue;
            files.current.push(Object.assign(file, { uid: file.name, uri: `/uploads/${file.name}` }));
            accepted.push(file);
          }
          if (uploadCompletion.deferred) {
            const pending = files.current;
            accepted.forEach(file => { (file as File & { uri: string }).uri = ''; });
            uploadCompletion.finish = () => {
              pending.forEach(file => { file.uri = `/uploads/${file.name}`; });
              props.updateFiles(pending);
            };
          }
          props.updateFiles(files.current);
          if (accepted.length > 0) props.onFilesAdded?.(accepted);
        },
      }));
      return <>
        <span data-testid="upload-slots" data-max={props.max} data-count={props.listNum} />
        <button type="button" data-testid="attach-test-pdf" data-accept={props.types.join(",")}
        onClick={() => {
          const file = Object.assign(new File(["PDF"], "paper.pdf", { type: "application/pdf" }), {
            uid: "pdf-1", uri: "/uploads/paper.pdf",
          });
          files.current = [file];
          props.updateFiles([file]);
        }}>attach PDF</button>
      </>;
    }),
  };
});

vi.mock("../PromptModal", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  return {
    default: React.forwardRef(function MockPromptModal(_props, ref) {
      React.useImperativeHandle(ref, () => ({ onOpen: vi.fn() }));
      return null;
    }),
  };
});

vi.mock("../BatchChat", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  return {
    default: React.forwardRef(function MockBatchChat(_props, ref) {
      React.useImperativeHandle(ref, () => ({}));
      return null;
    }),
  };
});

vi.mock("../ShowChatFileList", () => ({
  default: ({ fileList, onRemove }: { fileList: ChatFileList[]; onRemove: (uid: string) => void }) => (
    <div aria-label="attachments">{fileList.map((file, index) => (
      <button key={index} onClick={() => onRemove(file.uid)}>{file.name}</button>
    ))}</div>
  ),
}));
const contextPreview = vi.hoisted(() => ({ build: null as null | (() => Record<string, any>) }));
vi.mock("./ContextUsageButton", () => ({ default: (props: { buildRequest: () => Record<string, any> }) => { contextPreview.build = props.buildRequest; return null; } }));
vi.mock("./LocalWorkspaceControl", () => ({
  default: ({ conversationId, onChange, onSavingChange }: { onSavingChange?: (saving: boolean) => void; conversationId?: string; onChange: (id: string | undefined, mode: "ask_as_needed" | "allow_all") => void }) => (
    <div data-testid="local-workspace-control">
      {conversationId ?? "draft"}
      <button onClick={() => onSavingChange?.(true)}>begin workspace save</button>
      <button onClick={() => onSavingChange?.(false)}>finish workspace save</button>
      <button type="button" onClick={() => onChange("grant-alpha", "allow_all")}>select workspace</button>
    </div>
  ),
}));
vi.mock("@/modules/memory/toolApi", () => ({
  listToolAssetsPage: vi.fn().mockImplementation(
    () => new Promise<never>(() => undefined),
  ),
  TOOL_AVAILABILITY_CHANGED_EVENT: "tool-availability-changed",
}));

describe("ChatInput model switch save lock", () => {
  beforeEach(() => {
    vi.mocked(getRuntimeMode).mockReturnValue("local");
    editorFocus.draftWithoutMentions.mockReset();
  });

  it("sends the selected example with the workflow after a retry, preserving a removed file", async () => {
    vi.stubGlobal("fetch", vi.fn()
      .mockResolvedValueOnce({ ok: true, blob: async () => new Blob(["first"], { type: "text/plain" }) })
      .mockResolvedValueOnce({ ok: false })
      .mockResolvedValueOnce({ ok: true, blob: async () => new Blob(["second"], { type: "text/plain" }) }));
    onTestFinished(() => { vi.unstubAllGlobals(); });
    const createObjectURL = URL.createObjectURL;
    const revokeObjectURL = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn(() => "blob:example");
    URL.revokeObjectURL = vi.fn();
    onTestFinished(() => { URL.createObjectURL = createObjectURL; URL.revokeObjectURL = revokeObjectURL; });

    const onSend = vi.fn();
    const binding: ChatMention = { mention_id: "example-writer", type: "workflow", resource_id: "builtin:writer-workflow", display_name: "AI Writer" };
    const attachments = [
      { name: "notes.txt", url: "/showcase-assets/notes.txt" },
      { name: "example.txt", url: "/showcase-assets/example.txt" },
    ];
    render(<ChatInput value="Run this example" onChange={vi.fn()} onSend={onSend} isChatContent runInBackground
      boundMentions={[binding]} showcaseAttachments={attachments} initialConversationSettings={{ enable_workflow: true }}
      showConversationConfig={false} showPromptSuggestions={false} />);

    expect(await screen.findByText("showcase.exampleAttachmentsFailed")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    expect(onSend).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "notes.txt" }));
    fireEvent.click(screen.getByRole("button", { name: "showcase.retryExampleAttachments" }));

    expect(await screen.findByRole("button", { name: "example.txt" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "notes.txt" })).not.toBeInTheDocument();
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(fetch).toHaveBeenLastCalledWith(attachments[1].url, { signal: expect.any(AbortSignal) });
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({
      mentions: [binding],
      referencedFiles: [{ input_type: "file", uri: "/uploads/example.txt", filename: "example.txt" }],
    })));
  });

  it("ignores a late example response from a previous task and clears only example files", async () => {
    let finishFirst!: (response: Response) => void;
    const loaded = { ok: true, blob: async () => new Blob(["example"], { type: "text/plain" }) } as Response;
    vi.stubGlobal("fetch", vi.fn()
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { finishFirst = resolve; }))
      .mockResolvedValueOnce(loaded));
    onTestFinished(() => { vi.unstubAllGlobals(); });
    const createObjectURL = URL.createObjectURL;
    const revokeObjectURL = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn(() => "blob:example");
    URL.revokeObjectURL = vi.fn();
    onTestFinished(() => { URL.createObjectURL = createObjectURL; URL.revokeObjectURL = revokeObjectURL; });

    const props = { value: "Example", onChange: vi.fn(), isChatContent: true, showConversationConfig: false, showPromptSuggestions: false };
    const first = [{ name: "old.txt", url: "/showcase-assets/old.txt" }];
    const second = [{ name: "new.txt", url: "/showcase-assets/new.txt" }];
    const view = render(<ChatInput {...props} showcaseAttachments={first} />);
    fireEvent.click(screen.getByTestId("attach-test-pdf"));
    view.rerender(<ChatInput {...props} showcaseAttachments={second} />);
    await screen.findByRole("button", { name: "new.txt" });
    await act(async () => finishFirst(loaded));
    expect(screen.queryByRole("button", { name: "old.txt" })).not.toBeInTheDocument();

    view.rerender(<ChatInput {...props} />);
    expect(screen.queryByRole("button", { name: "new.txt" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "paper.pdf" })).toBeInTheDocument();
  });

  it("previews the explainer prompt for a fresh draft, then uses only the saved conversation ID", () => {
    const props = { value: "Explain eigenvectors", onChange: vi.fn(), isChatContent: false, showConversationConfig: false };
    const view = render(<ChatInput {...props} launchAgentProfile="topic_explainer" />);
    expect(contextPreview.build?.()).toMatchObject({
      agent_profile: "topic_explainer",
      input: [{ input_type: "text", text: "Explain eigenvectors" }],
    });
    expect(contextPreview.build?.()).not.toHaveProperty("conversation_id");
    view.rerender(<ChatInput {...props} isChatContent sessionId="saved-explainer" launchAgentProfile="topic_explainer" />);
    expect(contextPreview.build?.()).toMatchObject({ conversation_id: "saved-explainer" });
    expect(contextPreview.build?.()).not.toHaveProperty("agent_profile");
    view.rerender(<ChatInput {...props} />);
    expect(contextPreview.build?.()).not.toHaveProperty("agent_profile");
  });

  it.each(['remove', 'send'])('does not restore an attachment after %s when an old uploader finishes another file', async action => {
    const sessionA = `review-removed-${action}-a`;
    const sessionB = `review-removed-${action}-b`;
    expect(useChatInputStore.getState().inputFiles[sessionA] ?? []).toEqual([]);
    uploadCompletion.deferred = true;
    onTestFinished(() => { uploadCompletion.deferred = false; uploadCompletion.finish = undefined; });
    const ref = createRef<ChatInputImperativeProps>();
    const onSend = vi.fn().mockResolvedValue(true);
    const props = { ref, onSend, value: 'draft', onChange: vi.fn(), isChatContent: true,
      showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} sessionId={sessionA} />);
    await act(async () => ref.current?.uploadFiles([new File(['first'], 'first.png', { type: 'image/png' })]));
    await act(async () => uploadCompletion.finish?.());
    await screen.findByRole('button', { name: 'first.png' });
    await act(async () => ref.current?.uploadFiles([new File(['late'], 'late.png', { type: 'image/png' })]));
    const finish = uploadCompletion.finish!;
    view.rerender(<ChatInput {...props} sessionId={sessionB} />);
    view.rerender(<ChatInput {...props} sessionId={sessionA} />);
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: action === 'remove' ? 'first.png' : 'chat.send' }));
    });
    if (action === 'send') {
      expect(onSend).toHaveBeenCalledWith(expect.objectContaining({
        referencedFiles: [{ input_type: 'image', uri: '/uploads/first.png', filename: 'first.png' }],
      }));
    }
    await waitFor(() => expect(useChatInputStore.getState().inputFiles[sessionA] ?? []).toEqual([]));
    await act(async () => finish());
    await screen.findByRole('button', { name: 'late.png' });
    expect(useChatInputStore.getState().inputFiles[sessionA].map(f => f.name)).toEqual(['late.png']);
    view.rerender(<ChatInput {...props} sessionId={sessionB} />);
    view.rerender(<ChatInput {...props} sessionId={sessionA} />);
    expect(screen.queryByRole('button', { name: 'first.png' })).not.toBeInTheDocument();
  });

  it.each([['image.png', 'rejected.pdf'], ['paper.pdf', 'rejected.png']])('preserves upload exclusion after restoring %s', async (original, rejected) => {
    const oldCreate = URL.createObjectURL;
    const oldRevoke = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn(() => 'blob:review-pdf');
    URL.revokeObjectURL = vi.fn();
    onTestFinished(() => { URL.createObjectURL = oldCreate; URL.revokeObjectURL = oldRevoke; });

    const ref = createRef<ChatInputImperativeProps>();
    const props = { ref, value: 'draft', onChange: vi.fn(), isChatContent: true,
      showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} sessionId="review-types-a" />);
    await act(async () => ref.current?.uploadFiles([new File(['original'], original)]));
    await screen.findByRole('button', { name: original });
    await act(async () => ref.current?.uploadFiles([new File(['rejected'], rejected)]));
    expect(screen.queryByRole('button', { name: rejected })).not.toBeInTheDocument();
    view.rerender(<ChatInput {...props} sessionId="review-types-b" />);
    view.rerender(<ChatInput {...props} sessionId="review-types-a" />);
    await act(async () => ref.current?.uploadFiles([new File(['rejected'], rejected)]));
    expect(screen.queryByRole('button', { name: rejected })).not.toBeInTheDocument();
    // A mixed incoming batch intentionally replaces existing files with documents.
    await act(async () => ref.current?.uploadFiles([new File(['image'], 'new.png'), new File(['PDF'], 'new.pdf')]));
    await screen.findByRole('button', { name: 'new.pdf' });
    expect(screen.queryByRole('button', { name: original })).not.toBeInTheDocument();
    expect(contextPreview.build?.().input).toEqual([
      { input_type: 'text', text: 'draft' },
      { input_type: 'file', uri: '/uploads/new.pdf', filename: 'new.pdf' },
    ]);
    view.rerender(<ChatInput {...props} sessionId="review-types-b" />);
    view.rerender(<ChatInput {...props} sessionId="review-types-a" />);
    expect(screen.queryByRole('button', { name: original })).not.toBeInTheDocument();
  });

  it.each(['conversation', 'welcome'])('restores the %s attachment draft after leaving the page', async kind => {
    const createObjectURL = URL.createObjectURL;
    const revokeObjectURL = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn(() => 'blob:draft-pdf');
    URL.revokeObjectURL = vi.fn();
    onTestFinished(() => { URL.createObjectURL = createObjectURL; URL.revokeObjectURL = revokeObjectURL; });
    const key = `attachment-${kind}`;
    const ref = createRef<ChatInputImperativeProps>();
    const onSend = vi.fn();
    const input = () => <ChatInput ref={ref} value="Summarize" onChange={vi.fn()} onSend={onSend}
      {...(kind === 'welcome' ? { draftKey: key } : { sessionId: key })}
      isChatContent showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />;
    const view = render(input());
    fireEvent.click(screen.getByTestId('attach-test-pdf'));
    await screen.findByRole('button', { name: 'paper.pdf' });
    view.unmount();
    await useChatInputStore.persist.rehydrate();
    const restored = render(input());
    expect(screen.getByRole('button', { name: 'paper.pdf' })).toBeInTheDocument();
    expect(screen.getByTestId('upload-slots')).toHaveAttribute('data-max', '2');
    expect(contextPreview.build?.().input).toContainEqual({ input_type: 'file', uri: '/uploads/paper.pdf', filename: 'paper.pdf' });
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({
      referencedFiles: [{ input_type: 'file', uri: '/uploads/paper.pdf', filename: 'paper.pdf' }],
    })));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'paper.pdf' })).not.toBeInTheDocument());
    restored.unmount();
    render(input());
    expect(screen.queryByRole('button', { name: 'paper.pdf' })).not.toBeInTheDocument();
  });

  it('isolates attachment-only drafts when switching conversations and remembers removal', async () => {
    const ref = createRef<ChatInputImperativeProps>();
    const props = { ref, value: '', onChange: vi.fn(), isChatContent: true,
      showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} sessionId="attachment-only-a" />);
    await act(async () => ref.current?.uploadFiles([new File(['image'], 'photo.png', { type: 'image/png' })]));
    await screen.findByRole('button', { name: 'photo.png' });
    view.rerender(<ChatInput {...props} sessionId="attachment-only-b" />);
    expect(screen.queryByRole('button', { name: 'photo.png' })).not.toBeInTheDocument();
    view.rerender(<ChatInput {...props} sessionId="attachment-only-a" />);
    expect(screen.getByRole('button', { name: 'photo.png' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'chat.send' })).toBeEnabled();
    fireEvent.click(screen.getByRole('button', { name: 'photo.png' }));
    view.rerender(<ChatInput {...props} sessionId="attachment-only-b" />);
    view.rerender(<ChatInput {...props} sessionId="attachment-only-a" />);
    expect(screen.queryByRole('button', { name: 'photo.png' })).not.toBeInTheDocument();
  });

  it('saves a late upload completion to its original conversation', async () => {
    uploadCompletion.deferred = true;
    onTestFinished(() => { uploadCompletion.deferred = false; uploadCompletion.finish = undefined; });
    useChatInputStore.getState().saveInputFiles('upload-in-progress', [{ id: 'upload:removed', name: 'removed.png',
      input: { input_type: 'image', uri: '/uploads/removed.png', filename: 'removed.png' } }]);
    const ref = createRef<ChatInputImperativeProps>();
    const props = { ref, value: '', onChange: vi.fn(), isChatContent: true,
      showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} sessionId="upload-in-progress" />);
    await act(async () => ref.current?.uploadFiles([new File(['image'], 'late.png', { type: 'image/png' })]));
    fireEvent.click(screen.getByRole('button', { name: 'removed.png' }));
    view.rerender(<ChatInput {...props} sessionId="other-conversation" />);
    await act(async () => uploadCompletion.finish?.());
    expect(screen.queryByRole('button', { name: 'late.png' })).not.toBeInTheDocument();
    view.rerender(<ChatInput {...props} sessionId="upload-in-progress" />);
    expect(screen.getByRole('button', { name: 'late.png' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'removed.png' })).not.toBeInTheDocument();
    expect(contextPreview.build?.().input).toContainEqual({ input_type: 'image', uri: '/uploads/late.png', filename: 'late.png' });
  });

  it('keeps two conversations with text and same-named image attachments independent', async () => {
    const store = useChatInputStore.getState();
    store.saveInputContent('two-drafts-a', 'draft A');
    store.saveInputContent('two-drafts-b', 'draft B');
    const ref = createRef<ChatInputImperativeProps>();
    const input = (sessionId: string) => <ChatInput ref={ref} sessionId={sessionId}
      value={store.getInputContent(sessionId)} onChange={vi.fn()} isChatContent
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />;
    const view = render(input('two-drafts-a'));
    await act(async () => ref.current?.uploadFiles([new File(['A'], 'image.png', { type: 'image/png' })]));
    await screen.findByRole('button', { name: 'image.png' });
    view.rerender(input('two-drafts-b'));
    expect(screen.queryByRole('button', { name: 'image.png' })).not.toBeInTheDocument();
    await act(async () => ref.current?.uploadFiles([new File(['B'], 'image.png', { type: 'image/png' })]));
    await screen.findByRole('button', { name: 'image.png' });
    for (const id of ['two-drafts-a', 'two-drafts-b', 'two-drafts-a']) {
      view.rerender(input(id));
      expect(within(screen.getByLabelText('attachments')).getAllByRole('button')).toHaveLength(1);
      expect(contextPreview.build?.().input).toContainEqual({ input_type: 'image', uri: '/uploads/image.png', filename: 'image.png' });
    }
    fireEvent.click(screen.getByRole('button', { name: 'image.png' }));
    view.rerender(input('two-drafts-b'));
    expect(screen.getByRole('button', { name: 'image.png' })).toBeInTheDocument();
    expect(store.getInputContent('two-drafts-a')).toBe('draft A');
    expect(store.getInputContent('two-drafts-b')).toBe('draft B');
    view.rerender(input('two-drafts-a'));
    expect(screen.queryByRole('button', { name: 'image.png' })).not.toBeInTheDocument();
  });

  it('preserves sendable late uploads after returning to the same conversation', async () => {
    uploadCompletion.deferred = true;
    onTestFinished(() => { uploadCompletion.deferred = false; uploadCompletion.finish = undefined; });
    const ref = createRef<ChatInputImperativeProps>();
    const onSend = vi.fn();
    const props = { ref, onSend, value: 'draft', onChange: vi.fn(), isChatContent: true,
      showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} sessionId="review-return-a" />);
    await act(async () => ref.current?.uploadFiles([new File(['A'], 'late.png', { type: 'image/png' })]));
    const finish = uploadCompletion.finish!;
    view.rerender(<ChatInput {...props} sessionId="review-return-b" />);
    view.rerender(<ChatInput {...props} sessionId="review-return-a" />);
    uploadCompletion.deferred = false;
    await act(async () => ref.current?.uploadFiles([new File(['B'], 'current.png', { type: 'image/png' })]));
    await screen.findByRole('button', { name: 'current.png' });
    await act(async () => finish());
    await screen.findByRole('button', { name: 'late.png' });
    expect(contextPreview.build?.().input).toContainEqual({ input_type: 'image', uri: '/uploads/late.png', filename: 'late.png' });
    expect(contextPreview.build?.().input).toContainEqual({ input_type: 'image', uri: '/uploads/current.png', filename: 'current.png' });
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ referencedFiles: expect.arrayContaining([
      { input_type: 'image', uri: '/uploads/late.png', filename: 'late.png' },
      { input_type: 'image', uri: '/uploads/current.png', filename: 'current.png' },
    ]) })));
  });

  it("warns about missing visual understanding only when an image attachment is added", async () => {
    const warning = vi.spyOn(message, "warning").mockImplementation(() => undefined as never);
    const ref = createRef<ChatInputImperativeProps>();
    const createObjectURL = URL.createObjectURL;
    const revokeObjectURL = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn(() => "blob:notes");
    URL.revokeObjectURL = vi.fn();
    try {
      const view = render(<ChatInput ref={ref} value="" onChange={vi.fn()} isChatContent={false}
        vlmReady={false} showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);

      await act(async () => ref.current?.uploadFiles([new File(["PDF"], "notes.pdf", { type: "application/pdf" })]));
      expect(warning).not.toHaveBeenCalledWith("chat.vlmNotReadyWarning");

      await act(async () => ref.current?.clearFiles());
      await act(async () => ref.current?.uploadFiles([new File([new Uint8Array(5 * 1024 * 1024 + 1)], "large.png", { type: "image/png" })]));
      expect(warning).not.toHaveBeenCalledWith("chat.vlmNotReadyWarning");

      await act(async () => ref.current?.clearFiles());
      await act(async () => ref.current?.uploadFiles([new File(["image"], "photo.png", { type: "image/png" })]));
      expect(warning).toHaveBeenCalledWith("chat.vlmNotReadyWarning");

      await act(async () => ref.current?.clearFiles());
      warning.mockClear();
      view.rerender(<ChatInput ref={ref} value="" onChange={vi.fn()} isChatContent={false}
        vlmReady={true} showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
      await act(async () => ref.current?.uploadFiles([new File(["image"], "ready.png", { type: "image/png" })]));
      expect(warning).not.toHaveBeenCalledWith("chat.vlmNotReadyWarning");
    } finally {
      warning.mockRestore();
      URL.createObjectURL = createObjectURL;
      URL.revokeObjectURL = revokeObjectURL;
    }
  });

  it.each([
    ["waiting", false, false],
    ["active", false, true],
    ["waiting", true, true],
  ] as const)("model recovery for workflow %s, auto running %s", (status, autoRunning, blocked) => {
    useWorkflowStore.setState({ sessionByConversation: { "model-recovery": {
      session_id: "waiting-flow", conversation_id: "model-recovery", controller_host: "lazymind",
      workflow_id: "workflow", workflow_mode: "dynamic", status, current_step_id: "step", created_at: "", updated_at: "",
    } }, autoRunningByConversation: { "model-recovery": autoRunning } });
    onTestFinished(() => useWorkflowStore.setState({ sessionByConversation: {}, autoRunningByConversation: {} }));
    render(<ChatInput value="继续" onChange={vi.fn()} sessionId="model-recovery" isChatContent
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false}
      showSkillDeposit={false} showThinkingDepth={false} />);
    if (blocked) expect(screen.getByRole("button", { name: "model selection" })).toBeDisabled();
    else expect(screen.getByRole("button", { name: "model selection" })).toBeEnabled();
  });

  it.each([
    ["cloud", true, true, false],
    ["local", true, true, true],
    ["desktop", true, true, true],
    ["cloud", false, true, false],
    ["local", false, true, false],
    ["desktop", false, true, false],
    ["cloud", true, false, false],
    ["local", true, false, false],
    ["desktop", true, false, false],
  ] as const)("workspace visibility: %s, task=%s, allowed=%s → %s", (runtime, runInBackground, allowLocalWorkspace, visible) => {
    vi.mocked(getRuntimeMode).mockReturnValue(runtime);
    const { container } = render(<ChatInput value="" onChange={vi.fn()} isChatContent
      runInBackground={runInBackground} allowLocalWorkspace={allowLocalWorkspace}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);

    expect(Boolean(screen.queryByTestId("local-workspace-control"))).toBe(visible);
    expect(Boolean(container.querySelector(".chat-input-environment"))).toBe(visible);
    expect(container.querySelector(".chat-input-surface")?.classList.contains("has-environment")).toBe(visible);
  });

  it('keeps an existing conversation draft separate when opening a new chat in another mode', () => {
    const rects = vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([{}] as unknown as DOMRectList);
    try {
      useChatInputStore.getState().saveInputContent('__new_chat__', 'Independent welcome draft');
      render(<ChatInput value='Keep historical draft' onChange={vi.fn()} isChatContent sessionId='draft-source' runInBackground
        showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
      window.dispatchEvent(new CustomEvent('lazymind:chat-capture-mode-draft', { detail: { runInBackground: false } }));
      expect(useChatInputStore.getState().modeDraft).toBeUndefined();
      expect(useChatInputStore.getState().getInputContent('__new_chat__')).toBe('Independent welcome draft');
    } finally { rects.mockRestore(); useChatInputStore.getState().clearInputContent('__new_chat__'); }
  });

  it('omits the selected template capability from a manually transferred welcome draft', () => {
    const rects = vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([{}] as unknown as DOMRectList);
    const binding = { mention_id: 'featured:chosen', type: 'workflow' as const, resource_id: 'builtin:chosen', display_name: 'Chosen' };
    editorFocus.draftWithoutMentions.mockReturnValueOnce({ text: 'Keep ', mentions: [] });
    try {
      render(<ChatInput value='Keep Chosen' onChange={vi.fn()} isChatContent={false} runInBackground boundMentions={[binding]}
        showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
      window.dispatchEvent(new CustomEvent('lazymind:chat-capture-mode-draft', { detail: { runInBackground: false } }));
      expect(editorFocus.draftWithoutMentions).toHaveBeenCalledWith([binding]);
      expect(useChatInputStore.getState().modeDraft).toEqual({ text: 'Keep ', mentions: [], files: [] });
    } finally {
      rects.mockRestore();
      useChatInputStore.getState().setModeDraft();
      useChatInputStore.getState().clearInputContent('__new_chat__');
    }
  });

  it('does not persist the old capability label when the restored editor reports its mentions', async () => {
    vi.useFakeTimers();
    editorFocus.restoreMentionsOnValueChange = true;
    const rects = vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([{}] as unknown as DOMRectList);
    onTestFinished(() => {
      editorFocus.restoreMentionsOnValueChange = false;
      rects.mockRestore();
      useChatInputStore.getState().clearInputContent('__new_chat__');
      useChatInputStore.getState().setModeDraft();
      vi.useRealTimers();
    });
    const binding = { mention_id: 'chosen', type: 'workflow' as const, resource_id: 'builtin:chosen', display_name: 'Chosen', start: 0, end: 6 };
    useChatInputStore.getState().saveInputContent('__new_chat__', 'Chosen', [binding]);
    const props = { onChange: vi.fn(), isChatContent: false, draftKey: '__new_chat__', showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} value='Chosen' runInBackground boundMentions={[binding]} />);
    editorFocus.draftWithoutMentions.mockReturnValueOnce({ text: '', mentions: [] });
    act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-capture-mode-draft', { detail: { runInBackground: false } })));
    const draft = useChatInputStore.getState().modeDraft!;
    expect(draft.text).toBe('');
    // The real editor reports restored mentions in a child passive effect.
    view.rerender(<ChatInput {...props} value={draft.text} transferredDraft={draft} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(600); });
    expect(useChatInputStore.getState().getInputContent('__new_chat__')).toBe('');
    expect(useChatInputStore.getState().getInputMentions('__new_chat__')).toEqual([]);
  });

  it('focuses the end once for each transferred draft without moving it during subsequent typing', async () => {
    editorFocus.atEnd.mockClear();
    const props = { value: '', onChange: vi.fn(), isChatContent: false, showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} />);
    expect(editorFocus.atEnd).not.toHaveBeenCalled();
    const draft = { mentions: [], files: [], featuredSelection: { caseId: 'chosen-case' } };
    view.rerender(<ChatInput {...props} value='Chosen' runInBackground transferredDraft={draft} />);
    await waitFor(() => expect(editorFocus.atEnd).toHaveBeenCalledTimes(1));
    view.rerender(<ChatInput {...props} value='Chosen Continue writing' runInBackground transferredDraft={draft} />);
    expect(editorFocus.atEnd).toHaveBeenCalledTimes(1);
    view.rerender(<ChatInput {...props} value='Another capability' transferredDraft={{ ...draft }} />);
    await waitFor(() => expect(editorFocus.atEnd).toHaveBeenCalledTimes(2));
  });

  it.each([false, true])('transfers the chosen capability and attachments to the other entry from task mode %s', async runInBackground => {
    const ref = createRef<ChatInputImperativeProps>();
    const onSend = vi.fn();
    const selected = vi.fn();
    window.addEventListener('lazymind:chat-select-conversation', selected);
    onTestFinished(() => {
      window.removeEventListener('lazymind:chat-select-conversation', selected);
      useChatInputStore.getState().setModeDraft();
      useChatInputStore.getState().clearInputContent('__new_chat__');
    });
    render(<ChatInput ref={ref} value='Keep /' onChange={vi.fn()} onSend={onSend} isChatContent sessionId='source-conversation'
      runInBackground={runInBackground} showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
    await act(async () => ref.current?.uploadFiles([new File(['test'], 'photo.png', { type: 'image/png' })]));
    await screen.findByRole('button', { name: 'photo.png' });
    fireEvent.click(screen.getByRole('button', { name: 'switch capability mode' }));
    expect(useChatInputStore.getState().modeDraft).toMatchObject({
      text: 'Keep Chosen', featuredSelection: { caseId: 'chosen-case' },
      mentions: [expect.objectContaining({ resource_id: 'chosen', start: 5, end: 11 })],
      files: [expect.objectContaining({ id: 'upload:photo.png', input: { input_type: 'image', uri: '/uploads/photo.png', filename: 'photo.png' } })],
    });
    expect(useChatInputStore.getState().getInputMentions('__new_chat__')).toEqual([expect.objectContaining({ resource_id: 'chosen' })]);
    expect(selected).toHaveBeenCalledOnce();
    expect(selected.mock.calls[0][0].detail).toEqual({ conversationId: '', runInBackground: !runInBackground, source: 'mention' });
    expect(onSend).not.toHaveBeenCalled();
  });

  it('keeps uploads unique and removable across repeated welcome mode switches', async () => {
    const rects = vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([{}] as unknown as DOMRectList);
    const ref = createRef<ChatInputImperativeProps>();
    let runInBackground = false;
    const input = (draft?: ChatModeDraft) => <ChatInput ref={ref} value="Summarize" onChange={vi.fn()}
      isChatContent={false} runInBackground={runInBackground}
      transferredDraft={draft} conversationFiles={draft?.files}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />;
    try {
      const view = render(input());
      await act(async () => ref.current?.uploadFiles([new File(['test'], 'photo.png', { type: 'image/png' })]));
      const attachments = () => within(screen.getByLabelText('attachments')).queryAllByRole('button');
      await waitFor(() => expect(attachments()).toHaveLength(1));
      for (let index = 0; index < 4; index++) {
        runInBackground = !runInBackground;
        fireEvent(window, new CustomEvent('lazymind:chat-capture-mode-draft', { detail: { runInBackground } }));
        const draft = useChatInputStore.getState().modeDraft;
        expect(draft?.files).toHaveLength(1);
        view.rerender(input(draft));
        expect(attachments()).toHaveLength(1);
        // The uploader still owns one local file and must retain its full capacity.
        expect(screen.getByTestId('upload-slots')).toHaveAttribute('data-max', '3');
      }
      expect(contextPreview.build?.().input).toEqual([
        expect.objectContaining({ input_type: 'text' }),
        { input_type: 'image', uri: '/uploads/photo.png', filename: 'photo.png' },
      ]);
      fireEvent.click(attachments()[0]);
      await waitFor(() => expect(attachments()).toHaveLength(0));
      runInBackground = !runInBackground;
      fireEvent(window, new CustomEvent('lazymind:chat-capture-mode-draft', { detail: { runInBackground } }));
      const draft = useChatInputStore.getState().modeDraft;
      expect(draft?.files).toEqual([]);
      view.rerender(input(draft));
      expect(attachments()).toHaveLength(0);
      fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
      await waitFor(() => expect(useChatMessageStore.getState().pendingMessage).toMatchObject({ referencedFiles: [] }));
    } finally {
      rects.mockRestore();
      act(() => { useChatInputStore.getState().setModeDraft(); useChatMessageStore.getState().clearPendingMessage(); });
    }
  });

  it('captures uploaded files as soon as the attachment is committed', async () => {
    const rects = vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue([{}] as unknown as DOMRectList);
    const ref = createRef<ChatInputImperativeProps>();
    const captured: ChatModeDraft[] = [];
    try {
      render(<Profiler id="composer" onRender={() => {
        // A synchronous mode switch can happen after the DOM commits but before
        // passive effects run, just as the async upload finishes in CI.
        if (captured.length || !screen.queryByRole('button', { name: 'photo.png' })) return;
        const detail: { runInBackground: boolean; draft?: ChatModeDraft } = { runInBackground: true };
        window.dispatchEvent(new CustomEvent('lazymind:chat-capture-mode-draft', { detail }));
        if (detail.draft) captured.push(detail.draft);
      }}>
        <ChatInput ref={ref} value="Summarize" onChange={vi.fn()} isChatContent={false}
          runInBackground={false} showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />
      </Profiler>);
      await act(async () => ref.current?.uploadFiles([new File(['test'], 'photo.png', { type: 'image/png' })]));
      await waitFor(() => expect(captured.length).toBeGreaterThan(0));
      for (const draft of captured) {
        expect(draft.files).toEqual([expect.objectContaining({
          id: 'upload:photo.png', input: { input_type: 'image', uri: '/uploads/photo.png', filename: 'photo.png' },
        })]);
      }
    } finally {
      rects.mockRestore();
      act(() => useChatInputStore.getState().setModeDraft());
    }
  });

  it('counts only restored-only uploads against new upload slots', async () => {
    const ref = createRef<ChatInputImperativeProps>();
    const draft = { text: 'Summarize', mentions: [], files: [{ id: 'upload:old', name: 'old.png', input: {
      input_type: 'image' as const, uri: '/uploads/old.png', filename: 'old.png',
    } }] };
    render(<ChatInput ref={ref} value={draft.text} onChange={vi.fn()} isChatContent={false}
      transferredDraft={draft} conversationFiles={draft.files}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
    expect(screen.getByTestId('upload-slots')).toHaveAttribute('data-max', '2');
    await act(async () => ref.current?.uploadFiles([new File(['test'], 'new.png', { type: 'image/png' })]));
    await waitFor(() => expect(within(screen.getByLabelText('attachments')).getAllByRole('button')).toHaveLength(2));
    // The restored file has already reduced max; it must not also count as local.
    expect(screen.getByTestId('upload-slots')).toHaveAttribute('data-count', '1');
    expect(screen.getByTestId('upload-slots')).toHaveAttribute('data-max', '2');
    await act(async () => ref.current?.uploadFiles([new File(['test'], 'other.png', { type: 'image/png' })]));
    await waitFor(() => expect(within(screen.getByLabelText('attachments')).getAllByRole('button')).toHaveLength(3));
    fireEvent.click(screen.getByRole('button', { name: 'old.png' }));
    expect(within(screen.getByLabelText('attachments')).getAllByRole('button')).toHaveLength(2);
    expect(screen.getByTestId('upload-slots')).toHaveAttribute('data-max', '3');
    expect(contextPreview.build?.().input).toHaveLength(3);
  });

  it('sends an uploaded image with Enter when there is no text', async () => {
    const ref = createRef<ChatInputImperativeProps>();
    const onSend = vi.fn();
    render(<ChatInput ref={ref} value="" onChange={vi.fn()} isChatContent onSend={onSend}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
    expect(screen.getByRole('button', { name: 'chat.send' })).toBeDisabled();
    await act(async () => ref.current?.uploadFiles([new File(['test'], 'photo.png', { type: 'image/png' })]));
    await waitFor(() => expect(screen.getByRole('button', { name: 'chat.send' })).toBeEnabled());
    fireEvent.keyDown(screen.getByRole('textbox', { name: 'message editor' }), { key: 'Enter' });
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({
      text: '',
      referencedFiles: [expect.objectContaining({ input_type: 'image', uri: '/uploads/photo.png' })],
    })));
  });

  it('adapts a restored current-conversation file identically for preview and send', async () => {
    const mention = { mention_id: 'file-chip', type: 'file' as const, resource_id: 'history:h1:0', display_name: 'report.pdf', start: 0, end: 10 };
    useChatInputStore.getState().saveInputContent('file-conversation', 'report.pdf 总结', [mention]);
    const input = { input_type: 'file' as const, uri: '/uploads/report.pdf', filename: 'report.pdf' };
    const onSend = vi.fn();
    render(<ChatInput value='report.pdf 总结' onChange={vi.fn()} isChatContent sessionId='file-conversation'
      onSend={onSend} conversationFiles={[{ id: mention.resource_id, name: mention.display_name, input }]}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
    expect(contextPreview.build?.()).toMatchObject({ mentions: [], input: [expect.objectContaining({ input_type: 'text' }), input] });
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ mentions: [], referencedFiles: [input] })));
  });

  afterEach(() => {
    vi.clearAllMocks();
    useModelSelectionStore.getState().resetForNewChat();
  });

  it("accepts and sends PDF attachments without RAG while leaving knowledge search disabled", async () => {
    const createObjectURL = URL.createObjectURL;
    const revokeObjectURL = URL.revokeObjectURL;
    URL.createObjectURL = vi.fn(() => "blob:test-pdf");
    URL.revokeObjectURL = vi.fn();
    onTestFinished(() => {
      URL.createObjectURL = createObjectURL;
      URL.revokeObjectURL = revokeObjectURL;
    });
    rag.availability = "missing";
    const onSend = vi.fn();
    render(<ChatInput value="Read this PDF" onChange={vi.fn()} onSend={onSend} isChatContent />);
    const upload = screen.getByTestId("attach-test-pdf");
    expect(upload).toHaveAttribute("data-accept", expect.stringContaining(".pdf"));
    fireEvent.click(upload);
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({
      fileList: [expect.objectContaining({ name: "paper.pdf" })],
      files: [expect.objectContaining({ name: "paper.pdf" })],
      chatConfigSnapshot: expect.objectContaining({ knowledgeBaseId: [] }),
    })));
  });

  it("does not mount workspace polling for document previews", () => {
    const props = { value: "", onChange: vi.fn(), isChatContent: true, sessionId: "pdf-preview", runInBackground: true };
    const view = render(<ChatInput {...props} allowLocalWorkspace={false} />);
    expect(screen.queryByTestId("local-workspace-control")).not.toBeInTheDocument();
    view.rerender(<ChatInput {...props} sessionId="conversation-1" />);
    expect(screen.getByTestId("local-workspace-control")).toBeInTheDocument();
  });

  it("blocks button, keyboard, and send handling until the workspace PUT settles", async () => {
    const onSend = vi.fn();
    const onSkillDeposit = vi.fn();
    render(
      <ChatInput
        value="hello"
        onChange={vi.fn()}
        onSend={onSend}
        isChatContent
        sessionId="conversation-1"
        runInBackground
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        skillDepositStats={{ userTurns: 3, toolCallTurns: 8 }}
        onSkillDeposit={onSkillDeposit}
        showThinkingDepth={false}
      />,
    );

    const sendButton = screen.getByRole("button", { name: "chat.send" });
    fireEvent.click(screen.getByRole("button", { name: "chat.addResource" }));
    const skillDepositButton = screen.getByRole("button", {
      name: /chat\.skillDeposit/,
    });
    expect(sendButton).toBeEnabled();
    expect(skillDepositButton).toHaveAttribute("aria-disabled", "false");

    fireEvent.click(screen.getByRole("button", { name: "begin workspace save" }));
    expect(sendButton).toBeDisabled();
    expect(skillDepositButton).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(sendButton);
    fireEvent.click(skillDepositButton);
    fireEvent.keyDown(screen.getByRole("textbox", { name: "message editor" }), {
      key: "Enter",
    });
    expect(onSend).not.toHaveBeenCalled();
    expect(onSkillDeposit).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "finish workspace save" }));
    expect(sendButton).toBeEnabled();
    expect(skillDepositButton).toHaveAttribute("aria-disabled", "false");
    fireEvent.click(sendButton);
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
  });

  it("blocks button, keyboard, and send handling until the model PATCH settles", async () => {
    const onSend = vi.fn();
    const onSkillDeposit = vi.fn();
    render(
      <ChatInput
        value="hello"
        onChange={vi.fn()}
        onSend={onSend}
        isChatContent
        sessionId="conversation-1"
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        skillDepositStats={{ userTurns: 3, toolCallTurns: 8 }}
        onSkillDeposit={onSkillDeposit}
        showThinkingDepth={false}
      />,
    );

    const sendButton = screen.getByRole("button", { name: "chat.send" });
    fireEvent.click(screen.getByRole("button", { name: "chat.addResource" }));
    const skillDepositButton = screen.getByRole("button", {
      name: /chat\.skillDeposit/,
    });
    expect(sendButton).toBeEnabled();
    expect(skillDepositButton).toHaveAttribute("aria-disabled", "false");

    fireEvent.click(screen.getByRole("button", { name: "begin model save" }));
    expect(sendButton).toBeDisabled();
    expect(skillDepositButton).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(sendButton);
    fireEvent.click(skillDepositButton);
    fireEvent.keyDown(screen.getByRole("textbox", { name: "message editor" }), {
      key: "Enter",
    });
    expect(onSend).not.toHaveBeenCalled();
    expect(onSkillDeposit).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "finish model save" }));
    expect(sendButton).toBeEnabled();
    expect(skillDepositButton).toHaveAttribute("aria-disabled", "false");
    fireEvent.click(sendButton);
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
  });

  it.each<{
    label: string;
    stored: ChatModelSelection;
    expected: ChatModelSelectionRequest;
  }>([
    {
      label: "fixed",
      stored: { mode: "fixed", model_id: "model-1", version: 0 },
      expected: { mode: "fixed", model_id: "model-1" },
    },
    {
      label: "Auto",
      stored: { mode: "auto", version: 0 },
      expected: { mode: "auto" },
    },
  ])(
    "reads the latest $label selection from the new-chat store when sending",
    async ({ stored, expected }) => {
      useModelSelectionStore
        .getState()
        .setSelection(NEW_CHAT_MODEL_SELECTION_KEY, stored);
      const onSend = vi.fn();

      render(
        <ChatInput
          value="hello"
          onChange={vi.fn()}
          onSend={onSend}
          isChatContent
          showConversationConfig={false}
          showHistoryButton={false}
          showPromptSuggestions={false}
          showSkillDeposit={false}
          showThinkingDepth={false}
        />,
      );

      fireEvent.click(screen.getByRole("button", { name: "chat.send" }));

      await waitFor(() => expect(onSend).toHaveBeenCalledWith(
        expect.objectContaining({ initial_model_selection: expected }),
      ));
    },
  );

  it("does not expose side chat as a persistent input action", () => {
    render(
      <ChatInput
        value=""
        onChange={vi.fn()}
        isChatContent
        isStreaming
        disabled
        disabledReason="main workflow is busy"
        sessionId="conversation-1"
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        showSkillDeposit={false}
        showThinkingDepth={false}
      />,
    );

    expect(
      screen.queryByRole("button", { name: "chat.sideChat.open" }),
    ).not.toBeInTheDocument();
  });

  it("queues keyboard input while a response is streaming", async () => {
    const onSend = vi.fn().mockResolvedValue(true);
    render(
      <ChatInput
        value="adjust the direction"
        onChange={vi.fn()}
        onSend={onSend}
        onStopGeneration={vi.fn()}
        isChatContent
        isStreaming
        sessionId="conversation-1"
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        showSkillDeposit={false}
        showThinkingDepth={false}
      />,
    );

    fireEvent.keyDown(screen.getByRole("textbox", { name: "message editor" }), { key: "Enter" });
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(
      expect.objectContaining({ text: "adjust the direction" }),
    ));
    expect(screen.getByRole("button", { name: "chat.send" })).toBeInTheDocument();
  });

  it("switches the streaming action between stop and send with the draft", () => {
    const props = {
      onChange: vi.fn(),
      onSend: vi.fn(),
      onStopGeneration: vi.fn(),
      isChatContent: true,
      isStreaming: true,
      sessionId: "conversation-1",
      showConversationConfig: false,
      showHistoryButton: false,
      showPromptSuggestions: false,
      showSkillDeposit: false,
      showThinkingDepth: false,
    };
    const { rerender } = render(<ChatInput {...props} value="" />);

    expect(screen.getByRole("button", { name: "chat.stopGenerate" })).toBeInTheDocument();

    rerender(<ChatInput {...props} value="guide this answer" />);
    expect(screen.getByRole("button", { name: "chat.send" })).toBeInTheDocument();

    rerender(<ChatInput {...props} value="" />);
    expect(screen.getByRole("button", { name: "chat.stopGenerate" })).toBeInTheDocument();
  });

  it("keeps the draft when queue submission is refused", async () => {
    const onChange = vi.fn();
    render(
      <ChatInput
        value="keep this draft"
        onChange={onChange}
        onSend={vi.fn().mockResolvedValue(false)}
        isChatContent
        isStreaming
        sessionId="conversation-1"
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        showSkillDeposit={false}
        showThinkingDepth={false}
      />,
    );
    onChange.mockClear();
    fireEvent.keyDown(screen.getByRole("textbox", { name: "message editor" }), { key: "Enter" });
    await act(async () => { await Promise.resolve(); });
    expect(onChange).not.toHaveBeenCalledWith("");
  });

  it.each([false, true])('keeps stop clickable regardless of send readiness (streaming: %s)', (isStreaming) => {
    const onStopGeneration = vi.fn();
    const { rerender } = render(<ChatInput value="" onChange={vi.fn()} isChatContent
      isStreaming={isStreaming} canStopGeneration onStopGeneration={onStopGeneration} disabled
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false}
      showSkillDeposit={false} showThinkingDepth={false} />);
    const stop = screen.getByRole('button', { name: 'chat.stopGenerate' });
    expect(stop).toBeEnabled();
    fireEvent.click(stop);
    expect(onStopGeneration).toHaveBeenCalledOnce();
    rerender(<ChatInput value="" onChange={vi.fn()} isChatContent canStopGeneration={false}
      onStopGeneration={onStopGeneration} disabled showConversationConfig={false}
      showHistoryButton={false} showPromptSuggestions={false} showSkillDeposit={false} showThinkingDepth={false} />);
    expect(screen.getByRole('button', { name: 'chat.send' })).toBeDisabled();
    expect(screen.queryByRole('button', { name: 'chat.stopGenerate' })).not.toBeInTheDocument();
  });

  it("keeps Send available when a workflow runs independently of the foreground Chat", () => {
    useWorkflowStore.setState({ sessionByConversation: { 'background-chat': {
      session_id: 'background-workflow', conversation_id: 'background-chat', controller_host: 'lazymind',
      workflow_id: 'workflow', workflow_mode: 'auto', status: 'active', current_step_id: '', created_at: '', updated_at: '',
      projection: { display: { status: 'running', reason: 'executing', approval_step_id: '' } },
    } } });
    onTestFinished(() => useWorkflowStore.setState({ sessionByConversation: {} }));
    render(<ChatInput value="hello" onChange={vi.fn()} sessionId="background-chat" isChatContent
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false}
      showSkillDeposit={false} showThinkingDepth={false} />);
    expect(screen.getByRole('button', { name: 'chat.send' })).toBeVisible();
    expect(screen.queryByRole('button', { name: 'chat.pause' })).not.toBeInTheDocument();
  });

  it("hides workspace selection and omits its fields in quick question mode", async () => {
    const onSend = vi.fn();
    const baseProps = {
      value: "hello", onChange: vi.fn(), onSend, isChatContent: true,
      showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false,
      showSkillDeposit: false, showThinkingDepth: false,
    };
    const { rerender } = render(<ChatInput {...baseProps} runInBackground />);
    fireEvent.click(screen.getByRole("button", { name: "select workspace" }));
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenLastCalledWith(expect.objectContaining({
        workspace_id: "grant-alpha", workspace_permission_mode: "allow_all",
      })));

    rerender(<ChatInput {...baseProps} runInBackground={false} />);
    expect(screen.queryByTestId("local-workspace-control")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(2));
    const resetPayload = onSend.mock.calls[onSend.mock.calls.length - 1]?.[0];
    expect(resetPayload).not.toHaveProperty("workspace_id");
    expect(resetPayload).not.toHaveProperty("workspace_permission_mode");
  });

  it("does not show workspace selection in a formal quick question", () => {
    render(
      <ChatInput
        value=""
        onChange={vi.fn()}
        isChatContent
        sessionId="conversation-1"
        runInBackground={false}
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        showSkillDeposit={false}
        showThinkingDepth={false}
      />,
    );

    expect(screen.queryByTestId("local-workspace-control")).not.toBeInTheDocument();
  });

  it("keeps the permission control mounted after a workspace task starts", () => {
    render(
      <ChatInput
        value=""
        onChange={vi.fn()}
        isChatContent
        sessionId="conversation-1"
        runInBackground
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        showSkillDeposit={false}
        showThinkingDepth={false}
      />,
    );

    expect(screen.getByTestId("local-workspace-control")).toHaveTextContent("conversation-1");
  });

  it.each([false, true])("prioritizes attachments and knowledge in the resource picker (existing chat: %s) and closes after selection", async (isChatContent) => {
    render(<ChatInput value="" onChange={vi.fn()} isChatContent={isChatContent}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} showSkillDeposit />);

    const trigger = screen.getByRole("button", { name: "chat.addResource" });
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    const attachment = await screen.findByRole("button", { name: /chat\.addAttachment/ });
    const menu = document.getElementById(trigger.getAttribute("aria-controls")!)!;
    expect(menu).toContainElement(attachment);
    const actions = within(menu).getAllByRole("button");
    expect(actions.map(action => action.textContent?.trim())).toEqual([
      "chat.addAttachment", "chat.knowledgeBase", ...(isChatContent ? ["chat.skillDeposit"] : []),
      "recording.title", "chat.promptTemplate",
    ]);
    for (const action of actions) {
      expect.soft(action.firstElementChild).toHaveClass("chat-add-resource-menu-icon");
    }
    const popoverInner = menu.closest<HTMLElement>(".ant-popover-inner")!;
    expect(popoverInner).not.toBeNull();
    expect.soft(popoverInner.style.height).toBe("");
    expect.soft(menu.closest<HTMLElement>(".ant-popover-inner-content")!.style.height).toBe("");

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole("button", { name: /chat\.promptTemplate/ }));
    expect(trigger).toHaveAttribute("aria-expanded", "false");
  });

  it("keeps the resource picker closed when the composer is disabled", () => {
    render(<ChatInput value="" onChange={vi.fn()} isChatContent disabled
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);

    const trigger = screen.getByRole("button", { name: "chat.addResource" });
    fireEvent.click(trigger);

    expect(trigger).toHaveAttribute("aria-disabled", "true");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: /chat\.addAttachment/ })).not.toBeInTheDocument();
  });

  it("hides knowledge-base selection for inherited child conversations", async () => {
    render(
      <ChatInput
        value=""
        onChange={vi.fn()}
        isChatContent
        sessionId="child-1"
        allowKnowledgeBaseSelection={false}
        showConversationConfig={false}
        showHistoryButton={false}
        showPromptSuggestions={false}
        showSkillDeposit={false}
        showThinkingDepth={false}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "chat.addResource" }));

    expect(
      await screen.findByRole("button", { name: /chat\.addAttachment/ }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "chat.knowledgeBase" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /chat\.promptTemplate/ }),
    ).toBeInTheDocument();
  });
});


describe("ChatInput saved mentions", () => {
  it.each([false, true])("filters saved and bound knowledge-base mentions before sending (runtime=%s)", async (runtime) => {
    const knowledge: ChatMention = { mention_id: 'kb', type: 'knowledge_base', resource_id: 'test-kb', display_name: '知识库', start: 0, end: 3 };
    const tool: ChatMention = { mention_id: 'tool', type: 'tool', resource_id: 'test-tool', display_name: '工具', start: 4, end: 6 };
    const sessionId = `restricted-draft-${runtime}`;
    useChatInputStore.getState().saveInputContent(sessionId, '知识库 工具 请总结', [knowledge, tool]);
    const onSend = vi.fn();
    function Composer({ allow }: { allow: boolean }) {
      const [value, setValue] = useState('');
      return <ChatInput value={value} onChange={setValue} onSend={onSend} sessionId={sessionId}
        allowKnowledgeBaseSelection={allow} boundMentions={[{ ...knowledge, resource_id: 'bound-kb' }]}
        isChatContent showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />;
    }
    const view = render(<Composer allow={runtime} />);
    if (runtime) view.rerender(<Composer allow={false} />);
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ mentions: [tool] })));
  });

  it.each(['工具 请总结', '请总结这份资料'])('clears draft mentions after prompt polishing to %s', async (nextPrompt) => {
    const sessionId = `polished-draft-${nextPrompt}`;
    const mention: ChatMention = { mention_id: 'tool', type: 'tool', resource_id: 'test-tool', display_name: '工具', start: 0, end: 2 };
    useChatInputStore.getState().saveInputContent(sessionId, '工具 请总结', [mention]);
    promptMocks.polish.mockResolvedValue({ data: { content: nextPrompt } });
    const onSend = vi.fn();
    function Composer() {
      const [value, setValue] = useState('');
      return <ChatInput value={value} onChange={setValue} onSend={onSend} sessionId={sessionId}
        isChatContent showConversationConfig={false} showHistoryButton={false} showPromptSuggestions />;
    }
    const view = render(<Composer />);
    fireEvent.click(screen.getByRole('button', { name: /^chat.promptSuggestionPolish/ }));
    await waitFor(() => expect(useChatInputStore.getState().getInputMentions(sessionId)).toEqual([]));
    expect(useChatInputStore.getState().getInputContent(sessionId)).toBe(nextPrompt);
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ text: nextPrompt, mentions: [] })));
    view.unmount();
    expect(useChatInputStore.getState().getInputMentions(sessionId)).toEqual([]);
  });

  it("does not resolve or send stale resource mentions in side chat", async () => {
    const mention: ChatMention = { mention_id: "old-side-skill", type: "skill", resource_id: "test-skill", display_name: "测试技能", start: 0, end: 4 };
    useChatInputStore.getState().saveInputContent("side-mention-draft", "测试技能 请解释", [mention]);
    const onSend = vi.fn();
    function Composer() {
      const [value, setValue] = useState("");
      return <ChatInput value={value} onChange={setValue} onSend={onSend} sessionId="side-mention-draft"
        allowMentions={false} boundMentions={[{ ...mention, type: "tool" }]}
        isChatContent showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />;
    }
    render(<Composer />);
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ mentions: [], text: "测试技能 请解释" })));
    expect(listSkillLinkedWorkflows).not.toHaveBeenCalled();
  });

  it("keeps the destination draft when switching from an empty temporary conversation", () => {
    useChatInputStore.getState().saveInputContent("saved-draft", "已有草稿");
    const onChange = vi.fn();
    const props = { value: "", onChange, isChatContent: true, showConversationConfig: false, showHistoryButton: false, showPromptSuggestions: false };
    const view = render(<ChatInput {...props} sessionId="temp_empty" />);
    view.rerender(<ChatInput {...props} sessionId="saved-draft" />);
    expect(onChange).toHaveBeenCalledWith("已有草稿");
    expect(useChatInputStore.getState().getInputContent("saved-draft")).toBe("已有草稿");
  });

  it("sends the restored resource identity and clears the sent draft", async () => {
    const mention: ChatMention = { mention_id: "draft-tool", type: "tool", resource_id: "test-tool", display_name: "测试工具", start: 0, end: 4 };
    useChatInputStore.getState().saveInputContent("mention-draft", "测试工具 请执行", [mention]);
    const onSend = vi.fn();
    function Composer() {
      const [value, setValue] = useState("");
      return <ChatInput value={value} onChange={setValue} onSend={onSend} sessionId="mention-draft" isChatContent showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />;
    }
    const view = render(<Composer />);
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ mentions: [mention], text: "测试工具 请执行" })));
    view.unmount();
    expect(useChatInputStore.getState().getInputContent("mention-draft")).toBe("");
    expect(useChatInputStore.getState().getInputMentions("mention-draft")).toEqual([]);
  });
});

describe("ChatInput optional reranking", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each(["selected", "mention"])("sends %s knowledge bases without reranking and notifies once per composer", async (source) => {
    const info = vi.spyOn(message, "info").mockImplementation(() => (() => {}) as never);
    const onSend = vi.fn();
    const mention: ChatMention = { mention_id: "kb", type: "knowledge_base", resource_id: "test-kb", display_name: "知识库" };
    if (source === "selected") {
      datasets.list.mockResolvedValueOnce({ data: { datasets: [{ dataset_id: "test-kb", display_name: "Test KB" }] } });
    }
    render(<ChatInput value="请检索知识库" onChange={vi.fn()} onSend={onSend} isChatContent sessionId={`optional-${source}`}
      embeddingReady multimodalEmbeddingReady rerankReady={false}
      chatConfig={source === "selected" ? { knowledgeBaseId: ["test-kb"] } : {}}
      boundMentions={source === "mention" ? [mention] : []}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);

    if (source === "selected") {
      fireEvent.click(screen.getByRole("button", { name: "chat.addResource" }));
      fireEvent.click(await screen.findByRole("button", { name: /chat\.knowledgeBase/ }));
      expect(await screen.findByText("Test KB")).toBeInTheDocument();
      expect(screen.getByPlaceholderText("chat.searchKnowledge")).toBeEnabled();
    }

    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend).toHaveBeenLastCalledWith(expect.objectContaining(source === "selected"
      ? { chatConfigSnapshot: expect.objectContaining({ knowledgeBaseId: ["test-kb"] }) }
      : { mentions: [mention] }));
    expect(info).toHaveBeenCalledWith({ key: "knowledge-rerank-optional", content: "chat.knowledgeSearchWithoutRerank", duration: 5 });

    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(2));
    expect(info).toHaveBeenCalledTimes(1);
  });

  it.each([
    { ready: true, kb: true },
    { ready: null, kb: true },
    { ready: false, kb: false },
  ])("does not notify for unrelated or unconfirmed searches: %j", async ({ ready, kb }) => {
    const info = vi.spyOn(message, "info").mockImplementation(() => (() => {}) as never);
    const onSend = vi.fn();
    render(<ChatInput value="hello" onChange={vi.fn()} onSend={onSend} isChatContent sessionId="optional-no-notice"
      rerankReady={ready} chatConfig={{ knowledgeBaseId: kb ? ["test-kb"] : [] }}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
    fireEvent.click(screen.getByRole("button", { name: "chat.send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(info).not.toHaveBeenCalled();
  });
});

it.each([
  { work: false, type: 'workflow' as const },
  { work: true, type: 'workflow' as const },
  { work: false, type: 'skill' as const },
  { work: true, type: 'skill' as const },
])('submits a selected $type directly in Work=$work without a repair dialog', async ({ work, type }) => {
  useChatInputStore.getState().clearAllInputContents();
  vi.mocked(listSkillLinkedWorkflows).mockResolvedValue({ skill_id: 'skill-1', skill_name: 'Advisor', workflows: [] });
  const mention: ChatMention = { mention_id: `selected-${type}`, type, resource_id: type === 'workflow' ? 'user:owner:workflow' : 'skill-1', display_name: 'Selected capability' };
  const onSend = vi.fn();
  render(<ChatInput value="Run this" onChange={vi.fn()} onSend={onSend} isChatContent runInBackground={work}
    boundMentions={[mention]} initialConversationSettings={{ enable_workflow: true, workflow_mode: 'dynamic' }}
    showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
  fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
  await waitFor(() => expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ text: 'Run this', mentions: [mention] })));
  expect(screen.queryByRole('dialog')).toBeNull();
});

describe('paper composer scope',()=>{
 it('keeps model selection and send while removing toolbar extras only in paper mode',()=>{
  const props={value:'Read this paper',onChange:vi.fn(),isChatContent:true,showConversationConfig:false,showPromptSuggestions:false};
  const view=render(<ChatInput {...props} composerVariant="paper"/>);
  expect(screen.getByRole('button',{name:'begin model save'})).toBeInTheDocument();
  expect(screen.getByRole('button',{name:'chat.send'})).toBeInTheDocument();
  expect(screen.queryByRole('button',{name:'chat.addResource'})).toBeNull();
  expect(view.container.querySelector('.chat-core-actions .chat-add-resource-trigger')).toBeNull();
  expect(view.container.querySelector('.chat-featured-capability')).toBeNull();
  view.rerender(<ChatInput {...props}/>);
  expect(screen.getByRole('button',{name:'chat.addResource'})).toBeInTheDocument();
 });
});

describe('resume presentation submission', () => {
  afterEach(() => useFeaturedSelectionStore.setState({ selections: {} }));
  const controls = {
    skill: { value: 'tailored-resume-generator', selectedLabel: 'Resume', options: [{ value: 'tailored-resume-generator', label: 'Resume' }],
      ariaLabel: 'capability', heading: 'capabilities', disabled: false, onChange: vi.fn() },
  };
  const mention: ChatMention = { mention_id: 'featured-resume', type: 'skill', resource_id: 'resume-skill', display_name: 'tailored-resume-generator' };

  it('sends the selected layout and the explicitly chosen historical photo through the real composer', async () => {
    const onSend = vi.fn();
    const photos = [
      { id: 'history:1:0', name: 'screenshot.png', input: { input_type: 'image' as const, uri: '/uploads/screenshot.png', filename: 'screenshot.png' } },
      { id: 'history:2:0', name: 'portrait.png', input: { input_type: 'image' as const, uri: '/uploads/portrait.png', filename: 'portrait.png' } },
    ];
    useFeaturedSelectionStore.getState().setSelection('resume-test', { caseId: 'tailored-resume-generator', resumePresentation: { template: 'sidebar', photoFit: 'contain' } });
    render(<ChatInput value='请优化并生成简历' onChange={vi.fn()} onSend={onSend} isChatContent sessionId='resume-test'
      showcaseSelection={controls} boundMentions={[mention]} conversationFiles={photos}
      showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
    fireEvent.change(screen.getByRole('combobox', { name: 'chat.resumePresentation.photo' }), { target: { value: '/uploads/portrait.png' } });
    fireEvent.change(screen.getByRole('combobox', { name: 'chat.resumePresentation.photoFit' }), { target: { value: 'cover' } });
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    const submission = onSend.mock.calls[0][0];
    expect(submission.text).toContain('专业侧栏（sidebar）');
    expect(submission.text).toContain('居中裁切（cover）');
    expect(submission.text).toContain('PDF');
    expect(submission.text).toContain('Word');
    expect(submission.text).not.toContain('screenshot.png');
    expect(submission.referencedFiles).toEqual([photos[1].input]);
    expect(submission.mentions).toEqual([mention]);
    expect(submission.featuredSelection.resumePresentation).toEqual({ template: 'sidebar', photoUri: '/uploads/portrait.png', photoFit: 'cover' });
  });

  it('blocks a removed selected photo and allows the user to opt out before sending', async () => {
    const onSend = vi.fn();
    const warning = vi.spyOn(message, 'warning').mockImplementation(() => undefined as never);
    onTestFinished(() => warning.mockRestore());
    useFeaturedSelectionStore.getState().setSelection('removed-photo', { caseId: 'tailored-resume-generator',
      resumePresentation: { template: 'business', photoFit: 'contain', photoUri: '/uploads/missing.png' } });
    render(<ChatInput value='生成简历' onChange={vi.fn()} onSend={onSend} isChatContent sessionId='removed-photo' showcaseSelection={controls}
      boundMentions={[mention]} showConversationConfig={false} showHistoryButton={false} showPromptSuggestions={false} />);
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    expect(warning).toHaveBeenCalledWith('chat.resumePresentation.photoUnavailableHint');
    expect(onSend).not.toHaveBeenCalled();
    fireEvent.change(screen.getByRole('combobox', { name: 'chat.resumePresentation.photo' }), { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
    await waitFor(() => expect(onSend).toHaveBeenCalledTimes(1));
    expect(onSend.mock.calls[0][0].text).toContain('照片：不添加照片');
  });
});

it('paper draft uses its isolated model selection on the first send',async()=>{
 const selected={mode:'fixed' as const,model_id:'paper-model',source:'own' as const,version:0};
 useModelSelectionStore.getState().setSelection('pdf-draft',selected);
 const send=vi.fn();render(<ChatInput composerVariant="paper" modelSelectionDraft sessionId="pdf-draft" value="Explain this paper" onChange={vi.fn()} onSend={send} isChatContent showConversationConfig={false}/>);
 fireEvent.click(screen.getByRole('button',{name:'chat.send'}));
 await waitFor(()=>expect(send).toHaveBeenCalledWith(expect.objectContaining({initial_model_selection:{mode:'fixed',model_id:'paper-model',source:'own'}})));
});


it.each([false, true])('skill list selection waits for send and removal=%s clears its identity', async (remove) => {
  const ref = createRef<ChatInputImperativeProps>();
  const onSend = vi.fn();
  vi.mocked(listSkillLinkedWorkflows).mockResolvedValue({ skill_id: 'installed-skill', skill_name: '技能', workflows: [] });
  render(<ChatInput ref={ref} value="补充要求" onChange={vi.fn()} onSend={onSend} isChatContent
    showConversationConfig={false} showPromptSuggestions={false} />);
  await act(async () => ref.current!.selectSkill({ skillId: 'installed-skill', name: '技能' }));
  expect(onSend).not.toHaveBeenCalled();
  if (remove) fireEvent.click(screen.getByRole('button', { name: 'remove selected workflow' }));
  fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
  await waitFor(() => expect(onSend).toHaveBeenCalledOnce());
  expect(onSend.mock.calls[0][0].mentions).toEqual(remove ? [] : [expect.objectContaining({ resource_id: 'installed-skill', type: 'skill' })]);
});

it.each([false, true])('list selection is sent only on confirmation and removal=%s clears the request', async (remove) => {
  const ref = createRef<ChatInputImperativeProps>();
  const onSend = vi.fn();
  render(<ChatInput ref={ref} value="补充任务要求" onChange={vi.fn()} onSend={onSend} isChatContent runInBackground
    initialConversationSettings={{ enable_workflow: true }} showConversationConfig={false} showPromptSuggestions={false} />);
  await act(async () => ref.current!.selectWorkflow({ workflowRef: 'builtin:paper-writing', name: '论文写作' }));
  expect(onSend).not.toHaveBeenCalled();
  if (remove) fireEvent.click(screen.getByRole('button', { name: 'remove selected workflow' }));
  fireEvent.click(screen.getByRole('button', { name: 'chat.send' }));
  await waitFor(() => expect(onSend).toHaveBeenCalledOnce());
  expect(onSend.mock.calls[0][0].mentions).toEqual(remove ? [] : [expect.objectContaining({ resource_id: 'builtin:paper-writing', type: 'workflow' })]);
});
