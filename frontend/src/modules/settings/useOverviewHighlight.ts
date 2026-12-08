import { useEffect, useRef } from "react";
import { useLocation } from "react-router-dom";

// Scroll only the panes that contain the target, keeping the fixed settings shell in place.
function revealInPanes(target: HTMLElement, boundary: HTMLElement) {
  for (let pane = target.parentElement; pane && boundary.contains(pane); pane = pane.parentElement) {
    if (pane.scrollHeight <= pane.clientHeight || !/auto|scroll/.test(getComputedStyle(pane).overflowY)) continue;
    const top = pane.getBoundingClientRect().top + pane.clientTop;
    const row = target.getBoundingClientRect();
    const delta = row.top - top;
    pane.scrollTop += delta < 0 ? delta : Math.min(delta, Math.max(0, row.bottom - top - pane.clientHeight));
  }
}

export function useOverviewHighlight(ready: boolean) {
  const content = useRef<HTMLDivElement>(null);
  const { state, key } = useLocation();
  const target = state?.overviewModule;
  useEffect(() => {
    if (!ready || !content.current || typeof target !== "string") return;
    const scope = content.current;
    let highlighted: HTMLElement | undefined;
    const show = () => {
      const element = Array.from(scope.querySelectorAll<HTMLElement>("[data-overview-anchor]"))
        .find(node => node.dataset.overviewAnchor === target);
      if (!element) return;
      observer.disconnect();
      highlighted = element;
      revealInPanes(element, scope);
      element.setAttribute("data-overview-highlight", "");
      timer = window.setTimeout(() => element.removeAttribute("data-overview-highlight"), 2000);
    };
    // Knowledge groups may mount after their tools finish loading.
    const observer = new MutationObserver(show);
    observer.observe(scope, { childList: true, subtree: true, attributes: true, attributeFilter: ["data-overview-anchor"] });
    let timer: number | undefined;
    show();
    return () => {
      observer.disconnect();
      window.clearTimeout(timer);
      highlighted?.removeAttribute("data-overview-highlight");
    };
  }, [key, target, ready]);
  return { ref: content, "data-overview-target": target };
}
