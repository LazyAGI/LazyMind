// Run on an idle, unfiltered desktop collection containing at least nine papers.
// Selection is local. Restore the original density after verifying reload.
async source => {
  const page = await source.context().newPage();
  const rows = page.locator('.paper-library-row');
  const button = page.getByRole('button', { name: '紧凑列表', exact: true });
  const box = rows.first().getByRole('checkbox');
  const compact = async () => (await button.getAttribute('aria-pressed')) === 'true';
  const measure = async () => {
    await rows.nth(8).waitFor({timeout:10000});
    await page.evaluate(() => document.fonts.ready.then(() => undefined));
    return rows.evaluateAll(items => {
      const root = document.querySelector('.paper-library-board');
      const bottom = Math.min(innerHeight, root.getBoundingClientRect().bottom);
      const visible = items.filter(item => item.getBoundingClientRect().bottom <= bottom + 1);
      return {size:[innerWidth, innerHeight], visible:visible.length,
        overflow:root.scrollWidth-root.clientWidth, heights:visible.map(item=>item.offsetHeight)};
    });
  };
  let previous;
  try {
    await page.goto(source.url());
    await box.waitFor();
    previous = await compact();
    if (previous) await button.click();
    const standard = await measure();
    await box.check();
    await button.click();
    if (!await box.isChecked()) throw new Error('Switching density cleared selection');
    await box.uncheck();
    await page.reload();
    const dense = await measure();
    if (!await compact()) throw new Error('Preference missing after reload');
    if (dense.overflow > 0 || dense.visible <= standard.visible) {
      throw new Error(JSON.stringify({standard, dense}));
    }
    return {standard, dense};
  } finally {
    try {
      if (previous !== undefined && await button.isVisible() && await compact() !== previous) await button.click();
    } finally {
      await page.close();
    }
  }
}
