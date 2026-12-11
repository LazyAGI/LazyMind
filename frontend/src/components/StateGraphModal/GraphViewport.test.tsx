import i18n from '@/i18n';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import GraphViewport from './GraphViewport';

beforeEach(async () => {
  await i18n.changeLanguage('zh-CN');
  vi.useFakeTimers();
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(400);
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(300);
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} });
  vi.stubGlobal('PointerEvent', class extends MouseEvent {
    pointerId: number; pointerType: string;
    constructor(type: string, init: PointerEventInit = {}) {
      super(type, init); this.pointerId = init.pointerId ?? 1; this.pointerType = init.pointerType ?? 'mouse';
    }
  });
});
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

function setup() {
  render(<GraphViewport width={1000} height={800}>{scale => <svg aria-label='graph' width={1000 * scale} height={800 * scale} />}</GraphViewport>);
  const scroll = screen.getByRole('region', { name: '工作流图' });
  const capture = (el: HTMLElement) => {
    el.setPointerCapture = vi.fn(); el.hasPointerCapture = () => false; el.releasePointerCapture = vi.fn();
  };
  capture(scroll);
  for (const bar of screen.getAllByRole('scrollbar')) capture(bar);
  const svg = screen.getByLabelText('graph');
  const scale = () => Number(svg.getAttribute('width')) / 1000;
  const point = (x: number, y: number) => ({
    x: (scroll.scrollLeft + x - (Math.max(400, 1000 * scale()) + 400 - 1000 * scale()) / 2) / scale(),
    y: (scroll.scrollTop + y - (Math.max(300, 800 * scale()) + 300 - 800 * scale()) / 2) / scale(),
  });
  return { scroll, scale, point, canvas: scroll.parentElement! };
}

it('zooms trackpad pinch around the pointer, while ordinary two-finger scrolling stays native', () => {
  const { scroll, scale, point, canvas } = setup();
  const before = point(100, 80), initial = scale();
  const ordinary = new WheelEvent('wheel', { bubbles: true, cancelable: true, deltaY: 60 });
  act(() => { scroll.dispatchEvent(ordinary); });
  expect(ordinary.defaultPrevented).toBe(false);
  expect(scale()).toBe(initial);
  expect(canvas).toHaveClass('state-graph-view__canvas--bars-visible');
  const pinch = new WheelEvent('wheel', { bubbles: true, cancelable: true, ctrlKey: true,
    deltaY: -Math.log(2) / .01, clientX: 100, clientY: 80 });
  act(() => { scroll.dispatchEvent(pinch); });
  expect(pinch.defaultPrevented).toBe(true);
  expect(scale()).toBeCloseTo(initial * 2);
  expect(point(100, 80).x).toBeCloseTo(before.x);
  expect(point(100, 80).y).toBeCloseTo(before.y);
  act(() => { vi.advanceTimersByTime(901); });
  expect(canvas).not.toHaveClass('state-graph-view__canvas--bars-visible');
});

it('tracks both touch points, preserves the moving midpoint and returns smoothly to one-finger panning', () => {
  const { scroll, scale, point } = setup();
  const before = point(150, 100), initial = scale();
  fireEvent.pointerDown(scroll, { pointerType: 'touch', pointerId: 1, clientX: 100, clientY: 100, button: 0, buttons: 1 });
  fireEvent.pointerDown(scroll, { pointerType: 'touch', pointerId: 2, clientX: 200, clientY: 100, button: 0, buttons: 1 });
  fireEvent.pointerMove(scroll, { pointerType: 'touch', pointerId: 2, clientX: 300, clientY: 100, buttons: 1 });
  expect(scale()).toBeCloseTo(initial * 2);
  expect(point(200, 100).x).toBeCloseTo(before.x);
  expect(point(200, 100).y).toBeCloseTo(before.y);
  fireEvent.pointerUp(scroll, { pointerType: 'touch', pointerId: 2 });
  const left = scroll.scrollLeft;
  fireEvent.pointerMove(scroll, { pointerType: 'touch', pointerId: 1, clientX: 140, clientY: 100, buttons: 1 });
  expect(scroll.scrollLeft).toBeCloseTo(left - 40);
  expect(scale()).toBeCloseTo(initial * 2);
  fireEvent.pointerCancel(scroll, { pointerType: 'touch', pointerId: 1 });
  expect(scroll).not.toHaveClass('sgv-scroll--panning');
});

it('allows midpoint panning at the maximum scale and clamps zoom gestures', () => {
  const { scroll, scale } = setup();
  fireEvent.wheel(scroll, { ctrlKey: true, deltaY: -1000, clientX: 200, clientY: 150 });
  expect(scale()).toBe(2);
  fireEvent.pointerDown(scroll, { pointerType: 'touch', pointerId: 1, clientX: 100, clientY: 100, button: 0, buttons: 1 });
  fireEvent.pointerDown(scroll, { pointerType: 'touch', pointerId: 2, clientX: 200, clientY: 100, button: 0, buttons: 1 });
  const left = scroll.scrollLeft;
  fireEvent.pointerMove(scroll, { pointerType: 'touch', pointerId: 2, clientX: 300, clientY: 100, buttons: 1 });
  expect(scale()).toBe(2);
  expect(scroll.scrollLeft).toBeCloseTo(left - 50);
  fireEvent.pointerCancel(scroll, { pointerType: 'touch', pointerId: 1 });
  fireEvent.pointerCancel(scroll, { pointerType: 'touch', pointerId: 2 });
  fireEvent.wheel(scroll, { ctrlKey: true, deltaY: 1000 });
  expect(scale()).toBe(.1);
});

it('drags both overlay thumbs, supports keyboard navigation and fades after release', () => {
  const { scroll, canvas } = setup();
  expect(canvas).not.toHaveClass('state-graph-view__canvas--bars-visible');
  const horizontal = screen.getByRole('scrollbar', { name: '水平滚动条' });
  const vertical = screen.getByRole('scrollbar', { name: '垂直滚动条' });
  fireEvent.pointerDown(horizontal.firstElementChild!, { clientX: 100, pointerId: 1, button: 0 });
  fireEvent.pointerMove(horizontal, { clientX: 140, pointerId: 1, buttons: 1 });
  expect(scroll.scrollLeft).toBeGreaterThan(200);
  act(() => { vi.advanceTimersByTime(1100); });
  expect(canvas).toHaveClass('state-graph-view__canvas--bars-visible');
  fireEvent.pointerUp(horizontal, { pointerId: 1 });
  act(() => { vi.advanceTimersByTime(901); });
  expect(canvas).not.toHaveClass('state-graph-view__canvas--bars-visible');
  fireEvent.pointerDown(vertical.firstElementChild!, { clientY: 100, pointerId: 1, button: 0 });
  fireEvent.pointerMove(vertical, { clientY: 140, pointerId: 1, buttons: 1 });
  expect(scroll.scrollTop).toBeGreaterThan(150);
  fireEvent.pointerUp(vertical, { pointerId: 1 });
  fireEvent.keyDown(vertical, { key: 'Home' });
  expect(scroll.scrollTop).toBe(0);
  fireEvent.keyDown(horizontal, { key: 'End' });
  expect(scroll.scrollLeft).toBe(400);
  fireEvent.scroll(scroll);
  expect(horizontal).toHaveAttribute('aria-valuenow', '100');
});
