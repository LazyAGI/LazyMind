import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { usePdfIR } from '../api/pdfIR';
import { ConfigProvider } from 'antd';
import ReadingPreparationAction from './ReadingPreparationAction';

const http = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
const api = vi.hoisted(() => ({ get: vi.fn(), prepare: vi.fn() }));
vi.mock('../api/readingPreparation', async original => ({ ...await original<typeof import('../api/readingPreparation')>(), getReadingPreparation: api.get, prepareReading: api.prepare }));
vi.mock('@/components/request', () => ({ BASE_URL: '', axiosInstance: http, getLocalizedErrorMessage: (e: Error) => e.message }));
afterEach(() => { cleanup(); vi.useRealTimers(); vi.clearAllMocks(); });
it('opens without paid work, explicitly submits chosen scopes, and polls to terminal failure', async () => {
  vi.useFakeTimers();
  api.get.mockResolvedValueOnce({ status: 'not_requested' }).mockResolvedValueOnce({ status: 'running', progress_current: 1, progress_total: 2 }).mockResolvedValue({ status: 'failed', error_message: '服务暂时不可用', model_requests: 1 });
  api.prepare.mockResolvedValueOnce({ status: 'pending' });
  render(<ReadingPreparationAction target={{ dataset: 'ds', document: 'doc', canWrite: true }} />);
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  await act(async () => { await Promise.resolve(); });
  expect(screen.queryByRole('region',{name:'论文解析状态'})).not.toBeInTheDocument();
  expect(api.prepare).not.toHaveBeenCalled();
  expect(screen.getByRole('radio', {name:/生成本篇解读/})).toBeChecked();
  fireEvent.click(screen.getByRole('button', { name: /开始生成/ }));
  await act(async () => { await Promise.resolve(); });
  expect(api.prepare).toHaveBeenCalledWith('ds', 'doc', ['pdf_parse', 'ai_study'], undefined);
  expect(screen.getByText('研读生成中')).toBeInTheDocument();
  await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
  expect(screen.getByText('服务暂时不可用')).toBeInTheDocument();
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(api.get).toHaveBeenCalledTimes(4);
  expect(api.prepare).toHaveBeenCalledOnce();
});

it('shows the parsed formula and visual total before generation starts', async () => {
  api.get.mockResolvedValue({
    status: 'not_requested', parse_status: 'ready',
    capabilities: [
      { id: 'formula', total: 2, completed: 0, status: 'not_requested' },
      { id: 'figure', total: 3, completed: 0, status: 'not_requested' },
      { id: 'table', total: 1, completed: 0, status: 'not_requested' },
    ],
  });
  render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}}/></ConfigProvider>);
  fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
  await waitFor(() => expect(screen.getByRole('list', {name:'研读进度'})).toBeVisible());
  const rows = within(screen.getByRole('list', {name:'研读进度'})).getAllByRole('listitem');
  expect(rows.map(row => row.textContent)).toEqual([
    expect.stringContaining('公式0 / 2'),
    expect.stringContaining('图0 / 3'),
    expect.stringContaining('表0 / 1'),
  ]);
  expect(screen.getByText('解读示例')).toBeVisible();
  expect(api.prepare).not.toHaveBeenCalled();
});

it('keeps the completed dialog compact and shows only aggregate progress', async () => {
  api.get.mockResolvedValue({
    status: 'succeeded', parse_status: 'ready', scopes: ['ai_study'],
    capabilities: [
      {id:'formula',total:0,completed:0,status:'empty'},
      {id:'figure',total:3,completed:3,status:'succeeded',results:[{block_id:'img',summary:'很长的图表解读摘要'}]},
      {id:'table',total:1,completed:1,status:'succeeded',results:[{block_id:'tbl',summary:'很长的表格解读摘要'}]},
    ],
  });
  render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}}/></ConfigProvider>);
  fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
  await waitFor(() => expect(screen.getByRole('list', {name:'研读进度'})).toBeVisible());
  const rows = within(screen.getByRole('list', {name:'研读进度'})).getAllByRole('listitem');
  expect(rows.map(row => row.textContent)).toEqual([
    expect.stringContaining('公式0 / 0'),
    expect.stringContaining('图3 / 3'),
    expect.stringContaining('表1 / 1'),
  ]);
  expect(screen.queryByText('很长的图表解读摘要')).not.toBeInTheDocument();
  expect(screen.queryByText('很长的表格解读摘要')).not.toBeInTheDocument();
  expect(screen.getByText('解读示例')).toBeVisible();
});

