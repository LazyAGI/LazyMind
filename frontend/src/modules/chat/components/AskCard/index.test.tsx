import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { message } from "antd";
import { StrictMode } from "react";

import { TopicExplainerPreviewContext } from "../MarkdownViewer/TopicExplainerPreviewContext";
import AskCard, { type AskPending } from "./index";

import { askDraftStore } from "@/modules/chat/store/askAnswerDraft";

beforeEach(() => { askDraftStore.clear(); sessionStorage.clear(); });

vi.mock("react-i18next", () => ({
  initReactI18next: { type: "3rdParty", init: vi.fn() },
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

vi.mock("@/modules/chat/utils/chunkUpload", () => ({
  uploadFileInChunks: vi.fn(async () => "/uploads/template.pptx"),
}));

describe("AskCard read-only history", () => {
  it.each(["getItem", "setItem"] as const)("allows typing and navigation when browser storage.%s fails", method => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const storage = vi.spyOn(sessionStorage, method).mockImplementation(() => { throw new DOMException("Storage unavailable", method === "getItem" ? "SecurityError" : "QuotaExceededError"); });
    try {
      const props = { navigationKey: "storage-failure", askPending: { ask_id: "storage-failure", questions: [
        { text: "First", type: "text" as const }, { text: "Second", type: "text" as const },
      ] }, onSubmit: vi.fn() };
      const view = render(<AskCard {...props} />);
      fireEvent.change(screen.getByRole("textbox"), { target: { value: "Still editable" } });
      expect(screen.getByRole("textbox")).toHaveValue("Still editable");
      fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
      act(() => { window.dispatchEvent(new Event("pagehide")); });
      expect(screen.getByText("Second")).toBeVisible();
      view.unmount();
      render(<AskCard {...props} />);
      expect(screen.getByText("Second")).toBeVisible();
      expect(warn).toHaveBeenCalled();
    } finally { storage.mockRestore(); warn.mockRestore(); }
  });

  it("remembers the question without an answer edit and isolates conversation and card scopes", () => {
    const props = { askPending: { ask_id: "ask", questions: [
      { text: "First", type: "text" as const },
      { text: "Second", type: "text" as const },
      { text: "Third", type: "text" as const },
    ] }, onSubmit: vi.fn(), onAnswerChange: vi.fn(), navigationKey: "conversation-a:history:ask" };
    const view = render(<AskCard {...props} />);
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    expect(screen.getByText("Third")).toBeVisible();
    view.unmount();
    const restored = render(<AskCard {...props} />);
    expect(screen.getByText("Third")).toBeVisible();
    restored.rerender(<AskCard {...props} navigationKey="conversation-b:history:ask" />);
    expect(screen.getByText("First")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Go to question 2" }));
    restored.rerender(<AskCard {...props} />);
    expect(screen.getByText("Third")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardPrev/ }));
    restored.unmount();
    render(<AskCard {...props} />);
    expect(screen.getByText("Second")).toBeVisible();
    expect(props.onAnswerChange).not.toHaveBeenCalled();
  });

  it("remembers automatic advance after selecting an option", () => {
    vi.useFakeTimers();
    const props = { navigationKey: "auto-advance", askPending: { ask_id: "auto", questions: [
      { text: "Choose", type: "single" as const, choices: ["A", "B"] },
      { text: "Follow-up", type: "text" as const },
    ] }, onSubmit: vi.fn() };
    try {
      const view = render(<AskCard {...props} />);
      fireEvent.click(screen.getByRole("radio", { name: "A" }));
      act(() => { vi.advanceTimersByTime(180); });
      expect(screen.getByText("Follow-up")).toBeVisible();
      view.unmount();
      render(<AskCard {...props} />);
      expect(screen.getByText("Follow-up")).toBeVisible();
    } finally { vi.useRealTimers(); }
  });

  it.each(["-1", "3", "invalid"])("ignores an invalid saved question index (%s)", saved => {
    sessionStorage.setItem("askDraft:bounds", JSON.stringify({ questionIndex: saved === "invalid" ? saved : Number(saved) }));
    render(<AskCard navigationKey="bounds" askPending={{ ask_id: "bounds", questions: [
      { text: "Only question", type: "text" },
    ] }} onSubmit={vi.fn()} />);
    expect(screen.getByText("Only question")).toBeVisible();
  });

  it("does not write navigation storage while typing", () => {
    const write = vi.spyOn(sessionStorage, "setItem");
    try {
      render(<AskCard navigationKey="typing" askPending={{ ask_id: "typing", questions: [
        { text: "Text?", type: "text" },
      ] }} onSubmit={vi.fn()} />);
      write.mockClear();
      fireEvent.change(screen.getByRole("textbox"), { target: { value: "a" } });
      fireEvent.change(screen.getByRole("textbox"), { target: { value: "ab" } });
      expect(write).not.toHaveBeenCalled();
    } finally { write.mockRestore(); }
  });

  it("notifies draft changes once per edit when React replays state updaters", () => {
    const changed = vi.fn();
    render(<StrictMode><AskCard askPending={{ ask_id: "typing", questions: [
      { id: "text", text: "Text?", type: "text" },
    ] }} onAnswerChange={changed} onSubmit={vi.fn()} /></StrictMode>);
    const input = screen.getByRole("textbox");
    fireEvent.change(input, { target: { value: "a" } });
    fireEvent.change(input, { target: { value: "ab" } });
    expect(input).toHaveValue("ab");
    expect(changed.mock.calls).toEqual([
      [0, { type: "text", value: "a" }],
      [0, { type: "text", value: "ab" }],
    ]);
  });

  it("submits every optional question as unanswered without requiring any input", async () => {
    const submit = vi.fn().mockResolvedValue(true);
    render(<AskCard onSubmit={submit} askPending={{ ask_id: "optional", questions: [
      { id: "text", text: "Text?", type: "text", required: false, validation: { min_length: 5 } },
      { id: "single", text: "Single?", type: "single", required: false, choices: ["A", "B"] },
      { id: "multiple", text: "Multiple?", type: "multiple", required: false, choices: ["A", "B"] },
      { id: "boolean", text: "Boolean?", type: "boolean", required: false },
    ] }} />);
    for (let index = 0; index < 3; index++) {
      fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    }
    const button = screen.getByRole("button", { name: "chat.askCardSubmit" });
    expect(button).toBeEnabled();
    fireEvent.click(button);
    await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
    expect(submit.mock.calls[0][0].structured.questions.map((q: { answer: unknown }) => q.answer))
      .toEqual([null, null, null, null]);
  });

  it("does not carry answers from a previous card into a different field", () => {
    const props = { onSubmit: vi.fn() };
    const { rerender } = render(<AskCard {...props} askPending={{ ask_id: "first", questions: [
      { id: "topic", text: "Topic?", type: "text", required: true },
    ] }} />);
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "RAG" } });
    rerender(<AskCard {...props} askPending={{ ask_id: "second", questions: [
      { id: "length", text: "Length?", type: "text", required: true },
    ] }} />);
    expect(screen.getByRole("textbox")).toHaveValue("");
  });
  it.each(["再重试一次底图生成", "改用纯色背景", "不要重试"])("keeps the selected action separate from the retry question: %s", async value => {
    const submit = vi.fn().mockResolvedValue(false);
    const text = "重试底图生成，还是选择其他方式？";
    const choices = ["再重试一次底图生成", "改用纯色背景", "不要重试"];
    render(<AskCard onSubmit={submit} askPending={{ ask_id: "recover", questions: [{
      id: "next", text, type: "single", required: true, choices,
    }] }} />);
    fireEvent.click(screen.getByRole("radio", { name: value }));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await waitFor(() => expect(submit).toHaveBeenCalledOnce());
    expect(submit.mock.calls[0][0]).toMatchObject({
      text: text + ": " + value,
      structured: { ask_id: "recover", questions: [{
        id: "next", choices, custom_choices: choices, answer: { type: "single", value },
      }] },
    });
  });

  it("submits the persisted retry option from the second question with a separate preset", async () => {
    const submit = vi.fn().mockResolvedValue(false);
    const choices = ["再重试一次底图生成", "改用纯色背景", "不要重试", "__ask_user_other__"];
    render(<AskCard onSubmit={submit} askPending={{ ask_id: "multi", questions: [
      { id: "q2", text: "补充说明", type: "single", choices: ["蓝色", "取消"], choice_policy: "fixed" },
      { id: "q1", text: "接下来怎么处理？", type: "single", choices, choice_policy: "seed", allow_other: true },
    ] }} />);
    fireEvent.click(screen.getByRole("radio", { name: "蓝色" }));
    fireEvent.click(await screen.findByRole("radio", { name: choices[0] }));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await waitFor(() => expect(submit).toHaveBeenCalledOnce());
    expect(submit.mock.calls[0][0].structured).toMatchObject({ ask_id: "multi", questions: [
      { id: "q2", answer: { type: "single", value: "蓝色" } },
      { id: "q1", choices, custom_choices: choices, answer: { type: "single", value: choices[0] } },
    ] });
  });

  it("requires a valid answer and submits its stable id", async () => {
    const submit = vi.fn().mockResolvedValue(false);
    render(<AskCard onSubmit={submit} askPending={{ ask_id: "required", questions: [{
      id: "count", text: "How many?", reason: "Controls output size", type: "text", required: true,
      validation: { format: "positive_integer", min: 1, max: 10, example: "1–10" },
    }] }} />);
    const button = screen.getByRole("button", { name: "chat.askCardSubmit" });
    expect(button).toBeDisabled();
    const input = screen.getByRole("textbox");
    fireEvent.change(input, { target: { value: "0" } });
    expect(button).toBeDisabled();
    fireEvent.change(input, { target: { value: "3" } });
    expect(button).toBeEnabled();
    fireEvent.click(button);
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0][0].structured.questions[0]).toMatchObject({ id: "count", answer: { value: "3" } });
  });

  it.each(["text", "single", "multiple"] as const)(
    "treats max_length=0 as unlimited for %s answers", async (type) => {
      const submit = vi.fn().mockResolvedValue(false);
      render(<AskCard onSubmit={submit} askPending={{ ask_id: "unlimited", questions: [{
        id: "source", text: "Source?", type, required: true, validation: { max_length: 0 },
        ...(type !== "text" ? { choices: ["A", "__ask_user_other__"] } : {}),
      }] }} />);
      if (type !== "text") {
        fireEvent.click(screen.getByRole(type === "single" ? "radio" : "checkbox", {
          name: "chat.askCardOtherOption",
        }));
      }
      const input = screen.getByRole("textbox");
      expect(input).not.toHaveAttribute("maxlength");
      fireEvent.change(input, { target: { value: "A complete original paragraph" } });
      const button = screen.getByRole("button", { name: "chat.askCardSubmit" });
      expect(button).toBeEnabled();
      fireEvent.click(button);
      await waitFor(() => expect(submit).toHaveBeenCalled());
      expect(submit.mock.calls[0][0].structured.questions[0].answer).toMatchObject(
        type === "text" ? { value: "A complete original paragraph" } : { otherText: "A complete original paragraph" },
      );
    },
  );

  it("retains a positive business length limit", () => {
    render(<AskCard onSubmit={vi.fn()} askPending={{ ask_id: "bounded", questions: [{
      id: "source", text: "Source?", type: "text", required: true,
      validation: { min_length: 2, max_length: 10 },
    }] }} />);
    const input = screen.getByRole("textbox");
    expect(input).toHaveAttribute("maxlength", "10");
    fireEvent.change(input, { target: { value: "A" } });
    expect(screen.getByRole("button", { name: "chat.askCardSubmit" })).toBeDisabled();
    fireEvent.change(input, { target: { value: "A paragraph".slice(0, 10) } });
    expect(screen.getByRole("button", { name: "chat.askCardSubmit" })).toBeEnabled();
  });

  it("keeps the custom lesson duration in its option and restores it after switching", () => {
    render(<TopicExplainerPreviewContext.Provider value="topic_explainer">
      <AskCard onSubmit={vi.fn()} askPending={{ ask_id: "duration", questions: [{
        text: "预计讲解时间", type: "single", choices: ["约 5 分钟", "__ask_user_other__"],
      }] }} />
    </TopicExplainerPreviewContext.Provider>);
    const other = screen.getByRole("radio", { name: "chat.askCardOtherOption" });
    fireEvent.click(other);
    const input = screen.getByRole("textbox");
    expect(other.closest(".explainer-ask__custom-choice")).toContainElement(input);
    fireEvent.change(input, { target: { value: "12分钟" } });
    fireEvent.click(screen.getByRole("radio", { name: "约 5 分钟" }));
    expect(screen.queryByRole("textbox")).toBeNull();
    fireEvent.click(other);
    expect(screen.getByRole("textbox")).toHaveValue("12分钟");
  });

  it("allows one multiple selection and inline Other with the selected options", async () => {
    const submit = vi.fn().mockResolvedValue(false);
    render(<AskCard onSubmit={submit} askPending={{ ask_id: "multiple", questions: [{
      id: "style", text: "Style?", type: "multiple", required: true,
      choices: ["A", "B", "__ask_user_other__"],
    }] }} />);
    const button = screen.getByRole("button", { name: "chat.askCardSubmit" });
    fireEvent.click(screen.getByRole("checkbox", { name: "A" }));
    expect(button).toBeEnabled();
    fireEvent.click(screen.getByRole("checkbox", { name: "chat.askCardOtherOption" }));
    expect(button).toBeDisabled();
    fireEvent.change(screen.getByPlaceholderText("chat.askCardOtherPlaceholder"), { target: { value: "Custom" } });
    fireEvent.click(button);
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0][0].structured.questions[0].answer).toEqual({
      type: "multiple", value: ["A", "__ask_user_other__"], otherText: "Custom",
    });
  });

  it("uses searchable selection for more than six fixed choices without removing any", async () => {
    const submit = vi.fn().mockResolvedValue(false);
    render(<AskCard onSubmit={submit} askPending={{ ask_id: "enum", questions: [{
      id: "format", text: "Format?", type: "single", required: true, choice_policy: "fixed",
      choices: ["A", "B", "C", "D", "E", "F", "G"],
    }] }} />);
    expect(screen.queryByRole("radio")).not.toBeInTheDocument();
    fireEvent.mouseDown(screen.getByRole("combobox"));
    fireEvent.click(await screen.findByText("G"));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0][0].structured.questions[0].answer.value).toBe("G");
  });

  it("shows semantic boolean labels and preserves their stable values", async () => {
    const submit = vi.fn().mockResolvedValue(false);
    render(<AskCard onSubmit={submit} askPending={{ ask_id: "boolean", questions: [{
      id: "backgrounds", text: "Backgrounds?", type: "boolean", required: true,
      choices: ["__ask_user_yes__", "__ask_user_no__"],
      boolean_labels: { yes: "Generate backgrounds", no: "Use ordinary backgrounds" },
    }] }} />);
    fireEvent.click(screen.getByRole("button", { name: "Use ordinary backgrounds" }));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0][0].text).toContain("Use ordinary backgrounds");
    expect(submit.mock.calls[0][0].structured.questions[0].answer.value).toBe("__ask_user_no__");
  });

  it.each([
    { type: "single", value: "old-option", otherText: "" },
    { type: "multiple", value: ["new-option"], otherText: "" },
  ])("discards saved answers incompatible with the current question: $type", async (saved) => {
    const submit = vi.fn().mockResolvedValue(false);
    render(<AskCard askPending={{ ask_id: "new", questions: [{ text: "New?", type: "single", choices: ["new-option"] }] }}
      savedAnswers={{ 0: saved } as any} onSubmit={submit} />);
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    await waitFor(() => expect(submit).toHaveBeenCalled());
    expect(submit.mock.calls[0][0].structured.questions[0].answer).toBeNull();
  });

  const deletion: AskPending = {
    ask_id: "env-delete",
    user_env_delete: { id: "env-test", name: "test_api_key", expected_updated_at: "2026-09-23T00:00:00Z" },
    questions: [{ text: "Delete test_api_key?", type: "boolean", choices: ["__ask_user_yes__", "__ask_user_no__"] }],
  };

  it.each(["yes", "no"])("requires an explicit %s deletion decision", (choice) => {
    const onSubmit = vi.fn().mockResolvedValue(false);
    render(<AskCard askPending={deletion} onSubmit={onSubmit} />);
    const submit = screen.getByRole("button", { name: "chat.askCardSubmit" });
    expect(submit).toBeDisabled();
    fireEvent.click(submit);
    expect(onSubmit).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: `common.${choice}` }));
    expect(submit).toBeEnabled();
  });

  it("renders legacy deletion confirmations that have no questions", () => {
    const onSubmit = vi.fn().mockResolvedValue(false);
    render(<AskCard askPending={{
      ask_id: "legacy-env-delete",
      user_env_delete: { id: "env-test", name: "test_api_key", expected_updated_at: "2026-09-23T00:00:00Z" },
      questions: [],
    }} onSubmit={onSubmit} />);
    expect(screen.getByText("settingsPage.envVars.deleteConfirm")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "common.yes" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "common.no" })).toBeInTheDocument();
  });

  it.each(["false", "reject"])("preserves the answer and allows retry after %s", async (failure) => {
    let resolve!: (value: boolean) => void;
    let reject!: (reason: Error) => void;
    const onSubmit = vi.fn().mockImplementationOnce(() => new Promise<boolean>((res, rej) => {
      resolve = res;
      reject = rej;
    })).mockResolvedValue(false);
    render(<AskCard askPending={deletion} onSubmit={onSubmit} />);
    fireEvent.click(screen.getByRole("button", { name: "common.no" }));
    const submit = screen.getByRole("button", { name: "chat.askCardSubmit" });
    fireEvent.click(submit);
    fireEvent.click(submit);
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(submit).toBeDisabled();
    expect(screen.getByRole("button", { name: "common.yes" })).toBeDisabled();
    await act(async () => {
      if (failure === "reject") reject(new Error("request failed"));
      else resolve(false);
    });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);
    expect(onSubmit).toHaveBeenCalledTimes(2);
    expect(onSubmit.mock.calls[1][0].structured.questions[0].answer.value).toBe("__ask_user_no__");
    await waitFor(() => expect(submit).toBeEnabled());
  });

  it("still allows ordinary questions to be skipped", async () => {
    const onSubmit = vi.fn();
    render(<AskCard askPending={{ ask_id: "ordinary", questions: [{ text: "Optional?", type: "text" }] }} onSubmit={onSubmit} />);
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    expect(onSubmit.mock.calls[0][0].structured.questions[0].answer).toBeNull();
    await waitFor(() => expect(screen.queryByRole("button", { name: "chat.askCardSubmit" })).toBeNull());
    expect(screen.getByRole("button", { name: /chat.askCardAnswered/ })).toHaveAttribute("aria-expanded", "false");
  });

  it("requires and submits a conditional attachment with the answer", async () => {
    const onSubmit = vi.fn();
    const { container } = render(<AskCard askPending={{
      ask_id: "ppt-template",
      questions: [{
        text: "Use a template?",
        type: "single",
        choices: ["No template", "Upload template"],
        attachment: {
          when_choice: "Upload template",
          material_id: "template_pptx",
          accept: [".pptx"],
          max_files: 1,
          required: true,
        },
      }],
    }} onSubmit={onSubmit} />);

    expect(screen.queryByRole("button", { name: /chat\.askCardUploadFile/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("radio", { name: "Upload template" }));
    expect(screen.getByRole("button", { name: /chat\.askCardUploadFile/ })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("radio", { name: "No template" }));
    expect(screen.queryByRole("button", { name: /chat\.askCardUploadFile/ })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("radio", { name: "Upload template" }));
    expect(screen.getByRole("button", { name: /chat\.askCardUploadFile/ })).toBeInTheDocument();
    const submit = screen.getByRole("button", { name: "chat.askCardSubmit" });
    expect(submit).toBeDisabled();
    fireEvent.change(container.querySelector('input[type="file"]')!, {
      target: { files: [new File(["pptx"], "brand.pptx", { type: "application/vnd.openxmlformats-officedocument.presentationml.presentation" })] },
    });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].files).toEqual([
      expect.objectContaining({ name: "brand.pptx", uri: "/uploads/template.pptx" }),
    ]);
  });

  it("warns about missing visual understanding only after an image attachment is accepted", async () => {
    const warning = vi.spyOn(message, "warning").mockImplementation(() => undefined as never);
    try {
      const upload = async (askId: string, file: File, accepted: boolean) => {
        const view = render(<AskCard vlmReady={false} askPending={{
          ask_id: askId,
          questions: [{ text: "Upload material?", type: "single", choices: ["Upload material"],
            attachment: { when_choice: "Upload material", material_id: "material",
              accept: [".pdf", ".png"], max_files: 2 } }],
        }} onSubmit={vi.fn()} />);
        fireEvent.click(screen.getByRole("radio", { name: "Upload material" }));
        fireEvent.change(view.container.querySelector('input[type="file"]')!, { target: { files: [file] } });
        if (accepted) await screen.findByText(file.name);
        view.unmount();
      };

      await upload("document-material", new File(["pdf"], "notes.pdf", { type: "application/pdf" }), true);
      expect(warning).not.toHaveBeenCalledWith("chat.vlmNotReadyWarning");

      await upload("large-material", new File([new Uint8Array(5 * 1024 * 1024 + 1)], "oversized.png", { type: "image/png" }), false);
      expect(warning).not.toHaveBeenCalledWith("chat.vlmNotReadyWarning");

      await upload("image-material", new File(["image"], "photo.png", { type: "image/png" }), true);
      expect(warning).toHaveBeenCalledWith("chat.vlmNotReadyWarning");
    } finally {
      warning.mockRestore();
    }
  });

  it("submits more than three academic papers without a count limit", async () => {
    const onSubmit = vi.fn();
    const { container } = render(<AskCard askPending={{
      ask_id: "papers",
      questions: [{ text: "Research materials", type: "single", choices: ["Upload papers"],
        attachment: { when_choice: "Upload papers", material_id: "uploaded_materials",
          accept: [".pdf"], max_files: -1, required: true } }],
    }} onSubmit={onSubmit} />);
    fireEvent.click(screen.getByRole("radio", { name: "Upload papers" }));
    const submit = screen.getByRole("button", { name: "chat.askCardSubmit" });
    expect(submit).toBeDisabled();
    fireEvent.change(container.querySelector('input[type="file"]')!, {
      target: { files: [1, 2, 3, 4, 5].map((i) => new File([String(i)], `${i}.pdf`, { type: "application/pdf" })) },
    });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);
    await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    expect(onSubmit.mock.calls[0][0].files.map((file: File) => file.name)).toEqual(["1.pdf", "2.pdf", "3.pdf", "4.pdf", "5.pdf"]);
  });

  it.each(["yes", "no"])("localizes boolean %s in the message but preserves its structured token", async (choice) => {
    const onSubmit = vi.fn();
    render(<AskCard askPending={{
      ask_id: "env-delete", title: "Delete variable",
      questions: [{ text: "Delete test_api_key?", type: "boolean", choices: ["__ask_user_yes__", "__ask_user_no__"] }],
    }} onSubmit={onSubmit} />);
    fireEvent.click(screen.getByRole("button", { name: `common.${choice}` }));
    fireEvent.click(screen.getByRole("button", { name: "chat.askCardSubmit" }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({
      text: `Delete test_api_key?: common.${choice}`,
      structured: expect.objectContaining({ questions: [expect.objectContaining({
        answer: { type: "boolean", value: `__ask_user_${choice}__` },
      })] }),
    }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "chat.askCardSubmit" })).toBeNull());
  });

  it("does not treat disabled unanswered cards as processed", () => {
    render(<AskCard askPending={deletion} disabled onSubmit={vi.fn()} />);
    expect(screen.getByRole("button", { name: "common.yes" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: /chat.askCardExpand/ })).toBeNull();
  });

  it("keeps answers immutable while allowing previous, next, and direct page navigation", () => {
    const onSubmit = vi.fn();
    const onAnswerChange = vi.fn();
    render(
      <AskCard
        askPending={{
          ask_id: "ask-history",
          questions: [
            { text: "第一题", type: "single", choices: ["答案 A", "答案 B"] },
            { text: "第二题", type: "text" },
          ],
        }}
        disabled
        savedAnswers={{
          0: { type: "single", value: "答案 A", otherText: "" },
          1: { type: "text", value: "已保存答案" },
        }}
        onSubmit={onSubmit}
        onAnswerChange={onAnswerChange}
      />,
    );

    expect(screen.getByRole("radio", { name: "答案 A" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: /chat\.askCardNext/ }));
    expect(screen.getByText("第二题")).toBeInTheDocument();
    expect(screen.getByDisplayValue("已保存答案")).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Go to question 1" }));
    expect(screen.getByText("第一题")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Go to question 2" }));
    fireEvent.click(screen.getByRole("button", { name: /chat\.askCardPrev/ }));
    expect(screen.getByText("第一题")).toBeInTheDocument();
    expect(onAnswerChange).not.toHaveBeenCalled();
    expect(onSubmit).not.toHaveBeenCalled();
  });
});

