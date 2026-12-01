import { describe, expect, it } from "vitest";
import { ChatConversationsResponseFinishReasonEnum } from "@/api/generated/chatbot-client";
import type { ChatModelSwitchRecord } from "@/api/generated/core-client";
import { RoleTypes } from "@/modules/chat/constants/common";
import { MailConfirmationReplayStore } from "./mailConfirmationReplay";
import {
  buildChatMessageListFromHistory,
  getCitationFromText,
  getCitationsFromText,
  getRegenerationInputs,
  isAskPendingReadOnly,
  mergeAskPending,
  mergeChatMessageLists,
  mergeConversationTrailIntoMessageList,
  normalizeMessageInputs,
  normalizeImportedUserText,
  shouldRenderAskPending,
  unansweredMailDrafts,
  mailDraftCardsReadOnly,
  stripAskUserReceipt,
  stripCitationFromText,
} from "./message";

describe("mail confirmation replay isolation", () => {
  const payload = { mail_draft_confirm_id: "draft", mail_draft_confirm_revision: 2,
    mail_draft_patch: { body: "original", attachments: [{ filename: "a.txt", content_base64: "YWJj" }] } };
  it("snapshots payloads and rejects conversation, turn and revision mutations", () => {
    const store = new MailConfirmationReplayStore();
    const input = structuredClone(payload);
    const key = store.put("conversation-a", "turn-a", input);
    input.mail_draft_patch.body = "changed";
    expect(store.get(key, "conversation-a", "turn-a", payload)).toEqual(payload);
    expect(store.get(key, "conversation-b", "turn-a", payload)).toBeUndefined();
    expect(store.get(key, "conversation-a", "turn-b", payload)).toBeUndefined();
    expect(store.get(key, "conversation-a", "turn-a", { ...payload, mail_draft_confirm_revision: 3 })).toBeUndefined();
    const replay = store.get(key, "conversation-a", "turn-a", payload)!;
    replay.mail_draft_patch!.body = "mutated retry";
    expect(store.get(key, "conversation-a", "turn-a", payload)).toEqual(payload);
  });
  it("bounds retention and never substitutes a newer payload for an evicted turn", () => {
    const store = new MailConfirmationReplayStore(1, 2048);
    const first = store.put("a", "first", payload);
    store.put("a", "second", payload);
    expect(store.get(first, "a", "first", payload)).toBeUndefined();
    const oversized = store.put("a", "large", { ...payload, mail_draft_patch: { body: "x".repeat(2048) } });
    expect(store.get(oversized, "a", "large", payload)).toBeUndefined();
  });
});

describe("mail confirmation history reconciliation", () => {
  it("retains only the matching unchanged turn's volatile replay key", () => {
    const metadata = { mail_draft_confirm_id: "draft", mail_draft_confirm_revision: 2 };
    const api = buildChatMessageListFromHistory([{ id: "history", query: "Confirm", mail_confirmation: metadata }]);
    const cached = api.map(item => ({ ...item }));
    cached[0].mail_confirmation_replay_key = "volatile-key";
    expect(mergeChatMessageLists(api, cached)[0].mail_confirmation_replay_key).toBe("volatile-key");
    for (const changed of [
      { ...api[0], delta: "Edited request" },
      { ...api[0], mail_confirmation: { ...metadata, mail_draft_confirm_revision: 3 } },
      { ...api[0], mail_confirmation: undefined },
    ]) {
      expect(mergeChatMessageLists([changed, api[1]], cached)[0].mail_confirmation_replay_key).toBeUndefined();
    }
  });
});

describe("normalizeImportedUserText", () => {
  it("shows only the request body from an existing Codex transport envelope", () => {
    expect(normalizeImportedUserText(`# Files mentioned by the user:

## image.png: /tmp/image.png

## My request for Codex:
修复界面
<image name="Image #1" path="/tmp/image.png"></image>`)).toBe("修复界面");
  });
});