it('does not update the PDF reader for status changes while results are closed', async () => {
  const onState = vi.fn();
  api.get.mockResolvedValue({status:'not_requested',parse_status:'ready',capabilities:[]});
  const view = render(<ReadingPreparationAction target={{dataset:'ds',document:'doc'}} observe onState={onState} />);
  await waitFor(() => expect(api.get).toHaveBeenCalled());
  expect(onState).not.toHaveBeenCalled();
  view.rerender(<ReadingPreparationAction target={{dataset:'ds',document:'doc'}} observe resultsOpen onState={onState} />);
  await waitFor(() => expect(onState).toHaveBeenCalledOnce());
});

it('refreshes a closed dialog when the parsed PDF becomes ready', async () => {
  api.get.mockResolvedValueOnce({status:'not_requested',parse_status:'running'})
    .mockResolvedValue({status:'succeeded',parse_status:'ready',capabilities:[{id:'figure',total:2,completed:2,status:'succeeded'}]});
  const view = render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}} observe structureSource="" /></ConfigProvider>);
  await waitFor(() => expect(api.get).toHaveBeenCalledTimes(1));
  view.rerender(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}} observe structureSource="sha-ready" /></ConfigProvider>);
  await waitFor(() => expect(api.get).toHaveBeenCalledTimes(2));
  fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
  await waitFor(() => expect(screen.getByText('本篇研读已完成')).toBeVisible());
});

it('refreshes observed artifacts once after preparation succeeds without generation or remount', async () => {
  vi.useFakeTimers();
  http.get.mockResolvedValueOnce({ data: { data: { status: 'not_requested' } } }).mockResolvedValue({ data: { data: { status: 'ready' } } });
  api.get.mockReset().mockResolvedValueOnce({ status: 'not_requested' }).mockResolvedValueOnce({ job_id: 'new-job', status: 'running' }).mockResolvedValue({ job_id: 'new-job', status: 'succeeded' });
  api.prepare.mockResolvedValueOnce({ job_id: 'new-job', status: 'pending' });
  function Reader() {
    const ir = usePdfIR({ dataset: 'ds', document: 'doc' });
    return <><button disabled={ir.state.status !== 'ready'}>研读工具</button><ReadingPreparationAction target={{ dataset: 'ds', document: 'doc' }} onPrepared={ir.refresh} /></>;
  }
  render(<Reader />);
  await act(async () => {});
  expect(screen.getByRole('button', { name: '研读工具' })).toBeDisabled();
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  await act(async () => {});
  fireEvent.click(screen.getByRole('button', { name: /开始生成/ }));
  await act(async () => {});
  await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
  expect(screen.getByRole('button', { name: '研读工具' })).toBeEnabled();
  expect(http.get).toHaveBeenCalledTimes(2);
  expect(http.post).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: /收起|收\s+起|关\s*闭/ }));
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(http.get).toHaveBeenCalledTimes(2);
  expect(api.prepare).toHaveBeenCalledOnce();
});
it('does not refresh for an old completed job when opened', async () => {
  api.get.mockReset().mockResolvedValue({ job_id: 'old-job', status: 'succeeded' });
  const refresh = vi.fn();
  render(<ReadingPreparationAction target={{ dataset: 'ds', document: 'doc' }} onPrepared={refresh} />);
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  await act(async () => {});
  expect(refresh).not.toHaveBeenCalled();
});

it('observes an active job to completion after progress closes and refreshes exactly once', async () => {
  vi.useFakeTimers();
  api.get.mockReset().mockResolvedValueOnce({ status: 'not_requested' })
    .mockResolvedValueOnce({ job_id: 'background-job', status: 'running' })
    .mockResolvedValueOnce({ job_id: 'background-job', status: 'running' })
    .mockResolvedValue({ job_id: 'background-job', status: 'succeeded' });
  api.prepare.mockResolvedValueOnce({ job_id: 'background-job', status: 'pending' });
  const refresh = vi.fn();
  render(<ReadingPreparationAction target={{ dataset: 'ds', document: 'doc' }} onPrepared={refresh} />);
  expect(api.get).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  await act(async () => {});
  fireEvent.click(screen.getByRole('button', { name: /开始生成/ }));
  await act(async () => {});
  fireEvent.click(screen.getByRole('button', { name: /收起|收\s+起|关\s*闭/ }));
  await act(async () => {});
  await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  expect(refresh).toHaveBeenCalledOnce();
  expect(screen.getByRole('button', {name:'研读论文'})).toBeEnabled();
  const reads = api.get.mock.calls.length;
  await act(async () => { await vi.advanceTimersByTimeAsync(10000); });
  expect(api.get).toHaveBeenCalledTimes(reads);
  expect(api.prepare).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  await act(async () => {});
  expect(refresh).toHaveBeenCalledOnce();
});

