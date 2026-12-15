// Run with playwright-cli run-code from an unfiltered desktop collection.
// Synthetic metadata only. Never submit these fixture IDs to a mutation endpoint.
async source => {
  const url = source.url();
  if (!new URL(url).pathname.includes('/lib/knowledge/detail/')) throw new Error('Open a paper collection first');
  const page = await source.context().newPage();
  try {
    const results = [];
    const endpoint = '**/api/core/academic/library?*';
    for (const count of [1000, 10000]) {
      let bytes, responseMs;
      const started = Date.now();
      await page.route(endpoint, async route => {
        const response = await route.fetch();
        const body = await response.json();
        const library = body.response || body;
        const original = library.data.papers;
        if (!original.length) return route.abort();
        library.data.papers = Array.from({length:count}, (_, i) => {
          const paper = original[i % original.length];
          return {...paper, id: 'fixture-' + i, attachmentIds: [], noteIds: [], metadata: {...paper.metadata, title: paper.metadata.title + ' case-' + i}};
        });
        library.data.attachments = [];
        library.data.notes = [];
        library.paper_count = count;
        library.can_write = false;
        library.active = false;
        bytes = Buffer.byteLength(JSON.stringify(body));
        responseMs = Date.now() - started;
        await route.fulfill({response,json:body});
      });
      try {
        await page.goto(url);
        await page.getByText('共 ' + count + ' 篇',{exact:true}).waitFor({timeout:15000});
        const loaded = Date.now() - started;
        const select = page.getByRole('checkbox',{name:'选择本页全部论文'});
        await select.check();
        const selection = page.getByRole('region',{name:'已选论文'});
        if (!(await selection.innerText()).includes('已选 50 篇')) throw new Error('Unexpected selection');
        if (await selection.getByRole('button',{name:'彻底删除'}).isEnabled()) throw new Error('Read-only fixture allows removal');
        await page.getByRole('button',{name:'搜索',exact:true}).click();
        const input = page.getByRole('textbox',{name:'搜索文献'});
        const samples = [];
        for(let i=0;i<24;i++) {
          const n = count - i - 1;
          const start=Date.now();
          await input.fill('case-'+n);
          await page.getByRole('heading',{name:new RegExp('case-'+n+'$')}).waitFor({timeout:3000});
          await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
          samples.push(Date.now()-start);
        }
        if (await selection.count()) throw new Error('Hidden selection retained');
        samples.sort((a,b) => a-b);
        results.push({count,bytes,loaded,responseMs,p50:samples[11],p95:samples[22],samples});
      } finally { await page.unroute(endpoint); }
    }
    return results;
  } finally { await page.close(); }
}
