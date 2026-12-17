import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { forwardRef, useImperativeHandle } from "react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  NEW_CHAT_INPUT_DRAFT_KEY,
  useChatInputStore,
} from "@/modules/chat/store/chatInput";
import NewChatPage from "./index";
import { readChatConversationFilters } from "../../constants/chat";
import type { ShowcaseCase } from "@/modules/showcase/api";
import { useFeaturedSelectionStore } from "@/modules/chat/store/featuredSelection";
import { useFeaturedCapabilityBinding } from "@/modules/showcase/useFeaturedCapabilityBinding";
import { message } from "antd";
import { showBuiltinSkillInstallDetails } from "@/modules/memory/skillInstallFeedback";

const mocks = vi.hoisted(() => ({
  setThinkingDepth: vi.fn(),
  listShowcaseCases: vi.fn(),
  getKnowledgeMarketItem: vi.fn(),
  getChatSettings: vi.fn(),
  clearFiles: vi.fn(),
  selectWorkflow: vi.fn().mockResolvedValue(undefined),
  selectSkill: vi.fn().mockResolvedValue(undefined),
  vlmReady: true,
  latestChatInputProps: null as any,
  latestChatLayoutProps: null as any,
}));

const entryDefaults = {
  quick_question: {
    thinking_depth: "low",
    conversation_settings: {
      chat_executor: "lazymind",
      enable_workflow: false,
      workflow_mode: "auto",
      enable_subagent: false,
    },
  },
  new_task: {
    thinking_depth: "max",
    conversation_settings: {
      chat_executor: "codex",
      enable_workflow: true,
      workflow_mode: "dynamic",
      enable_subagent: true,
    },
  },
};

const featuredCase: ShowcaseCase = {
  provider: "SkillHub",
  builtin_skill_uid: "builtin.product-design",
  id: "aiProduct",
  category: "product",
  description: "从需求生成产品方案",
  detail_description: "产品设计详情",
  detail_title: "产品设计",
  featured: true,
  featured_order: 1,
  gallery: true,
  hot: false,
  image_url: "/showcase/product.png",
  output_label: "PRD",
  output_type: "document",
  result_summary: "产品需求文档",
  source_url: "https://skillhub.example/product-design",
  tasks: [
    {
      id: "product-plan",
      title: "产品方案",
      description: "生成产品方案",
      output_label: "产品方案",
      prompt: "帮我生成一份产品方案",
      prompt_short: "生成产品方案",
      steps: [],
      result: {
        template: "generic_report_v1",
        eyebrow: "产品方案",
        title: "产品方案",
        summary: "产品方案摘要",
      },
    },
    {
      id: "product-review",
      title: "产品评审",
      description: "评审产品方案",
      output_label: "评审意见",
      prompt: "帮我评审这份产品方案",
      prompt_short: "评审产品方案",
      steps: [],
      result: {
        template: "generic_report_v1",
        eyebrow: "产品评审",
        title: "产品评审",
        summary: "产品评审摘要",
      },
    },
  ],
  title: "产品设计与 PRD 生成",
  type: "chat",
};

vi.mock("react-i18next", async (importOriginal) => {
  const original = await importOriginal<typeof import("react-i18next")>();
  return {
    ...original,
    useTranslation: () => ({
      i18n: { language: "zh-CN", resolvedLanguage: "zh-CN" },
      t: (key: string) => key,
    }),
  };
});

vi.mock("@/modules/chat/components/ChatInput", () => ({
  default: forwardRef(function MockChatInput(props: any, ref) {
    mocks.latestChatInputProps = props;
    useImperativeHandle(ref, () => ({
      clearFiles: () => {
        mocks.clearFiles();
        // Match the composer's public API: clearing files also discards its
        // persisted attachments, even while the welcome composer is hidden.
        useChatInputStore.getState().saveInputFiles(props.draftKey, []);
      },
      focus: vi.fn(),
      selectWorkflow: mocks.selectWorkflow,
      selectSkill: mocks.selectSkill,
      element: null,
    }));
    return (
      <div>
        <textarea
          aria-label="chat-input"
          value={props.value}
          onChange={(event) => props.onChange(event.target.value)}
        />
        {props.showPromptSuggestions !== false && props.value.trim() ? (
          <div>prompt-suggestions</div>
        ) : null}
        {props.disabledAction}
      </div>
    );
  }),
}));

vi.mock("@/modules/showcase/FeaturedCases", () => ({
  default: ({ onTry }: { onTry: (item: ShowcaseCase) => void }) => (
    <section aria-label="featured-cases">
      <button type="button" onClick={() => onTry(featuredCase)}>
        试一试模板
      </button>
    </section>
  ),
}));

