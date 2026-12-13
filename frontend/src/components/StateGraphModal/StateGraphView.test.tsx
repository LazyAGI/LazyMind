import i18n from '@/i18n';
import yaml from 'js-yaml';
import paperState from '../../../../workflows/paper-writing/scenario/state.yml?raw';
import { useState } from 'react';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import StateGraphView, { type SGNode, type StateGraphData } from './StateGraphView';

vi.mock('antd', () => ({
  Popover: ({ children, content }: { children: React.ReactNode; content: React.ReactNode }) => {
    const [open, setOpen] = useState(false);
    return <><button onClick={() => setOpen(!open)}>{children}</button>{open && <div role='dialog'>{content}</div>}</>;
  },
  Tooltip: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
beforeEach(async () => { await i18n.changeLanguage('zh-CN'); });
afterEach(cleanup);
const node = (id: string, status: string, extra: Partial<SGNode> = {}): SGNode => ({
  id, label: id, status, step_index: 1, is_current: false, ...extra,
});

it('deduplicates runtime aliases and only describes visible node/edge styles', () => {
  const nodes = [node('__start__', 'succeeded'), node('a', 'interrupted'), node('b', 'paused'),
    node('c', 'skipped'), node('d', 'pruned'), node('e', 'bypassed'), node('f', 'running')];
  render(<StateGraphView data={{ nodes, initial: '__start__', edges: [
    { from: 'b', to: 'c', condition: '', edge_type: 'pruned' },
    { from: 'c', to: 'd', condition: '', edge_type: 'bypassed' },
    { from: 'missing', to: 'e', condition: '', edge_type: 'inactive' },
  ] }} />);
  const legend = within(screen.getByLabelText('工作流图例'));
  for (const label of ['已失败', '已暂停', '已跳过', '执行中', '已跳过路线']) expect(legend.getAllByText(label)).toHaveLength(1);
  for (const label of ['已中断', '运行中', '已完成', '可执行', '输入未满足', '结果已失效', '后续可达', '已失效路线']) {
    expect(legend.queryByText(label)).not.toBeInTheDocument();
  }
});

it('updates node status and edge styling without changing topology', () => {
  const data: StateGraphData = { initial: 'a', nodes: [node('a', 'running'), node('b', 'pending')], edges: [
    { from: 'a', to: 'b', condition: '', edge_type: 'inactive' },
  ] };
  const { rerender, container } = render(<StateGraphView data={data} />);
  rerender(<StateGraphView data={{ ...data, nodes: [node('a', 'succeeded'), node('b', 'interrupted', { is_current: true })], edges: [
    { ...data.edges[0], edge_type: 'current_direct' },
  ] }} />);
  const graph = within(screen.getByLabelText('Workflow graph'));
  expect(graph.queryByText('执行中')).not.toBeInTheDocument();
  expect(graph.getByText('已完成')).toBeInTheDocument();
  expect(graph.getByText('已失败')).toBeInTheDocument();
  const edge = container.querySelector('path[marker-end]')!;
  expect(edge.getAttribute('stroke')).toBe('#1677ff');
  expect(edge.getAttribute('stroke-dasharray')).toBeNull();
});

it('matches every edge legend to the rendered line and arrowhead', () => {
  const types = ['executed', 'current_direct', 'pruned', 'bypassed', 'inactive'] as const;
  const statuses = ['succeeded', 'ready', 'pending', 'canceled', 'pending', 'failed'];
  const { container } = render(<StateGraphView data={{ initial: '0', nodes: statuses.map((s, i) => node(String(i), s)),
    edges: types.map((edge_type, i) => ({ from: String(i), to: String(i + 1), condition: '', edge_type })),
  }} />);
  const legend = screen.getByLabelText('工作流图例');
  expect(within(legend).getAllByText('待执行')).toHaveLength(1);
  expect(within(legend).queryByText('可执行')).not.toBeInTheDocument();
  for (const label of ['输入未满足', '结果已失效', '已失效路线']) expect(within(legend).queryByText(label)).not.toBeInTheDocument();
  for (const edge of container.querySelectorAll('path[marker-end]')) {
    const stroke = edge.getAttribute('stroke');
    const dash = edge.getAttribute('stroke-dasharray');
    expect([...legend.querySelectorAll('line')].some(line => line.getAttribute('stroke') === stroke && line.getAttribute('stroke-dasharray') === dash)).toBe(true);
    const markerId = edge.getAttribute('marker-end')!.slice(5, -1);
    const marker = [...container.querySelectorAll('marker')].find(item => item.id === markerId)!;
    expect(marker.querySelector('path')?.getAttribute('fill')).toBe(stroke);
  }
});

it('shows dependency and regeneration explanations only in node details', () => {
  const notes = ['原执行结果已不再适用，需要重新生成。', '等待依赖：输入条件尚未满足，涉及输入：大纲。'];
  render(<StateGraphView data={{ initial: 'step', nodes: [node('等待步骤', 'pending', { status_notes: notes })], edges: [] }} />);
  expect(within(screen.getByLabelText('工作流图例')).getByText('待执行')).toBeInTheDocument();
  expect(screen.queryByText(notes[0])).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: /等待步骤/ }));
  for (const note of notes) expect(within(screen.getByRole('dialog')).getByText(note)).toBeInTheDocument();
});


