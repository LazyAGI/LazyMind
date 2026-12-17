import { citationArxiv } from "./paperVersion";
import { CopyPaperNote, type NoteScope } from './PaperNoteExport';
import { noteEntry, noteOrigin, uniqueIndex } from './noteExport';
import { resolvePrimaryPdf } from './libraryDocuments';
import PaperGuideText from '../components/PaperGuide/PaperGuideText';
import { externalLinkProps } from '@/runtime/externalNavigation';
import ExternalLink from '@/components/ExternalLink';
import DocumentPdfParseStatus from './DocumentPdfParseStatus';
import type { PdfIRState } from '../api/pdfIR';
import PaperAuthors from './PaperAuthors';
import {v4 as uuidv4} from 'uuid';
import { useEffect, useMemo, useRef, useState, type ChangeEvent, type ReactNode } from 'react';
import { Alert, Button, Dropdown, Input, message, Modal, Select, Tabs, Tag, Tooltip } from 'antd';
import { EditOutlined, ArrowLeftOutlined, CheckCircleOutlined, CloseOutlined, ClockCircleOutlined, DownOutlined, EllipsisOutlined, ExclamationCircleOutlined, FilePdfOutlined, InfoCircleOutlined, LoadingOutlined, PlusOutlined, PushpinOutlined, ReadOutlined } from '@ant-design/icons';
import type { PaperLibraryData, PaperRecord, Attachment } from './libraryModel';
import { readingSummary } from './libraryModel';
import { paperMatchText, type PaperMatch, getPaperTags, paperImportMethodName, paperSourceProviderLabels, safePaperUrl, sourceLabel, statusLabel, type PaperEdits } from './model';
import type { PdfViewPosition } from '@/components/ui/RenderPdf';
import { recognizeAttachment } from './attachmentPdf';
import { getBibliographyCompletion, retryBibliographyCompletion, type BibliographyCompletionState } from '../api/academicReferences';
import type { PaperMetadata } from './model';
import PaperAttachmentPreview from './PaperAttachmentPreview';
import type { DocumentAcademic } from '../api/paperWorkflows';
import PaperMetadataForm from '../components/PaperTasks/PaperMetadataForm';
import { isStoredPdfAttachment } from './paperFilters';
import PaperRelations from './PaperRelations';
import type { PaperNotification } from './usePaperNotifications';
import './PaperDetailDrawer.scss';
export type PaperDetailTab = 'overview' | 'attachments' | 'notes' | 'annotations' | 'relations';
interface Props {
    noteScope?: NoteScope;
    datasetId: string;
    paper: PaperRecord;
    data: PaperLibraryData;
    initialTab?: PaperDetailTab;
    searchMatch?: PaperMatch;
    initialEditing?: boolean;
    mode?: 'drawer' | 'page';
    importanceControl?: ReactNode;
    onStatusChange?: (status: PaperRecord['status']) => Promise<void>;
    onSetPrimaryAttachment?: (attachment: Attachment) => Promise<void>;
    academic?: DocumentAcademic;
    onClose: () => void;
    onAddNote: (id:string,content:string)=>Promise<void>;
    disabled?: boolean;
    personalDisabled?: boolean;
    onOpenAttachment?: (documentId: string) => void;
    onOpenPaper?: (id: string) => void;
    onEdit?: () => void;
    onSave?: (edits: PaperEdits) => Promise<boolean>;
    editError?: string | null;
    onRetryIdentification?: () => Promise<void>;
    onBibliographyUpdated?: () => void;
    onReparse?: (document: string, force: boolean) => Promise<PdfIRState>;
    reparseDisabledReason?: (document: string) => string | undefined;
    onAddPdf?: () => void;
    onDetachAttachment?: (attachment: Attachment) => Promise<void>;
    onNotification?: (notice: PaperNotification) => void;
    onNotificationResolved?: (id: string) => void;
}
function sourceName(attachment?: Attachment) {
    if (!attachment)
        return '未记录';
    if (attachment.importMethod === 'upload' || attachment.sourceProvider === 'upload')
        return '本地文件';
    if (attachment.sourceProvider === 'arxiv')
        return 'arXiv';
    const url = safePaperUrl(attachment.sourceUrl);
    if (url)
        return new URL(url).hostname;
    return '未记录';
}
export default function PaperDetailDrawer({ noteScope, datasetId, paper, data, searchMatch, initialTab = 'overview', initialEditing = false, mode = 'drawer', importanceControl, onStatusChange, onSetPrimaryAttachment, academic, onClose, onAddNote, onOpenAttachment, onOpenPaper, onEdit, onSave, editError, onRetryIdentification, onBibliographyUpdated, onReparse, reparseDisabledReason, onAddPdf, onDetachAttachment, onNotification, onNotificationResolved, disabled = false, personalDisabled = disabled }: Props) {
    const [tab, setTab] = useState<PaperDetailTab>(initialEditing ? 'overview' : initialTab);
    const [editing, setEditing] = useState(initialEditing);
    const [recognized, setRecognized] = useState<PaperMetadata>();
    const [recognizing, setRecognizing] = useState(false);
    const [bibliography, setBibliography] = useState<BibliographyCompletionState>();
    const refreshedBibliography = useRef(false);
    const bibliographyUpdated = useRef(onBibliographyUpdated);
    bibliographyUpdated.current = onBibliographyUpdated;
    useEffect(() => {
        let active = true;
        const load = () => { void getBibliographyCompletion(datasetId, paper.id).then(state => {
            if (!active) return;
            setBibliography(state);
            if ((state.status === 'succeeded' || state.status === 'incomplete') && !refreshedBibliography.current) {
                refreshedBibliography.current = true;
                bibliographyUpdated.current?.();
            }
        }).catch(() => {}); };
        load();
        const timer = window.setInterval(load, 5000);
        return () => { active = false; window.clearInterval(timer); };
    }, [datasetId, paper.id]);
    const [messageApi, messageHolder] = message.useMessage();
    const [note, setNote] = useState('');
 const noteDraft=useRef<{id:string;content:string}|null>(null);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const savingRef = useRef(false);
    const [selectedAttachmentId, setSelectedAttachmentId] = useState<string | null>(null);
    const [positions, setPositions] = useState<Record<string, PdfViewPosition>>({});
    const current = data.papers.find((item) => item.id === paper.id) || paper;
    const draftMetadata = recognized || current.metadata;
    const notes = useMemo(() => {
        const ids = new Set(current.noteIds);
        return data.notes.filter(item => item.paperId === current.id && ids.has(item.id));
    }, [data.notes, current.noteIds, current.id]);
    const drawerRef = useRef<HTMLElement>(null);
    useEffect(() => {
        if (mode !== 'drawer') return;
        const trigger = document.activeElement;
        drawerRef.current?.focus({ preventScroll: true });
        return () => {
            if (trigger instanceof HTMLElement && trigger.isConnected) trigger.focus({ preventScroll: true });
        };
    }, [mode]);
    const matchRef = useRef<HTMLElement>(null);
    useEffect(() => {
        if (!searchMatch) return;
        const frame = requestAnimationFrame(() => matchRef.current?.scrollIntoView?.({ block: 'center' }));
        return () => cancelAnimationFrame(frame);
    }, [searchMatch]);
    const highlight = (text: string, source: PaperMatch['source'], noteId?: string) => {
        const display = (value: string) => source === 'abstract' && value.includes('$')
            ? <PaperGuideText text={value} mapSource={false} /> : value;
        if (searchMatch?.source !== source || searchMatch.noteId !== noteId) return display(text);
        const part = paperMatchText(text, searchMatch.term);
        return part ? <>{display(part.before)}<mark className="paper-content-highlight" ref={matchRef}>{part.hit}</mark>{display(part.after)}</> : display(text);
    };
    const attached = data.attachments.filter((item) => item.paperId === current.id && current.attachmentIds.includes(item.id));
    const attachments = attached.filter(item => item.available !== false);
    // Resolve historical anchors only by their original attachment. A replacement
    // primary or a similarly named PDF must never inherit the old page number.
    const noteAttachments = useMemo(() => {
        const linked = new Set(current.attachmentIds);
        return uniqueIndex(data.attachments.filter(item => linked.has(item.id)));
    }, [current.attachmentIds, data.attachments]);
    const pdfs = attachments.filter(isStoredPdfAttachment);
    const summary = { ...readingSummary(data, current.id), attachments: attachments.length };
    const {primary:primaryPdf, unavailablePrimary} = resolvePrimaryPdf(attached);
    const primary = primaryPdf || unavailablePrimary || attachments[0];
    const selectedAttachment = attachments.find(item => item.id === selectedAttachmentId) || primaryPdf || attachments[0];
    const sourceUrl = safePaperUrl(current.sourceUrl);
    const attachmentSourceUrl = safePaperUrl(primary?.sourceUrl);
    const { titleSource, authorsSource } = current.metadata;
    const hasFieldSources = !!(titleSource || authorsSource);
    const sourceNames = { filename: '文件名暂填', missing: '待补全', pdf: 'PDF 识别', manual: '人工编辑' };
    const identifyStatus = academic?.state.manual ? '已手动确认' : ({ pending: '待识别', processing: '识别中', succeeded: '识别成功', failed: '识别失败' }[academic?.state.status || ''] || '未记录');
    const readButton = <Tooltip title={unavailablePrimary ? '主 PDF 暂不可用' : !primaryPdf ? '请先在附件中添加 PDF' : undefined}><Button type="primary" aria-label="阅读 PDF" icon={<ReadOutlined aria-hidden />} disabled={!primaryPdf} href={primaryPdf?.contentRef && !onOpenAttachment ? `/lib/knowledge/knowledge/${encodeURIComponent(datasetId)}/${encodeURIComponent(primaryPdf.contentRef)}` : undefined} onClick={primaryPdf?.contentRef && onOpenAttachment ? () => onOpenAttachment(primaryPdf.contentRef!) : undefined}>阅读 PDF</Button></Tooltip>;
    const run = async (action: () => Promise<void>, fallback: string, personal = false) => {
        if ((personal ? personalDisabled : disabled) || savingRef.current)
            return;
        savingRef.current = true;
        setSaving(true);
        setError(null);
        try {
            await action();
        }
        catch (failure) {
            setError(onNotification ? '操作尚未完成，已保留当前内容；请重试或查看通知。' : failure instanceof Error ? failure.message : fallback);
        }
        finally {
            savingRef.current = false;
            setSaving(false);
        }
    };
    const changeTab = (next: PaperDetailTab) => {
        if (editing) {
            void messageApi.warning({ key: 'paper-metadata-editing', content: '请先保存题录或取消编辑，再切换标签页。' });
            return;
        }
        if (!saving)
            setTab(next);
    };
    const addNote = () => {
        if (!note.trim())
            return;
        if(!noteDraft.current||noteDraft.current.content!==note.trim())noteDraft.current={id:uuidv4(),content:note.trim()};
        const draft=noteDraft.current;
        return run(async()=>{await onAddNote(draft.id,draft.content);noteDraft.current=null;setNote('');
        }, '笔记保存失败，请重试');
    };
    const attachmentLabel = (item: Attachment) => item.name + (item.sourceVersion && !item.name.toLowerCase().includes(item.sourceVersion.toLowerCase()) ? ` · ${item.sourceVersion}` : '');
    return <div className={mode === 'drawer' ? 'paper-detail-mask' : 'paper-detail-page'} onClick={(event) => { if (mode === 'drawer' && event.target === event.currentTarget && !saving)
        onClose(); }}>
    {messageHolder}
    <section ref={drawerRef} tabIndex={-1} onKeyDown={event => {
        if (mode === 'drawer' && event.key === 'Escape' && !event.defaultPrevented && !event.nativeEvent.isComposing && !saving && !editing && !note.trim()) {
            event.stopPropagation();
            onClose();
        }
    }} className={mode === 'drawer' ? 'paper-detail-drawer' : 'paper-detail-content'} role={mode === 'drawer' ? 'dialog' : 'region'} aria-modal={mode === 'drawer' ? true : undefined} aria-label="文献详情">
      <div className="paper-detail-toolbar">
          {mode === 'page' ? <Button type="text" icon={<ArrowLeftOutlined />} disabled={saving} onClick={onClose}>返回目录</Button> : <span className="paper-detail-kicker">文献档案</span>}
          <div className="paper-detail-head-actions">
            {mode === 'drawer' && <Button type="text" aria-label="关闭" icon={<CloseOutlined />} disabled={saving || (editing && disabled)} onClick={onClose}/>}
          </div>
        </div>
      <header className="paper-detail-head">
        <div className="paper-detail-title"><h2>{current.metadata.title}</h2>{importanceControl}</div>
        <p className="paper-detail-authors"><PaperAuthors authors={current.metadata.authors} empty="作者待补全" /></p>
        <p className="paper-detail-publication">{current.metadata.venue} {current.metadata.year || ''}</p>
        <div className="paper-detail-actions">
          {readButton}
          {onAddPdf && <Button icon={<PlusOutlined aria-hidden="true"/>} disabled={disabled || saving || editing} onClick={onAddPdf}>添加 PDF</Button>}
          {onStatusChange ? <Select<PaperRecord['status']>
            className="paper-detail-reading-status"
            aria-label="论文阅读状态"
            value={current.status}
            disabled={personalDisabled || saving}
            options={Object.entries(statusLabel).map(([value, label]) => ({ value, label }))}
            onChange={(status: PaperRecord['status']) => void run(() => onStatusChange(status), '阅读状态保存失败', true)}
          /> : <Tag>{statusLabel[current.status]}</Tag>}
          {onSave && <Button type="text" disabled={disabled || saving} onClick={() => {
            if (editing) {
                setEditing(false);
                return;
            }
            setRecognized(undefined);
            onEdit?.();
            setTab('overview');
            setEditing(true);
          }}>{editing ? '取消编辑' : '编辑题录'}</Button>}
        </div>
      </header>
      {unavailablePrimary && <p className="paper-detail-read-hint"><InfoCircleOutlined /><span>主 PDF 暂不可用（{unavailablePrimary.name}）。<button type="button" className="paper-detail-tab-link" disabled={saving || editing} onClick={() => changeTab('attachments')}>查看附件</button>{onSetPrimaryAttachment && !disabled && pdfs.length > 0 ? '，核对版本后可另设主附件。' : '，请检查原文件。'}</span></p>}
      {!unavailablePrimary && !pdfs.length && <p className="paper-detail-read-hint"><InfoCircleOutlined /><span>当前只有题录，可添加本地 PDF 或查看<button type="button" className="paper-detail-tab-link" disabled={saving || editing} onClick={() => changeTab('attachments')}>附件</button></span></p>}
      {error && (onNotification ? <p className="paper-detail-error" role="status">{error}</p> : <Alert className="paper-detail-error" type="error" showIcon message="操作未完成" description={error}/>)}
      {current.associationConflict && <Alert type="warning" showIcon message="附件归属待核对" description={current.associationConflict}/>}
      <Tabs activeKey={tab} onChange={(next: string) => changeTab(next as PaperDetailTab)} items={[
            { key: 'overview', label: '概览', children: <div className="paper-detail-section">
          <div className="paper-detail-section-head">
            <div className="paper-detail-info-heading"><h3>论文信息</h3>{onSave && !editing && <Tooltip title="编辑文献信息"><Button className="paper-detail-edit" type="text" size="small" aria-label="编辑文献信息" icon={<EditOutlined />} disabled={disabled || saving} onClick={() => { setRecognized(undefined); onEdit?.(); setEditing(true); }} /></Tooltip>}</div>
            <div className="paper-detail-identification">
              {primaryPdf && onSave && !editing && <Button size="small" loading={recognizing} disabled={disabled || saving} onClick={async () => {
                if (savingRef.current) return;
                savingRef.current = true;
                setSaving(true);
                setRecognizing(true);
                onEdit?.();
                try {
                    const { metadata: found } = await recognizeAttachment(datasetId, primaryPdf);
                    if (!(found.title || found.authors.length || found.year || found.venue || found.abstract)) {
                        void messageApi.warning('未能从 PDF 正文确认题录，可手动补全。');
                        return;
                    }
                    setRecognized({ ...current.metadata,
                        title: found.title || current.metadata.title,
                        authors: found.authors.length ? found.authors : current.metadata.authors,
                        year: found.year || current.metadata.year,
                        venue: found.venue || current.metadata.venue,
                        abstract: found.abstract || current.metadata.abstract,
                    });
                    setEditing(true);
                } catch (error) {
                    void messageApi.error(error instanceof Error ? error.message : '题录识别失败，请重试');
                } finally {
                    savingRef.current = false;
                    setSaving(false);
                    setRecognizing(false);
                }
              }}>从 PDF 重新识别</Button>}
              {academic && !hasFieldSources && <span className={academic.state.status === 'failed' && !academic.state.manual ? 'paper-detail-status-failed' : undefined} role="status" aria-label="论文信息自动识别">{identifyStatus}</span>}
              {academic?.state.status === 'failed' && onRetryIdentification && <Button size="small" aria-label="重试自动识别" disabled={disabled || saving || editing} loading={saving} onClick={() => void run(onRetryIdentification, '自动识别重试失败，请稍后重试')}>重试自动识别</Button>}
            </div>
          </div>
          {primaryPdf && bibliography && <div className={`paper-detail-bibliography paper-detail-bibliography--${bibliography.status}`} role="status" aria-label="补充完整题录">
            <span className="paper-detail-bibliography-icon" aria-hidden="true">{{ idle: <ClockCircleOutlined />, pending: <ClockCircleOutlined />, running: <LoadingOutlined spin />, succeeded: <CheckCircleOutlined />, failed: <ExclamationCircleOutlined />, incomplete: <InfoCircleOutlined /> }[bibliography.status]}</span>
            <div className="paper-detail-bibliography-copy">
              <strong>{{ idle: '等待补全题录', pending: '等待补全题录', running: '正在补全题录', succeeded: '题录已补全', failed: '补全未完成', incomplete: '题录已部分补全' }[bibliography.status]}</strong>
              <span>{bibliography.status === 'failed' ? bibliography.error || '在线检索或 PDF 提取未完成，已保存的文献不受影响。' : bibliography.status === 'incomplete' ? '已保留识别到的信息；缺少的内容可稍后重试。' : bibliography.status === 'succeeded' ? '已自动补充可确认的信息。' : '后台查找公开题录并提取 PDF 信息，不影响阅读。'}</span>
            </div>
            {(bibliography.status === 'idle' || bibliography.status === 'failed' || bibliography.status === 'incomplete') && <Button type="text" size="small" className="paper-detail-bibliography-retry" disabled={disabled || saving}
              onClick={() => void run(async () => { const state = await retryBibliographyCompletion(datasetId, paper.id); setBibliography(state); if (state.status === 'succeeded' || state.status === 'incomplete') { refreshedBibliography.current = true; bibliographyUpdated.current?.(); } else { refreshedBibliography.current = false; } }, '补充完整题录重试失败')}>重新补全题录</Button>}
          </div>}
          {editing ? <>
            {editError && (onNotification ? <p role="status">{editError}</p> : <Alert type="error" showIcon message="文献信息尚未保存" description={editError}/>)}
            {recognized && <p role="status">已从主 PDF 读取题录，请核对后保存。未识别出的字段保留原值。</p>}
            <PaperMetadataForm value={{...draftMetadata,authors:draftMetadata.authors.join('; '),doi:current.metadata.identifiers.doi,arxiv_id:current.metadata.identifiers.arxiv,tags:current.tags.join(';')}} disabled={disabled || saving} includeTags onSave={value => run(async () => {
                            const saved = await onSave!({ title: value.title, authors: value.authors || '', venue: value.venue || '', year: value.year || 0, doi: value.doi, arxiv: value.arxiv_id, abstract: value.abstract, tags: (value.tags || '').split(/[;；]/) });
                            if (saved)
                                setEditing(false);
                        }, '论文信息保存失败，请重试')}/>
            <Button disabled={disabled || saving} onClick={() => setEditing(false)}>取消编辑</Button>
          </> : <>
            <dl><dt>标题</dt><dd>{current.metadata.title}</dd>{titleSource && <><dt>标题来源</dt><dd>{sourceNames[titleSource]}</dd></>}{authorsSource && <><dt>作者来源</dt><dd>{sourceNames[authorsSource]}</dd></>}<dt>年份</dt><dd>{current.metadata.year || '待补全'}</dd><dt>会议／期刊</dt><dd>{current.metadata.venue || '待补全'}</dd>{current.metadata.citationKeys?.length ? <><dt>引用键</dt><dd>{current.metadata.citationKeys.join("、")}</dd></> : null}{current.metadata.bibtex?.pages && <><dt>页码</dt><dd>{current.metadata.bibtex.pages}</dd></>}<dt>DOI</dt><dd>{current.metadata.identifiers.doi || '未填写'}</dd><dt>arXiv</dt><dd>{citationArxiv(current) || '未填写'}</dd><dt>摘要</dt><dd>{highlight(current.metadata.abstract || '待补全', 'abstract')}</dd></dl>
            <div className="paper-detail-tags">{getPaperTags(current.tags).map(tag => <Tag key={tag}>{tag}</Tag>)}</div>
          </>}
          <div className="paper-detail-section-head"><h3>全文附件</h3></div>
          <p className="paper-detail-muted">{unavailablePrimary && !pdfs.length ? '已关联的主 PDF 暂不可用。' : pdfs.length ? <button type="button" className="paper-detail-tab-link" onClick={() => changeTab('attachments')}>PDF · {pdfs.length} 份，查看附件与版本</button> : attachments.length ? '尚未添加入库 PDF，可在附件页查看其他材料。' : '仅题录，尚未添加 PDF。'}</p>
          <div className="paper-detail-section-head"><h3>导入信息</h3></div>
          <dl aria-label="论文导入信息"><dt>导入方式</dt><dd>{paperImportMethodName(current.importMethod)}</dd><dt>导入来源</dt><dd>{sourceLabel[current.source] || '未记录'}</dd><dt>原始链接</dt><dd>{sourceUrl ? <ExternalLink href={sourceUrl} target="_blank" rel="noopener noreferrer">{sourceUrl}</ExternalLink> : '未记录'}</dd></dl>
          {primary && <><div className="paper-detail-section-head"><h3>主附件来源</h3></div>
          <dl aria-label="主附件来源"><dt>附件导入方式</dt><dd>{paperImportMethodName(primary.importMethod)}</dd><dt>原文来源</dt><dd>{sourceName(primary)}</dd><dt>全文提供方</dt><dd>{paperSourceProviderLabels[primary.sourceProvider || ''] || '未记录'}</dd><dt>附件链接</dt><dd>{attachmentSourceUrl ? <ExternalLink href={attachmentSourceUrl} target="_blank" rel="noopener noreferrer">{attachmentSourceUrl}</ExternalLink> : '未记录'}</dd><dt>来源版本</dt><dd>{primary.sourceVersion || '未记录'}</dd></dl></>}
        </div> },
            { key: 'attachments', label: `附件 ${summary.attachments}`, children: selectedAttachment ? <div className="paper-attachment-frame">
              <div className="paper-attachment-bar">
                <div className="paper-attachment-identity"><span className="paper-attachment-icon"><FilePdfOutlined /></span><div className="paper-attachment-name">
                  <div className="paper-attachment-name-line">{attachments.length > 1 ? <label className="paper-attachment-selector"><select aria-label="选择预览附件与版本" disabled={saving || editing} value={selectedAttachment.id} onChange={event => setSelectedAttachmentId(event.target.value)}>{attachments.map(item => <option key={item.id} value={item.id}>{attachmentLabel(item)}</option>)}</select><DownOutlined /></label> : <strong>{attachmentLabel(selectedAttachment)}</strong>}{selectedAttachment.id === primaryPdf?.id && <span className="paper-attachment-primary"><PushpinOutlined />主附件</span>}</div>
                  <span className="paper-attachment-meta">{[paperImportMethodName(selectedAttachment.importMethod), sourceName(selectedAttachment), !selectedAttachment.sourceVersion ? '版本未标注' : '', selectedAttachment.size ? `${(selectedAttachment.size / 1024 / 1024).toFixed(1)} MB` : ''].filter(Boolean).join(' · ')}</span>
                  {isStoredPdfAttachment(selectedAttachment) && <div><DocumentPdfParseStatus dataset={datasetId} document={selectedAttachment.contentRef!} initial={selectedAttachment.pdf_structure} observeOnMount={false}
                    fallback={selectedAttachment.parse || (selectedAttachment.id === primaryPdf?.id ? current.parse : 'unknown')}
                    fallbackError={selectedAttachment.processingError || (selectedAttachment.id === primaryPdf?.id ? current.processingError : undefined)} onSubmit={onReparse}
                    disabledReason={disabled ? '当前文档暂不可编辑' : saving || editing ? '正在编辑，暂不可解析' : !onReparse ? '当前文档为只读' : reparseDisabledReason?.(selectedAttachment.contentRef!)} /></div>}
                </div></div>
                <div className="paper-attachment-controls">
                  {selectedAttachment.contentRef ? <Button href={onOpenAttachment ? undefined : `/lib/knowledge/knowledge/${encodeURIComponent(datasetId)}/${encodeURIComponent(selectedAttachment.contentRef)}`} onClick={onOpenAttachment ? () => onOpenAttachment(selectedAttachment.contentRef!) : undefined}>阅读此附件</Button> : safePaperUrl(selectedAttachment.sourceUrl) ? <Button {...externalLinkProps(safePaperUrl(selectedAttachment.sourceUrl))} target="_blank" rel="noopener noreferrer">打开原文 ↗</Button> : null}
                  {onSetPrimaryAttachment && isStoredPdfAttachment(selectedAttachment) && selectedAttachment.id !== primaryPdf?.id && <Button type="text" aria-label="设为主附件" icon={<PushpinOutlined aria-hidden />} disabled={disabled || saving || editing} onClick={() => void run(() => onSetPrimaryAttachment(selectedAttachment), '主附件设置失败，请重试')}>设为主附件</Button>}
                  {(onAddPdf || onDetachAttachment) && <Dropdown trigger={['click']} menu={{ items: [
                    ...(onAddPdf ? [{ key: 'add', label: '添加 PDF', icon: <PlusOutlined aria-hidden />, disabled: disabled || saving || editing, onClick: onAddPdf }] : []),
                    ...(onDetachAttachment ? [{ key: 'detach', label: '解除论文关联', disabled: disabled || saving || editing, onClick: () => Modal.confirm({ title: '解除与这篇论文的关联？', content: `「${selectedAttachment.name}」将从本论文的附件中移出。文件仍保留在知识库中，论文和笔记保留。`, okText: '解除关联', cancelText: '取消', onOk: () => run(() => onDetachAttachment(selectedAttachment), '解除关联失败，请重试') }) }] : []),
                  ] }}><Button type="text" icon={<EllipsisOutlined />} aria-label="附件操作" /></Dropdown>}
                </div>
              </div>
              {selectedAttachment.contentRef ? <PaperAttachmentPreview key={`${datasetId}:${selectedAttachment.contentRef}`} datasetId={datasetId} attachment={selectedAttachment} canWrite={!!onReparse && !disabled && !saving && !editing} position={positions[selectedAttachment.contentRef]} onPositionChange={position => setPositions(current => ({ ...current, [selectedAttachment.contentRef!]: position }))} /> : <p className="paper-attachment-preview-status">此附件尚无入库原文件，可通过原始链接阅读。</p>}
            </div> : <div className="paper-detail-section"><p className="paper-detail-muted">尚未添加 PDF。</p>{onAddPdf && <Button disabled={disabled || saving || editing} onClick={onAddPdf}>添加 PDF</Button>}</div> },
            { key: 'notes', label: `笔记 ${notes.length}`, children: <div className="paper-detail-section">
                <div className="paper-detail-muted">
                    <span>这篇论文的所有 PDF 附件共用笔记。</span>
                    <span>能查看本库的人都能看到已保存的笔记。</span>
                </div>
                <Input.TextArea disabled={disabled || saving} value={note} rows={3} placeholder="写下这篇文献的阅读笔记" onChange={(event: ChangeEvent<HTMLTextAreaElement>) => setNote(event.target.value)}/>
                <Button type="primary" loading={saving} disabled={disabled || saving || !note.trim()} onClick={addNote}>添加笔记</Button>
                {notes.map(item => {
                    const source = item.source;
                    const attachment = source && noteAttachments.get(source.attachmentId);
                    const origin = noteOrigin(datasetId, item, attachment);
                    const { page, href } = origin || {};
                    return <article className="paper-detail-note" key={item.id}>
                        <strong>{highlight(item.title, 'noteTitle', item.id)}</strong>
                        <p>{highlight(item.content, 'noteContent', item.id)}</p>
                        {source && <>
                            {source.quote && <blockquote>{highlight(source.quote, 'noteQuote', item.id)}</blockquote>}
                            <div className="paper-note-origin">
                                {origin?.label && <span>{origin.label}</span>}
                                {href ? <a href={href} target="_blank" rel="noopener noreferrer">查看原文第 {page} 页 ↗</a>
                                    : <span>{page ? `第 ${page} 页 · ` : ''}无法定位原文</span>}
                            </div>
                        </>}
                        {noteScope && <CopyPaperNote scope={noteScope} entry={noteEntry(current, item, origin)}/>}
                    </article>;
                })}
            </div> },
            { key: 'annotations', label: '批注', children: <div className="paper-detail-section">{(data.annotations || []).filter(item => item.paperId === current.id).map(item => <article className="paper-detail-note" key={item.id}>{item.page && <strong>第 {item.page} 页</strong>}{item.quote && <blockquote>{item.quote}</blockquote>}<p>{item.comment}</p></article>)}</div> },
            { key: 'relations', label: '关系', children: <PaperRelations key={current.id} datasetId={datasetId} paper={current} data={data} attachments={attachments} onOpenPaper={onOpenPaper} onAttachments={() => changeTab('attachments')} onNotification={onNotification} onNotificationResolved={onNotificationResolved}/> },
        ]}/>
    </section>
  </div>;
}
