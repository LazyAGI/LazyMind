import { useCallback, useEffect, useRef, useState, type ChangeEvent } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { Alert, Button, Input, Spin, Tag } from 'antd';
import { useTranslation } from 'react-i18next';
import { getLocalizedErrorMessage } from '@/components/request';
import StateGraphEditor, { type SavePayload, type StateGraphEditorHandle } from '../../components/StateGraphEditor';
import { getAdaptiveVersion, publishAdaptiveVersion, saveAdaptiveVersion, validateAdaptiveVersion, type AdaptiveVersionContent } from '../../workflowAdaptiveApi';
import './index.scss';

function notify(sessionId: string) {
  if (typeof BroadcastChannel !== 'undefined') {
    const channel = new BroadcastChannel('workflow-versions');
    channel.postMessage(sessionId);
    channel.close();
  }
}
function Editor({ sessionId, versionId }: { sessionId: string; versionId: string }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [initial, setInitial] = useState<AdaptiveVersionContent>();
  const [record, setRecord] = useState<AdaptiveVersionContent>();
  const current = useRef<AdaptiveVersionContent>();
  const editor = useRef<StateGraphEditorHandle>(null);
  const summary = useRef('');
  const saveQueue = useRef(Promise.resolve());
  const [summaryValue, setSummary] = useState('');
  const [error, setError] = useState('');
  const [publishing, setPublishing] = useState(false);
  const [showChanges, setShowChanges] = useState(false);
  useEffect(() => {
    let active = true;
    void getAdaptiveVersion(sessionId, versionId).then(value => {
      if (!active) return;
      current.current = value; summary.current = value.summary; setSummary(value.summary); setInitial(value); setRecord(value);
    }).catch(cause => { if (active) setError(getLocalizedErrorMessage(cause)); });
    return () => { active = false; };
  }, [sessionId, versionId]);
  const save = useCallback((payload: SavePayload) => {
    // Serialize editor autosave and summary saves; each write uses the version
    // returned by the preceding write, never an optimistic client increment.
    const operation = saveQueue.current.then(async () => {
      if (!current.current) throw new Error('Version is not loaded');
      const files = current.current.files;
      const scripts = JSON.stringify(Object.fromEntries(Object.entries(files).filter(([path]) => path.startsWith('scripts/'))));
      if (summary.current === current.current.summary && payload.workflowYaml === files['workflow.yaml']
        && payload.stateYaml === files['scenario/state.yml'] && payload.scenarioContent === files['scenario/scenario.md']
        && payload.stateLayoutContent === (files['scenario/layout.json'] || '{}') && payload.scriptsContent === scripts) return;
      const value = await saveAdaptiveVersion(sessionId, versionId, current.current.editVersion, payload, summary.current);
      current.current = value; setRecord(value); setError(''); notify(sessionId);
    });
    saveQueue.current = operation.catch(cause => { setError(getLocalizedErrorMessage(cause)); });
    return operation;
  }, [sessionId, versionId]);
  const saveSummary = async () => {
    if (!await editor.current?.flushPendingChanges()) return false;
    if (current.current && summary.current !== current.current.summary) {
      const files = current.current.files;
      await save({ workflowYaml: files['workflow.yaml'], stateYaml: files['scenario/state.yml'], scenarioContent: files['scenario/scenario.md'], scriptsContent: JSON.stringify(Object.fromEntries(Object.entries(files).filter(([path]) => path.startsWith('scripts/')))), stateLayoutContent: files['scenario/layout.json'] || '{}' });
    }
    return true;
  };
  const publish = async () => {
    if (publishing || !current.current) return;
    setPublishing(true); setError('');
    try {
      if (!await saveSummary()) return;
      const value = await publishAdaptiveVersion(sessionId, versionId, current.current.editVersion);
      current.current = value; setInitial(value); setRecord(value); notify(sessionId);
    } catch (cause) { setError(getLocalizedErrorMessage(cause)); }
    finally { setPublishing(false); }
  };
  const close = async () => { try { if (await saveSummary()) navigate(-1); } catch (cause) { setError(getLocalizedErrorMessage(cause)); } };
  if (!initial || !record) return error ? <Alert type='error' showIcon message={error} /> : <Spin />;
  const files = initial.files;
  const layout = files['scenario/layout.json'];
  const state = layout && layout !== '{}' ? `x-layout: ${layout}\n${files['scenario/state.yml']}` : files['scenario/state.yml'];
  return <div className='workflow-conversation-editor'>
    {error && <Alert type='error' showIcon message={error} />}
    <div className='workflow-conversation-editor__summary'>
      <Tag>{record.displayVersion}</Tag><span>{t('chat.workflowVersionDetails')}</span>
      <Input aria-label={t('chat.workflowVersionDetails')} value={summaryValue} disabled={Boolean(record.publishedVersion) || publishing}
        onBlur={() => { void saveSummary().catch(cause => setError(getLocalizedErrorMessage(cause))); }} maxLength={600} onChange={(event: ChangeEvent<HTMLInputElement>) => { summary.current = event.target.value; setSummary(event.target.value); }} />
      <Button onClick={() => setShowChanges(value => !value)}>{t('chat.workflowVersionDetails')}</Button>
    </div>
    {showChanges && <div className='workflow-conversation-editor__changes'>
      <ul>{record.changes.map((change, index) => <li key={`${change.stepId}:${index}`}><strong>{change.stepLabel}</strong>：{change.description}</li>)}</ul>
    </div>}
    <StateGraphEditor editorRef={editor} initialWorkflowYaml={files['workflow.yaml']} initialStateYaml={state}
      initialScenarioContent={files['scenario/scenario.md']} initialScriptsContent={JSON.stringify(Object.fromEntries(Object.entries(files).filter(([path]) => path.startsWith('scripts/'))))}
      workflowName={record.displayVersion} onSave={save} onValidate={() => validateAdaptiveVersion(sessionId, versionId)} onClose={() => void close()} readonly={Boolean(record.publishedVersion) || publishing}
      topbarExtra={<Tag>{t(record.publishedVersion ? 'chat.workflowVersionPublished' : 'chat.workflowConversationOnly', { version: record.publishedVersion })}</Tag>}
      topbarActions={<Button type='primary' loading={publishing} disabled={Boolean(record.publishedVersion)} onClick={() => void publish()}>
        {t('chat.workflowPublishVersion')}
      </Button>} />
  </div>;
}
export default function WorkflowConversationVersionPage() {
  const { sessionId = '', versionId = '' } = useParams();
  return <Editor key={`${sessionId}:${versionId}`} sessionId={sessionId} versionId={versionId} />;
}
