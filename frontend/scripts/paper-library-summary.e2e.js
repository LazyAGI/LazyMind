// Run from a signed-in collection with at least one abstract about attention.
// Validate actual network responses without submitting writes or altering the source page.
async source => {
  const url = new URL(source.url());
  if (!url.pathname.includes('/lib/knowledge/detail/')) throw new Error('Open a paper collection first');
  const page = await source.context().newPage();
  try {
    const list = response => {
      const u = new URL(response.url());
      return u.pathname === '/api/core/academic/library' && u.searchParams.get('target_dataset_id') === url.pathname.split('/').pop() &&
        u.searchParams.get('include_archive') === 'false' && !u.searchParams.has('document_id');
    };
    const first = page.waitForResponse(list, {timeout:12000});
    await page.goto(url.href);
    const summary = await first;
    const small = await summary.json();
    if (!small.summary_only || !small.data.papers.length || small.data.notes.length ||
        small.data.annotations?.length || small.data.papers.some(p=>p.metadata.abstract)) throw new Error('Incomplete or unmarked projection');
    const search = page.getByRole('button',{name:'搜索',exact:true});
    await page.locator('.paper-library-row').first().waitFor({timeout:6000});
    await search.click();
    await page.getByRole('textbox',{name:'搜索文献'}).fill('attention');
    const upgrade = page.waitForResponse(r => list(r) && !new URL(r.url()).searchParams.has('summary_only'), {timeout:12000});
    await page.getByRole('checkbox',{name:'含摘要和笔记'}).check({timeout:4000});
    const full = await upgrade;
    if (full.status() !== 200 || full.headers().etag === summary.headers().etag || full.request().headers()['if-none-match'] === summary.headers().etag) {
      throw new Error('Full read reused summary');
    }
    const expanded = await full.json();
    const identity = snap => snap.data.papers.map(p => [p.id,p.revision,p.noteIds,p.attachmentIds]);
    if (expanded.summary_only || JSON.stringify(identity(small)) !== JSON.stringify(identity(expanded))) throw new Error('List identities changed');
    await page.locator('.paper-content-hit').first().waitFor({timeout:5000});
    const sizes = async response => [(await response.body()).length,(await response.request().sizes()).responseBodySize];
    return {count:small.paper_count, summary:await sizes(summary), full:await sizes(full),
      abstracts:expanded.data.papers.filter(p=>p.metadata.abstract).length, notes:expanded.data.notes.length,
      matches:await page.locator('.paper-content-hit').count()};
  } finally { await page.close(); }
}