it.each(['target change', 'unmount'])('stops closed-dialog observation on %s', async (stop) => {
  vi.useFakeTimers();
  api.get.mockReset().mockResolvedValue({ job_id: 'active-job', status: 'running' });
  const refresh = vi.fn();
  const view = render(<ReadingPreparationAction target={{ dataset: 'ds', document: 'doc' }} onPrepared={refresh} />);
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  await act(async () => {});
  fireEvent.click(screen.getByRole('button', { name: /收起|收\s+起|关\s*闭/ }));
  await act(async () => {});
  if (stop === 'unmount') view.unmount();
  else view.rerender(<ReadingPreparationAction target={{ dataset: 'ds', document: 'another-doc' }} onPrepared={refresh} />);
  const reads = api.get.mock.calls.length;
  await act(async () => { await vi.advanceTimersByTimeAsync(10000); });
  expect(api.get).toHaveBeenCalledTimes(reads);
  expect(refresh).not.toHaveBeenCalled();
  expect(api.prepare).not.toHaveBeenCalled();
});

it('shows preparation choices and the example immediately', async () => {
 api.get.mockReset().mockResolvedValue({status:'not_requested'});
 const view=render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}}/></ConfigProvider>);
 fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
 await act(async()=>{});
 await waitFor(() => expect(screen.getByText('生成本篇解读')).toBeVisible());
 expect(screen.getByText('解读示例')).toBeVisible();
});

it('ignores a delayed response from a different document while the dialog stays open', async () => {
 let resolveOld!: (value: unknown) => void;
 api.get.mockReset().mockImplementation((_dataset: string, document: string) => document === 'old' ? new Promise(resolve => {resolveOld=resolve;}) : Promise.resolve({status:'failed',error_message:'当前文档失败'}));
 const view=render(<ReadingPreparationAction target={{dataset:'ds',document:'old'}}/>);
 fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
 await act(async()=>{});
 view.rerender(<ReadingPreparationAction target={{dataset:'ds',document:'new'}}/>);
 await act(async()=>{});
 expect(screen.getByText('当前文档失败')).toBeInTheDocument();
 await act(async()=>{resolveOld({status:'failed',error_message:'旧文档失败'});});
 expect(screen.queryByText('旧文档失败')).not.toBeInTheDocument();
 expect(screen.getByText('当前文档失败')).toBeInTheDocument();
});

it.each([
  ['reading_quota_exhausted', 'AI 论文精读额度已用尽'],
  ['reading_structure_required', '缺少 PDF 解析结果'],
])('can submit a manual study while an automatic study is deferred (%s)', async (error_code, error_message) => {
  api.get.mockReset().mockResolvedValue({ job_id: 'deferred', status: 'pending', error_code, error_message, scopes: ['formula', 'figure', 'table'] });
  api.prepare.mockResolvedValueOnce({ job_id: 'manual', status: 'pending' });
  render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{ dataset: 'ds', document: 'doc' }} /></ConfigProvider>);
  fireEvent.click(screen.getByRole('button', { name: '研读论文' }));
  expect(await screen.findByText(error_message)).toBeInTheDocument();
  await act(async () => fireEvent.click(screen.getByRole('button', { name: /继续生成/ })));
  expect(api.prepare).toHaveBeenCalledOnce();
  expect(api.prepare).toHaveBeenCalledWith('ds', 'doc', ['pdf_parse','ai_study'], {resume_job:'deferred'});
});

it('switches labeled examples and explicitly submits parse alone', async () => {
 api.get.mockReset().mockResolvedValue({status:'not_requested'});
 api.prepare.mockResolvedValueOnce({status:'pending',job_id:'parse'});
 render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}}/></ConfigProvider>);
 fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
 await waitFor(() => expect(screen.getByText('解读示例')).toBeVisible());
 fireEvent.click(screen.getByRole('button',{name:'公式'}));
 expect(screen.getByText(/F₁ =/)).toBeVisible();
 expect(screen.getByRole('button',{name:'公式'})).toHaveAttribute('aria-pressed','true');
 fireEvent.click(screen.getByRole('button',{name:'表'}));
 expect(screen.getByText('测试准确率示例')).toBeVisible();
 fireEvent.click(screen.getByRole('button',{name:'图'}));
 expect(screen.getByLabelText('检索增强问答流程图')).toBeVisible();
 fireEvent.click(screen.getByRole('radio',{name:/仅解析 PDF/}));
 await act(async()=>fireEvent.click(screen.getByRole('button',{name:/开始生成/})));
 expect(api.prepare).toHaveBeenCalledWith('ds','doc',['pdf_parse'],undefined);
});

