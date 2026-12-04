import { useEffect, useRef, useState } from 'react';
import { ExclamationCircleOutlined, HistoryOutlined } from '@ant-design/icons';
import { Alert, Empty, Modal, Spin, Switch, Tooltip, message } from 'antd';
import { useTranslation } from 'react-i18next';
import type { WorkflowConversationVersion, WorkflowConversationVersions } from './workflowVersionTypes';
import './WorkflowVersions.scss';
import WorkflowIcon from '@/modules/workflow/components/WorkflowIcon';
import { getAdaptiveBest } from '@/modules/workflow/workflowAdaptiveApi';
import type { WorkflowAdaptiveAssessment } from './workflowVersionTypes';
import { workflowToolbarTooltipProps } from './workflowToolbarTooltip';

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
  const showVersions = state.enabled || state.versions.some(version => !version.isBaseline || version.editable);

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
    <Tooltip {...workflowToolbarTooltipProps} title={state.supported === false ? t('chat.workflowAdaptiveNativeOnly') : t('chat.workflowAdaptiveAutomatic')}>
      <label className='workflow-versions__toggle'>
        <Switch checked={state.enabled} loading={saving} disabled={loading || state.supported === false}
          aria-label={t('chat.workflowAdaptiveMode')} onChange={changeEnabled} size='small' />
        <span>{t('chat.workflowAdaptiveMode')}</span>
      </label>
    </Tooltip>
    {showVersions && <Tooltip {...workflowToolbarTooltipProps}
      title={t(state.enabled ? 'chat.workflowVersionsHint' : 'chat.workflowVersionsHistoryHint')}>
      <button type='button' className='workflow-versions__trigger' aria-expanded={open}
        aria-haspopup='dialog' aria-label={t('chat.workflowDefinitionVersions')} onClick={() => setOpen(true)}>
        <HistoryOutlined aria-hidden />{t('chat.workflowVersionsButton')}
      </button>
    </Tooltip>}
    {state.error && <Tooltip {...workflowToolbarTooltipProps} title={t('chat.workflowAdaptiveErrorDetails')}>
      <button type='button' className='workflow-versions__error-trigger'
        aria-label={t('chat.workflowAdaptiveErrorDetails')} onClick={() => setOpen(true)}>
        <ExclamationCircleOutlined aria-hidden />
      </button>
    </Tooltip>}
    <Modal centered open={open} onCancel={() => setOpen(false)} footer={null} width={520}
      title={<div className='workflow-versions__list-heading'>
        <strong>{t('chat.workflowDefinitionVersions')}</strong>
        <span>{t('chat.workflowConversationOnly')}</span>
      </div>}>
      <div className='workflow-versions__list'>
        {state.error && <Alert className='workflow-versions__run-error' type='warning' showIcon message={state.error} />}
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
                  <span className='workflow-versions__item-heading'>
                    <span className='workflow-versions__identity'>
                      <span className='workflow-versions__item-title'>
                        <strong className={version.id === state.currentVersionId ? 'workflow-versions__number--current' : undefined}>{version.displayVersion}</strong>
                        {version.sourceVersionId && <span className='workflow-versions__selection workflow-versions__selection--manual'>{t('chat.workflowManualAdjustment')}</span>}
                        {!version.sourceVersionId && version.selection && version.selection !== 'adopted' && <span className={`workflow-versions__selection workflow-versions__selection--${version.selection}`}>
                          {t(`chat.workflowSelection_${version.selection}`)}
                        </span>}
                      </span>
                      {version.id === state.currentVersionId && <span className='workflow-versions__current'>
                        <WorkflowIcon name='corner-up-right' size={13} />{t('chat.workflowCurrentRunVersion')}
                      </span>}
                    </span>
                    <span className={`workflow-versions__status workflow-versions__status--${version.isBaseline ? 'baseline' : version.publishedRevisionNo !== undefined ? 'published' : 'unpublished'}`}>
                      <WorkflowIcon name={version.isBaseline ? 'flag' : version.publishedRevisionNo !== undefined ? 'circle-check' : 'circle-dashed'} size={14} />
                      <span>{t(version.isBaseline ? 'chat.workflowVersionInitial' : version.publishedRevisionNo !== undefined ? 'chat.workflowVersionPublishedStatus' : 'chat.workflowVersionUnpublished')}</span>
                      {(version.isBaseline ? version.baselineRevisionNo : version.publishedRevisionNo) !== undefined && <span className='workflow-versions__revision'>
                        v{version.isBaseline ? version.baselineRevisionNo : version.publishedRevisionNo}
                      </span>}
                    </span>
                  </span>
                  <span className='workflow-versions__summary'>{version.summary}</span>
                </button>
              </li>)}
            </ul>}
        {open && !error && !loading && state.run && <details className='workflow-versions__run-details'>
          <summary>{t('chat.workflowAdaptiveReport')}</summary>
          <WorkflowAdaptiveReport state={state} />
        </details>}
      </div>
    </Modal>
    {saveError && <span role='alert' className='workflow-versions__error'>{t('chat.workflowAdaptiveSaveFailed')}</span>}
  </div>;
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
    {!!run.requirements?.length && <details><summary>{t('chat.workflowDemandBasis')}</summary>
      <ul>{run.requirements.map(requirement => <li key={requirement.id}>
        {t(`chat.workflowRequirement_${requirement.kind}`)} · {requirement.meaning}
        <blockquote>{requirement.quote}</blockquote>
      </li>)}</ul>
    </details>}
    {run.stopReason && <p>{label('Stop', run.stopReason)}</p>}
    {run.latest && <details><summary>{t('chat.workflowAdaptiveAssessmentDetails')}</summary>
      <p>{run.latest.summary}</p>
      {run.latest.feedback?.gaps?.map(gap => <p key={gap.id}>{gap.evidence} → {gap.expectedImprovement}</p>)}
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
