// Remember only the last reader launch in this tab. Never restore action targets.
export interface ReaderReturn {
  folderId: string | null;
  view: import('./model').LibraryView;
  filters: import('./paperFilters').PaperFilters;
  keyword: string;
  includeContent: boolean;
  page: number;
  scrollTop: number;
  sort: PaperSort;
}
export type PaperSort = 'default' | 'year' | 'citations' | 'title';
let pending: { token: string; dataset: string; state: ReaderReturn } | undefined;
export function rememberReaderReturn(token: string, dataset: string, state: ReaderReturn) {
  if (token) pending = { token, dataset, state };
}
export function takeReaderReturn(token: string, dataset: string) {
  const state = pending?.token === token && pending.dataset === dataset ? pending.state : undefined;
  pending = undefined;
  return state;
}
