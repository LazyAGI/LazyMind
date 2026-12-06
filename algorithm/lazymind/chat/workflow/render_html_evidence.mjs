// Render immutable HTML evidence in both screen and print media in one browser.
// Dependency resolution and browser isolation reuse the installed host renderer.
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { dirname, join } from 'node:path';

const [renderer, source, output] = process.argv.slice(2);
const require = createRequire(pathToFileURL(renderer));
const { chromium } = require('playwright');
const { hiddenChromiumLaunchOptions, installHiddenProcessHooks, loadOfflineSlide } =
  await import(pathToFileURL(join(dirname(renderer), 'lib/browser_setup.mjs')));
installHiddenProcessHooks();
let browser;
try {
  browser = await chromium.launch(hiddenChromiumLaunchOptions());
  const page = await browser.newPage({ viewport: { width: 1600, height: 900 },
    deviceScaleFactor: 1, serviceWorkers: 'block', javaScriptEnabled: false });
  await loadOfflineSlide(page, source);
  await page.evaluate(() => document.fonts.ready);
  for (const media of ['screen', 'print']) {
    await page.emulateMedia({ media });
    // Capture the document, including sibling containers and overflow, rather
    // than guessing a workflow-specific root from CSS class names.
    await page.screenshot({ path: `${output}-${media}.png`, fullPage: true, animations: 'disabled' });
  }
  console.log(JSON.stringify({ status: 'ok' }));
} catch (error) {
  console.log(JSON.stringify({ status: 'failed', error: String(error.message) }));
  process.exitCode = 1;
} finally {
  if (browser) await browser.close();
}
