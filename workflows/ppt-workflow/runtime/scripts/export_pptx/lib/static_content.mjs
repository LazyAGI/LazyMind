// Only the export browser's disposable DOM is adapted. Published HTML, scripts,
// selected tabs and source files are never edited by the static exporter.
export async function prepareStaticContent(page, { minimumTableFontPt = 14 } = {}) {
  if (!Number.isFinite(minimumTableFontPt) || minimumTableFontPt <= 0) {
    throw new Error('minimumTableFontPt must be a positive number');
  }
  return page.evaluate(({ minimumTableFontPt }) => {
    const root = document.querySelector('.wrapper') || document.querySelector('.slide') || document.body;
    // The PPTX builder maps the canvas width to ten inches (720 points).
    const pointsPerPixel = 720 / root.getBoundingClientRect().width;
    const readabilityError = () => new Error(
      `PPTX_READABILITY: table content cannot fit at ${minimumTableFontPt}pt within the fixed page count. `
      + 'Reduce content density or explicitly allow continuation pages; content was not omitted or shrunk below the limit.');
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
    const textElements = element => [element, ...element.querySelectorAll('*')]
      .filter(node => [...node.childNodes].some(child => child.nodeType === Node.TEXT_NODE && child.textContent.trim()));
    const fontPoints = text => {
      let zoom = 1;
      for (let node = text; node && node !== root.parentElement; node = node.parentElement) {
        zoom *= parseFloat(getComputedStyle(node).zoom) || 1;
      }
      return parseFloat(getComputedStyle(text).fontSize) * zoom * pointsPerPixel;
    };
    const reflowTables = (element, scale) => {
      for (const table of element.querySelectorAll('table')) {
        for (let wrapper = table.parentElement; wrapper && wrapper !== element; wrapper = wrapper.parentElement) {
          set(wrapper, { width: '100%', 'max-width': '100%', 'min-width': '0' });
        }
        set(table, { width: '100%', 'max-width': '100%', 'min-width': '0', 'table-layout': 'auto' });
        for (const cell of table.querySelectorAll('th,td')) {
          for (const text of textElements(cell)) {
            const font = Math.max(parseFloat(getComputedStyle(text).fontSize), minimumTableFontPt / pointsPerPixel / scale);
            set(text, { 'font-size': `${font}px` });
          }
          set(cell, { 'white-space': 'normal', 'overflow-wrap': 'anywhere',
            'line-height': '1.15', 'padding-top': '2px', 'padding-bottom': '2px', 'min-width': '0' });
        }
      }
    };
    const splitTable = (element, width, height) => {
      const tables = element.querySelectorAll('table');
      if (tables.length !== 1) return false;
      const table = tables[0];
      // Transparent scroll wrappers do not prevent a plain table from splitting.
      let container = element;
      while (container.children.length === 1 && container.firstElementChild !== table) {
        container = container.firstElementChild;
      }
      if (container.children.length !== 1 || container.firstElementChild !== table) return false;
      if (table.querySelector('[rowspan],[colspan],caption') || !table.tHead || table.tBodies.length !== 1) return false;
      const rows = [...table.tBodies[0].rows];
      // Only split plain tables with explicit headers; keep every data row once.
      // No inference about grouped rows or business meaning is performed here.
      for (let columns = 2; columns <= Math.min(4, rows.length); columns++) {
        const grid = document.createElement('div');
        set(grid, { display: 'grid', 'grid-template-columns': `repeat(${columns},minmax(0,1fr))`, gap: '12px' });
        const size = Math.ceil(rows.length / columns);
        for (let start = 0; start < rows.length; start += size) {
          const part = table.cloneNode(false);
          part.removeAttribute('id');
          part.append(table.tHead.cloneNode(true));
          const body = document.createElement('tbody');
          for (const row of rows.slice(start, start + size)) body.append(row.cloneNode(true));
          part.append(body); grid.append(part);
        }
        container.replaceChildren(grid);
        set(element, { zoom: '1', width: `${width}px` });
        reflowTables(element, 1);
        const box = grid.getBoundingClientRect();
        if (box.width <= width + 0.5 && box.height <= height + 0.5) return true;
      }
      container.replaceChildren(table);
      return false;
    };
    const fit = (element, width, height, initialScale, position) => {
      const hasTables = !!element.querySelector('table');
      let scale = hasTables ? 1 : initialScale;
      if (hasTables) reflowTables(element, 1);
      if (hasTables && element.scrollHeight > height && splitTable(element, width, height)) scale = 1;
      // Browser text/table rounding can change intrinsic height under zoom.
      // Measure the fitted DOM, not only its unscaled estimate, before export.
      for (let pass = 0; pass < 4; pass++) {
        set(element, { zoom: String(scale), ...(position ? {
          left: `${position.x / scale}px`, top: `${position.y / scale}px`,
        } : {}) });
        if (hasTables) {
          // Fill the available width after scaling, instead of leaving most of
          // the column empty. The font floor is reapplied at the actual scale.
          set(element, { width: `${width / scale}px` });
          reflowTables(element, scale);
        }
        const box = element.getBoundingClientRect();
        const children = [...element.querySelectorAll('*')].filter(child => child instanceof HTMLElement && visible(child))
          .map(child => child.getBoundingClientRect());
        const actualWidth = Math.max(box.width, ...children.map(child => child.right - box.left));
        const actualHeight = Math.max(box.height, ...children.map(child => child.bottom - box.top));
        if (actualWidth <= width + 0.5 && actualHeight <= height + 0.5) return scale;
        scale *= Math.min(width / actualWidth, height / actualHeight) * 0.99;
      }
      throw hasTables ? readabilityError() : new Error('Static export content cannot fit without clipping');
    };
    let panelCount = 0, scrollCount = 0;
    for (const [parent, members] of groups) {
      const panels = [...members];
      const active = panels.find(visible);
      if (!active) throw new Error('Static export cannot locate the visible tab panel');
      const area = active.getBoundingClientRect().toJSON();
      const parentBox = parent.getBoundingClientRect();
      const later = [...parent.children].filter(child => !members.has(child) && visible(child))
        .map(child => child.getBoundingClientRect()).filter(box => box.top >= area.bottom - 0.5);
      const bottom = Math.min(parentBox.bottom, ...later.map(box => box.top));
      area.height = Math.max(area.height, bottom - area.top);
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
    // Ordinary tables can also use unoccupied space in their own parent. Stop
    // at siblings and parent bounds, so reflow cannot cover a caption/footer.
    let tableCount = 0;
    for (const table of [...root.querySelectorAll('table')]) {
      if (!visible(table)) continue;
      let adapted = false;
      for (let node = table; node && node !== root; node = node.parentElement) {
        if (handled.has(node)) adapted = true;
      }
      if (adapted || ![...table.querySelectorAll('th,td')].flatMap(textElements)
        .some(text => visible(text) && fontPoints(text) + 0.05 < minimumTableFontPt)) continue;
      const area = table.getBoundingClientRect(), parent = table.parentElement.getBoundingClientRect();
      const siblings = [...table.parentElement.children].filter(node => node !== table && visible(node))
        .map(node => node.getBoundingClientRect());
      const width = Math.min(parent.right, root.getBoundingClientRect().right,
        ...siblings.filter(box => box.left >= area.right && box.bottom > area.top && box.top < area.bottom)
          .map(box => box.left)) - area.left;
      const height = Math.min(parent.bottom, root.getBoundingClientRect().bottom,
        ...siblings.filter(box => box.top >= area.bottom - 0.5).map(box => box.top)) - area.top;
      if (!(width > 0 && height > 0)) throw readabilityError();
      const container = document.createElement('div');
      set(container, { width: `${width}px`, 'box-sizing': 'border-box' });
      table.before(container); container.append(table);
      scales.push(fit(container, width, height, 1));
      tableCount++;
    }
    // Include ordinary and nested text: no tiny text may bypass the floor.
    for (const cell of root.querySelectorAll('th,td')) {
      if (!visible(cell) || !cell.textContent.trim()) continue;
      for (const text of textElements(cell)) {
        if (visible(text) && fontPoints(text) + 0.05 < minimumTableFontPt) throw readabilityError();
      }
    }
    if (!panelCount && !scrollCount && !tableCount) return { changed: false, panels: 0, scrolls: 0 };
    return { changed: true, panels: panelCount, scrolls: scrollCount, tables: tableCount, scales,
      minimumScale: Math.min(...scales), scope: 'All declared tab panels and overflowing scroll regions, fitted inside their original areas' };
  }, { minimumTableFontPt });
}
