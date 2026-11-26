import { useEffect, useRef, useState } from 'react';
import { ArrowLeftOutlined, HistoryOutlined } from '@ant-design/icons';
import { Alert, Empty, Modal, Spin, Switch, Tooltip, message } from 'antd';
import { useTranslation } from 'react-i18next';
import type { WorkflowConversationVersion, WorkflowConversationVersions } from './workflowVersionTypes';
import './WorkflowVersions.scss';
import { getAdaptiveBest } from '@/modules/workflow/workflowAdaptiveApi';
import type { WorkflowAdaptiveAssessment } from './workflowVersionTypes';

interface ToolbarProps {
  state: WorkflowConversationVersions;
  loading?: boolean;
  error?: string;
  onRetry(): void;
  onEnabledChange(enabled: boolean): Promise<void>;
  onSelect(version: WorkflowConversationVersion): void;
}

/** Key by session so a pending mutation cannot update controls belonging to a different run. */
export function WorkflowVersionsToolbar(props: ToolbarProps) {
  return <SessionVersionsToolbar key={props.state.sessionId} {...props} />;
}

function SessionVersionsToolbar({ state, loading = false, error, onRetry, onEnabledChange, onSelect }: ToolbarProps) {
  const { t } = useTranslation();
  const [messageApi, messageContextHolder] = message.useMessage();
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState(false);

  const changeEnabled = async (enabled: boolean) => {
    if (saving || loading) return;
    setSaving(true);
    setSaveError(false);
    try {
      // The owner refreshes authoritative state after persistence succeeds.
      await onEnabledChange(enabled);
      void messageApi.info({
        key: 'workflow-adaptive-mode',
        content: t(enabled ? 'chat.workflowAdaptiveEnabled' : 'chat.workflowAdaptiveDisabled'),
        duration: 3,
      });
    } catch {
      setSaveError(true);
    } finally {
      setSaving(false);
    }
  };

  return <div className='workflow-versions__toolbar'>
    {messageContextHolder}
    <Tooltip title={state.supported === false ? t('chat.workflowAdaptiveNativeOnly') : t('chat.workflowAdaptiveAutomatic')}>
      <label className='workflow-versions__toggle'>
        <Switch checked={state.enabled} loading={saving} disabled={loading || state.supported === false}
          aria-label={t('chat.workflowAdaptiveMode')} onChange={changeEnabled} size='small' />
        <span>{t('chat.workflowAdaptiveMode')}</span>
      </label>
    </Tooltip>
    <button type='button' className='workflow-versions__trigger' aria-expanded={open}
      aria-haspopup='dialog' aria-label={t('chat.workflowDefinitionVersions')} onClick={() => setOpen(true)}>
      <HistoryOutlined aria-hidden />{t('chat.workflowVersionsButton')}
    </button>
    <Modal centered open={open} onCancel={() => setOpen(false)} footer={null} width={520}
      title={<div className='workflow-versions__list-heading'>
        <strong>{t('chat.workflowDefinitionVersions')}</strong>
        <span>{t('chat.workflowConversationOnly')}</span>
      </div>}>
      <div className='workflow-versions__list'>
        {error ? <Alert type='error' showIcon message={error} action={
          <button type='button' onClick={onRetry}>{t('chat.workflowVersionsRetry')}</button>
        } /> : loading ? <div role='status' aria-label={t('chat.workflowVersionsLoading')}><Spin size='small' /></div>
          : state.versions.length === 0 ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE}
            description={t('chat.workflowVersionsEmpty')} />
            : <ul aria-label={t('chat.workflowDefinitionVersions')}>
              {state.versions.map(version => <li key={version.id}>
                <button type='button' className='workflow-versions__item'
                  aria-label={`${version.displayVersion}${version.id === state.currentVersionId ? ` ${t('chat.workflowCurrentRunVersion')}` : ''}`} onClick={() => {
                  setOpen(false);
                  onSelect(version);
                }}>
                  <span className='workflow-versions__item-title'>
                    <strong>{version.displayVersion}</strong>
                    {version.id === state.currentVersionId && <span>{t('chat.workflowCurrentRunVersion')}</span>}
                  </span>
                  <span className='workflow-versions__summary'>{version.summary}</span>
                  <span className='workflow-versions__saved'>{version.publishedVersion
                    ? t('chat.workflowVersionPublished', { version: version.publishedVersion })
                    : t('chat.workflowVersionSaved')}</span>
                </button>
              </li>)}
            </ul>}
      </div>
    </Modal>
    {state.error && <span role='alert' className='workflow-versions__error'>{state.error}</span>}
    {saveError && <span role='alert' className='workflow-versions__error'>{t('chat.workflowAdaptiveSaveFailed')}</span>}
  </div>;
}