describe("isAskPendingReadOnly", () => {
  it("keeps the latest unanswered Ask interactive after history reload", () => {
    expect(isAskPendingReadOnly(false, true)).toBe(false);
  });

  it("disables answered or superseded Ask cards", () => {
    expect(isAskPendingReadOnly(true, true)).toBe(true);
    expect(isAskPendingReadOnly(false, false, true)).toBe(true);
  });

  it("keeps an unanswered Ask interactive when only assistant placeholders follow it", () => {
    expect(isAskPendingReadOnly(false, false, false)).toBe(false);
  });
});

describe("shouldRenderAskPending", () => {
  it("keeps answered and superseded Ask cards in the transcript", () => {
    expect(shouldRenderAskPending(false, true)).toBe(true);
    expect(shouldRenderAskPending(true, true)).toBe(true);
    expect(shouldRenderAskPending(false, false, true)).toBe(true);
  });

  it("keeps a resumable Ask when only an assistant placeholder follows it", () => {
    expect(shouldRenderAskPending(false, false, false)).toBe(true);
  });
});

describe("unansweredMailDrafts", () => {
  it("keeps sibling drafts after one confirmation", () => {
    const remaining = unansweredMailDrafts(
      {
        mail_drafts: [
          { draft_id: "draft_one", status: "draft" },
          { draft_id: "draft_two", status: "draft" },
        ],
      },
      ["draft_one"],
    );
    expect(remaining.map((item) => item.draft_id)).toEqual(["draft_two"]);
  });
});

describe("mailDraftCardsReadOnly", () => {
  it("keeps remaining drafts editable after a later user turn", () => {
    expect(mailDraftCardsReadOnly(false, false)).toBe(false);
  });

  it("locks cards only after the whole ask is answered", () => {
    expect(mailDraftCardsReadOnly(false, true)).toBe(true);
  });
});

describe("mergeAskPending", () => {
  it("replaces question-specific metadata across ask IDs while retaining mail receipts", () => {
    const previous = { ask_id: "old", title: "Delete", description: "Old target", title_i18n_key: "old.title",
      knowledge_management: { confirmation_id: "old" }, knowledge_management_preview: { impact: "Delete" },
      user_env_delete: { id: "env" }, env_input: { name: "SECRET" }, skill_ambiguity: { candidates: ["old"] },
      questions: [{ text: "Old?", type: "boolean" }], mail_draft: { draft_id: "mail", status: "sent" } };
    const incoming = { ask_id: "new", questions: [{ text: "Next?", type: "single", choices: ["Stop"] }] };
    const merged = mergeAskPending(previous, incoming);
    for (const key of ["title", "description", "title_i18n_key", "knowledge_management", "knowledge_management_preview", "user_env_delete", "env_input", "skill_ambiguity"]) {
      expect(merged[key]).toBeUndefined();
    }
    expect(merged.questions).toEqual(incoming.questions);
    expect(merged.mail_draft_only).toBe(false);
    expect(merged.mail_drafts).toEqual([previous.mail_draft]);
  });
  it("keeps metadata for a partial update to the same question", () => {
    const previous = { ask_id: "same", title: "Question", questions: [{ text: "When?", type: "text" }] };
    expect(mergeAskPending(previous, { ask_id: "same", description: "Detail" })).toMatchObject(previous);
  });

  it("keeps ordinary questions distinguishable when mail cards precede them", () => {
    const merged = mergeAskPending(
      { ask_id: "mail", mail_draft: { draft_id: "a", status: "sent" } },
      { ask_id: "question", questions: [{ text: "Which report next?", type: "text" }] },
    );
    expect(merged.mail_draft_only).toBe(false);
    expect(merged.questions[0].text).toBe("Which report next?");
    expect(merged.mail_drafts).toHaveLength(1);
  });
  it("does not regress a sent receipt when an older preview arrives late", () => {
    const previous = { mail_draft: { draft_id: "a", revision: 2, status: "sent", attachments: ["report.pdf"] } };
    const merged = mergeAskPending(previous, { mail_draft: { draft_id: "a", revision: 1, status: "draft", attachments: [] } });
    expect(merged.mail_draft).toEqual(previous.mail_draft);
  });
  it("keeps sent terminal at the same revision", () => {
    const merged = mergeAskPending(
      { mail_draft: { draft_id: "a", revision: 2, status: "sent", attachments: ["report.pdf"] } },
      { mail_draft: { draft_id: "a", revision: 2, status: "draft", attachments: [] } },
    );
    expect(merged.mail_draft.status).toBe("sent");
    expect(merged.mail_draft.attachments).toEqual(["report.pdf"]);
  });
  it("keeps every mail draft card from later stream frames", () => {
    const merged = mergeAskPending(
      { ask_id: "a1", mail_draft: { draft_id: "draft_one", subject: "one" } },
      { ask_id: "a2", mail_draft: { draft_id: "draft_two", subject: "two" } },
    );
    expect(merged.mail_drafts.map((item: { draft_id: string }) => item.draft_id)).toEqual([
      "draft_one",
      "draft_two",
    ]);
  });

  it("keeps earlier attachment names when a later sent frame omits them", () => {
    const merged = mergeAskPending(
      {
        ask_id: "a1",
        mail_draft: { draft_id: "draft_one", attachments: ["invoice.pdf"], status: "draft" },
      },
      {
        ask_id: "a1",
        mail_draft: { draft_id: "draft_one", status: "sent" },
      },
    );
    expect(merged.mail_draft.attachments).toEqual(["invoice.pdf"]);
    expect(merged.mail_draft.status).toBe("sent");
  });

  it("clears attachments when a later frame explicitly sends an empty list", () => {
    const merged = mergeAskPending(
      {
        ask_id: "a1",
        mail_draft: { draft_id: "draft_one", attachments: ["invoice.pdf"], status: "draft" },
      },
      {
        ask_id: "a1",
        mail_draft: { draft_id: "draft_one", attachments: [], status: "draft" },
      },
    );
    expect(merged.mail_draft.attachments).toEqual([]);
  });
});

