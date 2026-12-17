import { computeFileSha256 } from '../utils/fileHash';
import PaperAuthors from './PaperAuthors';
import { useEffect, useRef, useState, type MutableRefObject, type Dispatch, type SetStateAction, type ChangeEvent } from 'react';
import { Alert, Button, Checkbox, Input, Modal, Radio, Tooltip, message, type RadioChangeEvent } from 'antd';
import { InfoCircleOutlined, UploadOutlined } from '@ant-design/icons';
import { v4 as uuidv4 } from 'uuid';
import { assignFolders, classifyIdentifier, duplicateOf, parseAuthorInput, parseBibTeX, parseCSV, parseRIS, planImport, paperSourceVersionLabels, type LibraryView, type PaperLibraryData, type PaperRecord } from './model';
import { mergeLibraryChanges, previewLibraryPapers, importLibraryPapers, type LibraryChanges } from './store';
import { previewPaperLink, previewPaperPDF, importPaperLink, isImportPreviewExpired, type PaperUploadContext, type ImportPreviewItem, type ImportOperationItem } from '../api/academicReferences';
import BatchPaperUpload from './BatchPaperUpload';
import { recognizeFile, savePdfRow, validatePdfHeader, selectTarget, type FileSelection, type FileRow } from './batchPaperFiles';
import { getImportErrorMessage } from '../utils/importError';
import { isArxivInput } from './arxivImport';
import { pdfTargetCandidates, type PdfPaper } from './pdfAssociation';
import PaperLinkProgress, { PaperBibliographyProgress, type PaperLinkPhase } from './PaperLinkProgress';
import type { PaperNotification } from './usePaperNotifications';
type ImportMethod = 'upload' | 'identifier' | 'bibliography';
const importTitles: Record<ImportMethod, string> = { upload: '上传文献', identifier: '通过链接导入', bibliography: '导入文献题录' };
interface ImportOptions {
    datasetId: string;
    dataState: PaperLibraryData;
    dataRef: MutableRefObject<PaperLibraryData>;
    disabled: boolean;
    saving: boolean;
    confirmingImport: boolean;
    busyRef: MutableRefObject<boolean>;
    loadedRef: MutableRefObject<boolean>;
    canWriteRef: MutableRefObject<boolean>;
    syncGeneration: MutableRefObject<number>;
    reloadPromiseRef: MutableRefObject<Promise<void> | null>;
    reload: () => Promise<void> | null;
    isCurrentScope: () => boolean;
    mutate: (operation: () => Promise<LibraryChanges>, notice?: Omit<PaperNotification, "message">) => Promise<void>;
    notify: (notice: PaperNotification) => void;
    resolve: (id: string) => void;
    applySnapshot: (data: PaperLibraryData) => void;
    setConfirmingImport: Dispatch<SetStateAction<boolean>>;
    setSyncRevision: Dispatch<SetStateAction<number>>;
    libraryView: LibraryView;
    folderId: string | null;
    onUploadPdf?: (file: File, context?: PaperUploadContext) => Promise<string | void>;
}
export function usePaperImports(options: ImportOptions) {
    const { datasetId, dataRef, disabled, saving, confirmingImport, busyRef, loadedRef, canWriteRef, syncGeneration, reloadPromiseRef, reload, isCurrentScope, mutate, applySnapshot, setConfirmingImport, setSyncRevision, libraryView, folderId, onUploadPdf, notify, resolve } = options;
    const [linkPhase, setLinkPhase] = useState<PaperLinkPhase | null>(null);
    const [pdfWarnings, setPdfWarnings] = useState<string[]>([]);
    const [linkFailurePhase, setLinkFailurePhase] = useState<PaperLinkPhase>("metadata");
    const [linkPreview, setLinkPreview] = useState<ImportPreviewItem>();
    const pendingImportKey = useRef(uuidv4());
    const pdfOpenChecks = useRef(new WeakMap<File, Promise<boolean>>());
    const batchBibliographyRequests = useRef(new Map<string, Parameters<typeof importLibraryPapers>>());
    const bibliographyFile = useRef<string>();
    const linkRequestKey = useRef(uuidv4());
    const linkGeneration = useRef(0);
    const [pendingArxiv, setPendingArxiv] = useState<PaperRecord | null>(null);
    const [importMethod, setImportMethod] = useState<ImportMethod | null>(null);
    const [importTargetPaperId, setImportTargetPaperId] = useState<string | null>(null);
    const [identifier, setIdentifier] = useState("");
    const [bibliography, setBibliography] = useState("");
    const [saveOnly, setSaveOnly] = useState(false);
    const [modeLocked, setModeLocked] = useState(false);
    const bibliographyKind = "local";
    const [format, setFormat] = useState<"bib" | "ris" | "csv">("bib");
    const [searching, setSearching] = useState(false);
    const [selectedFile, setSelectedFile] = useState<File | null>(null);
    const [pending, setPending] = useState<{
        fresh: PaperRecord[];
        skipped: PaperRecord[];
        folders: PaperLibraryData["folders"];
    } | null>(null);
    const [recoveredPdf, setRecoveredPdf] = useState<FileRow>();
    const [importError, setImportError] = useState<string | null>(null);
    const fileRef = useRef<HTMLInputElement>(null);
    useEffect(() => { setImportMethod(null); setImportTargetPaperId(null); setSearching(false); setIdentifier(''); setBibliography(''); clearImportResult(); }, [datasetId]);
    const clearImportResult = () => {
        ++linkGeneration.current;
        setLinkPhase(null);
        setPdfWarnings([]);
        pendingImportKey.current = uuidv4();
        setModeLocked(false);
        bibliographyFile.current = undefined;
        batchBibliographyRequests.current.clear();
        setImportError(null);
        setSelectedFile(null);
        setPendingArxiv(null);
        setLinkPreview(undefined);
        setPending(null);
        setRecoveredPdf(undefined);
    };
    const showImportError = (error: unknown, fallback: string) => {
        setImportError(error instanceof Error && error.message ? error.message : fallback);
    };
    const stage = async (items: PaperRecord[], folderNames?: Array<string | null>) => {
        if (!items.length) {
            setPending(null);
            throw new Error("没有识别到文献，请检查文件内容或题录格式");
        }
        try {
            items = await previewLibraryPapers(datasetId, items);
            if (isCurrentScope()) resolve('bibliography-preview');
        } catch (error) {
            reportImportError(error, '题录导入预览失败', 'bibliography-preview');
            return;
        }
        if (!isCurrentScope())
            return;
        const current = dataRef.current;
        const targetFolder = current.folders.some((folder) => folder.id === folderId) ? folderId : null;
        const planned = planImport(current.papers, items);
        const fresh = new Set(planned.fresh);
        const names = items.flatMap((item, i) => fresh.has(item) ? [folderNames?.[i] ?? null] : []);
        const placed = assignFolders(current, planned.fresh, names, targetFolder);
        setPending({ fresh: placed.papers, skipped: planned.skipped, folders: placed.folders });
    };
    const reportImportError = (error: unknown, title: string, id = "import-submit") => {
        if (!isCurrentScope()) return;
        const reason = getImportErrorMessage(error, title);
        notify({ id, title, message: reason });
        setImportError(reason);
    };
    const commit = async () => {
        if (disabled || busyRef.current || searching || !pending?.fresh.length)
            return;
        busyRef.current = true;
        syncGeneration.current += 1;
        setConfirmingImport(true);
        setImportError(null);
        let submitting = false;
        try {
            const current = dataRef.current;
            const folders = pending.folders.filter(f => !current.folders.some(saved => saved.id === f.id));
            const papers = pending.fresh;
            busyRef.current = false;
            submitting = true;
            setModeLocked(true);
            await mutate(() => importLibraryPapers(datasetId, papers, folders, pendingImportKey.current, format, bibliographyFile.current, saveOnly), { id: "import-submit", title: "题录导入保存失败" });
            message.success(saveOnly ? `已保存 ${papers.length} 条题录，未启动自动补全或下载` : `已提交 ${papers.length} 条题录${pending.skipped.length ? `，跳过 ${pending.skipped.length} 条重复记录` : ""}。可在通知中查看处理结果`);
            if (!isCurrentScope())
                return;
            resolve("import-submit");
            clearImportResult();
            setImportMethod(null);
            setSyncRevision(value => value + 1);
        }
        catch (error) {
            if (isCurrentScope()) {
                if (submitting) reportImportError(error, '文献导入保存失败');
                else showImportError(error, '文献保存失败，请重试');
            }
        }
        finally {
            if (isCurrentScope()) {
                busyRef.current = false;
                setConfirmingImport(false);
            }
        }
    };
    const openImport = (method: ImportMethod, targetPaperId: string | null = null) => {
        if (disabled || busyRef.current)
            return;
        clearImportResult();
        setSaveOnly(false);
        setImportMethod(method);
        setImportTargetPaperId(targetPaperId);
    };
    const resumeAssociation = (item: ImportOperationItem) => {
        const documentId = item.document_id || item.current_document?.document_id;
        if (disabled || !documentId || !item.upload_request_key)
            return;
        const snapshot = item.pending_paper;
        if (!snapshot?.id || !snapshot.metadata || !Array.isArray(snapshot.metadata.authors)) {
            notify({ id: `association:${item.item_id}`, title: '上传记录无法恢复关联', message: '上传回执缺少有效题录，请重新选择原文件。' });
            return;
        }
        clearImportResult();
        const current = dataRef.current;
        const existing = current.papers.find(paper => paper.id === item.library_paper_id);
        const metadata: PdfPaper = { ...snapshot, metadata: { ...snapshot.metadata, authors: parseAuthorInput(snapshot.metadata.authors) }, identityVerified: false };
        const restored = { ...metadata, arxivVersion: item.source_version || metadata.arxivVersion, folderId: metadata.folderId && current.folders.some(folder => folder.id === metadata.folderId) ? metadata.folderId : null };
        setRecoveredPdf(selectTarget({
            key: item.upload_request_key, state: 'ready', path: item.title,
            documentId, paper: restored, pdf: restored, hash: item.content_sha256,
        }, current, existing));
        setImportMethod('upload');
        setImportTargetPaperId(existing?.id || null);
    };
    const importBibliography = async () => {
        if (disabled || busyRef.current || searching)
            return;
        clearImportResult();
        setSearching(true);
        try {
            const parsed = format === "ris"
                ? parseRIS(bibliography, bibliographyKind)
                : format === "csv"
                    ? parseCSV(bibliography, bibliographyKind)
                    : { papers: parseBibTeX(bibliography, bibliographyKind), folderNames: [] as Array<string | null> };
            const papers = "papers" in parsed ? parsed.papers : parsed;
            const folderNames = "folderNames" in parsed ? parsed.folderNames : undefined;
            await stage(papers.map(item => ({ ...item, importMethod: "bibliography" })), folderNames);
        }
        catch (error) {
            showImportError(error, "题录解析失败，请检查内容和格式");
        } finally {
            if (isCurrentScope()) setSearching(false);
        }
    };
    const importIdentifier = async () => {
        if (disabled || busyRef.current || searching)
            return;
        clearImportResult();
        const kind = classifyIdentifier(identifier);
        const arxivInput = isArxivInput(identifier);
        if (!kind && !arxivInput) {
            showImportError(null, "请粘贴有效的 DOI、arXiv 编号或链接");
            return;
        }
        setSearching(true);
        setLinkPhase('metadata');
        setLinkFailurePhase('metadata');
        const generation = ++linkGeneration.current;
        const active = () => isCurrentScope() && generation === linkGeneration.current;
        try {
            let result = await previewPaperLink(identifier, datasetId, true, false);
            if (!active()) return;
            setPdfWarnings(result.warnings || []);
            setLinkPhase('ready');
            if (!isCurrentScope())
                return;
            resolve("import-preview");
            const paper = result.paper;
            const item: PaperRecord = { revision: 0, attachmentIds: [], noteIds: [], id: `link-${result.work_id}`,
                arxivVersion: result.fulltext_candidates[0]?.version,
                source: result.arxiv_id ? 'arxiv' : 'doi', importMethod: 'link',
                sourceUrl: result.fulltext_candidates[0]?.url,
                folderId: null, status: 'unread', important: false, tags: [], parse: 'parsing', metadata: {
                    title: paper?.title || result.title,
                    authors: paper?.authors || [],
                    citationCount: paper?.citation_count,
                    year: paper?.year || 0,
                    venue: paper?.venue || '',
                    abstract: paper?.abstract || undefined,
                    identifiers: { doi: result.doi, arxiv: result.arxiv_id }
                } };
            linkRequestKey.current = uuidv4();
            setLinkPreview(result);
            setPendingArxiv(item);
            if (!result.arxiv_id) {
                setLinkPhase('pdf');
                setLinkFailurePhase('pdf');
                try {
                    result = await previewPaperPDF(result.work_id, datasetId);
                } catch (error) {
                    result = { ...result, fulltext_candidates: [], warnings: [error instanceof Error ? error.message : 'PDF 来源查询失败'] };
                }
                if (!active()) return;
                setLinkPreview(result);
                setPdfWarnings(result.warnings || []);
                setLinkPhase('ready');
            }
        }
        catch (error) {
            if (active()) { setLinkPhase('failed'); reportImportError(error, '论文链接查询失败', 'import-preview'); }
        }
        finally {
            if (active())
                setSearching(false);
        }
    };
    const commitArxiv = async () => {
        if (disabled || busyRef.current || !pendingArxiv || !linkPreview || (searching && linkPhase !== 'pdf'))
            return;
        ++linkGeneration.current;
        setSearching(true);
        setLinkPhase('submitting');
        setLinkFailurePhase('submitting');
        setImportError(null);
        try {
            const result = await importPaperLink(datasetId, linkPreview, linkRequestKey.current, libraryView === 'directory' ? folderId : null, true);
            if (!isCurrentScope())
                return;
            if ('data' in result && result.data)
                applySnapshot(mergeLibraryChanges(dataRef.current, result as unknown as LibraryChanges));
            setSyncRevision(value => value + 1);
            clearImportResult();
            setImportMethod(null);
            resolve('import-link');
            message.success('已提交导入，可在导入记录中查看进度');
        }
        catch (error) {
            if (isCurrentScope()) setLinkPhase('failed');
            if (isImportPreviewExpired(error)) {
                setLinkPreview(undefined);
                setPendingArxiv(null);
                setImportError('导入预览已过期，请重新查询');
            }
            else if (isCurrentScope()) reportImportError(error, '链接导入提交失败', 'import-link');
        }
        finally {
            if (isCurrentScope())
                setSearching(false);
        }
    };
    const importFile = async (file: File) => {
        if (!isCurrentScope() || saving || confirmingImport || searching)
            return;
        clearImportResult();
        setSelectedFile(file);
        const name = file.name.toLowerCase();
        setSearching(true);
        try {
            if (!loadedRef.current) {
                await reload();
                if (!isCurrentScope())
                    return;
            }
            const text = await file.text();
            if (!isCurrentScope()) return;
            bibliographyFile.current = file.name;
            setBibliography(text);
            if (name.endsWith(".ris")) {
                setFormat("ris");
                await stage(parseRIS(text, "local"));
            }
            else if (name.endsWith(".csv")) {
                setFormat("csv");
                const parsed = parseCSV(text);
                await stage(parsed.papers, parsed.folderNames);
            }
            else if (name.endsWith(".bib")) {
                setFormat("bib");
                await stage(parseBibTeX(text, "local"));
            }
            else
                throw new Error("请选择 PDF、BibTeX、RIS 或 CSV 文件");
        }
        catch (error) {
            if (isCurrentScope()) {
                setPending(null);
                showImportError(error, "文件没有读出来");
            }
        }
        finally {
            if (isCurrentScope())
                setSearching(false);
        }
    };
    const uploadFolder = libraryView === 'directory' ? folderId : null;
    const batchUpload = {
        saveOnly, onSaveOnlyChange: setSaveOnly,
        folderId: uploadFolder,
        recognize: async (file: FileSelection) => {
            let finishPdfCheck: (valid: boolean) => void = () => {};
            if (file.file && /\.pdf$/i.test(file.file.name)) {
                const check = new Promise<boolean>(resolve => { finishPdfCheck = resolve; });
                pdfOpenChecks.current.set(file.file, check);
            }
            try {
                if (!loadedRef.current) await reload();
                const recognized = await recognizeFile(file, datasetId, async () => {
                    while (reloadPromiseRef.current) await reloadPromiseRef.current;
                    if (!isCurrentScope() || !loadedRef.current) throw new Error('论文库尚未就绪，请重试识别');
                    if (!canWriteRef.current) throw new Error('当前论文库没有编辑权限，无法导入文献');
                    return dataRef.current;
                }, uploadFolder, importTargetPaperId, () => finishPdfCheck(true));
                finishPdfCheck(true);
                return recognized;
            } catch (error) {
                finishPdfCheck(!(error instanceof Error && error.name === 'InvalidPDFException'));
                throw error;
            }
        },
        save: async (row: FileRow, onUploaded: (id: string) => void, batchGroupId: string) => {
            const notice = { id: 'import-submit', title: '文献导入保存失败' };
            if (row.format && row.paper) {
                const current = dataRef.current;
                let request = batchBibliographyRequests.current.get(row.key);
                if (!request) {
                    if (duplicateOf(current.papers, row.paper)) return false as const;
                    const folderName = [...row.path.split('/').slice(0, -1), row.folderName].filter(Boolean).join(' / ');
                    const placed = assignFolders(current, [row.paper], [folderName], uploadFolder);
                    const folders = placed.folders.filter(folder => !current.folders.some(saved => saved.id === folder.id));
                    request = [datasetId, placed.papers, folders, row.key, row.format, row.file?.name, saveOnly];
                    // The server compares the complete request, including generated folder IDs, on replay.
                    batchBibliographyRequests.current.set(row.key, request);
                }
                const args = request;
                await mutate(() => importLibraryPapers(...args), notice);
                batchBibliographyRequests.current.delete(row.key);
                return {};
            }
            // Recognition may finish after submit starts. Recheck before upload so
            // a normal import never silently attaches to an existing paper.
            if (!row.documentId && !row.hash && row.file) {
                // Submission needs the PDF to open, but the local byline and title
                // can finish independently. The backend can recover the placeholders.
                if (await pdfOpenChecks.current.get(row.file) === false) throw new Error('PDF 文件无效或已损坏');
                await validatePdfHeader(row.file);
                row = { ...row, hash: await computeFileSha256(row.file) };
            }
            if (!row.documentId && !row.target && row.pdf) {
                const current = dataRef.current;
                if (current.attachments.some(a => a.kind === 'pdf' && a.available !== false && a.contentHash && a.contentHash === row.hash)
                    || pdfTargetCandidates(current.papers, row.pdf).length) return false as const;
            }
            await mutate(() => savePdfRow(row, datasetId, dataRef.current, onUploadPdf, onUploaded, isCurrentScope, batchGroupId), notice);
            return { updated: dataRef.current.papers.find(p => p.id === row.target?.id) };
        },
        onSubmitting: (active: boolean) => { setConfirmingImport(active); if (!active) setSyncRevision(value => value + 1); },
        onSuccess: () => {
            clearImportResult();
            setImportMethod(null);
            setSyncRevision(value => value + 1);
        },
    };
    return { batchUpload, saveOnly, setSaveOnly, modeLocked, linkPhase, linkFailurePhase, pdfWarnings, openImport, resumeAssociation, importMethod, setImportMethod, clearImportResult, importError, selectedFile, pending, importFile, importTargetPaperId, searching, identifier, setIdentifier, importIdentifier, format, setFormat, fileRef, bibliography, setBibliography, importBibliography, pendingArxiv, linkPreview, commitArxiv, recoveredPdf, commit };
}
interface DialogProps {
    imports: ReturnType<typeof usePaperImports>;
    data: PaperLibraryData;
    disabled: boolean;
    loading: boolean;
    saving: boolean;
    confirmingImport: boolean;
    fileImportDisabled: boolean;
}
export function PaperImportDialog({ imports, data, disabled, loading, saving, confirmingImport, fileImportDisabled }: DialogProps) {
    const { linkPhase, linkFailurePhase, pdfWarnings, importMethod, setImportMethod, clearImportResult, importError, selectedFile, pending, importFile, importTargetPaperId, searching, identifier, setIdentifier, importIdentifier, format, setFormat, fileRef, bibliography, setBibliography, importBibliography, pendingArxiv, linkPreview, commitArxiv, recoveredPdf, commit } = imports;
    const [uploadDetailOpen, setUploadDetailOpen] = useState(false);
    useEffect(() => { if (importMethod !== 'upload') setUploadDetailOpen(false); }, [importMethod]);
    return <Modal title={importMethod ? importTitles[importMethod] : "导入文献"} open={!!importMethod} onCancel={() => {
            if (!searching && !saving && !confirmingImport) {
                setImportMethod(null);
                clearImportResult();
            }
        }} footer={null} width={importMethod === "upload" ? uploadDetailOpen ? 960 : 600 : 560} centered destroyOnHidden className={`paper-library-import-modal${importMethod === 'upload' ? ' paper-library-import-modal--upload' : ''}`} closable={!searching && !saving && !confirmingImport} maskClosable={!searching && !saving && !confirmingImport} keyboard={!searching && !saving && !confirmingImport}>
        <div className="paper-library-import-content">
          {importError && <Alert type="error" showIcon message="导入未完成" description={importError} action={selectedFile && !pending ? <Button size="small" disabled={loading || saving || confirmingImport || searching} onClick={() => void importFile(selectedFile)}>重试识别</Button> : undefined}/>}
          {(importMethod === 'bibliography') && (searching || !!pending?.fresh.length || importError || confirmingImport) && <PaperBibliographyProgress saveOnly={imports.saveOnly} phase={confirmingImport ? 'submitting' : searching ? 'metadata' : importError ? 'failed' : 'ready'} count={(pending?.fresh.length || 0) + (pending?.skipped.length || 0)} />}
          {importMethod === 'upload' && <BatchPaperUpload initialRow={recoveredPdf} {...imports.batchUpload} data={data} disabled={disabled} fileDisabled={fileImportDisabled} targetId={importTargetPaperId} onDetailOpenChange={setUploadDetailOpen}/>}
          {importMethod === "identifier" && <>
            <p>粘贴 arXiv 链接、编号或 DOI，先确认文献信息再导入。</p>
            {linkPhase && <PaperLinkProgress phase={linkPhase} failurePhase={linkFailurePhase} hasPDF={!!linkPreview?.fulltext_candidates.length} warnings={pdfWarnings} manualURLs={linkPreview?.manual_download_urls} doi={linkPreview?.doi} />}
            <label className="paper-library-import-label" htmlFor="paper-import-identifier">链接或标识符
              <Tooltip title={<div>支持 arXiv 编号、arXiv: 前缀、abs / pdf / html 链接、旧版分类编号，以及 arXiv DOI。系统从输入中提取编号，统一访问官方来源。v3 等版本号会保留；未指定版本时获取最新版。也支持普通 DOI 与 doi.org 链接。DOI 元信息最多查询 10 秒，PDF 来源总共最多查询 6 秒：优先开放来源，再查 Sci-Hub；无可用 PDF 时可仅加入文献库。</div>}>
                <button type="button" className="paper-library-info" aria-label="支持的 DOI 与 arXiv 格式说明"><InfoCircleOutlined /></button>
              </Tooltip>
            </label>
            <Input id="paper-import-identifier" autoFocus size="large" value={identifier} placeholder="https://arxiv.org/abs/2404.06654" disabled={disabled || searching} onChange={(event: ChangeEvent<HTMLInputElement>) => { setIdentifier(event.target.value); clearImportResult(); }} onPressEnter={() => {
                if (!searching)
                    void importIdentifier();
            }}/>
            <div className="paper-library-modal-actions"><Button type="primary" loading={searching} disabled={disabled || !identifier.trim()} onClick={importIdentifier}>查找文献</Button></div>
          </>}
          {importMethod === "bibliography" && <>
            {!pending && <p>上传 BibTeX、RIS 或 CSV 文件，也可以直接粘贴题录内容。</p>}
            <div className="paper-library-bibliography-toolbar">
              <Radio.Group value={format} disabled={disabled || searching} onChange={(event: RadioChangeEvent) => {
                const nextFormat = event.target.value;
                if (nextFormat === "bib" || nextFormat === "ris" || nextFormat === "csv") {
                    setFormat(nextFormat);
                    clearImportResult();
                }
            }} optionType="button" buttonStyle="solid" options={[{ label: "BibTeX", value: "bib" }, { label: "RIS", value: "ris" }, { label: "CSV", value: "csv" }]}/>
              <Button icon={<UploadOutlined />} disabled={fileImportDisabled || searching} onClick={() => fileRef.current?.click()}>选择文件</Button>
              <input ref={fileRef} hidden type="file" accept=".bib,.ris,.csv" onChange={(event: ChangeEvent<HTMLInputElement>) => {
                const file = event.target.files?.[0];
                event.target.value = "";
                if (file)
                    void importFile(file);
            }}/>
            </div>
            <Input.TextArea aria-label="文献题录内容" rows={pending ? 2 : 7} value={bibliography} disabled={disabled || searching} placeholder={format === "csv" ? "题名,作者,出处,年份,DOI,arXiv,标签,文件夹" : format === "bib" ? "@article{...}\n\n在这里粘贴 BibTeX 题录" : "TY  - JOUR\nTI  - ...\nER  -"} onChange={(event: ChangeEvent<HTMLTextAreaElement>) => { setBibliography(event.target.value); clearImportResult(); }}/>
            {!pending && <div className="paper-library-modal-actions"><Button type="primary" loading={searching} disabled={disabled || searching || !bibliography.trim()} onClick={importBibliography}>识别题录</Button></div>}
          </>}
          {pendingArxiv && <section className="paper-library-import-confirm" aria-label="链接导入确认">
            <div className="paper-library-arxiv-source"><span>{pendingArxiv.metadata.identifiers.arxiv ? "ARXIV" : "DOI"}</span><code>{pendingArxiv.metadata.identifiers.arxiv || pendingArxiv.metadata.identifiers.doi}{pendingArxiv.metadata.identifiers.arxiv && /^v[1-9][0-9]*$/.test(pendingArxiv.arxivVersion || '') ? pendingArxiv.arxivVersion : ''}</code>{pendingArxiv.arxivVersion && !pendingArxiv.metadata.identifiers.arxiv && <span>{paperSourceVersionLabels[pendingArxiv.arxivVersion] || pendingArxiv.arxivVersion}</span>}</div>
            <h3>{pendingArxiv.metadata.title}</h3>
            <p className="paper-library-arxiv-authors"><PaperAuthors authors={pendingArxiv.metadata.authors} /> · {pendingArxiv.metadata.year}</p>
            {pendingArxiv.metadata.abstract && <p className="paper-library-arxiv-abstract">{pendingArxiv.metadata.abstract}</p>}
            {linkPreview?.fulltext_error && <div role="alert"><p>{linkPreview.fulltext_error.message}。{linkPreview.fulltext_error.recovery}</p><Button disabled={disabled || searching} onClick={importIdentifier}>重新查询全文</Button></div>}
            <p className="paper-library-arxiv-hint">{linkPreview?.fulltext_candidates.length ? "确认后提交下载入库任务，同一论文的不同版本保留为独立附件。" : "仅找到文献信息，可先加入文献库，后续补充 PDF。"}</p>
            {linkPhase === 'pdf' && <p role="status">元信息已就绪，可以立即加入文献库；等待查找完成后也可连同 PDF 一起导入。</p>}
            <div className="paper-library-modal-actions"><Button className={linkPhase === 'pdf' || linkPhase === 'ready' ? 'paper-import-unlocked' : undefined} type="primary" loading={linkPhase === 'submitting' || saving} disabled={disabled} onClick={commitArxiv}>{linkPhase === 'submitting' ? "正在提交…" : linkPreview?.fulltext_candidates.length ? "导入文献与 PDF" : linkPhase === 'pdf' ? "立即加入文献库" : "加入文献库"}</Button></div>
          </section>}
          {pending && <section className="paper-library-import-confirm" aria-label="导入确认">
            <h3>{pending.fresh.length ? `可导入 ${pending.fresh.length} 篇文献` : `全部 ${pending.skipped.length} 条题录均已在库中，无需导入`}</h3>
            <div className="paper-library-import-preview">
              {pending.fresh.map((item) => <p key={item.id}>{item.metadata.title}
                <small className="paper-preview-details">{[item.metadata.authors.slice(0,3).join(" · ") + (item.metadata.authors.length > 3 ? " 等" : ""), item.metadata.year || "", item.metadata.citationKeys?.[0] || item.metadata.identifiers.doi].filter(Boolean).join(" · ")}</small>
              </p>)}
              {[...pending.skipped.reduce((counts, item) => counts.set(item, (counts.get(item) || 0) + 1), new Map<PaperRecord, number>())]
                .map(([item, count]) => <p key={`skip-${item.id}`} className="paper-library-import-skipped">跳过重复{count > 1 ? `（${count} 条）` : ''}：{item.metadata.title}</p>)}
            </div>
            {!!pending.fresh.length && <Checkbox checked={imports.saveOnly} disabled={imports.modeLocked || saving || confirmingImport}
              onChange={(event: { target: { checked: boolean } }) => imports.setSaveOnly(event.target.checked)}>仅保存题录，不自动补全或下载 PDF</Checkbox>}
            <div className="paper-library-modal-actions">{pending.fresh.length ?
              <Button type="primary" loading={saving || confirmingImport} disabled={disabled || searching} onClick={commit}>加入论文库</Button> :
              <Button type="primary" onClick={() => { setImportMethod(null); clearImportResult(); }}>完成</Button>}</div>
          </section>}
        </div>
      </Modal>;
}
