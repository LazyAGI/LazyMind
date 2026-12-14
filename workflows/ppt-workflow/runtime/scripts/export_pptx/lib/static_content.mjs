// Only the export browser's disposable DOM is adapted. Published HTML, scripts,
// selected tabs and source files are never edited by the static exporter.
export async function prepareStaticContent(page) {
  return page.evaluate(() => {
    const root = document.querySelector('.wrapper') || document.querySelector('.slide') || document.body;
    const set = (element, properties) => {
      for (const [name, value] of Object.entries(properties)) element.style.setProperty(name, value, 'important');
    };
    const visible = element => {
      for (let node = element; node; node = node.parentElement) {
        const css = getComputedStyle(node);
        if (css.display === 'none' || css.visibility === 'hidden' || css.opacity === '0') return false;
      }
      return true;
    };
    const scrollable = element => {
      const css = getComputedStyle(element);
      return ((/auto|scroll/.test(css.overflowY) && element.scrollHeight > element.clientHeight + 1)
        || (/auto|scroll/.test(css.overflowX) && element.scrollWidth > element.clientWidth + 1));
    };
    const expand = element => {
      element.scrollTop = element.scrollLeft = 0;
      const width = Math.max(element.clientWidth, element.scrollWidth);
      set(element, { height: 'auto', 'max-height': 'none', 'min-height': '0',
        overflow: 'visible', 'flex-shrink': '0', 'flex-basis': 'auto' });
      if (width > element.clientWidth + 1) set(element, { width: `${width}px` });
      for (const child of element.querySelectorAll('*')) {
        if (getComputedStyle(child).position === 'sticky') set(child, { position: 'relative', inset: 'auto' });
      }
    };
    const groups = new Map();
    // A declared tab -> tabpanel relationship is required. Never reveal notes,
    // templates or arbitrary hidden DOM simply because it contains text.
    for (const tab of root.querySelectorAll('[role="tab"][aria-controls]')) {
      if (!visible(tab)) continue;
      for (const id of tab.getAttribute('aria-controls').trim().split(/\s+/)) {
        const panel = document.getElementById(id);
        if (!panel || !root.contains(panel) || panel.getAttribute('role') !== 'tabpanel') continue;
        const parent = panel.parentElement;
        if (!groups.has(parent)) groups.set(parent, new Set());
        groups.get(parent).add(panel);
      }
    }
    const handled = new Set();
    const scales = [];
    const fit = (element, width, height, initialScale, position) => {
      let scale = initialScale;
      // Browser text/table rounding can change intrinsic height under zoom.
      // Measure the fitted DOM, not only its unscaled estimate, before export.
      for (let pass = 0; pass < 4; pass++) {
        set(element, { zoom: String(scale), ...(position ? {
          left: `${position.x / scale}px`, top: `${position.y / scale}px`,
        } : {}) });
        const box = element.getBoundingClientRect();
        const children = [...element.querySelectorAll('*')].filter(child => child instanceof HTMLElement && visible(child))
          .map(child => child.getBoundingClientRect());
        const actualWidth = Math.max(box.width, ...children.map(child => child.right - box.left));
        const actualHeight = Math.max(box.height, ...children.map(child => child.bottom - box.top));
        if (actualWidth <= width + 0.5 && actualHeight <= height + 0.5) return scale;
        scale *= Math.min(width / actualWidth, height / actualHeight) * 0.99;
      }
      throw new Error('Static export content cannot fit without clipping');
    };
    let panelCount = 0, scrollCount = 0;
    for (const [parent, members] of groups) {
      const panels = [...members];
      const active = panels.find(visible);
      if (!active) throw new Error('Static export cannot locate the visible tab panel');
      const area = active.getBoundingClientRect();
      const parentBox = parent.getBoundingClientRect();
      if (area.width <= 0 || area.height <= 0) throw new Error('Static export tab panel has no layout area');
      if (getComputedStyle(parent).position === 'static') set(parent, { position: 'relative' });
      set(parent, { 'min-height': `${parentBox.height}px` });
      const sizes = [];
      for (const panel of panels) {
        panel.removeAttribute('hidden');
        panel.removeAttribute('aria-hidden');
        set(panel, { display: 'block', visibility: 'visible', opacity: '1', width: `${area.width}px`,
          'box-sizing': 'border-box', position: 'absolute', margin: '0', inset: 'auto', left: '0', top: '0' });
        expand(panel);
        for (const child of panel.querySelectorAll('*')) {
          if (visible(child) && scrollable(child)) { expand(child); scrollCount++; }
          handled.add(child);
        }
        handled.add(panel);
        const box = panel.getBoundingClientRect();
        const children = [...panel.querySelectorAll('*')].filter(child => child instanceof HTMLElement && visible(child))
          .map(child => child.getBoundingClientRect());
        sizes.push({ width: Math.max(box.width, panel.scrollWidth, ...children.map(child => child.right - box.left)),
          height: Math.max(box.height, panel.scrollHeight, ...children.map(child => child.bottom - box.top)) });
      }
      // Pack all states inside the original tab region. No page-count change,
      // no shifted headers/footers and no global shrinking of the whole slide.
      const gap = 12;
      let best;
      for (let columns = 1; columns <= panels.length; columns++) {
        const rows = Math.ceil(panels.length / columns);
        const width = (area.width - gap * (columns - 1)) / columns - 2;
        const height = (area.height - gap * (rows - 1)) / rows - 2;
        const factors = sizes.map(size => Math.min(1, width / size.width, height / size.height));
        const score = Math.min(...factors);
        if (!best || score > best.score) best = { columns, width, height, factors, score };
      }
      if (!(best.score > 0)) throw new Error('Static export cannot fit tab panels in the available region');
      panels.forEach((panel, index) => {
        scales.push(fit(panel, best.width, best.height, best.factors[index], {
          x: area.left - parentBox.left + (index % best.columns) * (best.width + gap),
          y: area.top - parentBox.top + Math.floor(index / best.columns) * (best.height + gap),
        }));
      });
      panelCount += panels.length;
    }
    for (const element of root.querySelectorAll('*')) {
      if (handled.has(element) || !visible(element) || !scrollable(element)) continue;
      const area = element.getBoundingClientRect();
      // Freeze the unzoomed width: an auto/percentage width otherwise grows
      // inversely with CSS zoom and defeats the measured uniform fit.
      set(element, { width: `${area.width}px`, 'box-sizing': 'border-box' });
      expand(element);
      const box = element.getBoundingClientRect();
      const scale = Math.min(1, area.width / Math.max(box.width, element.scrollWidth),
        area.height / Math.max(box.height, element.scrollHeight));
      if (!(scale > 0)) throw new Error('Static export cannot fit scrolling content');
      scales.push(fit(element, area.width, area.height, scale));
      scrollCount++;
    }
    if (!panelCount && !scrollCount) return { changed: false, panels: 0, scrolls: 0 };
    return { changed: true, panels: panelCount, scrolls: scrollCount, scales,
      minimumScale: Math.min(...scales), scope: 'All declared tab panels and overflowing scroll regions, fitted inside their original areas' };
  });
}