it('updates status and route hints when switching between Chinese and English', async () => {
  const nodes = [node('a', 'paused'), node('b', 'pending'), node('c', 'skipped')];
  render(<StateGraphView data={{ nodes, initial: 'a', edges: [
    { from: 'a', to: 'b', condition: '', edge_type: 'current_direct' },
    { from: 'b', to: 'c', condition: '', edge_type: 'bypassed' },
  ] }} />);
  expect(within(screen.getByLabelText('工作流图例')).getByText('已暂停')).toBeInTheDocument();
  await act(async () => { await i18n.changeLanguage('en-US'); });
  const legend = within(screen.getByLabelText('Workflow legend'));
  for (const label of ['Paused', 'Pending', 'Skipped', 'Active route', 'Skipped route']) {
    expect(legend.getByText(label)).toBeInTheDocument();
  }
  expect(screen.queryByText('已暂停')).not.toBeInTheDocument();
});

it('distinguishes waiting for input from approval in the graph and legend', () => {
  render(<StateGraphView data={{ nodes: [node('approval', 'waiting'), node('input', 'waiting_input')], edges: [], initial: 'approval' }} />);
  const legend = within(screen.getByLabelText('工作流图例'));
  expect(legend.getByText('等待输入')).toBeInTheDocument();
  const approval = legend.getByText('等待审批').querySelector('span')!;
  const input = legend.getByText('等待输入').querySelector('span')!;
  expect(input.style.background).not.toBe(approval.style.background);
});

it('shows the latest attempt count on the node and keeps older counts in attempt history', () => {
  const attempt = (number: number, count: number) => ({
    attempt: number, status: 'succeeded', artifact_count: count, duration_sec: number, started_at: '',
  });
  const data: StateGraphData = { initial: 'write', edges: [], nodes: [node('write', 'succeeded', {
    step_attempts: [attempt(2, 2), attempt(1, 9)],
  })] };
  const view = render(<StateGraphView data={data} />);
  const card = screen.getByRole('button', { name: /write/ });
  expect(within(card).getByText('📎2')).toBeInTheDocument();
  expect(within(card).queryByText('📎11')).not.toBeInTheDocument();
  fireEvent.click(card);
  const details = screen.getByRole('dialog');
  // The header and current attempt both show 2; history still retains the old 9.
  expect(within(details).getAllByText('📎 2')).toHaveLength(2);
  expect(within(details).getByText('📎 9')).toBeInTheDocument();
  view.rerender(<StateGraphView data={{ ...data, nodes: [node('write', 'running', {
    step_attempts: [...data.nodes[0].step_attempts!, attempt(3, 0)],
  })] }} />);
  expect(within(card).queryByText(/📎/)).not.toBeInTheDocument();
});

