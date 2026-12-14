import assert from 'node:assert/strict';
import test from 'node:test';
import { mkdtemp, writeFile, readFile, rm } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { chromium } from 'playwright';
import { extractPage, extractPages } from '../lib/dom_extractor.mjs';
import { buildPptx } from '../lib/pptx_builder.mjs';
import { prepareStaticContent } from '../lib/static_content.mjs';

test('static export preserves all tab panels and scrolled rows without changing the HTML preview', async () => {
  const directory = await mkdtemp(path.join(os.tmpdir(), 'ppt-static-content-'));
  const browser = await chromium.launch({ headless: true });
  try {
    const file = path.join(directory, 'slide.html');
    const rows = Array.from({ length: 30 }, (_, i) => `<tr><td>RECORD-${i + 1}</td><td>Value ${i}</td></tr>`).join('');
    const source = `<style>
      .wrapper{width:1600px;height:900px;position:relative;overflow:hidden}
      #ct{position:absolute;inset:40px;display:flex;flex-direction:column;gap:12px;overflow:hidden}
      [role=tabpanel]{height:160px}[hidden]{display:none}
      .scroll{height:160px;overflow:auto}table{width:1400px}td{height:35px;font-size:24px}
      </style><div class="wrapper"><main id="ct"><h1>Quarterly result</h1>
      <nav role="tablist"><button role="tab" aria-controls="first">Overview</button>
      <button role="tab" aria-controls="second">Cases</button></nav>
      <section id="first" role="tabpanel">VISIBLE-OVERVIEW</section>
      <section id="second" role="tabpanel" hidden><div class="scroll"><table><thead><tr><th>Record</th><th>Value</th></tr></thead><tbody>${rows}</tbody></table></div></section>
      <aside hidden>PRIVATE-NOTES-MUST-STAY-HIDDEN</aside></main></div>`;
    await writeFile(file, source);
    const page = await browser.newPage();
    await page.goto('file://' + file);
    assert.equal(await page.locator('#second').isVisible(), false);
    const ir = await extractPage(page, file);
    assert.equal(ir.staticContent.panels, 2);
    assert.ok(ir.staticContent.scrolls >= 1);
    const text = JSON.stringify(ir);
    assert.match(text, /RECORD-1/);
    assert.match(text, /RECORD-30/);
    assert.doesNotMatch(text, /PRIVATE-NOTES-MUST-STAY-HIDDEN/);
    assert.equal(ir.canvasWidth, 1600);
    assert.equal(ir.canvasHeight, 900);
    const lastCell = await page.locator('#second tbody tr:last-child td:first-child').last().evaluate(element => {
      const cell = element.getBoundingClientRect();
      const panel = element.closest('[role="tabpanel"]').getBoundingClientRect();
      return { bottom: cell.bottom, panelBottom: panel.bottom };
    });
    assert.ok(lastCell.bottom <= lastCell.panelBottom + 1);
    assert.ok(lastCell.bottom <= 900);
    const nodes = [];
    const visit = node => { if (node) { nodes.push(node); (node.children || []).forEach(visit); } };
    [ir.ct, ...(ir.rest || [])].forEach(visit);
    const cell = nodes.find(node => node.text === 'RECORD-30');
    assert.ok(cell, 'last scrolled row remains editable');
    assert.ok(parseFloat(cell.styles.fontSize) * 720 / ir.canvasWidth >= 13.95, 'export text stays at least 14pt');
    const output = path.join(directory, 'result.pptx');
    const result = await buildPptx([{ path: file, ir }], directory, output, { embedFonts: false });
    assert.equal(result.failCount, 0);
    assert.equal(result.totalPages, 1);
    const xml = execFileSync('python3', ['-c',
      'import sys,zipfile;print(zipfile.ZipFile(sys.argv[1]).read("ppt/slides/slide1.xml").decode())', output],
      { encoding: 'utf8' });
    for (let i = 1; i <= 30; i++) assert.ok(xml.includes(`RECORD-${i}`));
    assert.doesNotMatch(xml, /PRIVATE-NOTES-MUST-STAY-HIDDEN/);
    assert.equal(await readFile(file, 'utf8'), source);
    await page.goto('file://' + file);
    assert.equal(await page.locator('#second').isVisible(), false);
    assert.equal(await page.locator('.scroll').evaluate(e => getComputedStyle(e).overflow), 'auto');
  } finally {
    await browser.close();
    await rm(directory, { recursive: true, force: true });
  }
});

