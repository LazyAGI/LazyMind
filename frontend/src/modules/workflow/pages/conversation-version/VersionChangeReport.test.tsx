import { fireEvent, render, screen, waitFor, cleanup } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import VersionChangeReport, { buildFileDiff } from './VersionChangeReport';
import type { AdaptiveVersionContent } from '../../workflowAdaptiveApi';
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
afterEach(cleanup);
it('keeps old and new line numbers aligned for additions, deletions and missing final newlines', () => {
  const diff = buildFileDiff('state.yml', 'keep\nold\nend\n', 'keep\nnew\nextra\nend');
  expect(diff?.added).toBe(3); expect(diff?.removed).toBe(2);
  expect(diff?.lines.find(line => line.text === '-old')).toMatchObject({ oldLine: '2', newLine: '', kind: 'removed' });
  expect(diff?.lines.find(line => line.text === '+new')).toMatchObject({ oldLine: '', newLine: '2', kind: 'added' });
  expect(diff?.lines.find(line => line.kind === 'meta')).toMatchObject({ oldLine: '', newLine: '' });
  expect(buildFileDiff('added', '', 'new\n')?.added).toBe(1);
  expect(buildFileDiff('deleted', 'old\n', '')?.removed).toBe(1);
});
it('shows actual evidence separately from cumulative changes and expands escaped code differences', async () => {
  const record = { conversationId: 'chat', workflowName: 'Draw', editVersion: 1, outcome: 'passed', id: 'v1', displayVersion: 'v0.9.1', baselineVersion: 'v0.9', summary: 'Fix image', changes: [],
    baselineChanges: [{ kind: 'modified', target: 'Draw', stepId: 'draw', fields: ['prompt'] }],
    baselineFiles: { 'scenario/state.yml': 'prompt: green\n', 'untouched': 'same' },
    files: { 'scenario/state.yml': 'prompt: <img src=x onerror=alert(1)>blue\n', 'untouched': 'same' },
    adjustmentFeedback: { requirements: [{ id: 'r1', kind: 'constraint', source: 'intent', meaning: '蓝色背景', quote: '蓝色背景' }], gaps: [{ id: 'g1', requirementId: 'r1', stepId: 'draw', evidence: '实际背景是绿色', expectedImprovement: '背景改为蓝色' }] },
    hasUnvalidatedEdits: true, selection: 'adopted', comparison: { selection: 'adopted', reason: 'Background matches after regeneration' },
    reuseDecisions: [{ stepId: 'plot', reuse: true, reason: '指标未改变，复用已有图表' }, { stepId: 'report', reuse: false, reason: '引用数据已变化，需要更新报告' }],
  } as AdaptiveVersionContent;
  const { container } = render(<VersionChangeReport record={record} summaryEditor={<input aria-label='summary' />} />);
  expect(screen.getByText('实际背景是绿色')).toBeInTheDocument();
  expect(screen.getByText('plot · chat.workflowResultReused')).toBeInTheDocument();
  expect(screen.getByText('report · chat.workflowResultRerun')).toBeInTheDocument();
  expect(screen.getByText('指标未改变，复用已有图表')).toBeInTheDocument();
  expect(screen.getByText(/chat.versionReportField_prompt/)).toBeInTheDocument();
  expect(screen.getByText('chat.workflowVersionEdited')).toBeInTheDocument();
  expect(screen.queryByText('untouched')).not.toBeInTheDocument();
  expect(screen.queryByText('chat.workflowSelection_adopted')).not.toBeInTheDocument();
  const comparison = container.querySelector('.version-report__comparison') as HTMLDetailsElement;
  expect(comparison.open).toBe(false);
  comparison.open = true; fireEvent(comparison, new Event('toggle'));
  expect(screen.getByRole('textbox', { name: 'chat.versionReportComparisonEvidence' }))
    .toHaveTextContent('Background matches after regeneration');
  expect(screen.getByRole('textbox', { name: 'chat.versionReportComparisonEvidence' }))
    .toHaveAttribute('aria-readonly', 'true');
  expect(screen.queryByRole('region')).not.toBeInTheDocument();
  const details = container.querySelector('.version-report__file') as HTMLDetailsElement;
  details.open = true; fireEvent(details, new Event('toggle'));
  await waitFor(() => expect(screen.getByRole('region')).toBeInTheDocument());
  expect(screen.getByText('-prompt: green')).toBeInTheDocument();
  expect(screen.getByText('+prompt: <img src=x onerror=alert(1)>blue')).toBeInTheDocument();
  expect(container.querySelector('img')).toBeNull();
});
