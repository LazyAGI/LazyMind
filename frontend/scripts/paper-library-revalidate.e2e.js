// From a signed-in, idle, unfiltered collection. No library mutations.
// Verify actual browser requests and status, not just the in-memory validator.
async page => {
  const url = new URL(page.url());
  const dataset = url.pathname.split('/').pop();
  if (!url.pathname.includes('/lib/knowledge/detail/') || !dataset) throw new Error('Open a paper collection first');
  const list = response => {
    const target = new URL(response.url());
    return target.pathname === '/api/core/academic/library' &&
      target.searchParams.get('target_dataset_id') === dataset &&
      target.searchParams.get('include_archive') === 'false' &&
      !target.searchParams.has('document_id') && target.searchParams.get('include_processing') !== 'false';
  };
  const first = page.waitForResponse(list);
  await page.reload();
  const original = await first;
  const snapshot = await original.json();
  const headers = original.headers();
  const count = snapshot.data.papers.length;
  if (original.status() !== 200 || !count || !headers.etag || !headers['cache-control']?.includes('no-store')) {
    throw new Error('Initial authorized snapshot or private validator missing');
  }
  const summary = page.getByRole('button',{name:new RegExp('全部 ' + count + '$')});
  await summary.waitFor();
  const sizes = await original.request().sizes();
  const decoded = (await original.body()).length;
  if (decoded > 10000 && (headers['content-encoding'] !== 'gzip' || sizes.responseBodySize >= decoded)) {
    throw new Error('Large snapshot was not compressed');
  }
  // A focus refresh becomes eligible 15 seconds after all import queues settle.
  const rechecked = page.waitForResponse(res => list(res) && !!res.request().headers()['if-none-match'], {timeout:35000});
  const timer = setInterval(() => page.evaluate(() => window.dispatchEvent(new Event('focus'))).catch(() => {}), 1000);
  try {
    const next = await rechecked;
    if (next.status() !== 304 || next.headers().etag !== headers.etag) throw new Error('Expected unchanged idle collection, got ' + next.status());
    await next.finished();
    await summary.waitFor();
    const check = await next.request().sizes();
    if (check.responseBodySize !== 0) throw new Error('Revalidation unexpectedly transferred a body');
    return {count, decoded, encoded: sizes.responseBodySize, recheckStatus: next.status(), recheckBytes: check.responseBodySize};
  } finally { clearInterval(timer); }
}
