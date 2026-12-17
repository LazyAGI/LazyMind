import { useEffect, useRef, useState, type ChangeEvent, type DragEvent } from 'react';
import { Button, Checkbox, Select, message } from 'antd';
import { CloseOutlined, FilePdfOutlined, FileTextOutlined, FolderOpenOutlined, PlusOutlined, RightOutlined, UploadOutlined } from '@ant-design/icons';
import { v4 as uuid } from 'uuid';
import { getImportErrorMessage } from '../utils/importError';
import { pdfIdentityMatch } from './pdfAssociation';
import { createPaperRecord, type PaperLibraryData, type PaperRecord } from './model';
import { duplicateOf } from './model';
import { PdfRevisionConflict, pdfAttachments, readDroppedFiles, selectTarget, type FileRow, type FileSelection } from './batchPaperFiles';
import PdfImportReview from './PdfImportReview';
import './BatchPaperUpload.scss';

interface Props {
    initialRow?: FileRow;
    saveOnly?: boolean;
    onSaveOnlyChange?: (value:boolean) => void;
    data: PaperLibraryData;
    disabled: boolean;
    fileDisabled: boolean;
    targetId: string | null;
    folderId?: string | null;
    recognize: (selection: FileSelection) => Promise<FileRow[]>;
    save: (row: FileRow, uploaded: (documentId: string) => void, batchGroupId: string) => Promise<false | { updated?: PaperRecord }>;
    onSubmitting: (submitting: boolean) => void;
    onSuccess: () => void;
    onDetailOpenChange?: (open: boolean) => void;
}

const batchRepeatReason = '本批重复';
const existingReason = '库中已有此题录';

function isBatchRepeat(row: FileRow, previous: FileRow[]) {
    return previous.some(other => !other.excluded && other.state !== 'skipped' && other.decision !== 'skip' && (
        (row.hash && row.hash === other.hash) ||
        (row.paper && other.paper && row.format && other.format && duplicateOf([other.paper], row.paper))
    ));
}

