import { StudySparkle } from '@/components/ui/PdfStudyActivation';
import { useEffect, useRef, useState } from 'react';
import { Alert, Button, Modal, Radio, type RadioChangeEvent, Segmented, Space, Spin } from 'antd';
import { getLocalizedErrorMessage } from '@/components/request';
import type { PdfIRTarget } from '../api/pdfIR';
import { getReadingPreparation, prepareReading, type ReadingPreparation, type ReadingScope } from '../api/readingPreparation';
import './PaperPreparationStatus.css';

export const studyKinds = [{ id: 'figure', name: '图' }, { id: 'table', name: '表' }, { id: 'formula', name: '公式' }] as const;
const parseLabels: Record<string, string> = { not_requested: '等待解析', queued: '排队中', running: '解析中', ready: '已解析', failed: '解析失败', unavailable: '解析服务不可用' };
export function studyRunning(state?: ReadingPreparation) {
  return state?.status === 'running' || (state?.status === 'pending' && !['reading_quota_exhausted', 'reading_structure_required'].includes(state.error_code || ''));
}
function StudyExample() {
  const [kind, setKind] = useState('图');
  return <section className="study-example"><strong>解读示例</strong><p>生成结果以本篇论文为准。</p>
    <Segmented aria-label="选择解读示例" options={['图', '表', '公式']} value={kind} onChange={(value: string | number) => setKind(String(value))}/>
    {kind === '图' && <><figure className="study-example-diagram" aria-label="检索增强问答流程图"><span>读者提问</span><i>↓</i><span>检索原文段落</span><i>↓</i><span>结合原文生成回答</span></figure><p>中间的检索步骤找出与问题相关的段落。生成回答时，模型可以直接引用这些段落中的证据。</p></>}
    {kind === '表' && <><table><caption>测试准确率示例</caption><thead><tr><th>方法</th><th>准确率</th></tr></thead><tbody><tr><td>完整方法</td><td>82%</td></tr><tr><td>移除策略库</td><td>76%</td></tr></tbody></table><p>移除策略库后，准确率下降了 6 个百分点。这组对照衡量了策略库在该任务中的贡献。</p></>}
    {kind === '公式' && <><div className="study-example-equation">F₁ = 2PR / (P + R)</div><p>P 表示精确率，R 表示召回率。F₁ 取两者的调和平均值，任一项较低都会拉低得分。</p></>}
  </section>;
}

export default function ReadingPreparationAction({ target, onPrepared, onRead, onState, onStatusError, resultsOpen = false, observe = false }: {
  target: PdfIRTarget; onPrepared?: () => void; onRead?: () => void;
  onState?: (state: ReadingPreparation) => void; onStatusError?: (error:string) => void; resultsOpen?: boolean; observe?: boolean;
}) {
  const key = JSON.stringify([target.dataset, target.document]);
  const [open, setOpen] = useState(false);
  const [scope, setScope] = useState<ReadingScope>('ai_study');
  const [restart, setRestart] = useState(false);
  const [state, setState] = useState<ReadingPreparation>();
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const callbacks = useRef({ onPrepared, onState, onStatusError, key });
  callbacks.current = { onPrepared, onState, onStatusError, key };
  const activeJob = useRef<string>();
  const parseReadyJob = useRef<string>();
  const submittingRef = useRef(false);
  useEffect(() => {
    setState(undefined); setError(''); setRestart(false); activeJob.current = undefined;
  }, [key]);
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
  }, [open, observe, resultsOpen, key, revision]);
  const running = studyRunning(state);
  const parseOnly = state?.scopes?.length === 1 && state.scopes[0] === 'pdf_parse';
  const partial = state?.status === 'succeeded' && !parseOnly && state.capabilities?.some(cap =>
    cap.status === 'partial' && cap.completed < cap.total && (!state.scopes?.length || state.scopes.includes('ai_study') || state.scopes.includes(cap.id)));
  const paused = !!state && (partial || ['failed', 'canceled', 'pending'].includes(state.status) && !running);
  const completed = state?.status === 'succeeded' && !partial;
  const setup = restart || (!running && !paused && !completed);
  const hasResults = state?.capabilities?.some(cap => cap.completed > 0);
  const studyTotal = state?.capabilities?.reduce((sum, cap) => sum + cap.total, 0) ?? 0;
  const studyCompleted = state?.capabilities?.reduce((sum, cap) => sum + (state.round_completed?.[cap.id] ?? cap.completed), 0) ?? 0;
  const hasStudyCount = state?.parse_status === 'ready' || studyTotal > 0;
  const studyProgress = <div className="study-progress" role="status"><strong>公式图表 {hasStudyCount ? `${studyCompleted} / ${studyTotal}` : state ? '解析后统计' : '读取中…'}</strong></div>;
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
  function read() { setOpen(false); onRead?.(); }
  const title = setup ? '论文研读' : running ? '研读生成中' : paused ? '研读待补齐' : parseOnly ? 'PDF 解析完成' : '本篇研读已完成';
  return <><button className="paper-preparation-trigger pdf-study-ai-button" type="button" aria-label="研读论文" onClick={() => {setRestart(false); setOpen(true);}}><StudySparkle/><span>研读论文</span></button>
    <Modal title={title} centered open={open} width={680} className="paper-preparation-modal" onCancel={() => setOpen(false)} footer={<Space wrap>
      <Button onClick={() => setOpen(false)}>{running || paused ? '收起' : '关闭'}</Button>
      {completed && !setup && target.canWrite !== false && <Button onClick={() => {setScope('ai_study');setRestart(true);}}>{parseOnly ? '生成本篇解读' : '我不满意，重新研读'}</Button>}
      {!setup && (hasResults || completed && !parseOnly) && onRead && <Button type="primary" onClick={read}>{completed ? '开始阅读' : '阅读已有解读'}</Button>}
      {(setup || paused) && <Button type="primary" onClick={submit} loading={submitting} disabled={!state || target.canWrite === false}>{paused && !setup ? '继续生成' : '开始生成'}</Button>}
    </Space>}>
      {error && <Alert type="error" message={error}/>}
      {target.canWrite === false && <Alert type="info" message="当前论文为只读，可查看已有解读。"/>}
      {setup ? <>{studyProgress}<div className="study-setup"><section><h3>选择研读内容</h3><Radio.Group name="reading-preparation-scope" value={scope} onChange={(event: RadioChangeEvent) => setScope(event.target.value)}>
        <Radio value="ai_study"><strong>生成本篇解读</strong><small>解析 PDF，解读图、表和公式</small></Radio>
        <Radio value="pdf_parse"><strong>仅解析 PDF</strong><small>识别正文、图表和公式的位置</small></Radio>
      </Radio.Group></section><StudyExample/></div><p>可能产生少量费用。</p></> : <div className="study-coverage">
        <div><strong>PDF 解析</strong><span>{parseLabels[state?.parse_status || ''] || (completed ? '已解析' : '等待解析')}</span></div>
        {!parseOnly && studyProgress}
        {running && <p>收起后继续在后台生成，已完成的解读可以先阅读。</p>}
        {paused && <Alert type="warning" message={state?.error_message || (partial ? '上次研读仅完成部分内容，可继续生成剩余解读。' : '任务已中断，可继续生成剩余内容。')}/>}
      </div>}
      {!state && !error && <Spin size="small"/>}
    </Modal></>;
}
