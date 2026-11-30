import { CheckOutlined, ClockCircleOutlined, CloseOutlined, LoadingOutlined, MessageOutlined, PauseOutlined, UnorderedListOutlined } from '@ant-design/icons';
import { useId, useLayoutEffect, useRef } from 'react';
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
  onOpen: (tab: WorkflowRailTab) => void;
}

export default function WorkflowShortcuts({ visible, selected, display, count, chatPane, taskPane, tasksDisabled, onOpen }: Props) {
  const { t } = useTranslation();
  const dock = useRef<HTMLDivElement>(null);
  const drag = useWorkflowShortcutDrag();
  const statusId = useId();
  useLayoutEffect(() => {
    if (visible) dock.current?.querySelector<HTMLButtonElement>(`[data-tab="${selected}"]:enabled`)?.focus({ preventScroll: true });
  }, [visible, selected]);
  if (!visible) return null;

  const tabs: WorkflowRailTab[] = ['chat', 'tasks'];
  const status = t(workflowDisplayLabel(display?.status, display?.reason));
  const StatusIcon = display && {
    running: LoadingOutlined, waiting: ClockCircleOutlined, waiting_input: ClockCircleOutlined,
    failed: CloseOutlined, completed: CheckOutlined, paused: PauseOutlined,
  }[display.status];

  return <div {...drag} ref={dock} className="workflow-rail-shortcuts" role="group" aria-label={t('chat.workflowRailConversation')}>
    {tabs.map(tab => {
      const chat = tab === 'chat';
      const label = t(chat ? 'chat.workflowRailShow' : 'chat.workflowRailShowTasks');
      const detail = chat ? status : count;
      return <button key={tab} type="button" data-tab={tab} aria-label={label}
        aria-expanded={false} aria-controls={chat ? chatPane : taskPane} aria-describedby={chat && display ? statusId : undefined}
        disabled={!chat && tasksDisabled} title={detail == null ? label : `${label} · ${detail}`} onClick={() => onOpen(tab)}>
        {chat ? <MessageOutlined aria-hidden /> : <UnorderedListOutlined aria-hidden />}
        {chat && StatusIcon && <span id={statusId} className="workflow-rail-shortcuts__status" data-status={display?.status}
          role="img" aria-label={status}><StatusIcon aria-hidden /></span>}
      </button>;
    })}
  </div>;
}
