import { useEffect, useRef, useState, type ChangeEvent, type DragEvent } from 'react';
import { Button, Checkbox, Select, message } from 'antd';
import { CloseOutlined, FilePdfOutlined, FileTextOutlined, FolderOpenOutlined, PlusOutlined, RightOutlined, UploadOutlined } from '@ant-design/icons';
import { v4 as uuid } from 'uuid';
import { getImportErrorMessage } from '../utils/importError';
import { pdfIdentityMatch, pdfTargetCandidates } from './pdfAssociation';
import { createPaperRecord, type PaperLibraryData, type PaperRecord } from './model';
import { duplicateOf } from './model';
import { PdfRevisionConflict, pdfAttachments, readDroppedFiles, selectTarget, type FileRow, type FileSelection } from './batchPaperFiles';
import PdfImportReview from './PdfImportReview';
import './BatchPaperUpload.scss';

interface Props {
    initialRow?: FileRow;
    data: PaperLibraryData;
    disabled: boolean;
    fileDisabled: boolean;
    targetId: string | null;
    recognize: (selection: FileSelection) => Promise<FileRow[]>;
    save: (row: FileRow, uploaded: (documentId: string) => void) => Promise<false | { updated?: PaperRecord }>;
    onSubmitting: (submitting: boolean) => void;
    onSuccess: () => void;
    onDetailOpenChange?: (open: boolean) => void;
}

function isBatchRepeat(row: FileRow, previous: FileRow[]) {
    return previous.some(other => other.state !== 'skipped' && other.decision !== 'skip' && (
        (row.hash && row.hash === other.hash) ||
        (row.paper && other.paper && row.format && other.format && duplicateOf([other.paper], row.paper))
    ));
}