describe("stripAskUserReceipt", () => {
  it("returns an empty string when the receipt pattern matches and an ask is pending", () => {
    const text = "Question sent to user (ask_id=abc). Waiting for answer on next turn.";
    expect(stripAskUserReceipt(text, true)).toBe("");
  });

  it("keeps the text unchanged when no ask is pending", () => {
    const text = "Question sent to user (ask_id=abc). Waiting for answer on next turn.";
    expect(stripAskUserReceipt(text, false)).toBe(text);
  });

  it("keeps unrelated text unchanged even when a ask is pending", () => {
    expect(stripAskUserReceipt("just a normal reply", true)).toBe("just a normal reply");
  });

  it("handles undefined input", () => {
    expect(stripAskUserReceipt(undefined, true)).toBe("");
  });

  it("renders ask_user protocol content without leaking internal tags", () => {
    expect(
      stripAskUserReceipt(
        "<ask_user>\n请问您更偏好哪个目的地？\n</ask_user>",
        false,
      ),
    ).toBe("请问您更偏好哪个目的地？");
  });

  it("hides an unfinished ask_user opening tag while streaming", () => {
    expect(stripAskUserReceipt("<ask_user>正在确认需求", false)).toBe(
      "正在确认需求",
    );
  });
});

describe("normalizeMessageInputs", () => {
  it("returns an empty array for non-array input with no fallback text", () => {
    expect(normalizeMessageInputs(null)).toEqual([]);
  });

  it("clones and returns provided inputs unchanged when a text input already exists", () => {
    const inputs = [{ input_type: "text", text: "hi" }];
    const result = normalizeMessageInputs(inputs, "ignored fallback");
    expect(result).toEqual([{ input_type: "text", text: "hi" }]);
    expect(result[0]).not.toBe(inputs[0]);
  });

  it("prepends a fallback text input when there is no existing text input", () => {
    const inputs = [{ input_type: "image", input_base64: "abc" }];
    const result = normalizeMessageInputs(inputs as never, "fallback text");
    expect(result[0]).toEqual({ input_type: "text", text: "fallback text" });
    expect(result).toHaveLength(2);
  });

  it("filters out falsy items from the input array", () => {
    const inputs = [null, { input_type: "text", text: "ok" }, undefined];
    const result = normalizeMessageInputs(inputs as never);
    expect(result).toEqual([{ input_type: "text", text: "ok" }]);
  });

  it("does not prepend fallback text when the trimmed fallback is empty", () => {
    const result = normalizeMessageInputs([], "   ");
    expect(result).toEqual([]);
  });
});

