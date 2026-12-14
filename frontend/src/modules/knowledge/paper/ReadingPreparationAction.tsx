import { StudySparkle } from '@/components/ui/PdfStudyActivation';
import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties } from 'react';
import { createPortal } from 'react-dom';
import { Alert, Button, Radio, type RadioChangeEvent, Space, Spin } from 'antd';
import { getLocalizedErrorMessage } from '@/components/request';
import type { PdfIRTarget } from '../api/pdfIR';
import { getReadingPreparation, prepareReading, type ReadingPreparation, type ReadingScope } from '../api/readingPreparation';
import './PaperPreparationStatus.css';

export const studyKinds = [{ id: 'formula', name: '公式' }, { id: 'figure', name: '图' }, { id: 'table', name: '表' }] as const;
const parseLabels: Record<string, string> = { not_requested: '等待解析', queued: '排队中', running: '解析中', ready: '已解析', failed: '解析失败', unavailable: '解析服务不可用' };
export function studyRunning(state?: ReadingPreparation) {
  return state?.status === 'running' || (state?.status === 'pending' && !['reading_quota_exhausted', 'reading_structure_required'].includes(state.error_code || ''));
}
function StudyExample() {
  const [kind, setKind] = useState('图');
  return <section className="study-example"><div className="study-example-heading"><strong>解读示例</strong><span>示意内容 · 实际解读以本篇论文为准</span></div>
    <div className="study-example-switch" role="group" aria-label="选择解读示例">{['图', '表', '公式'].map(option =>
      <button key={option} type="button" aria-pressed={kind === option} onClick={() => setKind(option)}>{option}</button>
    )}</div>
    {kind === '图' && <><figure className="study-example-diagram" aria-label="检索增强问答流程图"><span>提出问题</span><i>→</i><span>定位证据</span><i>→</i><span>生成解读</span></figure><p>先找到与问题相关的原文，再依据这些段落生成可追溯的解读。</p></>}
    {kind === '表' && <><table><caption>测试准确率示例</caption><thead><tr><th>方法</th><th>准确率</th></tr></thead><tbody><tr><td>完整方法</td><td>82%</td></tr><tr><td>移除策略库</td><td>76%</td></tr></tbody></table><p>移除策略库后，准确率下降了 6 个百分点。这组对照衡量了策略库在该任务中的贡献。</p></>}
    {kind === '公式' && <><div className="study-example-equation">F₁ = 2PR / (P + R)</div><p>P 表示精确率，R 表示召回率。F₁ 取两者的调和平均值，任一项较低都会拉低得分。</p></>}
  </section>;
}

function StudyProgress({ state }: { state?: ReadingPreparation }) {
  const total = state?.capabilities?.reduce((sum, cap) => sum + cap.total, 0) ?? 0;
  const known = state?.parse_status === 'ready' || total > 0;
  const completed = state?.capabilities?.reduce((sum, cap) => sum + (state.round_completed?.[cap.id] ?? cap.completed), 0) ?? 0;
  return <section className="study-progress-panel" aria-label="本篇研读进度">
    <div className="study-progress-head"><span>本篇进度</span><span className="study-parse-state">PDF {parseLabels[state?.parse_status || ''] || '读取中'}</span></div>
    <div className="study-progress-list" role="list" aria-label="研读进度">{studyKinds.map(({ id, name }, index) => {
      const cap = state?.capabilities?.find(item => item.id === id);
      const done = state?.round_completed?.[id] ?? cap?.completed ?? 0;
      const count = known ? `${done} / ${cap?.total ?? 0}` : '— / —';
      const percent = cap?.total ? Math.min(100, Math.max(0, done / cap.total * 100)) : 0;
      return <div className="study-progress-row" role="listitem" key={id}>
        <div className="study-progress-row-main"><span className="study-progress-index" aria-hidden="true">{String(index + 1).padStart(2, '0')}</span><strong>{name}</strong><span className="study-progress-count">{count}</span></div>
        {cap?.error_message && cap.error_message !== state?.error_message && <small>{cap.error_message}</small>}
        {!!cap?.total && done < cap.total && <div className="study-progress-track" aria-hidden="true"><span style={{ width: `${percent}%` } as CSSProperties}/></div>}
      </div>;
    })}</div>
    <span className="study-progress-announcement" role="status" aria-atomic="true">{known ? `公式、图和表已研读 ${completed} 项，共 ${total} 项` : 'PDF 解析后显示研读数量'}</span>
  </section>;
}