it('fits the complete paper-writing topology, supports readable zoom, and refits after resizing', () => {
  const state = yaml.load(paperState) as {
    steps: Record<string, { label: string }>;
    transitions: Record<string, { to: string; when: string }[]>;
  };
  const data: StateGraphData = {
    initial: '__start__',
    nodes: ['__start__', ...Object.keys(state.steps), '__end__'].map(id => node(id, 'pending', { label: state.steps[id]?.label ?? id })),
    edges: Object.entries(state.transitions).flatMap(([from, edges]) => edges.map(edge => ({
      from, to: edge.to, condition: edge.when, edge_type: 'inactive' as const,
    }))),
  };
  let resize!: () => void;
  const disconnect = vi.fn();
  let width = 440, height = 300;
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect = disconnect;
  });
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(() => width);
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockImplementation(() => height);
  try {
    const view = render(<StateGraphView data={data} />);
    const svg = screen.getByLabelText('Workflow graph');
    const fits = () => {
      expect(Number(svg.getAttribute('width'))).toBeLessThanOrEqual(width);
      expect(Number(svg.getAttribute('height'))).toBeLessThanOrEqual(height);
      expect(svg.querySelectorAll('foreignObject')).toHaveLength(Object.keys(state.steps).length);
    };
    fits();
    const bounds = svg.getAttribute('viewBox')!.split(' ').map(Number);
    for (const path of svg.querySelectorAll('path[marker-end]')) {
      const coordinates = path.getAttribute('d')!.match(/-?\d+(?:\.\d+)?/g)!.map(Number);
      // Curve control points stay between routing points: check all routes,
      // including the branches above the first node, not just node rectangles.
      coordinates.forEach((value, index) => {
        expect(value).toBeGreaterThanOrEqual(43.9);
        expect(value).toBeLessThanOrEqual(bounds[index % 2 + 2] - 43.9);
      });
    }
    const scroll = screen.getByRole('region', { name: '工作流图' });
    expect(scroll.scrollLeft).toBeCloseTo(width / 2);
    expect(scroll.scrollTop).toBeCloseTo(height / 2);
    expect(screen.queryByRole('button', { name: '查看全图' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: '原始尺寸' })).not.toBeInTheDocument();
    const originalWidth = Number(svg.getAttribute('width'));
    fireEvent.click(screen.getByRole('button', { name: '放大' }));
    expect(Number(svg.getAttribute('width'))).toBeGreaterThan(originalWidth);
    fireEvent.click(screen.getByRole('button', { name: '缩小' }));
    expect(Number(svg.getAttribute('width'))).toBeCloseTo(originalWidth);
    view.rerender(<StateGraphView data={{ ...data, nodes: data.nodes.map(item => ({ ...item, status: 'succeeded' })) }} />);
    expect(Number(svg.getAttribute('width'))).toBeCloseTo(originalWidth);
    // Reopening restores automatic fitting; explicit zoom persists until then.
    view.unmount();
    const reopened = render(<StateGraphView data={data} />);
    const reopenedSvg = screen.getByLabelText('Workflow graph');
    act(() => { width = 1000; height = 500; resize(); });
    const wideWidth = Number(reopenedSvg.getAttribute('width'));
    expect(wideWidth).toBeLessThanOrEqual(width);
    act(() => { width = 320; height = 180; resize(); });
    expect(Number(reopenedSvg.getAttribute('width'))).toBeLessThan(wideWidth);
    expect(Number(reopenedSvg.getAttribute('height'))).toBeLessThanOrEqual(height);
    reopened.unmount();
    expect(disconnect).toHaveBeenCalledTimes(2);
  } finally {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});


it('renders floating zoom controls and pans without opening a node', () => {
  vi.stubGlobal('PointerEvent', MouseEvent);
  const release = vi.fn();
  try {
    render(<StateGraphView data={{ initial: 'a', nodes: [node('a', 'pending')], edges: [] }} />);
    const toolbar = screen.getByRole('toolbar', { name: '执行图缩放' });
    expect(toolbar.closest('.state-graph-view__canvas')).toBeInTheDocument();
    expect(within(toolbar).getAllByRole('button')).toHaveLength(2);
    const scroll = screen.getByRole('region', { name: '工作流图' });
    scroll.setPointerCapture = vi.fn();
    scroll.hasPointerCapture = () => true;
    scroll.releasePointerCapture = release;
    scroll.scrollLeft = 200;
    scroll.scrollTop = 200;
    const card = screen.getByRole('button', { name: /a.*待执行/ });
    fireEvent.pointerDown(card, { clientX: 100, clientY: 100, button: 0 });
    fireEvent.pointerMove(scroll, { clientX: 140, clientY: 160, buttons: 1 });
    expect(scroll.scrollLeft).toBe(160);
    expect(scroll.scrollTop).toBe(140);
    expect(scroll).toHaveClass('sgv-scroll--panning');
    fireEvent.pointerUp(scroll);
    fireEvent.click(card);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(release).toHaveBeenCalledOnce();
    fireEvent.pointerDown(card, { clientX: 100, clientY: 100, button: 0 });
    fireEvent.pointerUp(card);
    fireEvent.click(card);
    expect(screen.getByRole('dialog')).toBeInTheDocument();
  } finally {
    cleanup();
    vi.unstubAllGlobals();
  }
});