describe("getRegenerationInputs", () => {
  it("returns an empty array when there is no user message", () => {
    expect(getRegenerationInputs(undefined)).toEqual([]);
  });

  it("derives inputs from delta when inputs are absent", () => {
    const result = getRegenerationInputs({ delta: "hello" });
    expect(result).toEqual([{ input_type: "text", text: "hello" }]);
  });

  it("preserves existing structured inputs", () => {
    const result = getRegenerationInputs({
      inputs: [{ input_type: "text", text: "hi" }],
      delta: "hi",
    });
    expect(result).toEqual([{ input_type: "text", text: "hi" }]);
  });
});

describe("citation helpers", () => {
  it("extracts a single citation from text", () => {
    const text = "<cite_message>quoted part</cite_message>\nfollow up";
    expect(getCitationFromText(text)).toBe("quoted part");
  });

  it("returns an empty string when there is no citation", () => {
    expect(getCitationFromText("no citation here")).toBe("");
  });

  it("extracts multiple citations from text", () => {
    const text = "<cite_message>one</cite_message><cite_message>two</cite_message>body";
    expect(getCitationsFromText(text)).toEqual(["one", "two"]);
  });

  it("returns an empty array when there are no citations", () => {
    expect(getCitationsFromText("plain text")).toEqual([]);
  });

  it("strips all citations and trims the remaining text", () => {
    const text = "<cite_message>one</cite_message>  actual question  ";
    expect(stripCitationFromText(text)).toBe("actual question");
  });
});