export default function BatchPaperUpload({ initialRow, data, disabled, fileDisabled, targetId, recognize, save, onSubmitting, onSuccess, onDetailOpenChange }: Props) {
    const [rows, setRows] = useState<FileRow[]>(initialRow ? [initialRow] : []);
    const [expanded, setExpanded] = useState<string | undefined>(initialRow?.pdf ? initialRow.key : undefined);
    const [dragging, setDragging] = useState(false);
    const [reading, setReading] = useState(false);
    const [progress, setProgress] = useState('');
    const [submitted, setSubmitted] = useState(false);
    const [dropError, setDropError] = useState('');
    const files = useRef<HTMLInputElement | null>(null);
    const folder = useRef<HTMLInputElement | null>(null);
    const locked = useRef(false);
    const mounted = useRef(true);
    useEffect(() => {
        mounted.current = true;
        return () => { mounted.current = false; };
    }, []);
    const patch = (key: string, changes: Partial<FileRow>) =>
        setRows(current => current.map(row => row.key === key ? { ...row, ...changes } : row));
    const removeRow = (key: string) => {
        const remaining = rows.filter(row => row.key !== key);
        setRows(remaining);
        setExpanded(current => current === key ? remaining.find(row => row.pdf)?.key : current);
        setSubmitted(false);
    };
    const append = async (selection: Promise<FileSelection[]> | FileSelection[], retry?: string) => {
        if (fileDisabled || locked.current) return;
        locked.current = true;
        setReading(true);
        setSubmitted(false);
        setDropError('');
        try {
            const incoming = await selection;
            if (!incoming.length) { setDropError('所选文件夹中没有文件'); return; }
            const next = rows.filter(row => row.key !== retry);
            for (const [index, item] of incoming.entries()) {
                if (!mounted.current) return;
                if (item.file && /\.pdf$/i.test(item.file.name)) {
                    const paper = createPaperRecord({
                        title: item.file.name.replace(/\.pdf$/i, ''), authors: [], venue: '', year: 0,
                    }, { source: 'local', importMethod: 'upload', incomplete: true });
                    const target = targetId ? data.papers.find(existing => existing.id === targetId) : undefined;
                    const initial = selectTarget({
                        ...item, key: uuid(), state: 'ready' as const, paper: { ...paper, folderId: null },
                        pdf: { ...paper, identityVerified: false },
                    }, data, target);
                    next.push(initial);
                    setExpanded(current => current ?? initial.key);
                    setRows(current => next.map(row => current.find(saved => saved.key === row.key) || row));
                    void recognize(item).then(found => {
                        if (!mounted.current) return;
                        const candidate = found[0];
                        if (!candidate) return;
                        setRows(current => current.map(existing => {
                            if (existing.key !== initial.key || existing.state !== 'ready') return existing;
                            const unchangedTitle = existing.paper?.metadata.title === paper.metadata.title;
                            const unchangedAuthors = !existing.paper?.metadata.authors.length;
                            const metadata = { ...candidate.paper!.metadata,
                                title: unchangedTitle ? candidate.paper!.metadata.title : existing.paper!.metadata.title,
                                authors: unchangedAuthors ? candidate.paper!.metadata.authors : existing.paper!.metadata.authors };
                            return { ...candidate, key: initial.key, paper: { ...candidate.paper!, metadata } };
                        }));
                    }).catch(() => {});
                    continue;
                }
                setProgress(incoming.length > 1 ? `（${index + 1}/${incoming.length}）` : '');
                try {
                    next.push(...await recognize(item));
                } catch (error) {
                    next.push({ ...item, key: uuid(), state: 'failed', reason: getImportErrorMessage(error, '文件没有读出来') });
                }
                if (!mounted.current) return;
                setRows(current => next.map(row => current.find(saved => saved.key === row.key) || row));
                if (next[0]?.pdf) setExpanded(current => current ?? next[0].key);
            }
            if (!mounted.current) return;
            setExpanded(current => next.some(row => row.key === current && row.pdf) ? current : next.find(row => row.pdf)?.key);
        } catch (error) {
            if (mounted.current) setDropError(getImportErrorMessage(error, '文件夹无法读取'));
        } finally {
            locked.current = false;
            if (mounted.current) { setReading(false); setProgress(''); }
        }
    };
    const choose = (event: ChangeEvent<HTMLInputElement>) => {
        const selection = Array.from(event.target.files || []).map(file => ({ file, path: file.webkitRelativePath || file.name }));
        event.target.value = '';
        if (selection.length) void append(selection);
    };
    const drop = (event: DragEvent) => {
        event.preventDefault();
        setDragging(false);
        if (!locked.current && !fileDisabled) void append(readDroppedFiles(event.dataTransfer));
    };
    const entries = rows.map((row, index) => {
        const repeated = isBatchRepeat(row, rows.slice(0, index));
        // After upload, retry the frozen confirmation even if a refresh already shows its result.
        const replay = !!row.confirmationStarted;
        const attachments = row.pdf ? pdfAttachments(data, row.target) : [];
        const duplicate = !!attachments.length && !repeated && row.state !== 'success' && row.state !== 'skipped';
        const skipped = repeated || row.excluded || row.state === 'skipped' || row.decision === 'skip';
        const conflict = !!row.pdf && !!row.target && pdfIdentityMatch(row.target, row.pdf) === 'conflict';
        const uncertain = !replay && !!row.pdf && !!row.target && pdfIdentityMatch(row.target, row.pdf) === 'uncertain' && !duplicate;
        const blocked = !replay && !skipped && !!row.paper && row.state !== 'success' && (
            conflict || (duplicate && (!row.decision || !row.attachmentId)) || (uncertain && !row.confirmed)
        );
        return { row, repeated, attachments, duplicate, skipped, conflict, uncertain, blocked, replay };
    });
    const duplicates = entries.filter(item => item.duplicate && !item.replay);
    const pending = entries.filter(({ row, skipped }) => row.paper && !skipped && row.state !== 'success' && row.state !== 'needs_review');
    const success = rows.filter(row => row.state === 'success').length;
    const failures = entries.filter(({ row, skipped }) => (row.state === 'failed' || row.state === 'needs_review') && !skipped).length;
    const skips = entries.filter(item => item.skipped).length;
    const finished = success === rows.length || (submitted && !pending.length);
    const changeAll = (decision: FileRow['decision']) => {
        const keys = new Set(duplicates.map(({ row }) => row.key));
        setRows(current => current.map(row => keys.has(row.key) ? { ...row, decision } : row));
    };
    const commit = async () => {
        if (locked.current || disabled || entries.some(item => item.blocked)) return;
        locked.current = true;
        onSubmitting(true);
        let imported = success;
        const revisions = new Map<string, { initial: number; updated: PaperRecord }>();
        try {
            for (const { row, skipped, replay } of entries) {
                if (!mounted.current) return;
                if (row.state === 'success' || row.state === 'skipped') continue;
                if (skipped) { patch(row.key, { state: 'skipped', reason: '已跳过' }); continue; }
                if (!row.paper || row.state === 'needs_review') continue;
                try {
                    const prior = !replay && row.target && revisions.get(row.target.id);
                    const current = prior && prior.initial === row.target?.revision ? { ...row, target: prior.updated } : row;
                    if (current.attachmentId && !current.target?.attachmentIds.includes(current.attachmentId))
                        throw new Error('所选附件已发生变化，请重新识别');
                    const confirmUpload = (documentId: string) =>
                        patch(row.key, { documentId, target: current.target, confirmationStarted: true });
                    if (current.documentId && !replay) confirmUpload(current.documentId);
                    const confirmed = current.paper && !current.paper.metadata.title.trim() && current.file
                        ? { ...current, paper: { ...current.paper, metadata: { ...current.paper.metadata,
                            title: current.file.name.replace(/\.pdf$/i, '') } } } : current;
                    const saved = await save(confirmed, confirmUpload);
                    if (!mounted.current) return;
                    if (saved) {
                        imported++;
                        if (saved.updated && row.target) revisions.set(row.target.id, { initial: row.target.revision, updated: saved.updated });
                    }
                    patch(row.key, { state: saved ? 'success' : 'skipped', reason: saved ? undefined : '库中已有此题录' });
                } catch (error) {
                    if (mounted.current) patch(row.key, { state: error instanceof PdfRevisionConflict ? 'needs_review' : 'failed', reason: getImportErrorMessage(error) });
                }
            }
            if (!mounted.current) return;
            if (imported === rows.length) {
                message.success(`${imported}篇文献已导入成功`);
                onSuccess();
            } else setSubmitted(true);
        } finally {
            locked.current = false;
            if (mounted.current) onSubmitting(false);
        }
    };
    const single = rows.length === 1 ? rows[0] : undefined;
    const selected = entries.find(item => item.row.key === expanded);
    const detailOpen = !!selected?.row.pdf;
    const singleReview = !!single && detailOpen;
    useEffect(() => onDetailOpenChange?.(detailOpen && !singleReview), [detailOpen, singleReview, onDetailOpenChange]);
    return <div className={`paper-batch-upload${dragging ? ' is-dragging' : ''}`}
        onDragEnter={event => { event.preventDefault(); setDragging(true); }}
        onDragOver={event => event.preventDefault()}
        onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node)) setDragging(false); }}
        onDrop={drop}>
        <div className="paper-batch-file-inputs">
            <input hidden type="file" ref={files} aria-label="选择文献文件" multiple disabled={fileDisabled || reading} accept={targetId ? '.pdf' : '.pdf,.bib,.ris,.csv'} onChange={choose}/>
            <input hidden type="file" ref={el => { folder.current = el; el?.setAttribute('webkitdirectory', ''); }} aria-label="选择文献文件夹" multiple disabled={fileDisabled || reading} onChange={choose}/>
        </div>
        {!rows.length && <div className="paper-batch-empty">
            <div className="paper-batch-empty-graphic" aria-hidden="true"><FilePdfOutlined /></div>
            <h3>把论文放进来</h3>
            <p>拖拽 PDF 到这里，或者从电脑选择文件</p>
            <Button type="primary" size="large" icon={<UploadOutlined aria-hidden="true"/>} disabled={fileDisabled || reading} onClick={() => files.current?.click()}>选择文件</Button>
            <div className="paper-batch-empty-secondary">
                <span>{targetId ? '支持 PDF' : '也支持 BibTeX、RIS、CSV'}</span>
                <button type="button" disabled={fileDisabled || reading} onClick={() => folder.current?.click()}><FolderOpenOutlined aria-hidden="true"/>导入文件夹</button>
            </div>
        </div>}
        {dropError && <div role="alert">{dropError}</div>}
        {!!rows.length && <>
            <div className="paper-batch-toolbar">
                <div><h3>可导入 {pending.filter(item => !item.blocked).length} 篇文献</h3><p>{reading ? `正在读取文件${progress}` : '选择论文，核对题名和作者'}</p></div>
                <div className="paper-batch-toolbar-actions">
                    <Button type="text" icon={<PlusOutlined aria-hidden="true"/>} disabled={fileDisabled || reading} onClick={() => files.current?.click()}>继续添加</Button>
                    <Button type="text" icon={<FolderOpenOutlined aria-hidden="true"/>} disabled={fileDisabled || reading} onClick={() => folder.current?.click()}>文件夹</Button>
                </div>
            </div>
            {duplicates.length > 1 && <div className="paper-batch-controls">
                <Button size="small" disabled={fileDisabled || reading} onClick={() => changeAll('replace')}>全部替换</Button>
                <Button size="small" disabled={fileDisabled || reading} onClick={() => changeAll('skip')}>全部跳过</Button>
            </div>}
            {Array.from(new Set(rows.filter(row => row.format).map(row => row.file))).map(file => {
                const group = rows.filter(row => row.file === file);
                if (!file || group.length < 2) return null;
                return <div className="paper-batch-line" key={group[0].key}>
                    <small>{group[0].path}（{group.length} 篇）</small>
                    <Button size="small" type="text" disabled={fileDisabled || reading} onClick={() => {
                        setRows(current => current.filter(row => row.file !== file));
                        setExpanded(current => group.some(row => row.key === current) ? rows.find(row => row.file !== file && row.pdf)?.key : current);
                        setSubmitted(false);
                    }}>移除文件</Button>
                </div>;
            })}
            <div className={`paper-batch-workspace${detailOpen ? ' is-expanded' : ''}${singleReview ? ' is-single' : ''}`}><div className="paper-batch-list-pane"><div className="paper-batch-list-heading"><span>待导入文件</span><span>{rows.length} 篇</span></div><ul className="paper-batch-list">
            {entries.map(({ row, repeated, conflict, uncertain, replay }) => {
                const title = row.target?.metadata.title || row.paper?.metadata.title || row.path;
                const inactive = fileDisabled || reading || row.state === 'success' || row.state === 'skipped';
                const immutable = inactive || replay;
                const open = row.key === expanded;
                const bibliographySummary = row.paper ? [row.paper.metadata.authors.join(', '), row.paper.metadata.year || '', row.paper.metadata.venue, row.paper.metadata.abstract].filter(Boolean).join(' · ') : '';
                return <li key={row.key} className={open ? 'is-current' : undefined}>
                    <div className="paper-batch-row">
                        <Checkbox aria-label={`导入 ${title}`} checked={!row.excluded} disabled={inactive} onChange={(event: { target: { checked: boolean } }) => patch(row.key, { excluded: !event.target.checked })}/>
                        <button type="button" className="paper-batch-entry" aria-label={title} aria-pressed={open} disabled={!row.paper} onClick={() => setExpanded(row.key)}>
                            <span className="paper-batch-entry-icon" aria-hidden="true">{row.format ? <FileTextOutlined/> : <FilePdfOutlined/>}</span>
                            <span className="paper-batch-entry-copy">
                                <strong>{title}</strong>
                                {!!row.paper?.metadata.authors.length && <small className="paper-batch-entry-authors">{row.paper.metadata.authors.join('、')}</small>}
                                <small className="paper-batch-entry-file" title={row.path}>{row.path}</small>
                            </span>
                            <RightOutlined className="paper-batch-entry-arrow" aria-hidden="true"/>
                        </button>
                        <Button type="text" className="paper-batch-remove" icon={<CloseOutlined aria-hidden="true"/>} aria-label={`移除 ${title}`} title="移除文件" disabled={fileDisabled || reading} onClick={() => removeRow(row.key)}/>
                    </div>
                    {!singleReview && <div className="paper-batch-row-notes">
                            {!open && conflict && <small>PDF 与当前论文身份不一致，请核对</small>}
                            {!open && uncertain && !row.confirmed && <small>请核对论文归属</small>}
                            {!open && row.paper && !row.target && !row.paper.metadata.title.trim() && <small>将使用文件名作为题名</small>}
                            {row.reason && <div role={row.state === 'failed' || row.state === 'needs_review' ? 'alert' : 'status'}>{row.reason}
                                {row.state === 'failed' && row.file && !row.documentId && (!row.paper || row.reason?.includes('重新识别')) && <Button type="link" size="small" disabled={fileDisabled || reading} onClick={() => void append([{ file: row.file, path: row.path }], row.key)}>重试识别</Button>}
                            </div>}
                            {repeated && row.state !== 'skipped' && <small>本次列表中已有相同文献，将跳过</small>}
                            {row.state === 'success' && <small>已导入</small>}
                    </div>}

                    {open && conflict && targetId && <Button disabled={immutable} onClick={() => patch(row.key, { ...selectTarget(row, data), selectedNew: true })}>作为新论文导入</Button>}
                    {open && row.format && bibliographySummary && <p>{bibliographySummary}</p>}
                </li>;
            })}
            </ul></div>
            {selected?.row.pdf && <aside className="paper-batch-detail" aria-label="当前 PDF 详情">
                <div className="paper-batch-detail-heading"><span>核对这篇论文</span>{singleReview ? <Button type="text" className="paper-batch-detail-remove" icon={<CloseOutlined aria-hidden="true"/>} aria-label="移除当前文件" title="移除文件" disabled={fileDisabled || reading} onClick={() => removeRow(selected.row.key)}/> : <small>{entries.findIndex(item => item.row.key === selected.row.key) + 1} / {rows.length}</small>}</div>
                <PdfImportReview key={selected.row.key} metadata={selected.row.pdf} draftMetadata={selected.row.paper?.metadata} file={selected.row.file}
                    target={selected.row.target} papers={data.papers}
                    candidateIds={pdfTargetCandidates(data.papers, selected.row.pdf).map(p => p.id)}
                    fixedTarget={!!targetId || !!selected.row.documentId}
                    conflict={selected.conflict} requiresConfirmation={selected.uncertain}
                    confirmed={!!selected.row.confirmed}
                    disabled={fileDisabled || reading || selected.replay || selected.row.state === 'success' || selected.row.state === 'skipped'}
                    metadataReadOnly={!!selected.row.documentId}
                    onConfirmedChange={confirmed => patch(selected.row.key, { confirmed })}
                    onTargetChange={id => patch(selected.row.key, { ...selectTarget(selected.row, data, data.papers.find(p => p.id === id)), selectedNew: !id })}
                    onMetadataChange={metadata => selected.row.paper && patch(selected.row.key, { paper: { ...selected.row.paper, metadata } })}/>
                {selected.duplicate && <div className="paper-batch-duplicate"><span>该文件已上传，是否覆盖？</span>
                        {selected.attachments.length > 1 && <Select aria-label="待替换的 PDF 附件" value={selected.row.attachmentId} placeholder="选择要替换的附件" options={selected.attachments.map(a => ({ value: a.id, label: a.name }))} disabled={fileDisabled || reading || selected.replay} onChange={(attachmentId: string) => patch(selected.row.key, { attachmentId })}/>}
                        <div className="paper-batch-controls">{(['replace', 'skip'] as const).map(decision =>
                            <Button size="small" aria-label={decision === 'replace' ? '替换' : '跳过'} key={decision} disabled={fileDisabled || reading || selected.replay} aria-pressed={selected.row.decision === decision} type={selected.row.decision === decision ? 'primary' : 'default'} onClick={() => patch(selected.row.key, { decision })}>{decision === 'replace' ? '替换' : '跳过'}</Button>)}</div>
                    </div>}
                {singleReview && selected.row.reason && <div className="paper-batch-single-status" role={selected.row.state === 'failed' || selected.row.state === 'needs_review' ? 'alert' : 'status'}>{selected.row.reason}
                    {selected.row.state === 'failed' && selected.row.file && !selected.row.documentId && (!selected.row.paper || selected.row.reason.includes('重新识别')) && <Button type="link" size="small" disabled={fileDisabled || reading} onClick={() => void append([{ file: selected.row.file, path: selected.row.path }], selected.row.key)}>重试识别</Button>}
                </div>}
            </aside>}
            </div>
            {submitted && <div role="status">导入结果：成功 {success} 篇，失败 {failures} 项，跳过 {skips} 项</div>}
            <div className="paper-batch-footer"><div className="paper-batch-selection-count">已选择 <strong>{entries.filter(item => !item.row.excluded && item.row.state !== 'skipped').length}</strong> / {rows.length} 篇</div><div className="paper-library-modal-actions"><Button type="primary" loading={fileDisabled} disabled={disabled || entries.some(item => item.blocked) || finished}
                onClick={() => void commit()}>{single?.target ? '添加 PDF' : pending.length ? '加入论文库' : '确认导入'}</Button></div>
            </div>
        </>}
    </div>;
}
