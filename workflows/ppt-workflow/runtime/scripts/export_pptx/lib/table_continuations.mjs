// Deterministic export-only pagination. Original HTML stays untouched. Tables
// leave an explicit reference on their source slide and retain editable cells,
// repeated headers and source notes on their continuation slides.
export async function prepareTableContinuations(page, minimumFontPt) {
  return page.evaluate(async ({ minimumFontPt }) => {
    const root = document.querySelector('.wrapper') || document.querySelector('.slide') || document.body;
    const rect = root.getBoundingClientRect();
    const width = Math.round(rect.width), height = Math.round(rect.height);
    const fontPx = minimumFontPt * width / 720;
    const title = root.querySelector('h1,h2')?.textContent.trim() || document.title || 'Table';
    const escape = text => text.replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
    const visible = element => {
      for (let node = element; node; node = node.parentElement) {
        const css = getComputedStyle(node);
        if (css.display === 'none' || css.visibility === 'hidden' || css.opacity === '0') return false;
      }
      return true;
    };
    // Only expose panels explicitly controlled by visible tabs, never notes or templates.
    for (const tab of root.querySelectorAll('[role=tab][aria-controls]')) {
      if (!visible(tab)) continue;
      for (const id of tab.getAttribute('aria-controls').trim().split(/\s+/)) {
        const panel = document.getElementById(id);
        if (panel?.getAttribute('role') === 'tabpanel' && root.contains(panel)) {
          panel.removeAttribute('hidden'); panel.removeAttribute('aria-hidden');
          panel.style.setProperty('display', 'block', 'important');
          panel.style.setProperty('visibility', 'visible', 'important');
        }
      }
    }
    const tables = [...root.querySelectorAll('table')].filter(t => visible(t) && !t.parentElement.closest('table'));
    const family = getComputedStyle(root).fontFamily;
    const fontFaces = [...document.styleSheets].flatMap(sheet => {
      try { return [...sheet.cssRules].filter(rule => rule.type === CSSRule.FONT_FACE_RULE).map(rule => rule.cssText); }
      catch (error) {
        if (error.name !== 'SecurityError') throw error;
        // Cross-origin stylesheets cannot be copied through the browser CSSOM.
        // Managed font resources are injected separately during extraction.
        return [];
      }
    }).join('\n');
    const style = `html,body{margin:0;padding:0}*{box-sizing:border-box}.wrapper{width:${width}px;height:${height}px;position:relative;background:white;color:#111;font-family:${family};overflow:hidden}#ct{position:absolute;left:40px;right:40px;top:100px;bottom:45px}h1{position:absolute;left:40px;right:40px;top:22px;margin:0;font-size:${Math.max(fontPx, 30)}px;line-height:1.15}table{width:100%;table-layout:fixed;border-collapse:collapse}th,td{font-size:${fontPx}px;line-height:1.15;padding:5px 8px;border:1px solid #aaa;white-space:normal;overflow-wrap:anywhere;vertical-align:top}th{background:#eee}td img,td svg,th img,th svg{display:block;max-width:100%;height:180px;width:100%;object-fit:contain}footer{position:absolute;left:40px;bottom:12px;font-size:18px}`;
    // Measure in an isolated frame: source selectors cannot alter continuation layout.
    const frame = document.createElement('iframe');
    frame.style.cssText = `position:fixed;left:-10000px;top:0;width:${width}px;height:${height}px;border:0`;
    document.body.append(frame);
    const doc = frame.contentDocument;
    doc.open(); doc.write(`<style>${fontFaces}\n${style}</style><div class="wrapper"><main id="ct"></main></div>`); doc.close();
    await doc.fonts.load(`${fontPx}px ${family.split(',')[0]}`);
    await doc.fonts.ready;
    const area = doc.getElementById('ct');
    const pages = [];
    for (let ti = 0; ti < tables.length; ti++) {
      const source = tables[ti];
      const caption = source.caption?.textContent.trim() || `表 ${ti + 1}`;
      // Flatten spans to an explicit grid. Carry row headers into every row so
      // pagination never severs the meaning of a merged cell across pages.
      const grid = [];
      const headerRows = source.tHead?.rows.length || ([...source.rows[0]?.cells || []].every(c => c.tagName === 'TH') ? 1 : 0);
      [...source.rows].forEach((row, ri) => {
        grid[ri] ||= [];
        let ci = 0;
        for (const cell of row.cells) {
          while (grid[ri][ci] !== undefined) ci++;
          const text = cell.innerText || cell.textContent || '';
          const media = [...cell.querySelectorAll('img,svg,canvas')].filter(node => !node.parentElement.closest('svg')).map(node => {
            if (node.tagName === 'CANVAS') return `<img src="${escape(node.toDataURL('image/png'))}" alt="${escape(node.getAttribute('aria-label') || '')}">`;
            const clone = node.cloneNode(true);
            if (node.tagName === 'IMG') clone.src = node.currentSrc || node.src;
            else {
              const originals = [node, ...node.querySelectorAll('*')];
              [clone, ...clone.querySelectorAll('*')].forEach((part, index) => {
                const css = getComputedStyle(originals[index]);
                for (const key of ['fill', 'stroke', 'stroke-width', 'font-size', 'font-family']) part.style.setProperty(key, css.getPropertyValue(key));
              });
            }
            clone.removeAttribute('id');
            return clone.outerHTML;
          }).join('');
          const rowspan = cell.rowSpan === 0 ? source.rows.length - ri : cell.rowSpan;
          for (let r = ri; r < Math.min(source.rows.length, ri + rowspan); r++) {
            grid[r] ||= [];
            for (let c = ci; c < ci + cell.colSpan; c++) grid[r][c] = { text, media };
          }
          ci += cell.colSpan;
        }
      });
      const columns = Math.max(1, ...grid.map(row => row.length));
      const rowHTML = (row, header = false) => '<tr>' + Array.from({ length: columns }, (_, i) =>
        `<${header ? 'th' : 'td'}>${escape(row[i]?.text || '')}${row[i]?.media || ''}</${header ? 'th' : 'td'}>`).join('') + '</tr>';
      const header = grid.slice(0, headerRows).map(row => rowHTML(row, true)).join('');
      const table = doc.createElement('table');
      table.innerHTML = `<thead>${header}</thead><tbody></tbody>`;
      area.replaceChildren(table);
      const body = table.tBodies[0];
      const chunks = [];
      const flush = () => { if (body.rows.length) { chunks.push(table.outerHTML); body.replaceChildren(); } };
      const fits = () => table.getBoundingClientRect().height <= area.clientHeight && table.scrollWidth <= area.clientWidth + 1;
      for (const original of grid.slice(headerRows)) {
        let remaining = Array.from({ length: columns }, (_, i) => original[i] || { text: '', media: '' });
        while (remaining.some(cell => cell.text || cell.media)) {
          body.insertAdjacentHTML('beforeend', rowHTML(remaining));
          if (fits()) break;
          body.lastElementChild.remove();
          if (body.rows.length) { flush(); continue; }
          // An individual long row can span pages too. Split each cell's text
          // without discarding a character; repeat the same column headers.
          const chars = remaining.map(cell => Array.from(cell.text));
          let low = 1, high = Math.max(1, ...chars.map(text => text.length)), accepted = 0;
          while (low <= high) {
            const count = Math.floor((low + high) / 2);
            body.innerHTML = rowHTML(chars.map((text, i) => ({ text: text.slice(0, count).join(''), media: remaining[i].media })));
            if (fits()) { accepted = count; low = count + 1; } else high = count - 1;
          }
          if (!accepted) throw new Error('Continuation header leaves no room for a table row');
          body.innerHTML = rowHTML(chars.map((text, i) => ({ text: text.slice(0, accepted).join(''), media: remaining[i].media })));
          flush();
          remaining = chars.map(text => ({ text: text.slice(accepted).join(''), media: '' }));
        }
        if (!original.some(cell => cell?.text || cell?.media)) {
          body.insertAdjacentHTML('beforeend', rowHTML(original));
          if (!fits()) { body.lastElementChild.remove(); flush(); body.insertAdjacentHTML('beforeend', rowHTML(original)); }
        }
      }
      flush();
      if (!chunks.length) chunks.push(table.outerHTML);
      chunks.forEach((chunk, index) => pages.push(`<!doctype html><html><head><meta charset="utf-8"><style>${fontFaces}\n${style}</style></head><body><div class="wrapper"><h1>${escape(title)} · ${escape(caption)}（续表 ${index + 1}/${chunks.length}）</h1><main id="ct">${chunk}</main><footer>原页表格 ${ti + 1} · 内容接续，重复表头</footer></div></body></html>`));
      const reference = document.createElement('p');
      reference.textContent = `${caption}：完整内容见本页后的续表（${chunks.length} 页）。`;
      reference.style.cssText = `font-size:${fontPx}px;line-height:1.3;margin:8px 0;white-space:normal`;
      source.replaceWith(reference);
    }
    frame.remove();
    return pages;
  }, { minimumFontPt });
}