describe("buildChatMessageListFromHistory", () => {
  it("restores the explainer choice for retry after reload", () => {
    const document_context = { technical_explainer: "harness", include_current_paper: false, duration_minutes: 15 };
    const [user] = buildChatMessageListFromHistory([{ id: "h1", query: "Shortest job first", document_context }]);
    expect(user.document_context).toEqual(document_context);
  });

  it("uses a persisted image URI when imported history has no base64 payload", () => {
    const list = buildChatMessageListFromHistory([
      {
        id: "history-1",
        query: "hello",
        input: [
          { input_type: "text", text: "hello" },
          { input_type: "image", uri: "/static-files/imported/image.png", file_id: "image.png" },
        ],
      },
    ], { reverseHistory: false });

    expect(list[0].images).toEqual([
      { base64: "/static-files/imported/image.png", uid: "image.png" },
    ]);
  });
  it("returns an empty list for null/undefined history", () => {
    expect(buildChatMessageListFromHistory(null)).toEqual([]);
    expect(buildChatMessageListFromHistory(undefined)).toEqual([]);
  });

  it("builds a user/assistant pair per record and reverses history by default", () => {
    const history = [
      { id: "h1", query: "first question", result: "first answer", create_time: "t1" },
      { id: "h2", query: "second question", result: "second answer", create_time: "t2" },
    ];

    const list = buildChatMessageListFromHistory(history);

    // reverseHistory defaults to true, so record h2 is processed first.
    expect(list).toHaveLength(4);
    expect(list[0]).toMatchObject({ role: RoleTypes.USER, delta: "second question" });
    expect(list[1]).toMatchObject({ role: RoleTypes.ASSISTANT, delta: "second answer" });
    expect(list[2]).toMatchObject({ role: RoleTypes.USER, delta: "first question" });
    expect(list[3]).toMatchObject({ role: RoleTypes.ASSISTANT, delta: "first answer" });
  });

  it("keeps original order when reverseHistory is false", () => {
    const history = [
      { id: "h1", query: "q1", result: "a1" },
      { id: "h2", query: "q2", result: "a2" },
    ];

    const list = buildChatMessageListFromHistory(history, { reverseHistory: false });

    expect(list[0]).toMatchObject({ delta: "q1" });
    expect(list[2]).toMatchObject({ delta: "q2" });
  });

  it("restores the authoritative external execution projection", () => {
    const execution = {
      run_id: "run-1",
      history_id: "h1",
      provider: "codex",
      status: "completed" as const,
      host_online: false,
      claim_count: 2,
      recovery_count: 1,
      event_count: 4,
      invocation: { total: 1, running: 0, succeeded: 1, failed: 0, interrupted: 0, tools: ["workflow.state"] },
      workflows: [],
      artifact_count: 0,
      artifact_revision_count: 0,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:01Z",
    };
    const list = buildChatMessageListFromHistory([
      { id: "h1", query: "q", result: "a", execution },
    ]);
    expect(list[1]).toMatchObject({ role: RoleTypes.ASSISTANT, execution });
  });

  it("renders observed external activity as the original user message only", () => {
    const list = buildChatMessageListFromHistory([
      { id: "h1", query: "查看有哪些知识库", result: "", external_user_only: true },
    ]);
    expect(list).toEqual([
      expect.objectContaining({ role: RoleTypes.USER, delta: "查看有哪些知识库" }),
    ]);
  });

  it("strips citation markers from the displayed user query by default", () => {
    const history = [
      { id: "h1", query: "<cite_message>ctx</cite_message>real question", result: "answer" },
    ];

    const list = buildChatMessageListFromHistory(history);

    expect(list[0]).toMatchObject({
      delta: "real question",
      cite_message: "ctx",
      cite_messages: ["ctx"],
    });
  });

  it("keeps the raw query when stripCitations is false", () => {
    const history = [
      { id: "h1", query: "<cite_message>ctx</cite_message>real question", result: "answer" },
    ];

    const list = buildChatMessageListFromHistory(history, { stripCitations: false });

    expect(list[0]!.delta).toBe("<cite_message>ctx</cite_message>real question");
  });

  it("marks the last assistant message as unfinished while isGenerating is true", () => {
    const history = [{ id: "h1", query: "q1", result: "a1" }];

    const list = buildChatMessageListFromHistory(history, { isGenerating: true });

    expect(list).toHaveLength(2);
    expect(list[1]).toMatchObject({
      role: RoleTypes.ASSISTANT,
      finish_reason: ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
    });
  });

  it("appends a placeholder user/assistant pair when isGenerating is true but there is no history yet", () => {
    const list = buildChatMessageListFromHistory([], { isGenerating: true });

    expect(list).toHaveLength(2);
    expect(list[0]).toMatchObject({ role: RoleTypes.USER, is_resumed: true });
    expect(list[1]).toMatchObject({
      role: RoleTypes.ASSISTANT,
      finish_reason: ChatConversationsResponseFinishReasonEnum.FinishReasonUnspecified,
    });
  });

  it("restores ask_pending state onto the assistant message", () => {
    const history = [
      {
        id: "h1",
        query: "q1",
        result: "a1",
        ask_pending: { question: "which one?" },
        ask_saved_answers: { a: "1" },
        ask_answered: true,
      },
    ];

    const list = buildChatMessageListFromHistory(history);
    const assistantMessage = list[1] as Record<string, unknown>;

    expect(assistantMessage.ask_pending).toEqual({ question: "which one?" });
    expect(assistantMessage.ask_saved_answers).toEqual({ a: "1" });
    expect(assistantMessage.ask_answered).toBe(true);
  });

  it("restores public model switch records without changing the selected route", () => {
    const records: ChatModelSwitchRecord[] = [{ event_id: "switch", switch_index: 1,
      reason_code: "model_config_unavailable", context_compacted: false,
      from_max_input_tokens: null, to_max_input_tokens: null,
      from: { candidate_id: "own:a", source: "own", model_id: "a", provider_group_id: "" },
      to: { candidate_id: "own:b", source: "own", model_id: "b", provider_group_id: "group" } }];
    const route = { mode: "fixed", model_id: "b" };
    const cursor = { run_id: "restored-run", call_index: 2, phase: "rollback" as const };
    const list = buildChatMessageListFromHistory([{ id: "history", query: "task", result: "answer",
      model_switches: records, model_route: route, model_output: cursor }] as any);
    expect(list[1]).toMatchObject({ model_switches: records, model_route: route, model_output: cursor });
    expect(buildChatMessageListFromHistory([{ id: "old", query: "old task", result: "answer" }])[1].model_switches).toBeUndefined();
  });

  it("restores performance metrics onto the assistant message", () => {
    const metrics = {
      schema_version: 1,
      steps: 2,
      wall_ms: 1000,
      model_ms: 800,
      input_tokens: 100,
      output_tokens: 20,
      cached_tokens: 40,
    };
    const list = buildChatMessageListFromHistory([
      {
        id: "h1",
        seq: 3,
        query: "q1",
        result: "a1",
        run_id: "run-1",
        performance_metrics: metrics,
      },
    ] as any);

    expect(list[1]).toMatchObject({
      role: RoleTypes.ASSISTANT,
      run_id: "run-1",
      performance_metrics: metrics,
    });
  });

  it("restores archived failure attempts before the latest answer", () => {
    const switches: ChatModelSwitchRecord[] = [{ event_id: "failed-run-switch", switch_index: 1,
      reason_code: "rate_limited", context_compacted: false,
      from_max_input_tokens: null, to_max_input_tokens: null,
      from: { candidate_id: "own:a", source: "own", model_id: "a", provider_group_id: "a" },
      to: { candidate_id: "own:b", source: "own", model_id: "b", provider_group_id: "b" } }];
    const failedTerminal = {
      status: "failed",
      reason: "model_failure",
      code: "rate_limited",
      partial_output: true,
      diagnostic_id: "diagnostic-1",
    };
    const list = buildChatMessageListFromHistory([
      {
        id: "h1",
        query: "q1",
        result: "latest answer",
        failed_attempts: [
          {
            result: "partial answer",
            run_id: "run-failed-1",
            run_status: "failed",
            run_terminal: failedTerminal,
            model_switches: switches,
            model_route: {
              mode: "auto",
              provider_name: "Fast",
              model_name: "fast-free",
              reason: "simple_task",
            },
            create_time: "2026-09-01T00:00:00Z",
          },
        ],
      },
    ]);

    expect(list).toHaveLength(3);
    expect(list[1]).toMatchObject({
      role: RoleTypes.ASSISTANT,
      history_id: "h1:failed:run-failed-1",
      original_history_id: "h1",
      delta: "partial answer",
      run_terminal: failedTerminal,
      model_switches: switches,
      model_route: {
        mode: "auto",
        provider_name: "Fast",
        model_name: "fast-free",
        reason: "simple_task",
      },
      archived_failure: true,
    });
    expect(list[2]).toMatchObject({
      role: RoleTypes.ASSISTANT,
      history_id: "h1",
      delta: "latest answer",
    });
  });

  it("separates image and file inputs into their respective arrays", () => {
    const history = [
      {
        id: "h1",
        query: "with attachments",
        result: "ok",
        input: [
          { input_type: "text", text: "with attachments" },
          { input_type: "image", input_base64: "b64", file_id: "img1" },
          { input_type: "file", uri: "s3://bucket/report.pdf", file_id: "file1" },
        ],
      },
    ];

    const list = buildChatMessageListFromHistory(history);
    const userMessage = list[0] as Record<string, unknown>;

    expect(userMessage.images).toEqual([{ base64: "b64", uid: "img1" }]);
    expect(userMessage.files).toEqual([{ name: "report.pdf", uid: "file1", uri: "s3://bucket/report.pdf" }]);
  });
});

