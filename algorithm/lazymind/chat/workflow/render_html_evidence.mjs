// Render immutable HTML evidence in both screen and print media in one browser.
// Dependency resolution and browser isolation reuse the installed host renderer.
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { dirname, join } from 'node:path';
import { createHash } from 'node:crypto';

const [renderer, source, output, ...flags] = process.argv.slice(2);
const capturePixels = !flags.includes('--no-screenshots');
const checkDownloads = flags.includes('--check-downloads');
const require = createRequire(pathToFileURL(renderer));
const { chromium } = require('playwright');
const { hiddenChromiumLaunchOptions, installHiddenProcessHooks, loadOfflineSlide } =
  await import(pathToFileURL(join(dirname(renderer), 'lib/browser_setup.mjs')));
installHiddenProcessHooks();
let browser;

// Inspect only native, self-contained downloads. No scripts, forms, external
// navigation or file URLs are enabled for the sake of passing acceptance.
async function inspectDownloads(page) {
  const links = page.locator('a[download]');
  const total = await links.count();
  const items = [];
  for (let index = 0; index < Math.min(total, 8); index++) {
    const link = links.nth(index);
    const href = await link.getAttribute('href') || '';
    const item = { index, label: (await link.innerText()).slice(0, 200), status: 'not_checked' };
    items.push(item);
    if (!href.startsWith('data:') || href.length > 28 * 1024 * 1024) {
      item.reason = 'Only bounded inline data downloads can be exercised in the offline sandbox';
      continue;
    }
    try {
      const [download] = await Promise.all([
        page.waitForEvent('download', { timeout: 3000 }), link.click({ timeout: 3000 }),
      ]);
      const stream = await download.createReadStream();
      const hash = createHash('sha256');
      let bytes = 0;
      for await (const chunk of stream) {
        bytes += chunk.length;
        if (bytes > 20 * 1024 * 1024) throw new Error('Downloaded content exceeds evidence byte limit');
        hash.update(chunk);
      }
      const failure = await download.failure();
      if (failure) throw new Error(failure);
      Object.assign(item, { status: 'downloaded', filename: download.suggestedFilename().slice(0, 256),
        bytes, sha256: hash.digest('hex') });
      await download.delete();
    } catch (error) {
      item.status = 'failed';
      item.reason = String(error.message).slice(0, 500);
    }
  }
  return { total, inspected: items.length, items,
    scope: 'Actual native download clicks with scripts and external resources disabled; '
      + 'does not verify other interactions or unsupported links' };
}

try {
  browser = await chromium.launch(hiddenChromiumLaunchOptions());
  const page = await browser.newPage({ viewport: { width: 1600, height: 900 },
    deviceScaleFactor: 1, serviceWorkers: 'block', javaScriptEnabled: false, acceptDownloads: true });
  await loadOfflineSlide(page, source);
  await page.evaluate(() => document.fonts.ready);
  for (const media of capturePixels ? ['screen', 'print'] : []) {
    await page.emulateMedia({ media });
    // Capture the document, including sibling containers and overflow, rather
    // than guessing a workflow-specific root from CSS class names.
    await page.screenshot({ path: `${output}-${media}.png`, fullPage: true, animations: 'disabled' });
  }
  await page.emulateMedia({ media: 'screen' });
  const downloads = checkDownloads ? await inspectDownloads(page)
    : { status: 'not_requested', inspected: 0, items: [] };
  console.log(JSON.stringify({ status: 'ok', downloads }));
} catch (error) {
  console.log(JSON.stringify({ status: 'failed', error: String(error.message) }));
  process.exitCode = 1;
} finally {
  if (browser) await browser.close();
}