it('opens actual completed results and submits a fresh reading only after confirmation', async () => {
 const read=vi.fn();
 api.get.mockReset().mockResolvedValue({status:'succeeded',capabilities:[{id:'figure',total:2,completed:2,results:[{block_id:'img',summary:'图中显示实际结果'}]}]});
 api.prepare.mockResolvedValueOnce({status:'pending',job_id:'again'});
 render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}} onRead={read}/></ConfigProvider>);
 fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
  await waitFor(() => expect(screen.getByRole('list', {name:'研读进度'})).toBeVisible());
 fireEvent.click(screen.getByRole('button',{name:'开始阅读'}));
 expect(read).toHaveBeenCalledOnce();
 fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
 fireEvent.click(await screen.findByRole('button',{name:'我不满意，重新研读'}));
 expect(api.prepare).not.toHaveBeenCalled();
 await act(async()=>fireEvent.click(screen.getByRole('button',{name:'开始生成'})));
 expect(api.prepare).toHaveBeenCalledWith('ds','doc',['pdf_parse','ai_study'],{regenerate:true});
});

it('preserves previously saved explanations when starting study after a parse-only job', async () => {
  api.get.mockReset().mockResolvedValue({status:'succeeded', scopes:['pdf_parse']});
  api.prepare.mockResolvedValueOnce({status:'pending',job_id:'study'});
  render(<ConfigProvider theme={{token:{motion:false}}}><ReadingPreparationAction target={{dataset:'ds',document:'doc'}}/></ConfigProvider>);
  fireEvent.click(screen.getByRole('button',{name:'研读论文'}));
  fireEvent.click(await screen.findByRole('button',{name:'生成本篇解读'}));
  await act(async () => fireEvent.click(screen.getByRole('button',{name:'开始生成'})));
  expect(api.prepare).toHaveBeenCalledWith('ds','doc',['pdf_parse','ai_study'],undefined);
});

it('shows the study panel and backdrop together and restores focus after closing', async () => {
  api.get.mockReset().mockResolvedValue({status:'succeeded'});
  render(<ReadingPreparationAction target={{dataset:'ds',document:'doc'}}/>);
  const trigger = screen.getByRole('button',{name:'研读论文'});
  trigger.focus();
  fireEvent.click(trigger);
  const dialog = screen.getByRole('dialog',{name:'论文研读'});
  expect(dialog.tagName).toBe('DIALOG');
  expect(dialog).toHaveAttribute('open');
  expect(document.querySelector('.ant-modal-mask')).toBeNull();
  fireEvent.click(screen.getByRole('button',{name:'退出研读窗口'}));
  expect(dialog).not.toHaveAttribute('open');
  expect(trigger).toHaveFocus();
});

it('keeps partial results and a fresh start available when chart evidence is missing', async () => {
  const read = vi.fn();
  api.get.mockReset().mockResolvedValue({
    job_id: 'limited', status: 'failed', error_code: 'reading_evidence_unavailable',
    error_message: '1 项研读因缺少可核对的原文依据未生成。请查看 PDF 原页。',
    capabilities: [{id: 'figure', status: 'partial', total: 2, completed: 1}],
  });
  api.prepare.mockResolvedValueOnce({status: 'pending', job_id: 'again'});
  render(<ReadingPreparationAction target={{dataset: 'ds', document: 'doc'}} onRead={read}/>);
  fireEvent.click(screen.getByRole('button', {name: '研读论文'}));
  expect(await screen.findByText(/缺少可核对的原文依据/)).toBeInTheDocument();
  expect(screen.queryByRole('button', {name: '继续生成'})).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', {name: '阅读已有解读'}));
  expect(read).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole('button', {name: '研读论文'}));
  fireEvent.click(screen.getByRole('button', {name: '我不满意，重新研读'}));
  await act(async () => fireEvent.click(screen.getByRole('button', {name: '开始生成'})));
  expect(api.prepare).toHaveBeenCalledWith('ds', 'doc', ['pdf_parse', 'ai_study'], {regenerate: true});
});