describe("mergeConversationTrailIntoMessageList", () => {
  it("returns the original list unchanged when there are no trail items", () => {
    const list = [{ history_id: "h1" }];
    expect(mergeConversationTrailIntoMessageList(list, null)).toBe(list);
    expect(mergeConversationTrailIntoMessageList(list, [])).toBe(list);
  });

  it("merges trail metadata onto matching user messages by history_id", () => {
    const list = [{ history_id: "h1", seq: 1, role: RoleTypes.USER }];
    const trail = [{ history_id: "h1", seq: 5, depth: 2, source: "search" }];

    const merged = mergeConversationTrailIntoMessageList(list, trail as never);

    expect(merged).not.toBe(list);
    expect(merged[0]).toMatchObject({ seq: 5, trail_depth: 2, trail_source: "search" });
  });

  it("leaves assistant messages untouched even when a matching trail entry exists", () => {
    const list = [{ history_id: "h1", seq: 1, role: RoleTypes.ASSISTANT }];
    const trail = [{ history_id: "h1", seq: 5, depth: 2 }];

    const merged = mergeConversationTrailIntoMessageList(list, trail as never);

    expect(merged[0]).toEqual(list[0]);
  });

  it("returns the same list reference when nothing actually changes", () => {
    const list = [{
      history_id: "h1",
      role: RoleTypes.USER,
      seq: 5,
      trail_depth: 0,
      trail_parent_history_id: "",
      trail_source: "",
      trail_summary: "",
      trail_question: "",
      cite_history_ids: undefined,
    }];
    const trail = [{ history_id: "h1", seq: 5 }];

    const merged = mergeConversationTrailIntoMessageList(list, trail as never);

    expect(merged).toBe(list);
  });

  it("leaves items without a matching trail entry untouched", () => {
    const list = [{ history_id: "h1", role: RoleTypes.USER }, { history_id: "h2", role: RoleTypes.USER }];
    const trail = [{ history_id: "h1", seq: 9 }];

    const merged = mergeConversationTrailIntoMessageList(list, trail as never);

    expect(merged[1]).toEqual({ history_id: "h2", role: RoleTypes.USER });
  });
});

