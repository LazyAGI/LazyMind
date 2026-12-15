/** Keep selection, match keys and the saved record on the same metadata rules. */
export function zoteroMetadata(data: Record<string, unknown>) {
  const text = (key: string) => typeof data[key] === 'string' ? data[key].trim() : '';
  const extra = text('extra');
  const citationKey = text('citationKey') || extra.match(/^Citation Key:[ \t]*(.+)$/im)?.[1].trim() || '';
  const isbn = text('ISBN') || text('isbn');
  const pmid = text('PMID') || text('pmid') || extra.match(/^PMID:[ \t]*(\d+)\b/im)?.[1] || '';
  const venue = text('publicationTitle') || text('proceedingsTitle') || text('bookTitle') || text('conferenceName') || text('publisher');
  const rawDOI = text('DOI') || text('doi');
  // Placeholder text (e.g. "N/A") is not an identity. Never use it to join
  // unrelated papers or their attachments.
  const doi = rawDOI.replace(/^(?:https?:\/\/(?:dx\.)?doi\.org\/|doi:\s*)/i, '').match(/^10\.\d{4,9}\/\S+$/i)?.[0].toLowerCase()
    .replace(/[.,;)\]}]+$/, '').replace(/(\/arxiv\.\d{4}\.\d{4,5})v\d+$/i, '$1') || '';
  const archive = [text('archiveID'), extra, text('url'), doi].join('\n');
  const arxiv = archive.match(/(?:^|arxiv(?:\.org\/(?:abs|pdf|html)\/|:\s*)|10\.48550\/arxiv\.)((?:\d{4}\.\d{4,5}|[a-z-]+\/\d{7}))(?:v\d+)?\b/i)?.[1].toLowerCase();
  return { citationKey, isbn, pmid, venue, doi, arxiv };
}
