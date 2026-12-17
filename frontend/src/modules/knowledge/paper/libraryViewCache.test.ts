import { expect, it } from 'vitest';
import { rememberReaderReturn, takeReaderReturn, type ReaderReturn } from './libraryViewCache';
import { DEFAULT_PAPER_FILTERS } from './paperFilters';
const view: ReaderReturn = { view: 'all', folderId: null, page: 3, sort: 'title', keyword: 'Dao', scrollTop: 80, filters: DEFAULT_PAPER_FILTERS, includeContent: true };
it('restores navigation only once in the launching session and dataset', () => {
  rememberReaderReturn('alice', 'library', view);
  expect(takeReaderReturn('alice', 'library')).toEqual(view);
  expect(takeReaderReturn('alice', 'library')).toBeUndefined();
  rememberReaderReturn('alice', 'library', view);
  expect(takeReaderReturn('bob', 'library')).toBeUndefined();
  rememberReaderReturn('alice', 'library', view);
  expect(takeReaderReturn('alice', 'other')).toBeUndefined();
});
