// Run on a completed library chat containing focused PDF reads. No data fixtures or stored credentials.
// Follow a real link for each distinct (document, revision, parsed page) in this chat.
// Compare the claims with the PDF separately. This only verifies routing and viewer position.
async page => {
  const main = page.getByRole('main');
  const links = main.getByRole('link');
  const targets = await links.evaluateAll(nodes => nodes.map((a,index) => ({index,href:a.href,label:a.innerText})));
  const unique = new Map();
  for (const target of targets) {
    const url = new URL(target.href);
    const params = url.searchParams;
    if (url.origin !== new URL(page.url()).origin || !url.pathname.startsWith('/lib/knowledge/knowledge/') ||
        params.get('group_name') !== 'paper_ir' || params.get('from') !== 'chat') continue;
    const digest = params.get('pdfHash');
    const number = params.get('parsedPage');
    if (!/^[0-9a-f]{64}$/.test(digest || '') || !/^[1-9]\d{0,5}$/.test(number || '')) throw Error('Missing version or position');
    unique.set(JSON.stringify([url.pathname,digest,number]),{...target,number});
  }
  if (!unique.size) throw Error('No paper passage links in this chat');
  const results = [];
  for (const {index,href,label,number} of unique.values()) {
    const link = links.nth(index);
    await link.scrollIntoViewIfNeeded();
    if (await link.getAttribute('href') !== new URL(href).pathname + new URL(href).search &&
        await link.getAttribute('href') !== href) throw Error('Chat changed. Wait until generation finishes.');
    const [pdf] = await Promise.all([page.waitForEvent('popup',{timeout:12000}),link.click({timeout:8000})])
      .catch(error => {throw Error(label + ' ' + error.message)});
    try {
      await pdf.waitForURL(href,{timeout:8000});
      await pdf.getByRole('alert').filter({hasText:'按解析结果定位至第 ' + number + ' 页'}).waitFor({timeout:20000});
      const control = pdf.getByRole('button',{name:new RegExp('页码 ' + number + ' / [1-9]')}).first();
      await control.waitFor({timeout:10000});
      results.push({label,page:await control.innerText(),path:new URL(pdf.url()).pathname});
    } finally { await pdf.close(); }
  }
  return results;
}