test('ordinary static slides retain the exact DOM and geometry', async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const page = await browser.newPage();
    await page.setContent('<div class="wrapper" style="width:1600px;height:900px;overflow:hidden">'
      + '<h1>Normal slide</h1><aside hidden>Notes</aside></div>');
    const before = await page.content();
    assert.deepEqual(await prepareStaticContent(page), { changed: false, panels: 0, scrolls: 0 });
    assert.equal(await page.content(), before);
  } finally { await browser.close(); }
});

test('impossible table density fails explicitly without dropping rows or raster fallback', async () => {
  const directory = await mkdtemp(path.join(os.tmpdir(), 'ppt-unreadable-'));
  try {
    const file = path.join(directory, 'dense.html');
    const rows = Array.from({ length: 100 }, (_, i) => `<tr><td>Row ${i}</td></tr>`).join('');
    const source = '<style>.wrapper{width:1600px;height:900px}.scroll{height:80px;overflow:auto}</style>'
      + `<div class="wrapper"><div id="ct"><div class="scroll"><table><thead><tr><th>ID</th></tr></thead><tbody>${rows}</tbody></table></div></div></div>`;
    await writeFile(file, source);
    await assert.rejects(extractPages([file]), error => error.exportCompleteness && /PPTX_READABILITY:/.test(error.message));
    assert.equal(await readFile(file, 'utf8'), source);
  } finally { await rm(directory, { recursive: true, force: true }); }
});

test('font floor checks nested text and supports an explicit threshold', async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const page = await browser.newPage();
    await page.setContent('<div class="wrapper" style="width:1600px;height:900px">'
      + '<table style="font-size:40px"><tr><td><span style="font-size:20px">Small text</span></td></tr></table></div>');
    const source = await page.content();
    const adapted = await prepareStaticContent(page);
    assert.equal(adapted.tables, 1);
    const font = await page.locator('td span').evaluate(node => parseFloat(getComputedStyle(node).fontSize));
    assert.ok(font * 720 / 1600 >= 13.95);
    await page.setContent(source);
    assert.deepEqual(await prepareStaticContent(page, { minimumTableFontPt: 9 }), { changed: false, panels: 0, scrolls: 0 });
    assert.equal(await page.content(), source);
    await assert.rejects(prepareStaticContent(page, { minimumTableFontPt: NaN }), /positive number/);
  } finally { await browser.close(); }
});

test('percentage-width scrolling content fits without widening under zoom', async () => {
  const browser = await chromium.launch({ headless: true });
  try {
    const page = await browser.newPage();
    await page.setContent('<style>.wrapper{width:1600px;height:900px}.scroll{width:100%;height:120px;overflow:auto}'
      + 'p{font-size:24px;line-height:1.4;margin:12px 0}</style><div class="wrapper"><h1>Heading</h1>'
      + '<div class="scroll">' + Array.from({ length: 30 }, (_, i) => `<p>Long paragraph ${i}</p>`).join('')
      + '</div><footer>Footer</footer></div>');
    const bounds = await page.locator('.scroll').boundingBox();
    const result = await prepareStaticContent(page);
    assert.equal(result.scrolls, 1);
    assert.ok(result.minimumScale < 1);
    const after = await page.locator('.scroll').boundingBox();
    assert.ok(after.width <= bounds.width + 1);
    assert.ok(after.height <= bounds.height + 1);
    assert.match(await page.locator('.scroll').innerText(), /Long paragraph 29/);
    const footer = await page.locator('footer').boundingBox();
    assert.ok(footer.y >= after.y + after.height);
  } finally { await browser.close(); }
});
