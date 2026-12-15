import { CloseOutlined } from '@ant-design/icons';
import { statusLabel } from './model';
import { DEFAULT_PAPER_FILTERS, PAPER_TAG_MATCH_LABELS, type PaperFilters } from './paperFilters';

interface Props {
  keyword: string;
  allVersions?: string;
  includeContent: boolean;
  contentVerified: boolean;
  onIncludeContent: (include: boolean) => void;
  filters: PaperFilters;
  count: number | undefined;
  onKeyword: (value: string) => void;
  onFilters: (filters: PaperFilters) => void;
}

export default function PaperQuerySummary({ keyword, allVersions, filters, count, onKeyword, onFilters, includeContent, onIncludeContent, contentVerified }: Props) {
  const chips: { label: string; remove: () => void }[] = [];
  const add = (key: keyof PaperFilters, label: string) => {
    chips.push({ label, remove: () => onFilters({ ...filters, [key]: DEFAULT_PAPER_FILTERS[key] }) });
  };
  if (keyword.trim()) chips.push({ label: `搜索「${keyword.trim()}」`, remove: () => onKeyword('') });
  if (filters.star !== 'all') add('star', filters.star === 'starred' ? '已收藏' : '未收藏');
  if (filters.pdf !== 'all') add('pdf', filters.pdf === 'has-pdf' ? '已有 PDF' : '待补 PDF');
  if (filters.folder && filters.folder !== 'all') add('folder', filters.folder === 'filed' ? '已归档' : '未归档');
  if (filters.status !== 'all') add('status', statusLabel[filters.status]);
  if (filters.yearRange) add('yearRange', filters.yearRange.join(' – '));
  if (filters.minCitations) add('minCitations', `引用 ≥ ${filters.minCitations}`);
  if (!chips.length && !filters.tags.length) return null;
  return <div className="paper-library-active-tags" role="group" aria-label="当前检索条件">
    {count !== undefined && <span role="status">{count} 篇</span>}
    {chips.map(({ label, remove }) => <button key={label} type="button" title={label}
      aria-label={`移除条件 ${label}`} onClick={remove}><span>{label}</span><CloseOutlined /></button>)}
    {filters.tags.length > 1 && <span className="paper-library-active-tag-mode">{PAPER_TAG_MATCH_LABELS[filters.tagMatch]}</span>}
    {filters.tags.map(tag => <button key={`tag-${tag}`} type="button" aria-label={`移除标签筛选 ${tag}`}
      onClick={() => onFilters({ ...filters, tags: filters.tags.filter(item => item !== tag) })}><span>{tag}</span><CloseOutlined /></button>)}
    {allVersions && <button type="button" title="取消 arXiv 版号限制，保留其他条件" onClick={() => onKeyword(allVersions)}>查看所有版本</button>}
    {keyword.trim() && <label className="paper-content-search-scope">
      <input type="checkbox" disabled={!contentVerified} checked={includeContent && contentVerified} onChange={event => onIncludeContent(event.target.checked)} />
      含摘要和笔记
    </label>}
    {chips.length + filters.tags.length > 1 && <button type="button" onClick={() => {
      onKeyword(''); onFilters(DEFAULT_PAPER_FILTERS);
    }}>清除全部条件</button>}
  </div>;
}
