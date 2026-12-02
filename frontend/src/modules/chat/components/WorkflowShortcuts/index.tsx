import { CheckOutlined, ClockCircleOutlined, CloseOutlined, LoadingOutlined, MessageOutlined, PauseOutlined, UnorderedListOutlined } from '@ant-design/icons';
import { Popover } from 'antd';
import { useEffect, useId, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { useWorkflowShortcutDrag } from './useWorkflowShortcutDrag';
import { workflowDisplayLabel, type WorkflowDisplayState } from '@/modules/chat/store/workflowStatus';
import './index.scss';

export type WorkflowRailTab = 'chat' | 'tasks';

interface Props {
  visible: boolean;
  selected: WorkflowRailTab;
  display?: WorkflowDisplayState;
  count?: number;
  chatPane: string;
  taskPane: string;
  tasksDisabled?: boolean;
  chatLabel?: string;
  previewTitle?: string;
  getPreviewText?: () => string | undefined;
  chatExpanded?: boolean;
  dockRef?: RefObject<HTMLDivElement>;
  dragControls?: ReturnType<typeof useWorkflowShortcutDrag>;
  onOpen: (tab: WorkflowRailTab) => void;
}

export default function WorkflowShortcuts({ visible, selected, display, count, chatPane, taskPane, tasksDisabled, chatLabel, previewTitle, getPreviewText, chatExpanded = false, dockRef, dragControls, onOpen }: Props) {
  const { t } = useTranslation();
  const localDock = useRef<HTMLDivElement>(null);
  const dock = dockRef ?? localDock;
  const drag = useWorkflowShortcutDrag();
  const statusId = useId();
  const [previewText, setPreviewText] = useState<string | null>(null);
  const blockHover = useRef(false);
  useEffect(() => {
    if (!visible || chatExpanded) setPreviewText(null);
  }, [visible, chatExpanded]);
  const previewOpen = previewText !== null;
  useEffect(() => {
    if (!previewOpen) return;
    const dismiss = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setPreviewText(null);
    };
    document.addEventListener('keydown', dismiss);
    return () => document.removeEventListener('keydown', dismiss);
  }, [previewOpen]);
  const wasChatExpanded = useRef(false);
  useLayoutEffect(() => {
    if (visible && !chatExpanded) {
      const focusTab = wasChatExpanded.current ? 'chat' : selected;
      dock.current?.querySelector<HTMLButtonElement>(`[data-tab="${focusTab}"]:enabled`)?.focus({ preventScroll: true });
    }
    wasChatExpanded.current = chatExpanded;
  }, [visible, selected, chatExpanded, dock]);
  if (!visible) return null;

  const tabs: WorkflowRailTab[] = ['chat', 'tasks'];
  const status = t(workflowDisplayLabel(display?.status, display?.reason));
  const StatusIcon = display && {
    running: LoadingOutlined, waiting: ClockCircleOutlined, waiting_input: ClockCircleOutlined,
    failed: CloseOutlined, completed: CheckOutlined, paused: PauseOutlined,
  }[display.status];

  return <div {...(dragControls ?? drag)} ref={dock} className="workflow-rail-shortcuts" aria-hidden={chatExpanded || undefined} role="group" aria-label={t('chat.workflowRailConversation')}>
    {tabs.map(tab => {
      const chat = tab === 'chat';
      const label = chat ? chatLabel ?? t('chat.workflowRailShow') : t('chat.workflowRailShowTasks');
      const detail = chat ? status : count;
      const button = <button key={tab} type="button" data-drag-handle data-tab={tab} aria-label={label}
        tabIndex={chatExpanded ? -1 : undefined}
        aria-expanded={chat && chatExpanded} aria-controls={chat ? chatPane : taskPane} aria-describedby={chat && display ? statusId : undefined}
        disabled={!chat && tasksDisabled} title={chat ? undefined : detail == null ? label : `${label} · ${detail}`}
        onPointerEnter={chat ? event => { blockHover.current = event.pointerType === 'touch' || event.buttons !== 0; } : undefined}
        onPointerDown={chat ? () => { blockHover.current = true; setPreviewText(null); } : undefined}
        onClick={() => { setPreviewText(null); onOpen(tab); }}>
        {chat ? <MessageOutlined aria-hidden /> : <UnorderedListOutlined aria-hidden />}
        {chat && StatusIcon && <span id={statusId} className="workflow-rail-shortcuts__status" data-status={display?.status}
          role="img" aria-label={status}><StatusIcon aria-hidden /></span>}
      </button>;
      if (!chat) return button;
      return <Popover key={tab} trigger="hover" placement="top" arrow={false} destroyOnHidden
        mouseEnterDelay={0.2} mouseLeaveDelay={0.12} open={!chatExpanded && previewOpen}
        onOpenChange={open => setPreviewText(open && !blockHover.current && !chatExpanded ? getPreviewText?.() || '' : null)}
        classNames={{ root: 'workflow-shortcut-preview' }} content={<>
          <div className="workflow-shortcut-preview__heading">
            {StatusIcon && <span data-status={display?.status} aria-label={status}><StatusIcon aria-hidden /></span>}
            <strong>{previewTitle || t('chat.workflowRailConversation')}</strong>
            <button type="button" aria-label={t('chat.closePreview')} onClick={() => setPreviewText(null)}><CloseOutlined /></button>
          </div>
          {previewText && <p>{previewText}</p>}
        </>}>{button}</Popover>;
    })}
  </div>;
}