it("restores accepted steering messages from durable conversation history", () => {
  const list = buildChatMessageListFromHistory(
    [{
      id: "history-1",
      seq: 1,
      query: "original request",
      result: "adjusted answer",
      create_time: "2026-10-22T10:00:00Z",
      steering_messages: [{
        id: "follow-up-1",
        text: "focus on the budget",
        target_history_id: "history-1",
        accepted_at: "2026-10-22T10:00:01Z",
      }],
    }],
    { reverseHistory: false },
  );

  expect(list.map((item) => item.role)).toEqual([
    RoleTypes.USER,
    RoleTypes.USER,
    RoleTypes.ASSISTANT,
  ]);
  expect(list[1]).toMatchObject({
    id: "steering:follow-up-1",
    history_id: "history-1",
    delta: "focus on the budget",
    display_delta: "focus on the budget",
    create_time: "2026-10-22T10:00:01Z",
    steering_message: true,
    steering_follow_up_id: "follow-up-1",
  });
});

it("omits a reasoning-only assistant placeholder before an early steering message", () => {
  const list = buildChatMessageListFromHistory(
    [{
      id: "history-early-steer",
      seq: 1,
      query: "compare four cities",
      result: "<think>planning the comparison</think>final answer",
      assistant_remainder: "final answer",
      reasoning_content: "",
      create_time: "2026-10-22T10:00:00Z",
      steering_messages: [{
        id: "follow-up-early",
        text: "only compare Tianjin and Jinan",
        target_history_id: "history-early-steer",
        assistant_segment: "",
        reasoning_content: "planning the comparison",
        accepted_at: "2026-10-22T10:00:01Z",
      }],
    }],
    { reverseHistory: false },
  );

  expect(list.map((item) => [item.role, item.delta])).toEqual([
    [RoleTypes.USER, "compare four cities"],
    [RoleTypes.USER, "only compare Tianjin and Jinan"],
    [RoleTypes.ASSISTANT, "final answer"],
  ]);
  expect(list.some((item) => item.reasoning_content === "planning the comparison")).toBe(false);
});

it("restores every partial assistant segment around multiple steering messages", () => {
  const list = buildChatMessageListFromHistory(
    [{
      id: "history-1",
      seq: 1,
      query: "compare seven cities",
      result: "first partialsecond partialfinal answer",
      create_time: "2026-10-22T10:00:00Z",
      steering_messages: [
        {
          id: "follow-up-1",
          text: "only compare Tianjin and Jinan",
          target_history_id: "history-1",
          assistant_snapshot: "first partial",
          accepted_at: "2026-10-22T10:00:01Z",
        },
        {
          id: "follow-up-2",
          text: "budget under 2000",
          target_history_id: "history-1",
          assistant_snapshot: "first partialsecond partial",
          accepted_at: "2026-10-22T10:00:02Z",
        },
      ],
    }],
    { reverseHistory: false },
  );

  expect(list.map((item) => [item.role, item.delta])).toEqual([
    [RoleTypes.USER, "compare seven cities"],
    [RoleTypes.ASSISTANT, "first partial"],
    [RoleTypes.USER, "only compare Tianjin and Jinan"],
    [RoleTypes.ASSISTANT, "second partial"],
    [RoleTypes.USER, "budget under 2000"],
    [RoleTypes.ASSISTANT, "final answer"],
  ]);
  expect(list[1]).toMatchObject({
    history_id: "steering-segment:history-1:follow-up-1",
    original_history_id: "history-1",
    steering_segment: true,
    steering_follow_up_id: "follow-up-1",
  });
  expect(list[3]).toMatchObject({
    history_id: "steering-segment:history-1:follow-up-2",
    original_history_id: "history-1",
    steering_segment: true,
    steering_follow_up_id: "follow-up-2",
  });
  expect(list[5]).toMatchObject({
    history_id: "history-1",
    run_status: undefined,
  });
});

