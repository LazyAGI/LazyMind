import { useEffect, useState } from "react";
import { ArrowRightOutlined, LoadingOutlined } from "@ant-design/icons";
import { axiosInstance, BASE_URL } from "@/components/request";
import { useTranslation } from "react-i18next";

const pending = new Map<string, Promise<string[]>>();

function requestQuestions(conversationId: string, historyId: string) {
  const key = `${conversationId}:${historyId}`;
  let promise = pending.get(key);
  if (!promise) {
    const call = async () => {
      for (let attempt = 0; attempt < 4; attempt++) {
        try {
          const response = await axiosInstance.post<{ questions: string[] }>(
            `${BASE_URL}/api/core/conversations/${encodeURIComponent(conversationId)}/histories/${encodeURIComponent(historyId)}:prompt-questions`,
            undefined,
            { silentError: true } as never,
          );
          return response.data.questions;
        } catch (error) {
          if ((error as { response?: { status?: number } }).response?.status !== 409 || attempt === 3) throw error;
          await new Promise(resolve => window.setTimeout(resolve, 400 * (attempt + 1)));
        }
      }
      return [];
    };
    promise = call().finally(() => pending.delete(key));
    pending.set(key, promise);
  }
  return promise;
}

interface Props {
  conversationId: string;
  historyId: string;
  questions?: string[];
  completed: boolean;
  latest: boolean;
  busy: boolean;
  hasAnswer: boolean;
  onSelect: (question: string) => void | Promise<boolean | void>;
}

export default function PaperFollowUps({
  conversationId, historyId, questions, completed, latest, busy, hasAnswer, onSelect,
}: Props) {
  const { i18n } = useTranslation();
  const zh = (i18n.resolvedLanguage || i18n.language || "en").startsWith("zh");
  const saved = Array.isArray(questions) && questions.length === 3 ? questions : [];
  const [generated, setGenerated] = useState<string[]>([]);
  const [state, setState] = useState<"idle" | "loading" | "error">("idle");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (saved.length || !latest || !completed || busy || !hasAnswer) return;
    let current = true;
    setState("loading");
    requestQuestions(conversationId, historyId)
      .then(items => {
        if (!current) return;
        if (items.length !== 3) throw new Error("invalid follow-up questions");
        setGenerated(items);
        setState("idle");
      })
      .catch(() => { if (current) setState("error"); });
    return () => { current = false; };
  }, [conversationId, historyId, saved.length, latest, completed, busy, hasAnswer, attempt]);

  if (!completed || !hasAnswer) return null;
  const items = saved.length ? saved : generated;
  if (!items.length && !latest) return null;
  return <section className="paper-follow-ups" aria-label={zh ? "继续探索" : "Explore further"}>
    <div className="paper-follow-ups__heading">{zh ? "如果想继续深入，可以接着问：" : "Want to go deeper? Ask next:"}</div>
    {items.length > 0 ? <div className="paper-follow-ups__list">{items.map(question =>
      <button key={question} type="button" disabled={busy} onClick={() => void onSelect(question)}>
        <span>{question}</span><ArrowRightOutlined aria-hidden />
      </button>)}</div> : state === "loading" ? <div className="paper-follow-ups__status" role="status">
        <LoadingOutlined spin aria-hidden /> {zh ? "正在整理后续问题…" : "Finding next questions…"}
      </div> : state === "error" ? <button className="paper-follow-ups__retry" type="button" onClick={() => setAttempt(value => value + 1)}>
        {zh ? "后续问题生成失败，点击重试" : "Could not suggest questions. Retry"}
      </button> : null}
  </section>;
}
