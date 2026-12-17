// playwright-cli run-code --filename=... from a signed-in, unfiltered
// Chinese paper collection containing the three evaluation PDFs on page 1.
// No writes to the library.
async page => {
  const assert = (condition, label) => { if (!condition) throw new Error(label); };
  const pick = name => page.getByRole('checkbox', { name });
  const button = name => page.getByRole('button', { name, exact: true });
  const search = page.getByRole('textbox', { name: '搜索文献' });
  await pick(/^选择 mHC/).waitFor({timeout:8000});
  assert(!await page.getByRole('region',{name:'已选论文'}).count(), 'Clear any prior selections first');
  await pick(/^选择 mHC/).check();
  if (!await search.isVisible()) await button('搜索').click();
  for (const query of ['Dao 2026 FlashAttention', 'FlashAttention4', 'FlashAttention 4']) {
    await search.fill(query);
    await pick(/^选择 mHC/).waitFor({state:'hidden'});
    await pick(/^选择 FlashAttention-4/).waitFor();
    assert(!await pick(/^选择 FlashAttention-3/).count(), query);
    assert(!await page.getByRole('region',{name:'已选论文'}).count(), 'Hidden selection after search');
  }
  await search.fill('');
  return {spellingCheck:true, hiddenSelection:false};
}
