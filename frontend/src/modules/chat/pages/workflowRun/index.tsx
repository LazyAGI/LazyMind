import { useExecutionActivity } from '@/modules/chat/components/WorkflowPanel/external/useExecutionActivity';
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Alert, Button, Spin, Tabs } from 'antd';
import { ReloadOutlined, RightOutlined } from '@ant-design/icons';
import WorkflowShortcuts, { type WorkflowRailTab } from '@/modules/chat/components/WorkflowShortcuts';
import TaskCenter from '@/modules/chat/components/TaskCenter';
import { useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { AgentAppsAuth } from '@/components/auth';
import { WorkflowPanel } from '@/modules/chat/components/WorkflowPanel';
import WorkflowInputRequestCard from '@/modules/chat/components/WorkflowPanel/WorkflowInputRequest';
import { useWorkflowStore } from '@/modules/chat/store/workflowPanel';
import { WorkflowSessionApi } from '@/modules/chat/utils/request';
import { controlActions, deliveryBanner, externalPanelAction, externalContinuationStep, overlayInfoBanner, REVIEW_CHANGED_NOTICE, ReviewRefreshRequired, INPUT_CHANGED_NOTICE, InputRefreshRequired, INPUT_SAVED_EXTERNAL_NOTICE, INPUT_SAVED_PAUSED_NOTICE, INPUT_SAVED_NOTICE, type WorkflowActionIntent, type WorkflowPanelActionIntent } from '@/modules/chat/utils/workflowControl';
import { loadWorkflowRunSnapshot, watchWorkflowRun, type WorkflowRunSnapshot } from './loadRun';
import './index.scss';
import { workflowHostOrigin } from './hostOrigin';
import WorkflowRequestMessage, { requestText } from './WorkflowRequestMessage';
import WorkflowStarInvite from './WorkflowStarInvite';

/** Shared run workbench: user intent goes to Core, never to an interpreted chat prompt. */
export default function WorkflowRunPage({ embedded = false, sessionId: suppliedSessionId, title, resultsOnly = false, conversationContent }: {
  embedded?: boolean;
  sessionId?: string;
  title?: string;
  resultsOnly?: boolean;
  conversationContent?: ReactNode;
}) {
  const { sessionId: routeSessionId = '' } = useParams();
  const sessionId = suppliedSessionId ?? routeSessionId;
  const { t } = useTranslation();
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [railTab, setRailTab] = useState<WorkflowRailTab>('chat');
  const railRef = useRef<HTMLElement>(null);
  const [hostExpanded, setHostExpanded] = useState(false);
  const [hostCollapsed, setHostCollapsed] = useState(false);
  const hostOrigin = useMemo(() => {
    const value = new URLSearchParams(window.location.search).get('hostOrigin');
    return workflowHostOrigin(value);
  }, []);
  const toggleHostExpand = useCallback(() => {
    if (hostOrigin) window.parent.postMessage({ type: 'lazymind.workflow.toggle-expand', sessionId }, hostOrigin);
  }, [hostOrigin, sessionId]);
  const toggleHostCollapse = useCallback(() => {
    if (hostOrigin) window.parent.postMessage({ type: 'lazymind.workflow.toggle-collapse', sessionId }, hostOrigin);
  }, [hostOrigin, sessionId]);
  useEffect(() => {
    if (!embedded || !hostOrigin) return;
    const receive = (event: MessageEvent) => {
      if (event.source === window.parent && event.origin === hostOrigin
        && event.data?.type === 'lazymind.workflow.expansion' && event.data.sessionId === sessionId
        && typeof event.data.expanded === 'boolean') setHostExpanded(event.data.expanded);
      if (event.source === window.parent && event.origin === hostOrigin
        && event.data?.type === 'lazymind.workflow.collapse' && event.data.sessionId === sessionId
        && typeof event.data.collapsed === 'boolean') setHostCollapsed(event.data.collapsed);
    };
    const keydown = (event: KeyboardEvent) => { if (event.key === 'Escape' && hostExpanded) toggleHostExpand(); };
    window.addEventListener('message', receive);
    window.addEventListener('keydown', keydown);
    return () => { window.removeEventListener('message', receive); window.removeEventListener('keydown', keydown); };
  }, [embedded, hostOrigin, sessionId, hostExpanded, toggleHostExpand]);

  const user = AgentAppsAuth.getUserInfo();
  const key = `workflow-run:${window.location.origin}:${user?.tenantId ?? user?.tenant_id ?? ''}:${user?.userId ?? user?.username ?? ''}:${sessionId}`;
  const [error, setError] = useState('');
  const [syncError, setSyncError] = useState('');
  const [streamError, setStreamError] = useState('');
  const [refreshing, setRefreshing] = useState(false);
  const [noticeKey, setNoticeKey] = useState('');
  const [snapshot, setSnapshot] = useState<WorkflowRunSnapshot>();
  const latest = useRef<WorkflowRunSnapshot>();
  const request = useRef(0);
  const lifetime = useRef<{ key: string; controller: AbortController }>();
  const translate = useRef(t);
  translate.current = t;
  const api = useMemo(() => WorkflowSessionApi(), []);
  const setSession = useWorkflowStore(s => s.setSession);
  const refresh = useCallback(async () => {
    const current = lifetime.current;
    if (!current || current.key !== key) throw new DOMException('Run page closed', 'AbortError');
    const sequence = ++request.current;
    const value = await loadWorkflowRunSnapshot(sessionId, api, { signal: current.controller.signal });
    if (current.controller.signal.aborted || lifetime.current !== current) throw new DOMException('Run page closed', 'AbortError');
    const older = value.control && latest.current?.control && value.control.state_version < latest.current.control.state_version;
    if (!older && sequence === request.current) {
      latest.current = value;
      setSyncError('');
      setSnapshot(value);
      setSession(key, value.session);
    }
    return latest.current ?? value;
  }, [sessionId, api, key, setSession]);
  const actions = useMemo(() => controlActions(async () => {
    const value = await refresh();
    if (!value.control) throw new Error('Legacy workflow controls are unavailable');
    return value.control;
  }, async command => {
    const current = lifetime.current;
    if (!current || current.key !== key) throw new DOMException('Run page closed', 'AbortError');
    const response = await api.control(sessionId, command, { signal: current.controller.signal, silentError: true });
    if (response.data?.data?.receipt?.command_id !== command.command_id) throw new Error('Workflow command acknowledgement is unavailable');
  }), [api, sessionId, key, refresh]);

  useEffect(() => {
    if (!embedded) return;
    document.documentElement.classList.add('workflow-run-embed');
    return () => document.documentElement.classList.remove('workflow-run-embed');
  }, [embedded]);

  useEffect(() => {
    const current = { key, controller: new AbortController() };
    lifetime.current = current;
    setRailCollapsed(false);
    setRailTab('chat');
    latest.current = undefined;
    setSnapshot(undefined);
    setError('');
    setSyncError('');
    setStreamError('');
    setNoticeKey('');
    // Subscribe before the baseline read. Both paths refresh the same versioned snapshot.
    const reload = () => {
      void refresh().catch(reason => { if (!current.controller.signal.aborted) setSyncError(reason instanceof Error ? reason.message : translate.current('chat.workflowRunLoadFailed')); });
    };
    const unsubscribe = watchWorkflowRun(sessionId, reload, message => {
      if (!current.controller.signal.aborted) setStreamError(message);
    });
    reload();
    return () => { current.controller.abort(); unsubscribe(); if (lifetime.current === current) lifetime.current = undefined; setSession(key, null); };
  }, [sessionId, refresh, key, setSession]);

  const act = async (intent: WorkflowPanelActionIntent | WorkflowActionIntent) => {
    setError(''); setNoticeKey('');
    try {
      if (!snapshot?.control) throw new Error('Workflow controls are unavailable');
      await actions.execute(intent.kind === 'answer_input' ? intent : externalPanelAction(intent as WorkflowPanelActionIntent, snapshot.session, snapshot.control));
      if (intent.kind === 'answer_input') {
        const current = latest.current?.control;
        if (current?.continuation === 'stopped') setNoticeKey(INPUT_SAVED_PAUSED_NOTICE);
        else if (!current?.binding?.bound) setNoticeKey(INPUT_SAVED_EXTERNAL_NOTICE);
        else setNoticeKey(INPUT_SAVED_NOTICE);
      }
      return true;
    } catch (reason) {
      if (lifetime.current?.key !== key || lifetime.current.controller.signal.aborted) return false;
      if (reason instanceof ReviewRefreshRequired) setNoticeKey(REVIEW_CHANGED_NOTICE);
      else if (reason instanceof InputRefreshRequired) setNoticeKey(INPUT_CHANGED_NOTICE);
      else {
        const payload = (reason as { response?: { data?: { error?: { code?: string; message?: string }; message?: string } } })?.response?.data;
        if (payload?.error?.code === 'REVIEW_VERSION_CONFLICT') setNoticeKey(REVIEW_CHANGED_NOTICE);
        else if (payload?.error?.code === 'INPUT_VERSION_CONFLICT') setNoticeKey(INPUT_CHANGED_NOTICE);
        else setError(payload?.error?.message ?? payload?.message ?? (reason instanceof Error ? reason.message : t('chat.workflowRunControlFailed')));
      }
      void refresh().catch(() => {});
      return false;
    }
  };
  const activities = useExecutionActivity(resultsOnly ? undefined : snapshot?.session);
  const control = snapshot?.control;
  const liveDelivery = deliveryBanner(control?.delivery, control?.binding, control?.continuation);
  const infoBanner = overlayInfoBanner(noticeKey, control?.delivery, control?.binding, control?.continuation);
  const bannerFromNotice = Boolean(infoBanner && (!liveDelivery || infoBanner.key === noticeKey));

  const splitWorkbench = !embedded;
  const standalone = splitWorkbench && !resultsOnly;
  const toggleWorkbenchExpand = standalone ? () => setRailCollapsed(previous => !previous) : undefined;
  const showWorkspace = Boolean(snapshot) || (splitWorkbench && conversationContent != null);
  const waitingForSnapshot = !snapshot && !error && !syncError;
  const refreshSnapshot = useCallback(() => refresh().then(() => {}), [refresh]);
  const manualRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try { await refresh(); }
    catch (reason) { if (lifetime.current?.key === key && !lifetime.current.controller.signal.aborted) setSyncError(String(reason)); }
    finally { setRefreshing(false); }
  };

  return <main className={`workflow-run workflow-run--embedded${resultsOnly ? ' workflow-run--results' : ''}${splitWorkbench ? ' workflow-run--workbench' : ''}`}>
    {standalone && <header className='workflow-run__heading'>
      <h1>{title || t('chat.workflowPanelTitle')}</h1>
      {snapshot && <Button className='workflow-run__refresh' type='text' size='small'
        icon={<ReloadOutlined spin={refreshing} />} disabled={refreshing} aria-busy={refreshing}
        onClick={() => { void manualRefresh(); }}>{t('chat.workflowRunRefresh')}</Button>}
    </header>}
    {error && <Alert type='error' showIcon closable onClose={() => setError('')} message={error} />}
    {(syncError || streamError) && <Alert type='warning' showIcon message={t('chat.workflowRunSyncFailed')} description={syncError || streamError} />}
    {control?.continuation === 'binding_required' && <Alert type='warning' showIcon
      message={t('chat.workflowHostBindingRequiredHint')} />}
    {!error && infoBanner && <Alert type={infoBanner.tone} showIcon
      closable={bannerFromNotice} onClose={() => setNoticeKey('')} message={t(infoBanner.key)} />}
    {!showWorkspace && waitingForSnapshot && <Spin />}
    {showWorkspace && <div className={splitWorkbench ? `workflow-run__workspace${railCollapsed ? ' workflow-run__workspace--collapsed' : ''}` : 'workflow-run__content'}>
      <section className='workflow-run__canvas'>
      {waitingForSnapshot && <Spin />}
      {snapshot && <>
      {control?.input_request && <WorkflowInputRequestCard request={control.input_request}
        onAnswer={answerText => act({ kind: 'answer_input', input: control.input_request!, answerText })} />}
      <WorkflowPanel conversationId={key} onRefresh={refreshSnapshot}
        embedded resultsOnly={resultsOnly} externalPresentation={{ activities, expanded: standalone ? railCollapsed : hostExpanded,
          compactEmptyStates: false,
          onToggleExpand: embedded && hostOrigin ? toggleHostExpand : toggleWorkbenchExpand,
          collapsed: embedded && hostCollapsed,
          onToggleCollapse: embedded && hostOrigin ? toggleHostCollapse : undefined }}
        controlAdapter={control ? {
          execute: async intent => { await act(intent); },
          continuationStep: () => latest.current && externalContinuationStep(latest.current.session, latest.current.control),
        } : undefined} />
      </>}
      </section>
      {splitWorkbench && <><WorkflowShortcuts visible={railCollapsed} selected={railTab} display={snapshot?.session.projection?.display} tasksDisabled={!snapshot}
        previewTitle={title} getPreviewText={() => requestText(snapshot?.session.intent_context, undefined).slice(0, 240)}
        chatPane="external-workflow-rail-panel-chat" taskPane="external-workflow-rail-panel-tasks"
        onOpen={tab => {
          setRailTab(tab);
          setRailCollapsed(false);
          requestAnimationFrame(() => railRef.current?.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')?.focus({ preventScroll: true }));
        }} />
      <aside className='workflow-run__rail' ref={railRef} hidden={railCollapsed}>
        <Tabs id="external-workflow-rail" activeKey={railTab} onChange={key => setRailTab(key as WorkflowRailTab)}
          tabBarExtraContent={<Button type="text" size="small" icon={<RightOutlined />} aria-label={t('chat.workflowRailHide')}
            title={t('chat.workflowRailHide')} onClick={() => setRailCollapsed(true)} />} items={[
          { key: 'chat', label: snapshot?.session.projection?.display?.status === 'waiting_input'
            ? t('chat.workflowRailConversation') + ' · ' + t('chat.workflowReplyNeeded')
            : t('chat.workflowRailConversation'), children:
            conversationContent ?? (snapshot && <WorkflowRequestMessage session={snapshot.session} fallback={title} />) },
          { key: 'tasks', label: t('taskCenter.panelTitle'), disabled: !snapshot, children:
            snapshot && <TaskCenter sessionId={key} workflowSteps={snapshot.session.steps}
              showHeader={false} onRefreshSnapshot={refreshSnapshot} /> },
        ]} />
      </aside></>}
    </div>}
    <WorkflowStarInvite userId={user?.userId || ''} session={snapshot?.session.session_id === sessionId ? snapshot.session : undefined}
      control={control} resultsOnly={resultsOnly} />
  </main>;
}
