import { FormulaMathText } from '@/components/ui/FormulaMathText';
import 'katex/dist/katex.min.css';
import { needsAccessCheck } from './libraryAccess';
import { useEffect, useRef, useState } from 'react';
import { Button, Modal, message } from 'antd';
import { SearchOutlined } from '@ant-design/icons';
import { getPdfIR, usablePdfIR } from '../api/pdfIR';
import { copySavedCitation } from './copyCitation';
import { evidenceTerms, originalEvidence, formatEvidence } from './originalEvidence';
import './PaperEvidenceSearch.scss';

interface Source { title: string; doi?: string; arxiv?: string; file?: string; document?: string; hash?: string }
interface Result { stale?: boolean; hash?: string; layer?: boolean; reason?: string; hits?: ReturnType<typeof originalEvidence> }
interface Props { onAccessFailure?: () => void; dataset: string; sources: Source[] }

async function searchDocument(dataset: string, source: Source, terms: string[], signal: AbortSignal, deny: () => void): Promise<Result> {
    if (!source.document) return {reason:'未关联可用的本地 PDF'};
    try {
        const ir = await getPdfIR(dataset, source.document, signal);
        const hash = source.hash || ir.source_sha256 || ir.document?.source_sha256;
        if (hash && ir.source_sha256 && hash !== ir.source_sha256) return {stale:true, reason:'PDF 版本已变化，请刷新后重试'};
        if (ir.status !== 'ready') return {hash, reason: ({
            queued:'等待解析', running:'解析中', failed:'解析失败', unavailable:'解析结果不可用', not_requested:'尚未解析 PDF',
        })[ir.status] || '无法读取解析结果'};
        const doc = usablePdfIR(ir, hash);
        if (!doc) return {stale:true, reason:'无法核对原文版本，请刷新后重试'};
        const hits = originalEvidence(doc, terms);
        return hits.readable ? {hits, hash:doc.source_sha256} : {reason:'没有可检索的文字', hash:doc.source_sha256};
    } catch (error) {
        if (!signal.aborted && needsAccessCheck(error)) deny();
        return {reason:'读取失败，请检查访问权限或重试'};
    }
}