/** Replaces the artifact area; the parent retains the selected artifact tab and scroll state. */
export function WorkflowVersionDetails({ version, onReturnToArtifacts, onOpenEditor }: {
  version: WorkflowConversationVersion;
  onReturnToArtifacts(): void;
  onOpenEditor(versionId: string): void;
}) {
  const { t } = useTranslation();
  const outcome = version.hasUnvalidatedEdits ? 'chat.workflowVersionEdited'
    : version.outcome === 'passed' ? 'chat.workflowVersionPassed'
      : version.outcome === 'failed' ? 'chat.workflowVersionFailed' : version.outcome === 'unknown' ? 'chat.workflowVersionUnknown' : 'chat.workflowVersionPending';
  return <section className='workflow-versions__details' aria-label={t('chat.workflowVersionDetails')}>
    <header>
      <span>{t('chat.workflowVersionDetails')} · {version.displayVersion}</span>
      <div className='workflow-versions__detail-actions'>
        <button type='button' onClick={onReturnToArtifacts}><ArrowLeftOutlined aria-hidden />{t('chat.workflowReturnArtifacts')}</button>
        <button type='button' aria-label={t('chat.workflowVersionOpenEditor')}
          title={t('chat.workflowVersionOpenEditor')} onClick={() => onOpenEditor(version.id)}>
          <svg width={14} height={14} viewBox='0 0 24 24' fill='none' stroke='currentColor'
            strokeWidth={1.75} strokeLinecap='round' strokeLinejoin='round' aria-hidden='true' focusable='false'>
            <path d='M15 3h6v6M10 14 21 3M10 5H5a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-5' />
          </svg>
        </button>
      </div>
    </header>
    <div className='workflow-versions__content'>
      <div className='workflow-versions__version-heading'>
        <h3>{version.displayVersion}</h3><span>{t('chat.workflowConversationOnly')}</span>
      </div>
      <p>{version.summary}</p>
      <ul className='workflow-versions__changes'>
        {version.changes.map((change, index) => <li key={`${change.stepId}:${index}`}>
          <span className='workflow-versions__change-kind'>{t(({ insert_step: 'chat.workflowVersionInserted', update_step: 'chat.workflowVersionUpdated',
            replace_step: 'chat.workflowVersionReplaced', skip_step: 'chat.workflowVersionSkipped',
            rerun_step: 'chat.workflowVersionRerun', request_help: 'chat.workflowVersionHelp' })[change.kind])}</span>
          <span><strong>{change.stepLabel}</strong>：{change.description}</span>
        </li>)}
      </ul>
      <div className='workflow-versions__outcome'>{t(outcome)}</div>
    </div>
  </section>;
}

/** A best snapshot is read-only and is never selected into the running graph. */
export function WorkflowAdaptiveReport({ state }: { state: WorkflowConversationVersions }) {
  return <SessionAdaptiveReport key={state.sessionId} state={state} />;
}
function SessionAdaptiveReport({ state }: { state: WorkflowConversationVersions }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [snapshot, setSnapshot] = useState<WorkflowAdaptiveAssessment>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(false);
  const request = useRef<AbortController>();
  useEffect(() => () => request.current?.abort(), []);
  const run = state.run;
  if (!run) return null;
  const label = (category: string, value: string) => t(`chat.workflowAdaptive${category}_${value}`);
  const loadBest = async () => {
    request.current?.abort();
    const controller = new AbortController(); request.current = controller;
    setOpen(true); setLoading(true); setError(false); setSnapshot(undefined);
    try { const value = await getAdaptiveBest(state.sessionId, controller.signal); if (!controller.signal.aborted) setSnapshot(value); }
    catch { if (!controller.signal.aborted) setError(true); }
    finally { if (!controller.signal.aborted) setLoading(false); }
  };
  const close = () => { request.current?.abort(); setOpen(false); };
  return <section className='workflow-versions__report' aria-label={t('chat.workflowAdaptiveReport')}>
    <div className='workflow-versions__report-line'>
      <strong>{label('Result', run.result)}</strong>
      <span>{t('chat.workflowAdaptiveAcceptance')}：{label('Acceptance', run.acceptance)}</span>
      {run.latest?.phase === 'completed' && <span>{t('chat.workflowAdaptiveChecks', { met: run.latest.met, total: run.latest.total })}</span>}
      {run.best && <button type='button' onClick={() => void loadBest()}>{t('chat.workflowAdaptiveBest')}</button>}
    </div>
    <div className='workflow-versions__budget'>
      {t('chat.workflowAdaptiveBudget', { evaluations: run.stepEvaluations, evaluationLimit: run.stepEvaluationLimit,
        reassessments: run.reassessments, reassessmentLimit: run.reassessmentLimit,
        finals: run.finalEvaluations, finalLimit: run.finalEvaluationLimit,
        adjustments: run.adjustments, adjustmentLimit: run.adjustmentLimit, executions: run.extraExecutions,
        executionLimit: run.executionLimit, added: run.addedNodes, addedLimit: run.addedNodeLimit })}
      {!!run.reservedExecutions && <span> · {t('chat.workflowAdaptiveReserved', { count: run.reservedExecutions })}</span>}
    </div>
    {run.stopReason && <p>{label('Stop', run.stopReason)}</p>}
    {run.latest && <details><summary>{t('chat.workflowAdaptiveAssessmentDetails')}</summary>
      <p>{run.latest.summary}</p>
      <ul>{run.latest.checks.map(check => <li key={check.id}>{label('Check', check.status)} · {check.evidence}</li>)}</ul>
    </details>}
    <Modal centered open={open} onCancel={close} footer={null} width={760} title={t('chat.workflowAdaptiveBest')}>
      <p>{t('chat.workflowAdaptiveBestReadonly')}</p>
      {loading ? <Spin /> : error ? <Alert type='error' showIcon message={t('chat.workflowAdaptiveBestError')}
        action={<button type='button' onClick={() => void loadBest()}>{t('chat.workflowVersionsRetry')}</button>} /> : snapshot && <>
        <p>{state.versions.find(v => v.id === snapshot.versionId)?.displayVersion} · {label('Acceptance', snapshot.verdict)} · {snapshot.met}/{snapshot.total}</p>
        <p>{snapshot.summary}</p>
        <div className='workflow-versions__snapshot'>{snapshot.artifacts?.map(artifact => <article key={artifact.id}>
          <strong>{artifact.slotId}{artifact.listIndex !== undefined ? ` · ${artifact.listIndex + 1}` : ''}</strong>
          <pre>{typeof artifact.value === 'string' ? artifact.value : JSON.stringify(artifact.value, null, 2)}</pre>
        </article>)}</div>
      </>}
    </Modal>
  </section>;
}
