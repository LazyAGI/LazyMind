import { useLayoutEffect, useRef } from 'react';

const headingSelector = 'h1,h2,h3,h4,h5,h6';

/** Keep disclosure controls outside the Lexical tree so they never enter the document. */
export function useMarkdownSectionDisclosure(surface: HTMLElement | null, enabled: boolean, documentKey?: string) {
  const reveal = useRef<(element: HTMLElement) => void>();
  useLayoutEffect(() => {
    if (!surface || !enabled) return;
    const content = surface.querySelector<HTMLElement>('.mdxeditor-root-contenteditable [contenteditable]');
    if (!content) return;
    const buttons = new Map<HTMLElement, HTMLButtonElement>();
    const collapsed = new Set<HTMLElement>();
    const hidden = new Set<HTMLElement>();

    function toggle(heading: HTMLElement) {
      if (collapsed.has(heading)) collapsed.delete(heading);
      else collapsed.add(heading);
      sync();
    }

    const sync = () => {
      let closedLevel = 0;
      const active = new Set<HTMLElement>();
      for (const block of Array.from(content.children)) {
        if (!(block instanceof HTMLElement)) continue;
        const isHeading = block.matches(headingSelector);
        const level = isHeading ? Number(block.tagName[1]) : 0;
        if (level && level <= closedLevel) closedLevel = 0;
        if (closedLevel) {
          if (!block.hidden) {
            block.hidden = true;
            block.dataset.writerSectionHidden = 'true';
            hidden.add(block);
          }
        } else if (hidden.delete(block)) {
          block.hidden = false;
          delete block.dataset.writerSectionHidden;
        }
        if (!isHeading) continue;
        const title = block.textContent?.trim();
        if (!title) continue;
        active.add(block);
        let button = buttons.get(block);
        if (!button) {
          button = document.createElement('button');
          button.type = 'button';
          button.className = 'writer-markdown-editor__section-toggle';
          button.onclick = () => toggle(block);
          surface.append(button);
          buttons.set(block, button);
        }
        block.dataset.writerSectionHeading = collapsed.has(block) ? 'closed' : 'open';
        button.setAttribute('aria-label', title);
        button.setAttribute('aria-expanded', String(!collapsed.has(block)));
        button.hidden = Boolean(closedLevel);
        if (!closedLevel && collapsed.has(block)) closedLevel = level;
      }
      if (!buttons.size) return;
      const surfaceRect = surface.getBoundingClientRect();
      for (const [heading, button] of buttons) {
        if (!active.has(heading)) {
          button.remove();
          buttons.delete(heading);
          collapsed.delete(heading);
          delete heading.dataset.writerSectionHeading;
        } else if (!button.hidden) {
          const rect = heading.getBoundingClientRect();
          const lineHeight = parseFloat(getComputedStyle(heading).lineHeight) || 24;
          button.style.top = `${rect.top - surfaceRect.top + surface.scrollTop + (lineHeight - 20) / 2}px`;
          button.style.left = `${rect.left - surfaceRect.left + surface.scrollLeft}px`;
        }
      }
    };

    function clickTitle(event: MouseEvent) {
      if (!(event.target instanceof Element) || event.target.closest('a, button')) return;
      const heading = event.target.closest<HTMLElement>(headingSelector);
      if (heading && buttons.has(heading) && !window.getSelection()?.toString()) toggle(heading);
    }
    reveal.current = (target) => {
      if (!target.closest('[data-writer-section-hidden]')) return;
      const ancestors: HTMLElement[] = [];
      for (const block of Array.from(content.children)) {
        if (block.matches(headingSelector)) {
          while (ancestors.length && ancestors[ancestors.length - 1].tagName >= block.tagName) ancestors.pop();
        }
        if (block.contains(target)) break;
        if (block instanceof HTMLElement && buttons.has(block)) ancestors.push(block);
      }
      ancestors.forEach((heading) => collapsed.delete(heading));
      sync();
    };
    let frame: number | undefined;
    const schedule = () => {
      if (frame !== undefined) return;
      frame = window.requestAnimationFrame(() => { frame = undefined; sync(); });
    };
    const observer = new MutationObserver(schedule);
    observer.observe(content, { childList: true, characterData: true, subtree: true });
    const resize = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(schedule);
    resize?.observe(content);
    window.addEventListener('resize', schedule);
    content.addEventListener('click', clickTitle);
    sync();
    return () => {
      reveal.current = undefined;
      observer.disconnect();
      resize?.disconnect();
      window.removeEventListener('resize', schedule);
      if (frame !== undefined) window.cancelAnimationFrame(frame);
      content.removeEventListener('click', clickTitle);
      hidden.forEach((block) => {
        block.hidden = false;
        delete block.dataset.writerSectionHidden;
      });
      buttons.forEach((button, heading) => {
        delete heading.dataset.writerSectionHeading;
        button.remove();
      });
    };
  }, [surface, enabled, documentKey]);
  return reveal;
}
