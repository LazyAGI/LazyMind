import { useCallback, useEffect, useRef, useState, type ChangeEvent } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import { Alert, Breadcrumb, Button, Input, Modal, Select, Space, Spin, Tag } from 'antd';
import jsYaml from 'js-yaml';
import type { RefSelectProps } from 'antd/es/select';
import { useTranslation } from 'react-i18next';
import { getLocalizedErrorMessage } from '@/components/request';
import StateGraphEditor, { type SavePayload, type RepairContext, type RepairTarget, type StateGraphEditorHandle } from '../../components/StateGraphEditor';
import { getAdaptiveVersion, getAdaptiveVersions, editAdaptiveHistory, repairAdaptiveVersion, publishAdaptiveVersion, saveAdaptiveVersion, validateAdaptiveVersion, type AdaptiveVersionContent } from '../../workflowAdaptiveApi';
import './index.scss';
import { getWorkflowVersion, listWorkflowVersions, type WorkflowVersionContent, type WorkflowVersionSummary } from '../../workflowDraftApi';
import type { WorkflowConversationVersion } from '@/modules/chat/components/WorkflowPanel/workflowVersionTypes';
import type { ValidationError } from '../../components/StateGraphEditor/core/validator';
import VersionChangeReport from './VersionChangeReport';