export default function BatchPaperUpload({ initialRow, saveOnly, onSaveOnlyChange, data, disabled, fileDisabled, targetId, folderId = null, recognize, save, onSubmitting, onSuccess, onDetailOpenChange }: Props) {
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
    const submittingKeys = useRef(new Set<string>());
    const [submitting, setSubmitting] = useState(false);
    const mounted = useRef(true);
    const batchGroupId = useRef(uuid());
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
        if (!remaining.length) setSubmitted(false);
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
                    paper.metadata.titleSource = 'filename';
                    paper.metadata.authorsSource = 'missing';
                    const target = targetId ? data.papers.find(existing => existing.id === targetId) : undefined;
                    const initial = selectTarget({
                        ...item, key: uuid(), state: 'ready' as const, paper: { ...paper, folderId },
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
                            if (existing.key !== initial.key || existing.state !== 'ready' || submittingKeys.current.has(existing.key)) return existing;
                            if (!existing.paper || !candidate.paper) return existing;
                            const draft = existing.paper.metadata;
                            const recognized = candidate.paper.metadata;
                            const titleEdited = draft.titleSource === 'manual';
                            const authorsEdited = draft.authorsSource === 'manual';
                            const metadata = {
                                ...recognized,
                                title: titleEdited ? draft.title : recognized.title,
                                titleSource: titleEdited ? draft.titleSource : recognized.titleSource,
                                authors: authorsEdited ? draft.authors : recognized.authors,
                                authorsSource: authorsEdited ? draft.authorsSource : recognized.authorsSource,
                            };
                            return { ...candidate, key: initial.key, excluded: existing.excluded,
                                paper: { ...candidate.paper, folderId: existing.paper.folderId, metadata } };
                        }));
                    }).catch(error => {
                        if (mounted.current && error?.name === 'InvalidPDFException') {
                            setRows(current => current.map(row => row.key === initial.key && row.state === 'ready' && !submittingKeys.current.has(row.key)
                                ? { ...row, paper: undefined, pdf: undefined, state: 'failed', reason: 'PDF 文件无效或已损坏' } : row));
                        }
                    });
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
        // Once skipped, the receipt must not change when a sibling succeeds,
        // fails, is removed or arrives in a refreshed library snapshot.
        const repeated = row.state === 'skipped' ? row.reason === batchRepeatReason :
            row.state !== 'success' && !row.excluded && !row.confirmationStarted && isBatchRepeat(row, rows.slice(0, index));
        // After upload, retry the frozen confirmation even if a refresh already shows its result.
        const replay = !!row.confirmationStarted;
        const attachments = row.pdf ? pdfAttachments(data, row.target) : [];
        const duplicate = !!attachments.length && !repeated && row.state !== 'success' && row.state !== 'skipped';
        const skipped = repeated || row.excluded || row.state === 'skipped' || row.decision === 'skip' || (duplicate && row.decision !== 'replace' && !replay);
        const conflict = !!row.pdf && !!row.target && pdfIdentityMatch(row.target, row.pdf) === 'conflict';
        const uncertain = !skipped && !replay && !!row.pdf && !!row.target && pdfIdentityMatch(row.target, row.pdf) === 'uncertain' && !duplicate;
        const blocked = !replay && !row.excluded && !!row.paper && row.state !== 'success' && row.state !== 'skipped' && (
            (conflict && (!!targetId || !skipped)) || (!skipped && ((duplicate && row.decision === 'replace' && !row.attachmentId) || (uncertain && !row.confirmed)))
        );
        return { row, repeated, attachments, duplicate, skipped, conflict, uncertain, blocked, replay };
    });
    const pending = entries.filter(({ row, skipped }) => row.paper && !skipped && row.state !== 'success' && row.state !== 'needs_review');
    const success = rows.filter(row => row.state === 'success').length;
    const failures = entries.filter(({ row, skipped }) => (row.state === 'failed' || row.state === 'needs_review') && !skipped).length;
    const skips = entries.filter(item => item.skipped).length;
    const completed = submitted && !!rows.length && !submitting && !reading && rows.every(row => row.state === 'success' || row.state === 'skipped');
    const resultText = (completed: number, failed: number, skipped: number) => `成功 ${completed} 篇 · 失败 ${failed} 项 · 跳过 ${skipped} 项`;
    const commit = async () => {
        if (locked.current || disabled || fileDisabled || completed || entries.some(item => item.blocked)) return;
        locked.current = true;
        submittingKeys.current = new Set(pending.map(({ row }) => row.key));
        setSubmitting(true);
        onSubmitting(true);
        let imported = success;
        let failed = failures - pending.filter(({ row }) => row.state === 'failed').length;
        let skippedCount = skips;
        const revisions = new Map<string, { initial: number; updated: PaperRecord }>();
        try {
            for (const { row, skipped, repeated, replay } of entries) {
                if (!mounted.current) return;
                if (row.state === 'success' || row.state === 'skipped') continue;
                if (skipped) {
                    patch(row.key, { state: 'skipped', reason: row.excluded ? '已取消选择' : repeated ? batchRepeatReason : existingReason });
                    continue;
                }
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
                            title: current.file.name.replace(/\.pdf$/i, ''), titleSource: 'filename' as const } } } : current;
                    const saved = await save(confirmed, confirmUpload, batchGroupId.current);
                    if (!mounted.current) return;
                    if (saved) {
                        imported++;
                        if (saved.updated && row.target) revisions.set(row.target.id, { initial: row.target.revision, updated: saved.updated });
                    }
                    if (!saved) skippedCount++;
                    patch(row.key, { state: saved ? 'success' : 'skipped', reason: saved ? undefined : existingReason });
                } catch (error) {
                    failed++;
                    if (mounted.current) patch(row.key, { state: error instanceof PdfRevisionConflict ? 'needs_review' : 'failed', reason: getImportErrorMessage(error) });
                }
            }
            if (!mounted.current) return;
            if (!failed && !skippedCount) {
                message.success(`${imported}篇文献已导入成功`);
                onSuccess();
            } else setSubmitted(true);
        } finally {
            locked.current = false;
            submittingKeys.current.clear();
            if (mounted.current) { setSubmitting(false); onSubmitting(false); }
        }
    };
    const single = rows.length === 1 ? rows[0] : undefined;
    const selected = entries.find(item => item.row.key === expanded);
    const detailOpen = !completed && !!selected?.row.pdf;
    const singleReview = !!single && detailOpen;
    useEffect(() => onDetailOpenChange?.(detailOpen && !singleReview), [detailOpen, singleReview, onDetailOpenChange]);
    if (completed) {
        return <div className="paper-batch-upload" onDragOver={event => event.preventDefault()} onDrop={event => event.preventDefault()}>
            <div className="paper-batch-toolbar">
                <div><h3>导入完成</h3><p role="status">{resultText(success, failures, skips)}</p></div>
            </div>
            <div className="paper-batch-workspace">
                <div className="paper-batch-list-pane">
                    <div className="paper-batch-list-heading"><span>导入结果</span><span>{rows.length} 项</span></div>
                    <ul className="paper-batch-list">
                        {rows.map(row => {
                            const title = row.target?.metadata.title || row.paper?.metadata.title || row.path;
                            const skipped = row.state === 'skipped';
                            return <li key={row.key} className={skipped ? 'is-duplicate' : undefined}>
                                <div className="paper-batch-entry-copy">
                                    <strong title={title}>{title}</strong>
                                    {row.path !== title && <small className="paper-batch-entry-file" title={row.path}>{row.path}</small>}
                                    {skipped ? <small className="paper-batch-entry-status">{row.reason ? row.reason + ' · ' : ''}已跳过</small>
                                        : <small>{row.decision === 'replace' ? '已替换 PDF' : '已导入'}</small>}
                                </div>
                            </li>;
                        })}
                    </ul>
                </div>
            </div>
            <div className="paper-batch-footer">
                <div className="paper-batch-selection-count">{success ? '可在论文库中查看已导入的论文' : '本次未新增论文'}</div>
                <Button type="primary" htmlType="button" aria-label="完成" onClick={onSuccess}>完成</Button>
            </div>
        </div>;
    }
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
            {Array.from(new Set(rows.filter(row => row.format).map(row => row.file))).map(file => {
                const group = rows.filter(row => row.file === file);
                if (!file || group.length < 2) return null;
                return <div className="paper-batch-line" key={group[0].key}>
                    <small>{group[0].path}（{group.length} 篇）</small>
                    <Button size="small" type="text" disabled={fileDisabled || reading} onClick={() => {
                        setRows(current => current.filter(row => row.file !== file));
                        setExpanded(current => group.some(row => row.key === current) ? rows.find(row => row.file !== file && row.pdf)?.key : current);
                        if (group.length === rows.length) setSubmitted(false);
                    }}>移除文件</Button>
                </div>;
            })}
            <div className={`paper-batch-workspace${detailOpen ? ' is-expanded' : ''}${singleReview ? ' is-single' : ''}`}><div className="paper-batch-list-pane"><div className="paper-batch-list-heading"><span>待导入文件</span><span>{rows.length} 篇</span></div><ul className="paper-batch-list">
            {entries.map(({ row, repeated, duplicate, skipped, conflict, uncertain }) => {
                const title = row.target?.metadata.title || row.paper?.metadata.title || row.path;
                const inactive = fileDisabled || reading || row.state === 'success' || row.state === 'skipped';
                const open = row.key === expanded;
                const duplicateStatus = duplicate || repeated || (row.state === 'skipped' && (row.reason === existingReason || row.reason?.includes('文献详情')));
                const bibliographySummary = row.paper ? [row.paper.metadata.authors.join(', '), row.paper.metadata.year || '', row.paper.metadata.venue, row.paper.metadata.abstract].filter(Boolean).join(' · ') : '';
                return <li key={row.key} className={[open && 'is-current', duplicateStatus && 'is-duplicate'].filter(Boolean).join(' ')}>
                    <div className="paper-batch-row">
                        <Checkbox aria-label={`导入 ${title}`} checked={!skipped} disabled={inactive || duplicate && row.decision !== 'replace' || repeated} onChange={(event: { target: { checked: boolean } }) => patch(row.key, { excluded: !event.target.checked })}/>
                        <button type="button" className="paper-batch-entry" aria-label={title} aria-pressed={open} disabled={!row.paper} onClick={() => setExpanded(row.key)}>
                            <span className="paper-batch-entry-icon" aria-hidden="true">{row.format ? <FileTextOutlined/> : <FilePdfOutlined/>}</span>
                            <span className="paper-batch-entry-copy">
                                <strong>{title}</strong>
                                {duplicateStatus && <small className="paper-batch-entry-status">{repeated ? batchRepeatReason : '库中已有'} · {row.state === 'skipped' ? '已跳过' : !repeated && row.decision === 'replace' ? '将替换' : '将跳过'}</small>}
                                {!!row.paper?.metadata.authors.length && <small className="paper-batch-entry-authors">{row.paper.metadata.authors.join('、')}</small>}
                                <small className="paper-batch-entry-file" title={row.path}>{row.path}</small>
                            </span>
                            <RightOutlined className="paper-batch-entry-arrow" aria-hidden="true"/>
                        </button>
                        <Button type="text" className="paper-batch-remove" icon={<CloseOutlined aria-hidden="true"/>} aria-label={`移除 ${title}`} title="移除文件" disabled={fileDisabled || reading} onClick={() => removeRow(row.key)}/>
                    </div>
                    {!singleReview && <div className="paper-batch-row-notes">
                            {!open && conflict && (targetId || !skipped) && <small>PDF 与当前论文身份不一致，请核对</small>}
                            {!open && uncertain && !row.confirmed && <small>请核对论文归属</small>}
                            {!open && row.paper && !row.target && !row.paper.metadata.title.trim() && <small>将使用文件名作为题名</small>}
                            {row.reason && !(row.state === 'skipped' && (row.reason === batchRepeatReason || row.reason === existingReason)) && <div role={row.state === 'failed' || row.state === 'needs_review' ? 'alert' : 'status'}>{row.reason}
                                {row.state === 'failed' && row.file && !row.documentId && (!row.paper || row.reason?.includes('重新识别')) && <Button type="link" size="small" disabled={fileDisabled || reading} onClick={() => void append([{ file: row.file, path: row.path }], row.key)}>重试识别</Button>}
                            </div>}
                            {row.state === 'success' && <small>已导入</small>}
                    </div>}

                    {open && row.format && bibliographySummary && <p>{bibliographySummary}</p>}
                </li>;
            })}
            </ul></div>
            {selected?.row.pdf && <aside className="paper-batch-detail" aria-label="当前 PDF 详情">
                <div className="paper-batch-detail-heading"><span>核对这篇论文</span>{singleReview ? <Button type="text" className="paper-batch-detail-remove" icon={<CloseOutlined aria-hidden="true"/>} aria-label="移除当前文件" title="移除文件" disabled={fileDisabled || reading} onClick={() => removeRow(selected.row.key)}/> : <small>{entries.findIndex(item => item.row.key === selected.row.key) + 1} / {rows.length}</small>}</div>
                <PdfImportReview key={selected.row.key} metadata={selected.row.pdf} draftMetadata={selected.row.paper?.metadata} file={selected.row.file}
                    target={selected.row.target}
                    conflict={selected.conflict && (!!targetId || !selected.skipped)} requiresConfirmation={selected.uncertain}
                    confirmed={!!selected.row.confirmed}
                    disabled={fileDisabled || reading || selected.replay || selected.row.state === 'success' || selected.row.state === 'skipped'}
                    metadataReadOnly={!!selected.row.documentId}
                    onConfirmedChange={confirmed => patch(selected.row.key, { confirmed })}
                    onMetadataChange={metadata => selected.row.paper && patch(selected.row.key, { paper: { ...selected.row.paper, metadata } })}/>
                {selected.duplicate && <div className="paper-batch-duplicate">
                        <div><strong>{selected.row.decision === 'replace' ? '准备替换已有 PDF' : '这份 PDF 已存在'}</strong><span>{selected.row.decision === 'replace' ? '确认要更新的附件，然后继续导入。' : '导入时会自动跳过，不影响其他论文。'}</span></div>
                        {selected.attachments.length > 1 && selected.row.decision === 'replace' && <Select aria-label="待替换的 PDF 附件" value={selected.row.attachmentId} placeholder="选择要替换的附件" options={selected.attachments.map(a => ({ value: a.id, label: a.name }))} disabled={fileDisabled || reading || selected.replay} onChange={(attachmentId: string) => patch(selected.row.key, { attachmentId })}/>}
                        <Button type="link" aria-label={selected.row.decision === 'replace' ? '跳过' : '替换'} disabled={fileDisabled || reading || selected.replay} onClick={() => patch(selected.row.key, { decision: selected.row.decision === 'replace' ? 'skip' : 'replace' })}>{selected.row.decision === 'replace' ? '仍然跳过' : '替换此附件'}</Button>
                    </div>}
                {singleReview && selected.row.reason && <div className="paper-batch-single-status" role={selected.row.state === 'failed' || selected.row.state === 'needs_review' ? 'alert' : 'status'}>{selected.row.reason}
                    {selected.row.state === 'failed' && selected.row.file && !selected.row.documentId && (!selected.row.paper || selected.row.reason.includes('重新识别')) && <Button type="link" size="small" disabled={fileDisabled || reading} onClick={() => void append([{ file: selected.row.file, path: selected.row.path }], selected.row.key)}>重试识别</Button>}
                </div>}
            </aside>}
            </div>
            {onSaveOnlyChange && rows.some(row => row.format) && <Checkbox disabled={submitted || submitting} checked={saveOnly}
                onChange={(event: { target: { checked: boolean } }) => onSaveOnlyChange(event.target.checked)}>题录文件仅保存题录，不自动补全或下载 PDF</Checkbox>}
            <div className="paper-batch-footer"><div className="paper-batch-selection-count">{submitting ? <span role="status">正在导入 · {resultText(success, failures, skips)}</span> : submitted ? <span role="status">{resultText(success, failures, skips)}</span> : <>已选择 <strong>{entries.filter(item => !item.skipped && item.row.state !== 'success').length}</strong> / {rows.length} 篇</>}</div><div className="paper-library-modal-actions"><Button type="primary" loading={fileDisabled} disabled={disabled || reading || submitting || success === rows.length || entries.some(item => item.blocked) || (submitted && !pending.length)}
                onClick={() => void commit()}>{single?.target ? '添加 PDF' : '加入论文库'}</Button></div>
            </div>
        </>}
    </div>;
}
