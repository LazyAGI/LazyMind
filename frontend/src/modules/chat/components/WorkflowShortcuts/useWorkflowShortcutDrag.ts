import { useRef, type RefObject, type CSSProperties, type MouseEvent, type PointerEvent } from "react";

export function useWorkflowShortcutDrag(handleSelector = "[data-drag-handle]", dockRef?: RefObject<HTMLDivElement>, onMove?: () => void) {
  const position = useRef<CSSProperties>({});
  const drag = useRef<{ id: number; x: number; y: number; right: number; bottom: number }>();
  const moved = useRef(false);

  function onPointerDown(event: PointerEvent<HTMLDivElement>) {
    if (!event.isPrimary || event.button !== 0) return;
    const button = (event.target as Element).closest(handleSelector);
    if (!button) return;
    const style = getComputedStyle(dockRef?.current ?? event.currentTarget);
    drag.current = {
      id: event.pointerId, x: event.clientX, y: event.clientY,
      right: parseFloat(style.right), bottom: parseFloat(style.bottom),
    };
    moved.current = false;
    button.setPointerCapture(event.pointerId);
  }

  function onPointerMove(event: PointerEvent<HTMLDivElement>) {
    const start = drag.current;
    if (!start || start.id !== event.pointerId) return;
    const dx = event.clientX - start.x;
    const dy = event.clientY - start.y;
    if (!moved.current && Math.hypot(dx, dy) < 5) return;
    moved.current = true;
    const dock = dockRef?.current ?? event.currentTarget;
    const bounds = dock.offsetParent;
    if (!bounds) return;
    const right = Math.max(8, Math.min(bounds.clientWidth - dock.offsetWidth - 8, start.right - dx));
    const bottom = Math.max(8, Math.min(bounds.clientHeight - dock.offsetHeight - 8, start.bottom - dy));
    const offsets = { "--shortcut-right": right + "px", "--shortcut-bottom": bottom + "px" };
    position.current = offsets as CSSProperties;
    for (const [name, value] of Object.entries(offsets)) dock.style.setProperty(name, value);
    onMove?.();
  }

  function endDrag(event: PointerEvent<HTMLDivElement>) {
    if (drag.current?.id === event.pointerId) drag.current = undefined;
  }

  function onClickCapture(event: MouseEvent<HTMLDivElement>) {
    if (moved.current && event.detail > 0) {
      event.stopPropagation();
      event.preventDefault();
    }
    moved.current = false;
  }

  return { style: position.current, onPointerDown, onPointerMove, onPointerUp: endDrag,
    onPointerCancel: endDrag, onLostPointerCapture: endDrag, onClickCapture };
}