export default function ReadingPreparationAction({ target, onPrepared, onRead, onState, onStatusError, resultsOpen = false, observe = false, structureSource = '' }: {
  target: PdfIRTarget; onPrepared?: () => void; onRead?: () => void;
  onState?: (state: ReadingPreparation) => void; onStatusError?: (error:string) => void; resultsOpen?: boolean; observe?: boolean; structureSource?: string;
}) {
  const key = JSON.stringify([target.dataset, target.document]);
  const [open, setOpen] = useState(false);
  const [scope, setScope] = useState<ReadingScope>('ai_study');
  const [restart, setRestart] = useState(false);
  const [state, setState] = useState<ReadingPreparation>();
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const titleId = useId();
  const triggerRef = useRef<HTMLButtonElement>(null);
  const dialogRef = useRef<HTMLDialogElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const perfEnabled = typeof window !== 'undefined' && new URLSearchParams(window.location.search).has('paperStudyPerf');
  const pendingPaint = useRef<{ kind: 'open' | 'close'; at: number }>();
  const paintSequence = useRef(0);
  const callbacks = useRef({ onPrepared, onState, onStatusError, key });
  callbacks.current = { onPrepared, onState, onStatusError, key };
  const activeJob = useRef<string>();
  const parseReadyJob = useRef<string>();
  const submittingRef = useRef(false);
  useEffect(() => {
    setState(undefined); setError(''); setRestart(false); activeJob.current = undefined;
  }, [key]);
  useLayoutEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open && !dialog.open) {
      if (typeof dialog.showModal === 'function') dialog.showModal();
      else dialog.setAttribute('open', '');
      closeRef.current?.focus({ preventScroll: true });
    } else if (!open && dialog.open) {
      if (typeof dialog.close === 'function') dialog.close();
      else dialog.removeAttribute('open');
      triggerRef.current?.focus({ preventScroll: true });
    }
    const pending = pendingPaint.current;
    if (pending?.kind === (open ? 'open' : 'close')) {
      const sequence = ++paintSequence.current;
      requestAnimationFrame(() => requestAnimationFrame(() => {
        if (sequence !== paintSequence.current) return;
        dialog.dataset[open ? 'openMs' : 'closeMs'] = String(Math.round(performance.now() - pending.at));
      }));
      pendingPaint.current = undefined;
    }
  }, [open]);
  useEffect(() => () => {
    const dialog = dialogRef.current;
    if (dialog?.open && typeof dialog.close === 'function') dialog.close();
  }, []);
  useEffect(() => {
    if (!open && !observe && !activeJob.current) return;
    let stale = false;
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        const result = await getReadingPreparation(target.dataset, target.document);
        if (stale) return;
        setState(result); setError('');
        if (resultsOpen) { callbacks.current.onState?.(result); callbacks.current.onStatusError?.(''); }
        if (studyRunning(result)) {
          activeJob.current = result.job_id;
          if (result.parse_status === 'ready' && result.job_id && parseReadyJob.current !== result.job_id) {
            parseReadyJob.current = result.job_id;
            callbacks.current.onPrepared?.();
          }
        }
        else {
          if (activeJob.current && activeJob.current === result.job_id && parseReadyJob.current !== result.job_id) callbacks.current.onPrepared?.();
          activeJob.current = undefined;
        }
        if (studyRunning(result) || open) timer = setTimeout(poll, studyRunning(result) ? 1500 : 4000);
      } catch (err) {
        if (stale) return;
        setError(getLocalizedErrorMessage(err));
        if (resultsOpen) callbacks.current.onStatusError?.(getLocalizedErrorMessage(err));
        if (open || resultsOpen || activeJob.current) timer = setTimeout(poll, 4000);
      }
    }
    void poll();
    return () => { stale = true; clearTimeout(timer); };
  }, [open, observe, resultsOpen, key, revision, structureSource]);
  const running = studyRunning(state);
  const parseOnly = state?.scopes?.length === 1 && state.scopes[0] === 'pdf_parse';
  const partial = state?.status === 'succeeded' && !parseOnly && state.capabilities?.some(cap =>
    cap.status === 'partial' && cap.completed < cap.total && (!state.scopes?.length || state.scopes.includes('ai_study') || state.scopes.includes(cap.id)));
  const sourceLimited = state?.status === 'failed' && state.error_code === 'reading_evidence_unavailable';
  const paused = !!state && !sourceLimited && (partial || ['failed', 'canceled', 'pending'].includes(state.status) && !running);
  const completed = state?.status === 'succeeded' && !partial;
  const setup = restart || (!running && !paused && !completed && !sourceLimited);
  const hasResults = state?.capabilities?.some(cap => cap.completed > 0);
  async function submit() {
    if (!state || running || target.canWrite === false || submittingRef.current) return;
    const parse = paused && !restart ? parseOnly : scope === 'pdf_parse';
    const scopes: ReadingScope[] = parse ? ['pdf_parse'] : ['pdf_parse', 'ai_study'];
    let options;
    if (restart && !parseOnly && !parse) options = { regenerate: true };
    else if (!restart && paused && state.job_id) options = { resume_job: state.job_id };
    submittingRef.current = true; setSubmitting(true); setError('');
    try {
      const next = await prepareReading(target.dataset, target.document, scopes, options);
      if (callbacks.current.key !== key) return;
      activeJob.current = next.job_id; setState(next); setRestart(false); setRevision(v => v + 1);
    } catch (err) { if (callbacks.current.key === key) setError(getLocalizedErrorMessage(err)); }
    finally { submittingRef.current = false; setSubmitting(false); }
  }
  function toggleDialog(next: boolean, eventTime?: number) {
    if (next === open) return;
    if (perfEnabled) {
      const now = performance.now();
      pendingPaint.current = { kind: next ? 'open' : 'close', at: eventTime && eventTime > 0 && eventTime <= now ? eventTime : now };
    }
    setOpen(next);
  }
  function read(eventTime?: number) { toggleDialog(false, eventTime); onRead?.(); }
  const title = setup ? '论文研读' : running ? '研读生成中' : sourceLimited ? '部分解读缺少原文依据' : paused ? '研读待补齐' : parseOnly ? 'PDF 解析完成' : '本篇研读已完成';
  return <><button ref={triggerRef} className="paper-preparation-trigger pdf-study-ai-button" type="button" aria-label="研读论文" onClick={event => {setRestart(false); toggleDialog(true, event.timeStamp);}}><StudySparkle/><span>研读论文</span></button>
    {typeof document !== 'undefined' && createPortal(<dialog ref={dialogRef} className="paper-preparation-modal paper-preparation-native-dialog" aria-labelledby={titleId} aria-modal="true" onCancel={event => {event.preventDefault();toggleDialog(false, event.timeStamp);}} onClick={event => {
      if (event.target !== event.currentTarget) return;
      const bounds = event.currentTarget.getBoundingClientRect();
      if (event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom) toggleDialog(false, event.timeStamp);
    }}>
      <div className="ant-modal-content"><div className="ant-modal-header"><h2 id={titleId} className="ant-modal-title">{title}</h2></div>
      <button ref={closeRef} className="paper-preparation-dialog-close" type="button" aria-label="退出研读窗口" onClick={event => toggleDialog(false, event.timeStamp)}><svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="1.5" aria-hidden="true"><path d="M3 3l10 10M13 3L3 13"/></svg></button>
      <div className="ant-modal-body">
      {error && <Alert type="error" message={error}/>}
      {target.canWrite === false && <Alert type="info" message="当前论文为只读，可查看已有解读。"/>}
      <div className="study-dialog-main"><StudyProgress state={state}/><StudyExample/></div>
      {setup ? <><div className="study-setup"><h3>选择研读内容</h3><Radio.Group name="reading-preparation-scope" value={scope} onChange={(event: RadioChangeEvent) => setScope(event.target.value)}>
        <Radio value="ai_study"><strong>生成本篇解读</strong><small>解析 PDF，解读图、表和公式</small></Radio>
        <Radio value="pdf_parse"><strong>仅解析 PDF</strong><small>识别正文、图表和公式的位置</small></Radio>
      </Radio.Group></div><p className="study-cost-note">生成解读可能产生少量费用。</p></> : <div className="study-coverage">
        {running && <p>收起后继续在后台生成，已完成的解读可以先阅读。</p>}
        {sourceLimited && <Alert type="warning" message={state?.error_message}/>}
        {paused && <Alert type="warning" message={state?.error_message || (partial ? '上次研读仅完成部分内容，可继续生成剩余解读。' : '任务已中断，可继续生成剩余内容。')}/>}
      </div>}
      {!state && !error && <Spin size="small"/>}
      </div>
      <div className="ant-modal-footer"><Space wrap>
      <Button onClick={event => toggleDialog(false, event.timeStamp)}>{running || paused ? '收起' : '关闭'}</Button>
      {(completed || sourceLimited) && !setup && target.canWrite !== false && <Button onClick={() => {setScope('ai_study');setRestart(true);}}>{parseOnly ? '生成本篇解读' : '我不满意，重新研读'}</Button>}
      {!setup && (hasResults || completed && !parseOnly) && onRead && <Button type="primary" onClick={event => read(event.timeStamp)}>{completed ? '开始阅读' : '阅读已有解读'}</Button>}
      {(setup || paused) && <Button type="primary" onClick={submit} loading={submitting} disabled={!state || target.canWrite === false}>{paused && !setup ? '继续生成' : '开始生成'}</Button>}
      </Space></div>
    </div></dialog>, document.body)}</>;
}
