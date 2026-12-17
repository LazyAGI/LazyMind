// All coordinates are relative to the scrollable PDF content. Reserve enough
// room for note mode so switching from Ask need not move across the selection.
export function selectionToolbarTop(start: number, end: number, scroll: number, height: number, panel: number) {
  const gap = 8;
  const min = scroll + gap;
  const max = Math.max(min, scroll + height - gap - panel);
  const above = start - gap - min;
  const below = scroll + height - gap - (end + gap);
  if (above >= Math.max(panel, 168) || (below < panel && above >= below)) {
    return Math.max(min, Math.min(max, start - gap - panel));
  }
  return Math.max(min, Math.min(max, end + gap));
}