vi.mock("../chatLayout", () => ({
  default: (props: any) => {
    mocks.latestChatLayoutProps = props;
    return <div data-testid="chat-layout" />;
  },
}));
vi.mock("@/modules/chat/components/PreferenceConfigNotice", () => ({
  default: () => null,
}));
vi.mock("@/modules/chat/hooks/useChatModelProviderGuard", () => ({
  useChatModelProviderGuard: () => ({
    canChat: true,
    embeddingReady: true,
    multimodalEmbeddingReady: true,
    rerankReady: true,
    vlmReady: mocks.vlmReady,
    needsModelProviderConfig: false,
    status: "ready",
    isRuntimeInitializing: false,
    isChecking: false,
    isConfigurationReady: true,
    refresh: vi.fn(),
  }),
}));
vi.mock("@/components/auth", () => ({
  AgentAppsAuth: { getUserInfo: () => ({ role: "system-admin" }) },
}));
vi.mock("@/components/request", () => ({
  axiosInstance: {},
  localizeErrorCode: (code: string) => code,
}));
vi.mock("@/modules/chat/utils/request", () => ({
  FALLBACK_CHAT_ENTRY_DEFAULTS: {
    quick_question: {
      thinking_depth: "medium",
      conversation_settings: {
        chat_executor: "lazymind",
        enable_workflow: false,
        workflow_mode: "dynamic",
        enable_subagent: true,
      },
    },
    new_task: {
      thinking_depth: "high",
      conversation_settings: {
        chat_executor: "lazymind",
        enable_workflow: true,
        workflow_mode: "dynamic",
        enable_subagent: true,
      },
    },
  },
  parseChatEntryDefaults: (payload: any) => payload?.data ?? payload,
  ConversationSettingsApi: () => ({ getChatSettings: mocks.getChatSettings }),
}));
vi.mock("@/modules/chat/store/chatThink", () => ({
  useChatThinkStore: {
    getState: () => ({ setThinkingDepth: mocks.setThinkingDepth }),
  },
}));
vi.mock("@/modules/showcase/api", () => ({
  listShowcaseCases: mocks.listShowcaseCases,
}));
vi.mock("@/modules/showcase/useFeaturedCapabilityBinding", () => ({
  useFeaturedCapabilityBinding: vi.fn(),
}));
vi.mock("@/modules/memory/skillInstallFeedback", () => ({
  showBuiltinSkillInstallDetails: vi.fn(),
}));
vi.mock("@/modules/knowledge/api/knowledgeMarket", () => ({
  getKnowledgeMarketItem: mocks.getKnowledgeMarketItem,
}));