describe("topic explainer planning card", () => {
  const outline = "建议的讲解顺序如下，是否接受？① 从稠密 FFN 到 MoE → ② 路由：softmax、top-k → ③ 用新案例自测。";
  const pending: AskPending = { ask_id: "explainer", title: "MoE 路由与训练损失", questions: [
    { id: "outline", text: outline, type: "single", required: true, choices: ["接受这个顺序"] },
    { id: "background", text: "哪些概念需要补充？", type: "text" },
  ] };

  it("typesets the outline, preserves answers and submits the original questions", async () => {
    const onSubmit = vi.fn();
    const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer">
      <AskCard askPending={pending} onSubmit={onSubmit} />
    </TopicExplainerPreviewContext.Provider>);
    expect(screen.getAllByRole("listitem").map(item => item.textContent)).toEqual([
      "从稠密 FFN 到 MoE", "路由：softmax、top-k", "用新案例自测。",
    ]);
    expect(screen.queryByRole("button", { name: /Go to question/ })).not.toBeInTheDocument();
    const lead = "建议的讲解顺序如下，是否接受？";
    const group = screen.getByRole("group", { name: lead });
    expect(group).toHaveAccessibleDescription(/chat.explainerAskRequired.*chat.explainerAskSingle/);
    const next = screen.getByRole("button", { name: /chat.askCardNext/ });
    expect(next).toBeDisabled();
    fireEvent.click(screen.getByRole("radio", { name: "接受这个顺序" }));
    fireEvent.click(next);
    expect(screen.getByRole("heading", { name: "哪些概念需要补充？" })).toHaveFocus();
    fireEvent.change(screen.getByRole("textbox", { name: "哪些概念需要补充？" }), { target: { value: "负载均衡" } });
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardPrev/ }));
    expect(screen.getByRole("radio", { name: "接受这个顺序" })).toBeChecked();
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    fireEvent.click(screen.getByRole("button", { name: /chat.explainerAskStart/ }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0].text).toContain("接受这个顺序");
    expect(onSubmit.mock.calls[0][0].text).not.toContain("路由：softmax");
    expect(onSubmit.mock.calls[0][0].structured.questions[0].text).toBe(outline);
    expect(onSubmit.mock.calls[0][0].structured.questions[1].answer.value).toBe("负载均衡");
    await waitFor(() => expect(view.container.querySelector(".ask-wizard__summary")).toBeInTheDocument());
  });

  it.each(["rejected", "exception"])("announces a %s submission and retries with the same draft", async mode => {
    const onSubmit = vi.fn();
    if (mode === "rejected") onSubmit.mockResolvedValueOnce(false);
    else onSubmit.mockRejectedValueOnce(new Error("offline"));
    onSubmit.mockResolvedValueOnce(true);
    render(<TopicExplainerPreviewContext.Provider value="topic_explainer">
      <AskCard askPending={{ ask_id: "retry", questions: [{ text: "Example?", type: "text" }] }} onSubmit={onSubmit} />
    </TopicExplainerPreviewContext.Provider>);
    const field = screen.getByRole("textbox", { name: "Example?" });
    fireEvent.change(field, { target: { value: "Three tokens" } });
    const start = screen.getByRole("button", { name: /chat.explainerAskStart/ });
    fireEvent.click(start);
    expect(await screen.findByRole("alert")).toHaveTextContent("chat.explainerAskFailed");
    expect(field).toHaveValue("Three tokens");
    fireEvent.click(start);
    const summary = await screen.findByRole("button", { name: /chat.askCardAnswered/ });
    expect(summary).toHaveFocus();
    expect(onSubmit.mock.calls[0][0]).toEqual(onSubmit.mock.calls[1][0]);
  });

  it("allows browsing a read-only partial response and relates validation to the active field", () => {
    const props = { askPending: { ask_id: "bounds", questions: [
      { text: "Group size?", type: "text" as const, reason: "Used for the example.", required: true,
        validation: { format: "integer" as const, min: 2, max: 4 } },
      { text: "Optional note?", type: "text" as const },
    ] }, onSubmit: vi.fn() };
    const view = render(<TopicExplainerPreviewContext.Provider value="topic_explainer"><AskCard {...props} />
    </TopicExplainerPreviewContext.Provider>);
    const size = screen.getByRole("textbox", { name: "Group size?" });
    fireEvent.change(size, { target: { value: "5" } });
    expect(size).toHaveAttribute("aria-invalid", "true");
    expect(size).toHaveAccessibleDescription(/Used for the example.*chat.explainerAskIntegerRange/);
    expect(screen.getByRole("button", { name: /chat.askCardNext/ })).toBeDisabled();
    view.rerender(<TopicExplainerPreviewContext.Provider value="topic_explainer">
      <AskCard {...props} answered />
    </TopicExplainerPreviewContext.Provider>);
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardExpand/ }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /chat.askCardNext/ }));
    expect(screen.getByRole("heading", { name: "Optional note?" })).toHaveFocus();
    expect(screen.queryByRole("button", { name: /chat.explainerAskStart/ })).not.toBeInTheDocument();
  });

  it("waits for required uploads on their question and allows an optional final answer to be skipped", async () => {
    const onSubmit = vi.fn();
    const { container } = render(<TopicExplainerPreviewContext.Provider value="topic_explainer">
      <AskCard askPending={{ ask_id: "sources", questions: [
        { text: "Source?", type: "single", choices: ["Upload"], attachment: {
          when_choice: "Upload", material_id: "source", accept: [".pptx"], required: true,
        } },
        { text: "Notes?", type: "text" },
      ] }} onSubmit={onSubmit} />
    </TopicExplainerPreviewContext.Provider>);
    fireEvent.click(screen.getByRole("radio", { name: "Upload" }));
    const next = screen.getByRole("button", { name: /chat.askCardNext/ });
    expect(next).toBeDisabled();
    expect(screen.getByRole("group", { name: "Source?" })).toHaveAccessibleDescription(/chat.askCardUploadRequired/);
    fireEvent.change(container.querySelector('input[type="file"]')!, {
      target: { files: [new File(["fixture"], "source.pptx")] },
    });
    await waitFor(() => expect(next).toBeEnabled());
    fireEvent.click(next);
    fireEvent.click(screen.getByRole("button", { name: /chat.explainerAskStart/ }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce());
    expect(onSubmit.mock.calls[0][0].files).toHaveLength(1);
    expect(onSubmit.mock.calls[0][0].structured.questions[1].answer).toBeNull();
  });

  it("keeps ordinary chat and workflow cards in their original layout", () => {
    const props = { askPending: pending, onSubmit: vi.fn() };
    const view = render(<AskCard {...props} />);
    expect(screen.getByText(outline)).toBeVisible();
    view.rerender(<TopicExplainerPreviewContext.Provider value="topic_explainer">
      <AskCard {...props} askPending={{ ...pending, workflow: { workflow_ref: "test", startup_request_id: "1" } }} />
    </TopicExplainerPreviewContext.Provider>);
    expect(screen.getByText(outline)).toBeVisible();
    expect(screen.getByRole("button", { name: "Go to question 2" })).toBeVisible();
  });

  it("preserves decimals and mathematical expressions inside a numbered outline", () => {
    const text = "Reading order: 1. Baseline 0.1 → 1.0 2. Compare N·Σ fᵢPᵢ";
    render(<TopicExplainerPreviewContext.Provider value="topic_explainer">
      <AskCard askPending={{ ask_id: "numbered", questions: [{ text, type: "text" }] }} onSubmit={vi.fn()} />
    </TopicExplainerPreviewContext.Provider>);
    expect(screen.getAllByRole("listitem").map(item => item.textContent)).toEqual([
      "Baseline 0.1 → 1.0", "Compare N·Σ fᵢPᵢ",
    ]);
  });
});