describe("mergeChatMessageLists", () => {
  it("prefers the cached list when it has content and no persisted overlap", () => {
    const api = [{ id: "api-1" }];
    const cached = [{ id: "cache-1" }];
    expect(mergeChatMessageLists(api, cached)).toBe(cached);
  });

  it("falls back to the api list when the cache is empty", () => {
    const api = [{ id: "api-1" }];
    expect(mergeChatMessageLists(api, [])).toBe(api);
    expect(mergeChatMessageLists(api, null)).toBe(api);
  });

  it("defaults to an empty array when both inputs are missing", () => {
    expect(mergeChatMessageLists(undefined, undefined)).toEqual([]);
  });

  it("deduplicates persisted ask_user turns while keeping unpersisted tail messages", () => {
    const api = [
      { role: RoleTypes.USER, history_id: "h1", delta: "run workflow" },
      {
        role: RoleTypes.ASSISTANT,
        history_id: "h1",
        delta: "need approval",
        ask_pending: { question: "approve?" },
      },
    ];
    const cached = [
      { role: RoleTypes.USER, history_id: "h1", delta: "run workflow" },
      {
        role: RoleTypes.ASSISTANT,
        history_id: "h1",
        delta: "need approval",
        ask_pending: { question: "approve?" },
      },
      { role: RoleTypes.USER, delta: "draft answer" },
    ];

    expect(mergeChatMessageLists(api, cached)).toEqual([
      ...api,
      { role: RoleTypes.USER, delta: "draft answer" },
    ]);
  });

  it("drops unkeyed cached duplicates once the same turn is present in api history", () => {
    const api = [
      { role: RoleTypes.USER, history_id: "h1", delta: "run workflow" },
      {
        role: RoleTypes.ASSISTANT,
        history_id: "h1",
        delta: "need approval",
        ask_pending: { question: "approve?" },
      },
    ];
    const cached = [
      { role: RoleTypes.USER, history_id: "h1", delta: "run workflow" },
      { role: RoleTypes.ASSISTANT, history_id: "h1", delta: "need approval" },
      { role: RoleTypes.USER, delta: "run workflow" },
      {
        role: RoleTypes.ASSISTANT,
        delta: "need approval",
        ask_pending: { question: "approve?" },
      },
    ];

    expect(mergeChatMessageLists(api, cached)).toEqual(api);
  });
});

it("renders unavailable inherited attachments as named placeholders", () => {
  const list = buildChatMessageListFromHistory([{ id: "h", query: "read file", result: "stored answer", input: [
    { input_type: "image", filename: "diagram.png", file_id: "img", fork_unavailable: true },
    { input_type: "file", filename: "report.pdf", file_id: "file", fork_unavailable: true },
  ] }]);
  expect(list[0].images).toEqual([]);
  expect(list[0].files).toEqual([{ name: "diagram.png", uid: "img", unavailable: true }, { name: "report.pdf", uid: "file", unavailable: true }]);
});

it("retains a reused attachment URI when restoring conversation history", () => {
  const [message] = buildChatMessageListFromHistory([{ id: "second-turn", query: "Read this again", input: [
    { input_type: "file", uri: "/static-files/report.pdf", filename: "report.pdf" },
  ] }]);
  expect(message.files[0]).toMatchObject({ name: "report.pdf", uri: "/static-files/report.pdf" });
});
