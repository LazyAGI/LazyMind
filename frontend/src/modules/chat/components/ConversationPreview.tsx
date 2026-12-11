import { cloneElement, useEffect, useRef, useState, type HTMLAttributes, type ReactElement, type ComponentRef, type MouseEvent, type DragEvent } from "react";
import { Popover } from "antd";
import { create } from "zustand";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { useConversationRunningStore } from "@/modules/chat/store/conversationRunning";
import { ChatServiceApi } from "../utils/request";
import { CONVERSATION_RELATION_FORK, getConversationRelation, type ConversationRelation } from "../utils/conversationRelation";
import "./ConversationPreview.scss";

const previewOverflow = { adjustX: 0, adjustY: 0, shiftY: 12 } as const;
const useActivePreview = create<{ trigger: object | null }>(() => ({ trigger: null }));

interface ConversationPreviewProps {
  conversationId: string;
  title: string;
  summary?: string;
  updateTime?: string;
  isTask?: boolean;
  relation?: ConversationRelation | null;
  groupName?: string;
  disabled?: boolean;
  children: ReactElement<HTMLAttributes<HTMLElement>>;
}

export default function ConversationPreview({
  conversationId, title, summary, updateTime, isTask, relation, groupName, disabled, children,
}: ConversationPreviewProps) {
  const { t } = useTranslation();
  const ref = useRef<ComponentRef<typeof Popover>>(null);
  const open = useActivePreview(state => state.trigger === ref);
  const setOpen = (next: boolean) => {
    if (next || useActivePreview.getState().trigger === ref) useActivePreview.setState({ trigger: next ? ref : null });
  };
  useEffect(() => () => {
    if (useActivePreview.getState().trigger === ref) useActivePreview.setState({ trigger: null });
  }, []);
  const [layout, setLayout] = useState({ offset: 8, width: 300 });
  const [source, setSource] = useState<{ id: string; relation: ConversationRelation | null } | null>(null);
  const status = useConversationRunningStore(state => {
    const entry = state.entries[conversationId];
    return entry?.status === "idle" ? entry.terminalStatus : entry?.status;
  });
  const statusLabels = {
    running: "chat.conversationRunning",
    unknown: "chat.conversationStatusUnavailable",
    completed: "chat.conversationCompleted",
    failed: "chat.conversationFailed",
    canceled: "chat.conversationCanceled",
  };
  const updated = updateTime ? dayjs(updateTime) : null;
  // Undefined while loading, null once the detail confirms this is a root.
  const resolvedRelation = relation ?? (source?.id === conversationId ? source.relation : undefined);
  let relationLabel = "";
  if (resolvedRelation?.relationType === CONVERSATION_RELATION_FORK) {
    relationLabel = resolvedRelation.parentDisplayName
      ? t("chat.conversationForkedFrom", { parent: resolvedRelation.parentDisplayName })
      : t("chat.fork.sourceUnavailable");
  } else if (resolvedRelation && !groupName) {
    relationLabel = t("chat.conversationSourceFrom", { parent: resolvedRelation.parentDisplayName });
  } else if (resolvedRelation === null && !groupName) {
    relationLabel = t("chat.conversationMainLabel");
  }

  useEffect(() => {
    if (!open || disabled || relation || source?.id === conversationId) return;
    let disposed = false;
    const controller = new AbortController();
    void ChatServiceApi().conversationServiceGetConversationDetail({ conversation: conversationId }, { signal: controller.signal }).then(response => {
      if (!disposed && response.data.conversation) setSource({ id: conversationId, relation: getConversationRelation(response.data.conversation) });
    }).catch(() => undefined);
    return () => { disposed = true; controller.abort(); };
  }, [open, disabled, relation, conversationId, source]);

  useEffect(() => {
    if (!open) return;
    const close = () => setOpen(false);
    const onKeyDown = (event: KeyboardEvent) => { if (event.key === "Escape") close(); };
    let timer: number | undefined;
    const onPointerMove = (event: PointerEvent) => {
      const target = event.target;
      if (target instanceof Node && (ref.current?.nativeElement?.contains(target) || ref.current?.popupElement?.contains(target))) {
        window.clearTimeout(timer);
        timer = undefined;
      } else if (timer === undefined) timer = window.setTimeout(close, 120);
    };
    document.addEventListener("pointermove", onPointerMove);
    window.addEventListener("resize", close);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("pointermove", onPointerMove);
      window.removeEventListener("resize", close);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const changeOpen = (next: boolean) => {
    const trigger = ref.current?.nativeElement;
    if (!next || disabled || !trigger) { setOpen(false); return; }
    const row = trigger.getBoundingClientRect();
    const edge = trigger.closest(".ant-layout-sider")?.getBoundingClientRect().right ?? row.right;
    const width = Math.min(300, window.innerWidth - edge - 20);
    if (width < 160 || trigger.closest(".record-sortable--dragging")) return;
    setLayout({ offset: edge - row.right + 8, width });
    setOpen(true);
  };

  return <Popover
    ref={ref}
    open={open && !disabled}
    onOpenChange={changeOpen}
    trigger={["hover", "focus"]}
    placement="rightTop"
    align={{ offset: [layout.offset, 0] }}
    autoAdjustOverflow={previewOverflow}
    arrow={false}
    mouseEnterDelay={0.25}
    mouseLeaveDelay={0.12}
    destroyOnHidden
    classNames={{ root: "record-preview-popover" }}
    styles={{ root: { width: layout.width } }}
    content={<section className="record-preview-card" aria-label={t("chat.conversationPreview")} onClick={event => event.stopPropagation()}>
      <strong className="record-preview-title">{title}</strong>
      {summary?.trim() && <p className="record-preview-summary">{summary.trim()}</p>}
      <div className="record-preview-meta">
        {isTask !== undefined && <span>{t(isTask ? "chat.conversationPreviewWork" : "chat.conversationPreviewChat")}</span>}
        {status && <span>{t(statusLabels[status])}</span>}
      </div>
      {groupName && <div className="record-preview-relation">{t("chat.conversationGroupSource", { group: groupName, defaultValue: "所属分组：{{group}}" })}</div>}
      {relationLabel && <div className="record-preview-relation">{relationLabel}</div>}
      {updated?.isValid() && <time className="record-preview-time" dateTime={updateTime}>{t("chat.conversationPreviewUpdated", { time: updated.format("YYYY/MM/DD HH:mm") })}</time>}
    </section>}
  >{cloneElement(children, {
    onClickCapture: (event: MouseEvent<HTMLElement>) => { setOpen(false); children.props.onClickCapture?.(event); },
    onDragStartCapture: (event: DragEvent<HTMLElement>) => { setOpen(false); children.props.onDragStartCapture?.(event); },
  })}</Popover>;
}