const baselineReadonly = (version?: WorkflowConversationVersion) => Boolean(version?.isBaseline && version.editable !== true);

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
  const [changesOpen, setChangesOpen] = useState(false);
  const [editingName, setEditingName] = useState(false);
  const [nameValue, setNameValue] = useState('');
  const [versions, setVersions] = useState<WorkflowVersionSummary[]>([]);
  const [conversationVersions, setConversationVersions] = useState<WorkflowConversationVersion[]>([]);
  const [history, setHistory] = useState<WorkflowVersionContent>();
  const versionPicker = useRef<RefSelectProps>(null);
  const [versionPickerOpen, setVersionPickerOpen] = useState(false);
  const selectedVersionValue = history ? `revision:${history.revision_id}` : record?.isBaseline ? 'initial' : 'draft';
  useEffect(() => {
    if (!versionPickerOpen) return;
    // Use Select's virtual-list API, including when history arrives after opening.
    const frame = requestAnimationFrame(() => versionPicker.current?.scrollTo({ key: selectedVersionValue, align: 'auto' }));
    return () => cancelAnimationFrame(frame);
  }, [versionPickerOpen, selectedVersionValue, versions, conversationVersions]);
  const [switching, setSwitching] = useState(false);
  const [editorGeneration, setEditorGeneration] = useState(0);
  const artifactsOpen = useRef(true);
  const [hasErrors, setHasErrors] = useState(false);
  const [repairOpen, setRepairOpen] = useState(false);
  const [repairing, setRepairing] = useState(false);
  const [applyingRepair, setApplyingRepair] = useState(false);
  const [repairTarget, setRepairTarget] = useState<RepairTarget>('statemachine');
  const [repairContext, setRepairContext] = useState<RepairContext>({ node_ids: [] });
  const [repairHint, setRepairHint] = useState('');
  const [repairErrors, setRepairErrors] = useState<ValidationError[]>([]);
  const repairAbort = useRef<AbortController>();
  useEffect(() => () => repairAbort.current?.abort(), []);
  useEffect(() => {
    let active = true;
    void getAdaptiveVersions(sessionId).then(value => { if (active) setConversationVersions(value.versions); })
      .catch(cause => { if (active) setError(getLocalizedErrorMessage(cause)); });
    return () => { active = false; };
  }, [sessionId, versionId]);
  useEffect(() => {
    let active = true;
    if (!record?.publishedWorkflowRef) { setVersions([]); return; }
    void listWorkflowVersions(record.publishedWorkflowRef).then(value => { if (active) setVersions(value); })
      .catch(cause => { if (active) setError(getLocalizedErrorMessage(cause)); });
    return () => { active = false; };
  }, [record?.publishedWorkflowRef, record?.currentRevisionId]);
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
      if (baselineReadonly(current.current)) throw new Error(t('chat.workflowBaselineReadonly'));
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
  }, [sessionId, versionId, t]);
  const saveSummary = async () => {
    if (baselineReadonly(current.current) || history) return true;
    if (!await editor.current?.flushPendingChanges()) return false;
    if (current.current && summary.current !== current.current.summary) {
      const files = current.current.files;
      await save({ workflowYaml: files['workflow.yaml'], stateYaml: files['scenario/state.yml'], scenarioContent: files['scenario/scenario.md'], scriptsContent: JSON.stringify(Object.fromEntries(Object.entries(files).filter(([path]) => path.startsWith('scripts/')))), stateLayoutContent: files['scenario/layout.json'] || '{}' });
    }
    return true;
  };
  const publish = async () => {
    if (publishing || switching || repairing || history || !current.current || baselineReadonly(current.current)) return;
    setPublishing(true); setError('');
    try {
      if (!await saveSummary()) return;
      if (!current.current.canPublish) return;
      const value = await publishAdaptiveVersion(sessionId, versionId, current.current.editVersion);
      current.current = value; setInitial(value); setRecord(value); notify(sessionId);
      if (value.id !== versionId) {
        navigate(`/memory-management/workflows/conversations/${encodeURIComponent(sessionId)}/versions/${encodeURIComponent(value.id)}`, { replace: true });
      }
    } catch (cause) { setError(getLocalizedErrorMessage(cause)); }
    finally { setPublishing(false); }
  };
  const close = async () => { if (publishing || switching || repairing || repairOpen) return; try { if (await saveSummary()) navigate(`/agent/chat/home/${encodeURIComponent(current.current!.conversationId)}`); } catch (cause) { setError(getLocalizedErrorMessage(cause)); } };
  const rename = async () => {
    setEditingName(false);
    const name = nameValue.trim();
    if (!name || name === current.current?.workflowName) return;
    setSwitching(true);
    try {
      if (!await saveSummary() || !current.current) return;
      const files = current.current.files;
      const manifest = jsYaml.load(files['workflow.yaml']);
      if (!manifest || typeof manifest !== 'object' || Array.isArray(manifest)) throw new Error('请先修正工作流配置格式。');
      await save({ workflowYaml: jsYaml.dump({ ...manifest, name }, { lineWidth: -1 }), stateYaml: files['scenario/state.yml'],
        scenarioContent: files['scenario/scenario.md'], stateLayoutContent: files['scenario/layout.json'] || '{}',
        scriptsContent: JSON.stringify(Object.fromEntries(Object.entries(files).filter(([path]) => path.startsWith('scripts/')))) });
      setInitial(current.current); setEditorGeneration(value => value + 1);
    } catch (cause) { setError(getLocalizedErrorMessage(cause)); }
    finally { setSwitching(false); }
  };
  const switchVersion = async (value: string) => {
    if (switching || publishing || repairing) return;
    setSwitching(true); setError('');
    try {
      if (!await saveSummary()) return;
      await saveQueue.current;
      if (value === 'draft' || value === 'initial') {
        // Returning from history remounts the editor. Seed it with the latest
        // saved draft, rather than the snapshot from the first page load.
        setInitial(current.current); setHistory(undefined); return;
      }
      if (value.startsWith('conversation:')) {
        navigate(`/memory-management/workflows/conversations/${encodeURIComponent(sessionId)}/versions/${encodeURIComponent(value.slice(13))}`);
      } else if (current.current?.publishedWorkflowRef) {
        setHistory(await getWorkflowVersion(current.current.publishedWorkflowRef, value.slice(9)));
      }
    } catch (cause) { setError(getLocalizedErrorMessage(cause)); }
    finally { setSwitching(false); }
  };
  const editHistory = () => {
    const revisionId = history?.revision_id || current.current?.baselineRevisionId;
    if (!revisionId || !current.current) return;
    Modal.confirm({ title: current.current.isBaseline ? '编辑此版本？' : '用此版本替换当前草稿？', content: current.current.isBaseline ? '将以初始版本创建会话草稿，不修改初始快照。' : '当前会话草稿会被选定历史版本覆盖，此操作不会修改已发布版本或当前运行流程。', okText: current.current.isBaseline ? '创建并编辑' : '替换并编辑', cancelText: '取消', onOk: async () => {
      setSwitching(true);
      try {
        const value = await editAdaptiveHistory(sessionId, versionId, current.current!.editVersion, revisionId);
        notify(sessionId);
        if (value.id === versionId) {
          current.current = value; summary.current = value.summary; setSummary(value.summary);
          setRecord(value); setInitial(value); setHistory(undefined); setEditorGeneration(generation => generation + 1);
        } else {
          navigate(`/memory-management/workflows/conversations/${encodeURIComponent(sessionId)}/versions/${encodeURIComponent(value.id)}`);
        }
      } catch (cause) { setError(getLocalizedErrorMessage(cause)); throw cause; }
      finally { setSwitching(false); }
    } });
  };
  const openRepair = (target: RepairTarget, diagnostics?: ValidationError[], context?: RepairContext) => {
    setRepairTarget(target === 'node_integration' ? 'statemachine' : target); setRepairContext(context || { node_ids: [] });
    setRepairErrors(diagnostics || []); setRepairHint(''); setRepairOpen(true);
  };
  const repair = async () => {
    if (repairing || !current.current || baselineReadonly(current.current) || history) return;
    const controller = new AbortController(); repairAbort.current = controller;
    setRepairing(true); setError('');
    try {
      if (!await saveSummary()) return;
      const expectedVersion = current.current.editVersion;
      const result = await repairAdaptiveVersion(sessionId, versionId, { expectedVersion, target: repairTarget, hint: repairHint, editContext: repairContext }, controller.signal);
      if (controller.signal.aborted) return;
      setRepairErrors(result.diagnostics || []);
      if (!result.valid) return;
      if (current.current.editVersion !== result.expectedVersion) throw new Error('草稿已更新，请重新发起修复。');
      setApplyingRepair(true);
      await save(result.payload);
      setInitial(current.current); setEditorGeneration(value => value + 1); setRepairOpen(false);
    } catch (cause) { if (!controller.signal.aborted) setError(getLocalizedErrorMessage(cause)); }
    finally { if (repairAbort.current === controller) { setApplyingRepair(false); setRepairing(false); repairAbort.current = undefined; } }
  };
  const validate = async () => {
    const diagnostics = await validateAdaptiveVersion(sessionId, versionId);
    setHasErrors(diagnostics.some(item => item.severity === 'error'));
    return diagnostics;
  };
  if (!initial || !record) return error ? <Alert type='error' showIcon message={error} /> : <Spin />;
  const files = history ? {
    'workflow.yaml': history.workflow_yaml_content, 'scenario/state.yml': history.state_yaml_content,
    'scenario/scenario.md': history.scenario_content, 'scenario/layout.json': history.state_layout_content,
    ...JSON.parse(history.scripts_content || '{}') as Record<string, string>,
  } : initial.files;
  const busy = publishing || switching || repairing;
  const readonly = Boolean(baselineReadonly(record) || history) || busy || repairOpen;
  // The detail response owns the current draft's label; include it exactly once
  // in chronological version order, even while the list request is pending.
  const conversationOptions = [...conversationVersions.filter(item => item.id !== versionId), record]
    .sort((a, b) => a.displayVersion.localeCompare(b.displayVersion, undefined, { numeric: true }))
    .map(item => ({
      value: item.id === versionId ? (record.isBaseline ? 'initial' : 'draft') : `conversation:${item.id}`,
      label: item.id === versionId && !record.isBaseline ? `草稿 · ${record.displayVersion}` : `${item.displayVersion}${item.isBaseline ? '（初始版本）' : ''}`,
    }));
  const layout = files['scenario/layout.json'];
  const state = layout && layout !== '{}' ? `x-layout: ${layout}\n${files['scenario/state.yml']}` : files['scenario/state.yml'];
  return <div className='workflow-conversation-editor'>
    {error && <Alert type='error' showIcon message={error} />}
    <Modal centered open={repairOpen} title={t('selfEvolutionRun.workflowDetailRepairModalTitle')}
      onCancel={() => { if (!repairing) setRepairOpen(false); }} maskClosable={!repairing}
      footer={repairing ? <Button disabled={applyingRepair} onClick={() => { repairAbort.current?.abort(); setRepairing(false); setRepairOpen(false); }}>停止修复</Button> : <Button type='primary' onClick={() => void repair()}>{t('selfEvolutionRun.workflowDetailRepairSubmit')}</Button>}>
      <Select aria-label='修复范围' value={repairTarget} disabled={repairing} style={{ width: '100%' }} onChange={setRepairTarget}
        options={[{ value: 'statemachine', label: '流程图' }, { value: 'ui', label: '用户界面 · UI' }, { value: 'scenario', label: '说明文档' }, { value: 'scripts', label: '脚本' }, { value: 'full', label: '完整工作流' }]} />
      <p>修复当前会话草稿，校验通过后自动保存。发布版本及正在运行的流程保持不变。</p>
      {repairErrors.length > 0 && <Alert type='warning' showIcon message='校验说明' description={<ul>{repairErrors.map((item, i) => <li key={i}>{item.message}</li>)}</ul>} />}
      {error && <Alert type='error' showIcon message={error} />}
      <Input.TextArea aria-label='修复要求' placeholder='描述需要修复的内容' value={repairHint} disabled={repairing} onChange={(event: ChangeEvent<HTMLTextAreaElement>) => setRepairHint(event.target.value)} rows={4} />
      {repairing && <Spin tip='正在修复…'><div style={{ height: 40 }} /></Spin>}
    </Modal>
    {!record.isBaseline && <Modal centered open={changesOpen} onCancel={() => setChangesOpen(false)} footer={null}
      title={t('chat.workflowChangesFromBaseline', { version: record.baselineVersion })} width={920}>
      <div className='workflow-conversation-editor__changes'><VersionChangeReport record={record} summaryEditor={<Input.TextArea autoSize={{ minRows: 2, maxRows: 6 }} aria-label={t('chat.workflowVersionDetails')} value={summaryValue} disabled={busy || Boolean(history)}
          onBlur={() => { void saveSummary().catch(cause => setError(getLocalizedErrorMessage(cause))); }} maxLength={600}
          onChange={(event: ChangeEvent<HTMLTextAreaElement>) => { summary.current = event.target.value; setSummary(event.target.value); }} />} /></div>
    </Modal>}
    <StateGraphEditor key={`${history?.revision_id || 'draft'}:${editorGeneration}`} editorRef={editor} initialWorkflowYaml={files['workflow.yaml']} initialStateYaml={state}
      initialScenarioContent={files['scenario/scenario.md']} initialScriptsContent={JSON.stringify(Object.fromEntries(Object.entries(files).filter(([path]) => path.startsWith('scripts/'))))}
      workflowName={<Space size={8}><Breadcrumb items={[
        { title: <a onClick={() => void close()}>{t('chat.workflowReturnConversation')}</a> },
        { title: editingName ? <Input autoFocus size='small' aria-label='工作流名称' value={nameValue}
          onChange={(event: ChangeEvent<HTMLInputElement>) => setNameValue(event.target.value)}
          onBlur={() => void rename()} onPressEnter={(event: React.KeyboardEvent<HTMLInputElement>) => event.currentTarget.blur()} />
          : <button type='button' className='workflow-conversation-editor__name' disabled={readonly}
            title={t('selfEvolutionRun.workflowDetailEditNameTitle')}
            onClick={() => { setNameValue(record.workflowName); setEditingName(true); }}>{record.workflowName}</button> },
      ]} /><span>/</span><Select ref={versionPicker} aria-label='工作流版本' variant='borderless' style={{ minWidth: 140 }}
        value={selectedVersionValue} disabled={busy || repairOpen} loading={switching}
        onOpenChange={setVersionPickerOpen}
        onChange={(value: string) => void switchVersion(value)} options={[
          ...versions.map(item => ({ value: `revision:${item.revision_id}`, label: `v${item.revision_no}${item.current ? '（线上）' : ''}` })),
          { label: '当前会话版本', options: conversationOptions },
        ]} /></Space>}
      onSave={baselineReadonly(record) || history ? undefined : save} onValidate={history ? undefined : validate} onClose={() => void close()} readonly={readonly}
      onRepair={openRepair} repairDiagnostics={repairErrors} defaultShowArtifacts={artifactsOpen.current} onArtifactsChange={value => { artifactsOpen.current = value; }}
      showEmptyHint={false}
      topbarExtra={<>
        {!record.isBaseline && <Button size='small' onClick={() => setChangesOpen(true)}>{t('chat.workflowVersionChangesButton')}</Button>}
        {record.currentRevisionNo === undefined && <Tag>未发布</Tag>}
      </>}
      topbarActions={history || baselineReadonly(record) ? <Button disabled={busy} onClick={editHistory}>编辑此版本</Button> : <Button type='primary' loading={publishing} disabled={!record.canPublish || hasErrors || busy || repairOpen} onClick={() => void publish()}>
        {t('chat.workflowPublishVersion')}
      </Button>} />
  </div>;
}
export default function WorkflowConversationVersionPage() {
  const { sessionId = '', versionId = '' } = useParams();
  return <Editor key={`${sessionId}:${versionId}`} sessionId={sessionId} versionId={versionId} />;
}