describe("NewChatPage featured templates", () => {
  beforeEach(() => {
    vi.mocked(useFeaturedCapabilityBinding).mockReturnValue({ mentions: [], retry: vi.fn(), status: "ready", installError: null });
    useChatInputStore.getState().clearAllInputContents();
    useFeaturedSelectionStore.setState({ selections: {} });
    window.localStorage.clear();
    window.sessionStorage.clear();
    mocks.setThinkingDepth.mockClear();
    mocks.listShowcaseCases.mockReset();
    mocks.listShowcaseCases.mockResolvedValue({
      cases: [featuredCase],
      categories: [],
      total: 1,
    });
    mocks.getKnowledgeMarketItem.mockReset();
    mocks.getChatSettings.mockReset();
    mocks.getChatSettings.mockResolvedValue({ data: { data: entryDefaults } });
    mocks.clearFiles.mockReset();
    mocks.selectWorkflow.mockClear();
    mocks.selectSkill.mockClear();
    mocks.vlmReady = true;
    mocks.latestChatInputProps = null;
    mocks.latestChatLayoutProps = null;
  });

  it("starts a fresh composer with default libraries suppressed for just one recovery chat", async () => {
    render(<MemoryRouter initialEntries={["/agent/chat/home/old"]}><Routes>
      <Route path="/agent/chat/home/:conversationId?" element={<NewChatPage />} />
    </Routes></MemoryRouter>);
    const layout = mocks.latestChatLayoutProps;
    act(() => layout.setChatConfigFn({ knowledgeBaseId: ["old"] }));
    await act(async () => {
      layout.setIsChatContent(false);
      layout.setChatConfigFn({ knowledgeBaseId: [] });
    });
    expect(screen.queryByTestId("chat-layout")).not.toBeInTheDocument();
    expect(mocks.latestChatInputProps.chatConfig).toEqual({ knowledgeBaseId: [] });
    await act(async () => mocks.latestChatInputProps.openNewChat());
    expect(mocks.latestChatInputProps.chatConfig.knowledgeBaseId).toBeUndefined();
  });

  it('keeps the selected capability failure details action available without retrying preparation', async () => {
    const retry = vi.fn();
    vi.mocked(showBuiltinSkillInstallDetails).mockClear();
    const toast = vi.spyOn(message, 'error').mockReturnValue(vi.fn() as never);
    const error = {
      response: { status: 502, data: { code: 2003147, data: { source_failures: [{ source: 'origin', reason: 'unreachable' }] } } },
    };
    vi.mocked(useFeaturedCapabilityBinding).mockReturnValue({ mentions: [], retry, status: 'failed', installError: error });
    try {
      render(<MemoryRouter initialEntries={['/agent/chat/home?showcase_case=aiProduct&showcase_entry=chat']}><NewChatPage /></MemoryRouter>);
      await screen.findByRole('button', { name: 'admin.memoryBuiltinSkillDownloadDetails' });
      vi.useFakeTimers();
      act(() => vi.advanceTimersByTime(9000));
      vi.useRealTimers();
      fireEvent.click(screen.getByRole('button', { name: 'admin.memoryBuiltinSkillDownloadDetails' }));
      fireEvent.click(screen.getByRole('button', { name: 'admin.memoryBuiltinSkillDownloadDetails' }));
      expect(showBuiltinSkillInstallDetails).toHaveBeenCalledTimes(2);
      expect(showBuiltinSkillInstallDetails).toHaveBeenLastCalledWith(error);
      expect(retry).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
      toast.mockRestore();
    }
  });

  it.each(["topic_explainer", "knowledge_explainer"])("keeps the canonical profile when opening %s", async profile => {
    window.sessionStorage.setItem("chat_new_run_in_background", "1");
    render(<MemoryRouter initialEntries={[`/agent/chat/home?agent_profile=${profile}`]}><NewChatPage /></MemoryRouter>);
    expect(screen.getByRole("heading", { name: "chat.topicExplainer.title" })).toBeVisible();
    expect(screen.getByText("chat.topicExplainer.welcome")).toBeVisible();
    expect(mocks.latestChatInputProps).toMatchObject({ runInBackground: false, allowMentions: false, launchAgentProfile: "topic_explainer" });
    expect(screen.queryByLabelText("featured-cases")).not.toBeInTheDocument();

    await act(async () => mocks.latestChatInputProps.setIsChatContent(true));
    expect(mocks.latestChatLayoutProps.launchAgentProfile).toBe("topic_explainer");
  });

  it('opens workflow launches in task mode, waits for defaults and never auto-submits', async () => {
    const submit = vi.fn();
    window.addEventListener('lazymind:chat-submit-input', submit);
    window.sessionStorage.setItem('lazymind:pending-conversation-prompt', 'stale prompt');
    const workflowLaunch = { workflowRef: 'builtin:paper-writing', name: '论文写作' };
    let resolveDefaults!: (response: unknown) => void;
    mocks.getChatSettings.mockReturnValue(new Promise(resolve => { resolveDefaults = resolve; }));
    const view = render(<MemoryRouter initialEntries={[{ pathname: '/agent/chat/home', state: { workflowLaunch } }]}><NewChatPage /></MemoryRouter>);
    expect(mocks.selectWorkflow).not.toHaveBeenCalled();
    await act(async () => resolveDefaults({ data: { data: entryDefaults } }));
    await waitFor(() => expect(mocks.selectWorkflow).toHaveBeenCalledWith(workflowLaunch));
    expect(mocks.selectWorkflow).toHaveBeenCalledOnce();
    expect(mocks.latestChatInputProps.runInBackground).toBe(true);
    expect(mocks.latestChatInputProps.initialConversationSettings).toEqual(entryDefaults.new_task.conversation_settings);
    expect(submit).not.toHaveBeenCalled();
    view.unmount();
    window.removeEventListener('lazymind:chat-submit-input', submit);
  });

  it.each(['chat', 'work'])('opens a skill launch in %s mode without auto-submitting', async (entryType) => {
    const submit = vi.fn();
    window.addEventListener('lazymind:chat-submit-input', submit);
    window.sessionStorage.setItem('lazymind:pending-conversation-prompt', 'stale prompt');
    const skillLaunch = { skillId: 'installed-skill', name: '写作技能', entryType };
    let resolveDefaults!: (response: unknown) => void;
    mocks.getChatSettings.mockReturnValue(new Promise(resolve => { resolveDefaults = resolve; }));
    const view = render(<MemoryRouter initialEntries={[{ pathname: '/agent/chat/home', state: { skillLaunch } }]}><NewChatPage /></MemoryRouter>);
    expect(mocks.selectSkill).not.toHaveBeenCalled();
    await act(async () => resolveDefaults({ data: { data: entryDefaults } }));
    await waitFor(() => expect(mocks.selectSkill).toHaveBeenCalledWith(skillLaunch));
    expect(mocks.selectSkill).toHaveBeenCalledOnce();
    expect(mocks.latestChatInputProps.runInBackground).toBe(entryType === 'work');
    expect(mocks.latestChatInputProps.initialConversationSettings).toEqual((entryType === 'work' ? entryDefaults.new_task : entryDefaults.quick_question).conversation_settings);
    expect(submit).not.toHaveBeenCalled();
    view.unmount();
    window.removeEventListener('lazymind:chat-submit-input', submit);
  });

  it("applies the configured Quick Q&A defaults to the welcome composer", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("low");
      expect(mocks.latestChatInputProps.initialConversationSettings).toEqual(
        entryDefaults.quick_question.conversation_settings,
      );
    });
  });

  it("does not show a visual-model setup warning before an image is attached", async () => {
    mocks.vlmReady = false;
    render(<MemoryRouter initialEntries={["/agent/chat/home"]}><NewChatPage /></MemoryRouter>);

    await waitFor(() => expect(mocks.latestChatInputProps).not.toBeNull());
    expect(screen.queryByText("chat.vlmNotReadyWarningAdmin")).not.toBeInTheDocument();
    expect(screen.queryByText("chat.vlmNotReadyWarning")).not.toBeInTheDocument();
  });

  it("keeps the disclaimer inside the scrollable welcome content", async () => {
    const { container } = render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.skill.options).toHaveLength(1);
      expect(
        screen.queryByText("settingsPage.tasks.entryDefaultsLoading"),
      ).not.toBeInTheDocument();
    });

    const mainContent = container.querySelector(".new-chat-main");
    const disclaimer = container.querySelector(".disclaimer-section");

    expect(mainContent).not.toBeNull();
    expect(disclaimer?.closest(".new-chat-main")).toBe(mainContent);
  });

  it("applies the configured New task defaults and switches profiles without mixing values", async () => {
    window.sessionStorage.setItem("chat_new_run_in_background", "1");
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("max");
      expect(mocks.latestChatInputProps.initialConversationSettings).toEqual(
        entryDefaults.new_task.conversation_settings,
      );
      expect(mocks.latestChatInputProps.runInBackground).toBe(true);
    });

    act(() => {
      window.dispatchEvent(new CustomEvent("lazymind:chat-select-conversation", {
        detail: { conversationId: "", runInBackground: false },
      }));
    });

    await waitFor(() => {
      expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("low");
      expect(mocks.latestChatInputProps.initialConversationSettings).toEqual(
        entryDefaults.quick_question.conversation_settings,
      );
      expect(mocks.latestChatInputProps.runInBackground).toBe(false);
    });
  });

  it('preserves the welcome draft and uploaded files when switching entry mode', async () => {
    window.sessionStorage.setItem('chat_new_run_in_background', '0');
    // Finish loading entry defaults and showcase data before simulating typing.
    await act(async () => {
      render(<MemoryRouter initialEntries={['/agent/chat/home']}><NewChatPage /></MemoryRouter>);
    });
    await waitFor(() => expect(mocks.latestChatInputProps).not.toBeNull());
    act(() => mocks.latestChatInputProps.onChange('Keep this draft @'));
    const cleared = mocks.clearFiles.mock.calls.length;
    act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', { detail: { conversationId: '', runInBackground: true } })));
    await waitFor(() => expect(mocks.latestChatInputProps.runInBackground).toBe(true));
    expect(mocks.latestChatInputProps.value).toBe('Keep this draft @');
    expect(mocks.clearFiles).toHaveBeenCalledTimes(cleared);
  });

  it.each([false, true])('preserves references and attachments across sidebar mode switches from task mode %s', async runInBackground => {
    window.sessionStorage.setItem('chat_new_run_in_background', runInBackground ? '1' : '0');
    await act(async () => render(<MemoryRouter initialEntries={['/agent/chat/home']}><NewChatPage /></MemoryRouter>));
    const store = useChatInputStore.getState();
    const text = '参考 旧对话';
    const mention = { mention_id: 'conversation:old', type: 'conversation' as const, resource_id: 'old', display_name: '旧对话', start: 3, end: 6 };
    const file = { id: 'upload:file', name: 'file.txt', input: { input_type: 'file' as const, uri: '/uploads/file.txt', filename: 'file.txt' } };
    act(() => mocks.latestChatInputProps.onChange(text));
    const clearedFiles = mocks.clearFiles.mock.calls.length;
    for (const mode of [!runInBackground, runInBackground]) {
      store.saveInputContent(NEW_CHAT_INPUT_DRAFT_KEY, text, [mention]);
      store.saveInputFiles(NEW_CHAT_INPUT_DRAFT_KEY, [file]);
      store.setModeDraft({ text, mentions: [mention], files: [file] });
      act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', {
        detail: { conversationId: '', runInBackground: mode, source: 'sidebar' },
      })));
      await waitFor(() => expect(mocks.latestChatInputProps.runInBackground).toBe(mode));
      expect(mocks.latestChatInputProps.value).toBe(text);
      expect(mocks.latestChatInputProps.transferredDraft).toMatchObject({ mentions: [mention], files: [file] });
      expect(store.getInputMentions(NEW_CHAT_INPUT_DRAFT_KEY)).toEqual([mention]);
      expect(useChatInputStore.getState().inputFiles[NEW_CHAT_INPUT_DRAFT_KEY]).toEqual([file]);
      expect(useChatInputStore.getState().modeDraft).toBeUndefined();
    }
    expect(mocks.clearFiles).toHaveBeenCalledTimes(clearedFiles);
  });

  it('clears the showcase URL and selection when manually leaving a loaded template', async () => {
    mocks.listShowcaseCases.mockResolvedValue({ cases: [{ ...featuredCase, type: 'workflow', workflow_ref: 'builtin:template' }], categories: [], total: 1 });
    await act(async () => render(<MemoryRouter initialEntries={['/agent/chat/home?showcase_case=aiProduct&showcase_entry=work']}><NewChatPage /></MemoryRouter>));
    await waitFor(() => expect(mocks.latestChatInputProps.showcaseSelection?.skill.value).toBe('aiProduct'));
    expect(mocks.latestChatInputProps.runInBackground).toBe(true);
    act(() => mocks.latestChatInputProps.onChange(''));
    useChatInputStore.getState().setModeDraft({ text: '', mentions: [], files: [] });
    act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', {
      detail: { conversationId: '', runInBackground: false, source: 'sidebar' },
    })));
    await waitFor(() => expect(mocks.latestChatInputProps.runInBackground).toBe(false));
    expect(mocks.latestChatInputProps.showcaseSelection?.skill.value).toBeFalsy();
    expect(useFeaturedSelectionStore.getState().selections.new).toBeUndefined();
  });

  it.each([false, true])('retains an explicitly confirmed capability switch from task mode %s', async runInBackground => {
    window.sessionStorage.setItem('chat_new_run_in_background', runInBackground ? '1' : '0');
    await act(async () => render(<MemoryRouter initialEntries={['/agent/chat/home']}><NewChatPage /></MemoryRouter>));
    const selection = { caseId: 'chosen' };
    const mention = { mention_id: 'chosen', type: 'workflow' as const, resource_id: 'builtin:chosen', display_name: 'Chosen', start: 0, end: 6 };
    useChatInputStore.getState().setModeDraft({ text: 'Chosen', mentions: [mention], files: [], featuredSelection: selection });
    act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', {
      detail: { conversationId: '', runInBackground: !runInBackground, source: 'mention' },
    })));
    await waitFor(() => expect(mocks.latestChatInputProps.runInBackground).toBe(!runInBackground));
    expect(useFeaturedSelectionStore.getState().selections.new).toEqual(selection);
    expect(mocks.latestChatInputProps.transferredDraft).toMatchObject({ featuredSelection: selection, mentions: [mention] });
    expect(mocks.latestChatInputProps.value).toBe('Chosen');
  });

  it('restores an unsent welcome draft after leaving and reopening Quick Q&A', async () => {
    const firstView = render(
      <MemoryRouter initialEntries={['/agent/chat/home']}>
        <NewChatPage />
      </MemoryRouter>,
    );
    await waitFor(() => expect(mocks.latestChatInputProps).not.toBeNull());

    act(() => mocks.latestChatInputProps.onChange('不要丢失这段快速问答草稿'));
    expect(
      useChatInputStore.getState().getInputContent(NEW_CHAT_INPUT_DRAFT_KEY),
    ).toBe('不要丢失这段快速问答草稿');

    firstView.unmount();
    mocks.latestChatInputProps = null;
    render(
      <MemoryRouter initialEntries={['/agent/chat/home']}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.latestChatInputProps.value).toBe('不要丢失这段快速问答草稿');
    });
  });

  it('restores an unsent New task draft after visiting another conversation', async () => {
    window.sessionStorage.setItem('chat_new_run_in_background', '1');
    render(
      <MemoryRouter initialEntries={['/agent/chat/home']}>
        <NewChatPage />
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(mocks.latestChatInputProps.runInBackground).toBe(true);
    });

    act(() => mocks.latestChatInputProps.onChange('继续完成这项后台任务'));
    act(() => {
      window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', {
        detail: { conversationId: 'another-conversation', source: 'sidebar' },
      }));
    });
    useChatInputStore.getState().setModeDraft({ text: '', mentions: [], files: [] });
    act(() => {
      window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', {
        detail: { conversationId: '', runInBackground: true, source: 'sidebar' },
      }));
    });

    await waitFor(() => {
      expect(mocks.latestChatInputProps.runInBackground).toBe(true);
      expect(mocks.latestChatInputProps.value).toBe('继续完成这项后台任务');
    });
  });

  it.each(['welcome text', ''])('preserves independent attachment drafts when returning home with text %j', async text => {
    const store = useChatInputStore.getState();
    const homeFiles = [{ id: 'upload:home', name: 'home.png', input: { input_type: 'image' as const, uri: '/static-files/home.png', filename: 'home.png' } }];
    const otherFiles = [{ id: 'upload:other', name: 'other.png', input: { input_type: 'image' as const, uri: '/static-files/other.png', filename: 'other.png' } }];
    store.saveInputContent(NEW_CHAT_INPUT_DRAFT_KEY, text);
    store.saveInputFiles(NEW_CHAT_INPUT_DRAFT_KEY, homeFiles);
    await act(async () => render(<MemoryRouter><NewChatPage /></MemoryRouter>));
    expect(useChatInputStore.getState().inputFiles[NEW_CHAT_INPUT_DRAFT_KEY]).toEqual(homeFiles);
    const cleared = mocks.clearFiles.mock.calls.length;
    for (let i = 0; i < 2; i++) {
      act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', {
        detail: { conversationId: 'other', source: 'sidebar' },
      })));
      store.saveInputContent('other', 'other text');
      store.saveInputFiles('other', otherFiles);
      act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', {
        detail: { conversationId: '', runInBackground: false, source: 'sidebar' },
      })));
      expect(mocks.latestChatInputProps.value).toBe(text);
      expect(useChatInputStore.getState().inputFiles[NEW_CHAT_INPUT_DRAFT_KEY]).toEqual(homeFiles);
      expect(useChatInputStore.getState().inputFiles.other).toEqual(otherFiles);
      expect(store.getInputContent('other')).toBe('other text');
    }
    expect(mocks.clearFiles).toHaveBeenCalledTimes(cleared);
  });

  it('restores the draft transferred from a historical conversation on mode change', async () => {
    const mention = { mention_id: 'draft-skill', type: 'skill', resource_id: 's1', display_name: 'Skill', start: 0, end: 5 };
    render(<MemoryRouter initialEntries={['/agent/chat/home/existing']}><Routes><Route path='/agent/chat/home/:conversationId' element={<NewChatPage />} /></Routes></MemoryRouter>);
    await waitFor(() => expect(mocks.latestChatInputProps).not.toBeNull());
    useChatInputStore.getState().setModeDraft({ text: 'Skill draft', mentions: [{ ...mention, type: 'skill' }], files: [] });
    act(() => window.dispatchEvent(new CustomEvent('lazymind:chat-select-conversation', { detail: {
      conversationId: '', runInBackground: true,
    } })));
    await waitFor(() => expect(mocks.latestChatInputProps.value).toBe('Skill draft'));
    expect(mocks.latestChatInputProps.transferredDraft.mentions).toEqual([mention]);
  });

  it("opens a work demo in New task mode even when Quick Q&A was active", async () => {
    window.sessionStorage.setItem("chat_new_run_in_background", "0");
    const workCase: ShowcaseCase = {
      ...featuredCase,
      id: "ppt-workflow",
      type: "workflow",
      tasks: [{
        ...featuredCase.tasks[0],
        prompt: "生成一份演示文稿",
      }],
    };
    mocks.listShowcaseCases.mockResolvedValue({
      cases: [workCase],
      categories: [],
      total: 1,
    });

    render(
      <MemoryRouter initialEntries={[
        "/agent/chat/home?showcase_case=ppt-workflow&showcase_entry=work",
      ]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "chat-input" })).toHaveValue(
        "生成一份演示文稿",
      );
      expect(mocks.latestChatInputProps.runInBackground).toBe(true);
      expect(mocks.latestChatInputProps.initialConversationSettings).toEqual(
        entryDefaults.new_task.conversation_settings,
      );
    });
    expect(readChatConversationFilters().filter).toBe("task");
  });

  function example(id: string, prompt: string, ...files: string[]): ShowcaseCase["tasks"][number] {
    return {
      ...featuredCase.tasks[0],
      id,
      prompt,
      attachments: files.length ? files.map(name => ({ name, url: `/showcase-assets/${name}` })) : undefined,
    };
  }

  it.each([
    { id: "writer-workflow", tasks: [
      example("cthulhu-short-story", "写一篇克苏鲁风格恐怖短篇小说"),
      example("greenhouse-weekly-report", "根据巡检记录写一份温室交接短报", "report.md"),
      example("team-retrospective-from-outline", "按大纲撰写团队复盘", "outline.md", "evidence.md"),
      example("locker-zero-mystery", "根据约稿写一篇悬疑短篇《零号寄存柜》", "brief.md"),
    ] },
    { id: "paper-writing", tasks: [
      example("outline-and-draft", "根据材料写论文初稿", "resnet.md"),
      example("bert-roberta-review", "根据两份材料写文献综述", "bert.md", "roberta.md"),
    ] },
  ])("launches $id with its first example and preserves explicit task choices", async ({ id, tasks }) => {
    const writerCase: ShowcaseCase = {
      ...featuredCase,
      id,
      type: "workflow",
      workflow_ref: `builtin:${id}`,
      tasks,
    };
    mocks.listShowcaseCases.mockResolvedValue({
      cases: [writerCase],
      categories: [],
      total: 1,
    });

    render(
      <MemoryRouter initialEntries={[`/agent/chat/home?showcase_case=${id}&showcase_entry=work`]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    const input = screen.getByRole("textbox", { name: "chat-input" });
    await waitFor(() => {
      expect(input).toHaveValue(writerCase.tasks[0].prompt);
      expect(mocks.latestChatInputProps.showcaseSelection.task.value).toBe(writerCase.tasks[0].id);
      expect(mocks.latestChatInputProps.showcaseAttachments).toEqual(writerCase.tasks[0].attachments);
    });
    expect(mocks.latestChatInputProps.runInBackground).toBe(true);

    act(() => mocks.latestChatInputProps.showcaseSelection.task.onChange("__full_capability__"));
    expect(input).toHaveValue("showcase.fullWritingCapabilityPrompt");
    expect(mocks.latestChatInputProps.showcaseSelection.task.value).toBe("__full_capability__");
    expect(mocks.latestChatInputProps.showcaseAttachments).toBeUndefined();

    expect(mocks.latestChatInputProps.showcaseSelection.task.options.map(({ value }: { value: string }) => value))
      .toEqual(["__full_capability__", ...tasks.map(task => task.id)]);
    for (const task of [...tasks.slice(1), tasks[0]]) {
      act(() => mocks.latestChatInputProps.showcaseSelection.task.onChange(task.id));
      expect(input).toHaveValue(task.prompt);
      expect(mocks.latestChatInputProps.showcaseSelection.task.value).toBe(task.id);
      expect(mocks.latestChatInputProps.showcaseAttachments).toEqual(task.attachments);
    }
  });

  it("opens a chat demo in Quick Q&A mode even when New task was active", async () => {
    window.sessionStorage.setItem("chat_new_run_in_background", "1");

    render(
      <MemoryRouter initialEntries={[
        "/agent/chat/home?showcase_case=aiProduct&showcase_task=product-plan&showcase_entry=chat",
      ]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "chat-input" })).toHaveValue(
        featuredCase.tasks[0].prompt,
      );
      expect(mocks.latestChatInputProps.runInBackground).toBe(false);
      expect(mocks.latestChatInputProps.initialConversationSettings).toEqual(
        entryDefaults.quick_question.conversation_settings,
      );
    });
    expect(readChatConversationFilters().filter).toBe("normal");
  });

  it("derives the correct mode from the case type for legacy links", async () => {
    window.sessionStorage.setItem("chat_new_run_in_background", "0");
    const legacyWorkflow: ShowcaseCase = {
      ...featuredCase,
      id: "legacy-workflow",
      type: "workflow",
      tasks: [featuredCase.tasks[0]],
    };
    mocks.listShowcaseCases.mockResolvedValue({
      cases: [legacyWorkflow],
      categories: [],
      total: 1,
    });

    render(
      <MemoryRouter initialEntries={[
        "/agent/chat/home?showcase_case=legacy-workflow",
      ]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.latestChatInputProps.runInBackground).toBe(true);
      expect(readChatConversationFilters().filter).toBe("task");
    });
  });

  it("blocks new conversations until failed defaults can be reloaded", async () => {
    mocks.getChatSettings.mockRejectedValueOnce(new Error("offline"));
    window.sessionStorage.setItem("chat_new_run_in_background", "1");

    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("high");
      expect(mocks.latestChatInputProps.initialConversationSettings).toEqual({
        chat_executor: "lazymind",
        enable_workflow: true,
        workflow_mode: "dynamic",
        enable_subagent: true,
      });
    });
    expect(screen.getByText("settingsPage.tasks.entryDefaultsLoadFailed")).toBeInTheDocument();
    expect(mocks.latestChatInputProps.disabled).toBe(true);

    fireEvent.click(screen.getByRole("button", {
      name: "settingsPage.tasks.retryEntryDefaults",
    }));

    await waitFor(() => {
      expect(mocks.latestChatInputProps.disabled).toBe(false);
      expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("max");
      expect(mocks.latestChatInputProps.initialConversationSettings).toEqual(
        entryDefaults.new_task.conversation_settings,
      );
    });
  });

  it("mounts an existing conversation from the detail route without applying entry defaults", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home/conversation-1"]}>
        <Routes>
          <Route
            path="/agent/chat/home/:conversationId"
            element={<NewChatPage />}
          />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByTestId("chat-layout")).toBeVisible();
    expect(mocks.latestChatLayoutProps.conversationId).toBe("conversation-1");
    expect(mocks.setThinkingDepth).not.toHaveBeenCalled();
    await waitFor(() => expect(mocks.getChatSettings).toHaveBeenCalledOnce());
    await waitFor(() => expect(
      screen.queryByText("settingsPage.tasks.entryDefaultsLoading"),
    ).not.toBeInTheDocument());
    expect(mocks.setThinkingDepth).not.toHaveBeenCalled();
  });

  it("stops applying entry defaults after an existing conversation is selected", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.setThinkingDepth).toHaveBeenLastCalledWith("low");
    });
    mocks.setThinkingDepth.mockClear();

    act(() => {
      window.dispatchEvent(new CustomEvent("lazymind:chat-select-conversation", {
        detail: { conversationId: "conversation-1", source: "sidebar" },
      }));
    });

    await waitFor(() => {
      expect(screen.getByRole("textbox", {
        name: "chat-input",
        hidden: true,
      })).not.toBeVisible();
    });
    expect(mocks.setThinkingDepth).not.toHaveBeenCalled();
  });

  it("keeps the Skill selector visible and reveals functions only after selection", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.skill.options).toEqual([
        {
          value: featuredCase.id,
          label: featuredCase.title,
          description: "productshowcase.capabilitySeparatorPRD",
        },
      ]);
    });
    expect(mocks.latestChatInputProps.showcaseSelection.skill.value).toBeUndefined();
    expect(mocks.latestChatInputProps.showcaseSelection.skill.placeholder).toBe(
      "showcase.chooseSkill",
    );
    expect(mocks.latestChatInputProps.showcaseSelection.task).toBeUndefined();

    act(() => {
      mocks.latestChatInputProps.showcaseSelection.skill.onChange(featuredCase.id);
    });

    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.skill.value).toBe(featuredCase.id);
      expect(mocks.latestChatInputProps.showcaseSelection.task).toBeDefined();
    });

    fireEvent.click(screen.getByRole("button", { name: "showcase.clearCase" }));
    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.skill.value).toBeUndefined();
      expect(mocks.latestChatInputProps.showcaseSelection.task).toBeUndefined();
    });
  });

  it("unmounts a stale chat layout when starting a new chat without a route change", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    act(() => {
      window.dispatchEvent(new CustomEvent("lazymind:chat-select-conversation", {
        detail: { conversationId: "temporary-conversation", source: "sidebar" },
      }));
    });
    await waitFor(() => expect(screen.getByTestId("chat-layout")).toBeVisible());

    act(() => {
      window.dispatchEvent(new CustomEvent("lazymind:chat-select-conversation", {
        detail: { conversationId: "", source: "sidebar" },
      }));
    });

    await waitFor(() => expect(screen.queryByTestId("chat-layout")).not.toBeInTheDocument());
    expect(screen.getByRole("textbox", { name: "chat-input" })).toBeVisible();

    act(() => {
      mocks.latestChatInputProps.setIsChatContent(true);
    });
    await waitFor(() => expect(screen.getByTestId("chat-layout")).toBeVisible());
    expect(mocks.latestChatLayoutProps.conversationId).toBe("");
  });

  it("keeps template controls and capability cards while the user edits the template", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );
    await waitFor(() => expect(
      screen.queryByText("settingsPage.tasks.entryDefaultsLoading"),
    ).not.toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "试一试模板" }));

    expect(screen.getByRole("textbox", { name: "chat-input" })).toHaveValue(
      "showcase.fullCapabilityPrompt",
    );
    expect(screen.getByRole("region", { name: "featured-cases" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "showcase.clearCase" })).toBeEnabled();
    expect(screen.queryByText("prompt-suggestions")).not.toBeInTheDocument();

    fireEvent.change(screen.getByRole("textbox", { name: "chat-input" }), {
      target: { value: "showcase.fullCapabilityPrompt，补充用户要求" },
    });

    expect(screen.getByRole("region", { name: "featured-cases" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "showcase.clearCase" })).toBeEnabled();
    expect(screen.queryByText("prompt-suggestions")).not.toBeInTheDocument();
  });

  it("clears an inserted template and returns to the empty welcome state", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );
    await waitFor(() => expect(
      screen.queryByText("settingsPage.tasks.entryDefaultsLoading"),
    ).not.toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "试一试模板" }));
    mocks.clearFiles.mockClear();
    fireEvent.click(screen.getByRole("button", { name: "showcase.clearCase" }));

    expect(screen.getByRole("textbox", { name: "chat-input" })).toHaveValue("");
    expect(screen.getByRole("region", { name: "featured-cases" })).toBeInTheDocument();
    expect(screen.queryByText("prompt-suggestions")).not.toBeInTheDocument();
    expect(mocks.clearFiles).toHaveBeenCalledOnce();
  });

  it("switches between the complete capability and configured functions", async () => {
    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );
    await waitFor(() => expect(mocks.listShowcaseCases).toHaveBeenCalledOnce());

    fireEvent.click(screen.getByRole("button", { name: "试一试模板" }));

    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.task.value).toBe(
        "__full_capability__",
      );
    });
    expect(mocks.latestChatInputProps.showcaseSelection.task.options).toEqual([
      { value: "__full_capability__", label: "showcase.fullCapability" },
      { value: "product-plan", label: "产品方案", description: "生成产品方案" },
      { value: "product-review", label: "产品评审", description: "评审产品方案" },
    ]);
    expect(mocks.latestChatInputProps.showcaseSelection.task.disabled).toBe(false);

    act(() => {
      mocks.latestChatInputProps.showcaseSelection.task.onChange("product-review");
    });
    expect(screen.getByRole("textbox", { name: "chat-input" })).toHaveValue(
      "帮我评审这份产品方案",
    );
  });

  it("shows a fixed complete-capability selector for a single-function Skill", async () => {
    const singleFunctionCase: ShowcaseCase = {
      ...featuredCase,
      id: "single-function",
      tasks: [featuredCase.tasks[0]],
    };
    mocks.listShowcaseCases.mockResolvedValue({
      cases: [singleFunctionCase],
      categories: [],
      total: 1,
    });

    render(
      <MemoryRouter initialEntries={["/agent/chat/home?showcase_case=single-function"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.task.options).toEqual([
        { value: "__full_capability__", label: "showcase.fullCapability" },
      ]);
    });
    expect(mocks.latestChatInputProps.showcaseSelection.task.disabled).toBe(true);
    expect(screen.getByRole("textbox", { name: "chat-input" })).toHaveValue(
      "帮我生成一份产品方案",
    );
  });

  it("limits quick selection to the first five configured capabilities", async () => {
    const cases = Array.from({ length: 6 }, (_, index): ShowcaseCase => ({
      ...featuredCase,
      id: `featured-${index + 1}`,
      title: `精选能力 ${index + 1}`,
      featured_order: index + 1,
    }));
    mocks.listShowcaseCases.mockResolvedValue({ cases, categories: [], total: cases.length });

    render(
      <MemoryRouter initialEntries={["/agent/chat/home"]}>
        <NewChatPage />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.skill.options).toHaveLength(5);
    });
    expect(mocks.latestChatInputProps.showcaseSelection.skill.options[4]?.value).toBe(
      "featured-5",
    );
    expect(mocks.latestChatInputProps.showcaseSelection.skill.moreLabel).toBe(
      "showcase.exploreMoreCapabilities",
    );
  });

  it.each(["chat", "work"])("opens the paper collection view from %s quick selection", async (mode) => {
    mocks.listShowcaseCases.mockResolvedValue({ cases: [{ ...featuredCase, id: "paper-reading", title: "论文阅读", type: "page", page_action: "open_paper_library", tasks: [] }], categories: [] });
    render(<MemoryRouter initialEntries={[`/agent/chat/home?showcase_entry=${mode}`]}><Routes>
      <Route path="/agent/chat/home" element={<NewChatPage />} />
      <Route path="/lib/knowledge/list" element={<span>论文集选择</span>} />
    </Routes></MemoryRouter>);
    await waitFor(() => expect(mocks.latestChatInputProps.showcaseSelection.skill.options[0]?.label).toBe("论文阅读"));
    act(() => mocks.latestChatInputProps.showcaseSelection.skill.onChange("paper-reading"));
    expect(await screen.findByText("论文集选择")).toBeInTheDocument();
    expect(mocks.latestChatInputProps.value).not.toContain("论文阅读");
  });

  it("shows topic explainer in chat quick selection, hides it in work, and offers a back-to-chat exit", async () => {
    mocks.listShowcaseCases.mockResolvedValue({
      cases: [
        { ...featuredCase, id: "paper-reading", title: "论文阅读", type: "page", page_action: "open_paper_library", featured_order: 1, tasks: [] },
        { ...featuredCase, id: "topic-explainer", title: "知识讲解", type: "page", page_action: "open_topic_explainer", featured_order: 2, tasks: [] },
      ],
      categories: [],
    });
    const view = render(
      <MemoryRouter initialEntries={["/agent/chat/home?showcase_entry=work"]}>
        <NewChatPage />
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.skill.options.map((option: { value: string }) => option.value)).toEqual(["paper-reading"]);
    });
    view.unmount();

    render(
      <MemoryRouter initialEntries={["/agent/chat/home?showcase_entry=chat"]}>
        <NewChatPage />
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(mocks.latestChatInputProps.showcaseSelection.skill.options.map((option: { value: string }) => option.value)).toEqual([
        "paper-reading",
        "topic-explainer",
      ]);
    });
    act(() => mocks.latestChatInputProps.showcaseSelection.skill.onChange("topic-explainer"));
    const exitButton = await screen.findByRole("button", { name: "chat.topicExplainer.backToChat" });
    expect(screen.getByRole("heading", { name: "chat.topicExplainer.title" })).toBeInTheDocument();

    fireEvent.click(exitButton);
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "chat.topicExplainer.backToChat" })).not.toBeInTheDocument();
    });
    expect(mocks.latestChatInputProps.runInBackground).toBe(false);
  });
});
