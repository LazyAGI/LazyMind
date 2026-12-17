import { expect, it } from 'vitest';
import { selectionToolbarTop } from './pdfSelectionPosition';

it('keeps the first title visible when adding the note notice', () => {
  for (const panel of [124, 150]) {
    expect(selectionToolbarTop(132, 186, 0, 660, panel)).toBe(194);
  }
});
it('tracks the actual toolbar height on a scrolled page', () => {
  for (const panel of [120, 150, 213]) {
    expect(selectionToolbarTop(980, 1040, 500, 560, panel) + panel).toBe(972);
  }
});
it('keeps controls visible even when the range fills the reader', () => {
  expect(selectionToolbarTop(25, 930, 400, 500, 180)).toBe(712);
});
