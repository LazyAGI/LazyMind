// Run on an unfiltered collection with at least one readable PDF. Only the
// browser's GET snapshot changes. Never confirm a mutation on this fixture.
async source => {
  const page = await source.context().newPage();
  try {
    let title;
    await page.route('**/api/core/academic/library?*', async route => {
      const response = await route.fetch();
      const body = await response.json();
      const { papers, attachments } = body.data;
      const file = attachments.find(a => a.kind==='pdf' && a.isPrimary && a.available && a.contentRef);
      const entry = papers.find(p => p.id === file.paperId);
      title = entry.metadata.title;
      const id = 'missing-original';
      file.isPrimary = false;
      entry.attachmentIds.push(id);
      attachments.push({...file, id, contentRef:'missing-doc', name:'Missing.pdf', isPrimary:true, available:false});
      await route.fulfill({response, json:body});
    });
    await page.goto(source.url());
    const warning = page.getByRole('button',{name:'主 PDF 暂不可用 · 查看附件'}).first();
    await warning.waitFor({timeout:12000});
    const row = warning.locator('xpath=ancestor::tr');
    if (!await row.getByRole('button',{name:title,exact:true}).count() || await row.getByRole('link',{name:title}).count()) {
      throw new Error('Paper title silently opens a replacement');
    }
    await warning.click();
    const drawer = page.getByRole('dialog',{name:'文献详情'});
    await drawer.getByRole('button',{name:'设为主附件'}).waitFor({timeout:6000});
    if (!await drawer.getByRole('button',{name:'阅读 PDF'}).isDisabled()) throw new Error('Replacement becomes the default reader');
    return {silentFallback:false, explicitPromotion:true};
  } finally { await page.close(); }
}