export default function PaperEvidenceSearch({ dataset, sources, onAccessFailure }: Props) {
    const [open, setOpen] = useState(false);
    const [query, setQuery] = useState('');
    const [submitted, setSubmitted] = useState('');
    const [results, setResults] = useState<Record<number, Result>>({});
    const [blocked, setBlocked] = useState(false);
    const [running, setRunning] = useState(false);
    const [checking, setChecking] = useState<number>();
    const controller = useRef<AbortController>();
    useEffect(() => () => controller.current?.abort(), []);
    const terms = evidenceTerms(query);
    const tooMany = sources.length > 20;
    const stop = () => { controller.current?.abort(); setRunning(false); setChecking(undefined); };
    const deny = (job: AbortController) => {
        if (job.signal.aborted) return;
        stop();
        setResults({});
        setSubmitted('');
        setBlocked(true);
        onAccessFailure?.();
    };
    const checkText = async (i: number) => {
        const source = sources[i];
        if (!source.document || running) return;
        stop();
        const job = new AbortController();
        controller.current = job;
        setRunning(true);
        setChecking(i);
        const save = (result: Result) => {
            if (!job.signal.aborted) setResults(prev => ({...prev, [i]:result}));
        };
        try {
            const { searchPdfText } = await import('./pdfTextEvidence');
            if (job.signal.aborted) return;
            const hash = source.hash || results[i].hash;
            const hits = await searchPdfText(dataset, source.document, hash, evidenceTerms(submitted), job.signal);
            save(hits.readable ? {hits, layer:true, hash:hits.hash} : {reason:'PDF 无可检索文字层', layer:true});
        } catch (error) {
            if (needsAccessCheck(error)) deny(job);
            else if (error instanceof Error && error.message === 'PDF_VERSION_CHANGED') {
                save({stale:true, reason:'PDF 版本已变化，请刷新后重试'});
            } else save({...results[i], reason:'文字层读取失败，可重试'});
        } finally {
            if (!job.signal.aborted) { setRunning(false); setChecking(undefined); }
        }
    };
    const search = async () => {
        stop();
        const job = new AbortController();
        controller.current = job;
        setBlocked(false);
        setSubmitted(query.trim());
        setRunning(true);
        setResults({});
        let next = 0;
        const worker = async () => {
            while (!job.signal.aborted && next < sources.length) {
                const i = next++;
                const result = await searchDocument(dataset, sources[i], terms, job.signal, () => deny(job));
                if (!job.signal.aborted) setResults(prev => ({...prev, [i]: result}));
            }
        };
        await Promise.all([worker(), worker()]);
        if (!job.signal.aborted) setRunning(false);
    };
    const checked = Object.values(results).filter(item => item.hits);
    const matched = checked.filter(item => item.hits?.count);
    return <>
        <Button type="text" size="small" icon={<SearchOutlined />} onClick={() => setOpen(true)}>查原文</Button>
        <Modal open={open} width={820} title={'查原文 · 已选 ' + sources.length + ' 篇'} footer={null}
            onCancel={() => { stop(); setOpen(false); setResults({}); setSubmitted(''); }} destroyOnHidden>
            {tooMany ? <p>需要逐篇读取 PDF 解析结果，请缩小到 20 篇以内再查。</p> :
            <div className="paper-evidence-search">
                <p>用论文原文中的词查主 PDF。多个词用空格隔开，须出现在同一段、图注或表格中。默认查已有解析结果。未命中时可单独读取 PDF 文字层，按页复查。</p>
                <form onSubmit={event => { event.preventDefault(); if (!running && terms.length && terms.length <= 8) void search(); }}>
                    <input autoFocus type="search" aria-label="原文关键词" placeholder="输入术语、数字或实验条件" maxLength={150}
                        value={query} onChange={event => setQuery(event.target.value)}/>
                    <Button aria-label="查找" htmlType="submit" type="primary" disabled={running || !terms.length || terms.length > 8}>查找</Button>
                    {running && <Button aria-label="停止" htmlType="button" onClick={stop}>停止</Button>}
                </form>
                {blocked && <p role="alert">有文档无法访问，已停止查找并重新核对权限。请刷新后重试。</p>}
                {terms.length > 8 && <p role="alert">一次最多查找 8 个词</p>}
                {submitted && <p role="status">「{submitted}」 · {matched.length} 篇命中，已查 {checked.length} 篇，{Object.keys(results).length - checked.length} 篇无法检查{running ? ' · 正在查找…' : Object.keys(results).length < sources.length ? ' · 已停止' : ''}</p>}
                {submitted && !running && checked.length > 0 && !matched.length &&
                    <p>已检查的文本中未找到匹配。识别可能漏字，可减少关键词或打开原 PDF 核对。</p>}
                <div className="evidence-list">
                    {sources.map((source,i) => {
                        const result = results[i];
                        const hits = result?.hits;
                        return <section key={i}>
                            <header><strong>{source.title}</strong>
                            <span>{checking === i ? '正在查文字层…' : result?.reason || (hits ? hits.count ? hits.count + (result?.layer ? ' 页' : ' 处') : result?.layer ? '文字层未命中' : '未命中' : (submitted ? running ? '待检查' : '未检查' : source.document ? '' : '无本地 PDF'))}</span></header>
                            {source.document && result && !result.stale && !result.layer && !hits?.count &&
                                <Button type="link" size="small" disabled={running || query.trim() !== submitted}
                                    onClick={() => void checkText(i)}>查 PDF 文字层</Button>}
                            {result?.layer && !!hits?.count && <small>关键词在同一页，可能分属不同段落或表格。请打开原文核对。</small>}
                            {hits?.passages.map(({ page, fragments, kind, rows, caption, uncertainTable },j) => <article key={j}>
                                <a target="_blank" rel="noopener noreferrer"
                                href={'/lib/knowledge/knowledge/' + encodeURIComponent(dataset) + '/' + encodeURIComponent(source.document!) + '?evidencePage=' + page + (result.hash ? '&evidenceSha256=' + encodeURIComponent(result.hash) : '')}>
                                <span>第 {page} 页 ↗<small>{kind}</small></span>
                                <div className="evidence-excerpt">
                                {rows && caption && <div className="evidence-caption" title={caption}>{caption}</div>}
                                {rows && <table aria-label="命中行列节选"><tbody>{rows.map((row, r) =>
                                    <tr key={r}>{row.map((cell, c) => {
                                        const Cell = !r || !c ? 'th' : 'td';
                                        const value = cell.value.includes('$') || cell.value.includes('\\')
                                            ? <FormulaMathText text={cell.value}/> : cell.value;
                                        return <Cell key={c}>{cell.match ? <mark>{value}</mark> : value}</Cell>;
                                    })}</tr>)}</tbody></table>}
                                {uncertainTable && <small>行列关系未核实，请打开原表核对</small>}
                                {rows ? <small>命中行列节选 · 打开原表核对完整数据</small> : <span>{fragments.map(({value, match},k) => match ? <mark key={k}>{value}</mark> : value)}</span>}
                                </div>
                            </a>
                            <Button type="link" size="small" aria-label={'复制第 ' + page + ' 页节选及出处'}
                                onClick={async () => {
                                    try {
                                        await copySavedCitation(Promise.resolve(formatEvidence(source, hits.passages[j])), '复制失败');
                                        message.success('已复制节选及出处');
                                    } catch { message.error('无法写入剪贴板，请检查浏览器权限'); }
                                }}>复制节选及出处</Button>
                            </article>)}
                            {hits && hits.passages.length < hits.count && <small>仅展示前 {hits.passages.length} 处，请增加关键词缩小范围。</small>}
                        </section>;
                    })}
                </div>
            </div>}
        </Modal>
    </>;
}
