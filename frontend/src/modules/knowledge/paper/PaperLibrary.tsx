import PaperNoteExport from './PaperNoteExport';
import { needsAccessCheck } from './libraryAccess';
import PaperGuideText from '../components/PaperGuide/PaperGuideText';
import { externalWebURL, openExternalUrl } from '@/runtime/externalNavigation';
import DocumentPdfParseStatus from './DocumentPdfParseStatus';
import { requestPdfIR, pdfIRQuotaWaiting, pdfIRSubmissionMessage } from '../api/pdfIR';
import ReadingPreferencesModal from "./ReadingPreferencesModal";
import { rememberReaderReturn, takeReaderReturn, type PaperSort } from "./libraryViewCache";
import { usePaperImports, PaperImportDialog } from './usePaperImports';
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode, type ChangeEvent } from "react";
import { Alert, Button, Dropdown, Input, Modal, Popover, Pagination, Select, Spin, Tooltip, message } from "antd";
import { DndContext, DragOverlay, PointerSensor, pointerWithin, useDraggable, useSensor, useSensors, type DragEndEvent, type DragStartEvent, type DragOverEvent } from "@dnd-kit/core";
import { ArrowLeftOutlined, DownOutlined, FileTextOutlined, FolderOutlined, LinkOutlined, PlusOutlined, DeleteOutlined, StarOutlined, CloseOutlined, UploadOutlined, FilterOutlined, ExportOutlined, SettingOutlined, CompressOutlined, HolderOutlined, EllipsisOutlined } from "@ant-design/icons";
import { v4 as uuidv4 } from "uuid";
import { applyPaperEdits, citationLabel, descendantFolderIds, papersInView, paperBelongsToFolders, indexPaperQuery, paperMatchText, type PaperMatch, filterLibraryView, formatCitation, getPaperTags, paperLink, paperTagOrder, venueName, safePaperUrl, statusLabel, type PaperEdits, type CitationStyle, type LibraryView, type PaperRecord, type PaperLibraryData, type ReadingStatus } from "./model";
import { readLibraryBackup, loadPersistedPaperLibrary, mergeLibraryChanges, deleteLibraryTag, patchLibraryPaper, moveLibraryPapers, deleteLibraryPapers, detachLibraryAttachment, addLibraryNote, createLibraryFolder, deleteLibraryFolder, type LibraryChanges, type PersistedPaperLibrary } from "./store";
import { emptyLibrary } from "./libraryModel";
import PaperDetailDrawer, { type PaperDetailTab } from "./PaperDetailDrawer";
import PaperAuthors from './PaperAuthors';
import { copySavedCitation } from "./copyCitation";
import { loadPaperLibraryForExport, downloadPaperCitations, downloadLibraryJson } from "./exportLibrary";
import PaperImportStatus from "./PaperImportStatus";
import { retryAcademicImport, listAcademicImportBatches, emptyImportBatchPage, type ImportBatchPage, type PaperUploadContext, type ImportOperationItem } from '../api/academicReferences';
import PaperBreadcrumb from "./PaperBreadcrumb";
import PaperQuerySummary from "./PaperQuerySummary";
import { filingPaths, filingScope, memberships } from "./paperFiling";
import PaperSearch from "./PaperSearch";
import PaperFilterPanel from "./PaperFilterPanel";
import { DEFAULT_PAPER_FILTERS, filterPaperRecords, hasPaperFilters, type PaperFilters } from "./paperFilters";
import PaperTags, { type PaperTagChange } from "./PaperTags";
import PaperTasks from '../components/PaperTasks';
import PaperImportanceButton from '../components/PaperTasks/PaperImportanceButton';
import { updatePaperIdentity, setPaperImportance } from '../api/paperWorkflows';
import { citationArxiv, citationRecord, primaryReference } from "./paperVersion";
import { indexLibrary } from "./libraryIndex";
import { paperDocument } from './libraryDocuments';
import PaperDirectoryTree from './PaperDirectoryTree';
import { usePaperNotifications, type PaperNotification } from "./usePaperNotifications";
import { AgentAppsAuth, AUTH_USER_CHANGE_EVENT, AUTH_LOGOUT_EVENT } from "@/components/auth";
import ZoteroImportModal from './ZoteroImportModal';
import PaperBackupRestore from './PaperBackupRestore';
import { executeZoteroImport, importZoteroSnapshot, storeZoteroAttachment } from './zoteroCommit';
import { listZoteroPapers } from './zoteroSelection';
import type { ZoteroPreview, ZoteroImportConfig, ZoteroImportOptions } from './zoteroImport';
import "./PaperLibrary.scss";
import "./PaperContentSearch.scss";
const paperSortLabels = { default: '默认顺序', year: '发表年份从新到旧', citations: '引用量从高到低', title: '题名升序' };
const batchLimit = 500;
interface Props {
    datasetId: string;
    canParse?: boolean;
    onUploadPdf?: (file: File, importContext?: PaperUploadContext) => Promise<string | void>;
    title?: string;
    onBack?: () => void;
    listLabel?: string;
    listHref?: string;
    backLabel?: string;
    onOpenAttachment?: (documentId: string) => void;
}
export default function PaperLibrary(props: Props) {
    const [session, setSession] = useState(() => ({ identity: AgentAppsAuth.getSessionIdentity(), generation: 0 }));
    useEffect(() => {
        const syncUser = () => {
            const identity = AgentAppsAuth.getSessionIdentity();
            setSession(previous => previous.identity === identity ? previous : { identity, generation: previous.generation + 1 });
        };
        window.addEventListener(AUTH_USER_CHANGE_EVENT, syncUser);
        window.addEventListener(AUTH_LOGOUT_EVENT, syncUser);
        window.addEventListener('storage', syncUser);
        syncUser();
        return () => {
            window.removeEventListener(AUTH_USER_CHANGE_EVENT, syncUser);
            window.removeEventListener(AUTH_LOGOUT_EVENT, syncUser);
            window.removeEventListener('storage', syncUser);
        };
    }, []);
    return <PaperLibraryContent key={session.generation + ':' + props.datasetId} {...props} sessionIdentity={session.identity}/>;
}
const densityKey = "lazymind:paper-library:density";
function readCompactPreference() {
    try {
        return window.localStorage.getItem(densityKey) === "compact";
    } catch {
        return false;
    }
}

function PaperLibraryContent({ sessionIdentity, datasetId, onUploadPdf, title = "论文库", onBack, listLabel, listHref, backLabel = "返回知识库", onOpenAttachment, canParse = true }: Props & { sessionIdentity: string }) {
    const [modals, modalHost] = Modal.useModal();
    const [compact, setCompact] = useState(readCompactPreference);
    function toggleDensity() {
        setCompact(!compact);
        try {
            window.localStorage.setItem(densityKey, compact ? "standard" : "compact");
        } catch {
            // Keep the current view usable even when browser storage is blocked.
        }
    }
    const [accessLost, setAccessLost] = useState(false);
    const lastRefresh = useRef(0);
    const dragSensors = useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 6 } }));
    const datasetScopeRef = useRef({ datasetId, active: true });
    if (datasetScopeRef.current.datasetId !== datasetId)
        datasetScopeRef.current = { datasetId, active: true };
    const datasetScope = datasetScopeRef.current;
    const [readingPreferencesOpen, setReadingPreferencesOpen] = useState(false);
    const isCurrentScope = () => datasetScopeRef.current === datasetScope && datasetScope.active && AgentAppsAuth.getSessionIdentity() === sessionIdentity;
    const { notifications, notify, resolve } = usePaperNotifications(datasetId);
    const [dataState, setData] = useState<PaperLibraryData>(() => emptyLibrary());
    const [snapshotReady, setSnapshotReady] = useState(false);
    // A partial mutation can supply one complete paper, never the whole collection.
    // Only a full read may upgrade the graph. Keep that mode until this scope unmounts.
    const requestSummary = useRef(true);
    const [summaryOnly, setSummaryOnly] = useState(false);
    const [pendingImport, setPendingImport] = useState<'upload' | 'zotero' | 'restore' | ImportOperationItem | null>(null);
    const [libraryActive, setLibraryActive] = useState(false);
    const refreshPendingRef = useRef(false);
    const [historyContainer, setHistoryContainer] = useState<HTMLDivElement | null>(null);
    const data = dataState;
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [confirmingImport, setConfirmingImport] = useState(false);
    const [zoteroOpen, setZoteroOpen] = useState(false);
    const [backingUp, setBackingUp] = useState(false);
    const [migrationId, setMigrationId] = useState<string>();
    const [backupOpen, setBackupOpen] = useState(false);
    const zoteroKey = useRef({ signature: '', key: '' });
    const [canWrite, setCanWrite] = useState(false);
    const [persistenceError, setPersistenceError] = useState<string | null>(null);
    const loadedRef = useRef(false);
    const canWriteRef = useRef(false);
    const busyRef = useRef(false);
    const reloadPromiseRef = useRef<Promise<void> | null>(null);
    const activeDatasetRef = useRef(datasetId);
    activeDatasetRef.current = datasetId;
    const personalDisabled = saving || confirmingImport || !snapshotReady || !!persistenceError;
    const disabled = personalDisabled || !canWrite;
    // Keep an already-open picker usable; check access after the refresh completes.
    const fileImportDisabled = saving || confirmingImport;
    const dataRef = useRef(dataState);
    const syncGeneration = useRef(0);
    const [syncRevision, setSyncRevision] = useState(0);
    const [syncError, setSyncError] = useState<string | null>(null);
    const initialLoading = !snapshotReady && loading && !persistenceError;
    const [importPage, setImportPage] = useState<ImportBatchPage>(emptyImportBatchPage);
    const [currentImportPage, setCurrentImportPage] = useState<ImportBatchPage>(emptyImportBatchPage);
    const [detailPaperId, setDetailPaperId] = useState<string | null>(null);
    const [detailTab, setDetailTab] = useState<PaperDetailTab>("overview");
    const [detailEditing, setDetailEditing] = useState(false);
    const [detailPresentation, setDetailPresentation] = useState<'drawer' | 'page'>('drawer');
    const submittingParses = useRef(new Set<string>());
    const openingPapers = useMemo(() => new Set<string>(), [datasetScope]);
    const [pendingParses, setPendingParses] = useState(new Set<string>());
    const [searchMatch, setSearchMatch] = useState<PaperMatch>();
    const openDetail = (id: string, tab: PaperDetailTab = "overview", presentation: 'drawer' | 'page' = 'drawer', match?: PaperMatch) => {
        setSearchMatch(match);
        setPendingImport(null);
        setActiveTool(null); setDetailEditing(false); setDetailTab(tab); setDetailPaperId(id); setDetailPresentation(presentation);
        if (presentation === 'page') { setFolderId(dataRef.current.papers.find(paper => paper.id === id)?.folderId || null); setLibraryView('directory'); }
    };
    const [folderId, setFolderId] = useState<string | null>(null);
    const [libraryView, setLibraryView] = useState<LibraryView>("all");
    const [filters, setFilters] = useState<PaperFilters>(DEFAULT_PAPER_FILTERS);
    const [sort, setSort] = useState<PaperSort>('default');
    const [keyword, setKeyword] = useState("");
    const [includeContent, setIncludeContent] = useState(false);
    // The disposable reader cache alone cannot authorize a fresh note search.
    const [contentVerified, setContentVerified] = useState(false);
    const changeKeyword = (value: string) => {
        if (!value.trim()) setIncludeContent(false);
        setKeyword(value);
    };
    const [selection, setSelected] = useState<string[]>([]);
    const [draggedIds, setDraggedIds] = useState<string[]>([]);
    const [dropFolderId, setDropFolderId] = useState<string | null>(null);
    const [activeTool, setActiveTool] = useState<"search" | "filter" | "imports" | null>(null);
    const setSearchOpen = useCallback((open: boolean) => setActiveTool((current) => open ? "search" : current === "search" ? null : current), []);
    const [folderDialogOpen, setFolderDialogOpen] = useState(false);
    const [newFolderParent, setNewFolderParent] = useState<string | null>(null);
    const [editing, setEditing] = useState<PaperRecord | null>(null);
    const editingRevisionRef = useRef<number | null>(null);
    const [editError, setEditError] = useState<string | null>(null);
    const [folderName, setFolderName] = useState("");
    const [folderError, setFolderError] = useState(false);
    const applySnapshot = useCallback((next: PaperLibraryData) => {
        dataRef.current = next;
        setData(next);
    }, []);
    const applySaved = useCallback((saved: PersistedPaperLibrary) => {
        if (!saved.summaryOnly) requestSummary.current = false;
        setSummaryOnly(!!saved.summaryOnly);
        setMigrationId(saved.browserMigration?.id);
        canWriteRef.current = saved.canWrite;
        setCanWrite(saved.canWrite);
        applySnapshot(saved.data);
        setSnapshotReady(true);
        setLibraryActive(saved.active);
    }, [applySnapshot, sessionIdentity, datasetId]);
    const reload = useCallback(() => {
        if (datasetScopeRef.current !== datasetScope || !datasetScope.active)
            return null;
        if (busyRef.current) {
            if (!reloadPromiseRef.current)
                refreshPendingRef.current = true;
            return reloadPromiseRef.current;
        }
        if (reloadPromiseRef.current) return reloadPromiseRef.current;
        refreshPendingRef.current = false;
        const generation = ++syncGeneration.current;
        setLoading(true);
        const current = () => sessionIdentity === AgentAppsAuth.getSessionIdentity() && generation === syncGeneration.current && activeDatasetRef.current === datasetId && datasetScope.active;
        const request = Promise.all([
            loadPersistedPaperLibrary(datasetId, undefined, dataRef.current, requestSummary.current).then(saved => {
                if (!current())
                    return;
                loadedRef.current = true;
                setPersistenceError(null);
                setContentVerified(true);
                applySaved(saved);
            }).catch(error => {
                if (current()) {
                    if (needsAccessCheck(error)) {
                        takeReaderReturn(sessionIdentity, datasetId);
                        applySnapshot(emptyLibrary());
                        setSnapshotReady(false);
                        setImportPage(emptyImportBatchPage());
                        setCurrentImportPage(emptyImportBatchPage());
                        setAccessLost(true);
                    }
                    loadedRef.current = false;
                    canWriteRef.current = false;
                    setCanWrite(false);
                    setContentVerified(false);
                    setPersistenceError(error instanceof Error ? error.message : "无法加载已保存的文献，请重试");
                }
            }),
            Promise.all([listAcademicImportBatches(datasetId), listAcademicImportBatches(datasetId, undefined, 'current')]).then(([queue, currentQueue]) => {
                if (current()) {
                    setImportPage(queue);
                    setCurrentImportPage(currentQueue);
                    setSyncError(null);
                }
            }).catch(error => {
                if (current())
                    setSyncError(error instanceof Error ? error.message : "导入任务同步失败，请重试");
            }),
        ]).then(() => {}).finally(() => {
            if (current()) {
                lastRefresh.current = Date.now();
            }
            if (datasetScope.active && activeDatasetRef.current === datasetId) {
                setLoading(false);
                if (!current()) setSyncRevision(value => value + 1);
            }
            if (reloadPromiseRef.current === request)
                reloadPromiseRef.current = null;
        });
        reloadPromiseRef.current = request;
        return request;
    }, [datasetId, datasetScope, applySaved, sessionIdentity]);
    useEffect(() => {
        datasetScope.active = true;
        syncGeneration.current += 1;
        busyRef.current = false;
        reloadPromiseRef.current = null;
        loadedRef.current = false;
        canWriteRef.current = false;
        requestSummary.current = true;
        setSummaryOnly(false);
        setPendingImport(null);
        setCanWrite(false);
        setSaving(false);
        setConfirmingImport(false);
        setZoteroOpen(false);
        setBackupOpen(false);
        setBackingUp(false);
        zoteroKey.current = { signature: '', key: '' };
        setPersistenceError(null);
        setSyncError(null);
        setSelected([]);
        setSort("default");
        setKeyword("");
        setContentVerified(false);
        setIncludeContent(false);
        setFilters(DEFAULT_PAPER_FILTERS);
        setSnapshotReady(false);
        setLibraryActive(false);
        setImportPage(emptyImportBatchPage());
        setCurrentImportPage(emptyImportBatchPage());
        refreshPendingRef.current = false;
        setDetailPaperId(null);
        setFolderId(null);
        setLibraryView("all");
        applySnapshot(emptyLibrary());
        void reload();
        const onFocus = () => { if (Date.now() - lastRefresh.current > 15_000) void reload(); };
        const onVisibility = () => { if (document.visibilityState === "visible") onFocus(); };
        const onOnline = async () => {
            // An offline refresh may still be clearing permissions when connectivity returns.
            if (reloadPromiseRef.current) await reloadPromiseRef.current;
            void reload();
        };
        window.addEventListener("online", onOnline);
        window.addEventListener("focus", onFocus);
        document.addEventListener("visibilitychange", onVisibility);
        return () => {
            datasetScope.active = false;
            syncGeneration.current += 1;
            window.removeEventListener("online", onOnline);
            window.removeEventListener("focus", onFocus);
            document.removeEventListener("visibilitychange", onVisibility);
        };
    }, [datasetId, datasetScope, reload, applySnapshot, applySaved, sessionIdentity]);
    // A completed side operation must not invalidate the active write's
    // generation. Wait for any older read, then let reload queue behind writes.
    const revalidate = useCallback(() => {
        void (reloadPromiseRef.current || Promise.resolve()).then(() => { void reload(); });
    }, [reload]);
    const mutate = useCallback(async (operation: () => Promise<LibraryChanges>, notice: Omit<PaperNotification, "message"> = { id: "library-write", title: "论文保存失败" }, personal = false) => {
        if (datasetScopeRef.current !== datasetScope || !datasetScope.active || AgentAppsAuth.getSessionIdentity() !== sessionIdentity)
            throw new Error('文献库已切换，请重新打开后重试');
        if (busyRef.current || !loadedRef.current || (!personal && !canWriteRef.current))
            throw new Error('文献库尚未就绪、正在保存或没有编辑权限');
        busyRef.current = true;
        const generation = ++syncGeneration.current;
        setSaving(true);
        try {
            const changes = await operation();
            if (generation !== syncGeneration.current || activeDatasetRef.current !== datasetId || !datasetScope.active || AgentAppsAuth.getSessionIdentity() !== sessionIdentity)
                throw new Error('文献库已切换，请重新加载查看保存结果');
            applySnapshot(mergeLibraryChanges(dataRef.current, changes));
            resolve(notice.id);
        }
        catch (error) {
            if (needsAccessCheck(error)) revalidate();
            if (generation === syncGeneration.current && activeDatasetRef.current === datasetId)
                notify({ ...notice, message: error instanceof Error ? error.message : '保存失败，请重试' });
            throw error;
        }
        finally {
            if (generation === syncGeneration.current && activeDatasetRef.current === datasetId) {
                busyRef.current = false;
                setSaving(false);
            }
        }
    }, [datasetId, datasetScope, sessionIdentity, applySnapshot, notify, resolve, revalidate]);
    const confirmBrowserMigration = () => {
        if (!migrationId || disabled) return;
        modals.confirm({
            title: '将旧版浏览器资料合并到「' + title + '」？',
            content: '旧版数据未记录所属账号，可能包含他人的笔记和批注。请仅在确认资料属于你、可以交给当前资料库成员查看时合并。本机原件会保留。',
            okText: '确认归属并合并', cancelText: '取消',
            async onOk() {
                if (!isCurrentScope() || busyRef.current || !loadedRef.current || !canWriteRef.current) return;
                busyRef.current = true;
                ++syncGeneration.current;
                setConfirmingImport(true);
                try {
                    const saved = await loadPersistedPaperLibrary(datasetId, { id: migrationId, stillCurrent: isCurrentScope });
                    if (isCurrentScope()) {
                        applySaved(saved);
                        message.success('已核对旧版资料，当前论文集已刷新');
                    }
                } catch (error) {
                    if (isCurrentScope()) message.error(error instanceof Error ? error.message : '合并失败，已保留本机资料');
                } finally {
                    if (isCurrentScope()) {
                        busyRef.current = false;
                        setConfirmingImport(false);
                        setSyncRevision(value => value + 1);
                    }
                }
            },
        });
    };
    const restoreBackup = async (backup: PaperLibraryData, key: string) => {
        if (summaryOnly || !isCurrentScope() || disabled || busyRef.current || !loadedRef.current || !canWriteRef.current)
            throw new Error('文献库正在保存或没有编辑权限，请稍后重试');
        busyRef.current = true; ++syncGeneration.current; setConfirmingImport(true);
        try {
            const saved = await importZoteroSnapshot(datasetId, backup, 'library-backup', key);
            if (!isCurrentScope()) throw new Error('文献库已切换，请重新加载查看恢复结果');
            applySaved(saved); message.success('文献库数据已恢复');
        } finally {
            if (isCurrentScope()) { busyRef.current = false; setConfirmingImport(false); setSyncRevision(value => value + 1); }
        }
    };
    const importZotero = async (preview: ZoteroPreview, config: ZoteroImportConfig, options: ZoteroImportOptions) => {
        if (summaryOnly || !isCurrentScope() || disabled || busyRef.current || !loadedRef.current || !canWriteRef.current)
            throw new Error('文献库正在保存或没有编辑权限，请稍后重试');
        const signature = JSON.stringify([preview.source_id, listZoteroPapers(preview).map(paper => paper.key).sort()]);
        if (zoteroKey.current.signature !== signature) zoteroKey.current = { signature, key: uuidv4() };
        busyRef.current = true;
        ++syncGeneration.current;
        setConfirmingImport(true);
        const currentLibrary = () => {
            if (!isCurrentScope()) throw new Error('文献库已切换，请重新打开后重试');
            return dataRef.current;
        };
        try {
            const result = await executeZoteroImport({ datasetId, preview, config, options, getLibrary: currentLibrary,
                saveLibrary: async next => {
                    currentLibrary();
                    const saved = await importZoteroSnapshot(datasetId, next, preview.source_id, zoteroKey.current.key, listZoteroPapers(preview).map(paper => paper.key));
                    currentLibrary(); applySaved(saved);
                },
                storeAttachment: async (file, candidate) => {
                    currentLibrary();
                    try {
                        const saved = await storeZoteroAttachment(datasetId, file, candidate);
                        currentLibrary(); applySaved(saved);
                    } catch (error) {
                        const saved = (error as { library?: PersistedPaperLibrary }).library;
                        if (saved && isCurrentScope()) applySaved(saved);
                        throw error;
                    }
                },
            });
            if (isCurrentScope()) {
                if (result.failures?.length) notify({ id: 'zotero-import', title: 'Zotero 附件导入未完成', message: result.failures.join('\n'), action: { label: '继续导入', onClick: () => setZoteroOpen(true) } });
                else { resolve('zotero-import'); message.success(`Zotero 已入库：${result.imported} 篇文献，${result.attachments} 份附件；解析在后台进行`); }
            }
            return result;
        } catch (error) {
            if (isCurrentScope()) notify({ id: 'zotero-import', title: 'Zotero 导入未完成', message: error instanceof Error ? error.message : '导入失败，请重试', action: { label: '继续导入', onClick: () => setZoteroOpen(true) } });
            throw error;
        } finally {
            if (isCurrentScope()) { busyRef.current = false; setConfirmingImport(false); setSyncRevision(value => value + 1); }
        }
    };
    const imports = usePaperImports({ datasetId, dataState, dataRef, disabled, saving, confirmingImport, busyRef, loadedRef, canWriteRef, syncGeneration, reloadPromiseRef, reload, isCurrentScope, mutate, applySnapshot, setConfirmingImport, setSyncRevision, libraryView, folderId, onUploadPdf, notify, resolve });
    const { openImport, resumeAssociation } = imports;
    const updatePaper = async (id: string, changes: { status: ReadingStatus }) => {
        const current = dataRef.current.papers.find(p => p.id === id);
        if (!current)
            return;
        try {
            await mutate(() => patchLibraryPaper(datasetId, current, changes), { id: `paper-status:${id}`, title: `《${current.metadata.title}》阅读状态保存失败`, action: { label: "查看论文", onClick: () => openDetail(id) } }, true);
        }
        catch { /* Preserve the server state and visible error. */ }
    };
    const markPaperOpened = async (id: string) => {
        const paper = dataRef.current.papers.find(item => item.id === id);
        if (paper?.status !== 'unread' || !isCurrentScope() || openingPapers.has(id)) return;
        openingPapers.add(id);
        const generation = syncGeneration.current;
        try {
            const changes = await patchLibraryPaper(datasetId, paper, { status: 'reading', status_if_unread: true });
            if (!isCurrentScope()) return;
            if (generation !== syncGeneration.current || busyRef.current || reloadPromiseRef.current) {
                void (reloadPromiseRef.current || Promise.resolve()).then(() => { void reload(); });
                return;
            }
            const status = changes.data.papers.find(item => item.id === id)?.status;
            if (status) applySnapshot({ ...dataRef.current, papers: dataRef.current.papers.map(item => item.id === id ? { ...item, status } : item) });
            resolve(`paper-status:${id}`);
        } catch (error) {
            if (!isCurrentScope()) return;
            if (needsAccessCheck(error)) revalidate();
            notify({ id: `paper-status:${id}`, title: `《${paper.metadata.title}》阅读状态保存失败`, message: error instanceof Error ? error.message : '保存失败，请重试' });
        } finally {
            openingPapers.delete(id);
        }
    };
    const needsFullRead = summaryOnly && (!!detailPaperId || includeContent || !!pendingImport);
    useEffect(() => {
        // Do not coalesce a full read with a list refresh already in flight.
        // A later completion or mutation reruns this effect with fresh state.
        if (!needsFullRead || loading || saving || confirmingImport || persistenceError || accessLost) return;
        requestSummary.current = false;
        void reload();
    }, [needsFullRead, loading, saving, confirmingImport, persistenceError, accessLost, reload]);
    useEffect(() => {
        if (!pendingImport || summaryOnly || !snapshotReady || saving || confirmingImport || persistenceError || !isCurrentScope()) return;
        setPendingImport(null);
        if (!canWrite) return;
        if (pendingImport === 'zotero') setZoteroOpen(true);
        else if (pendingImport === 'restore') setBackupOpen(true);
        else if (pendingImport === 'upload') openImport('upload');
        else resumeAssociation(pendingImport);
    }, [pendingImport, summaryOnly, snapshotReady, saving, confirmingImport, persistenceError, canWrite, openImport, resumeAssociation]);
    const queueImport = (action: NonNullable<typeof pendingImport> | 'identifier' | 'bibliography') => {
        setActiveTool(null);
        if (action === 'identifier' || action === 'bibliography') {
            // These forms work immediately. A slower full read must not
            // replace a new draft with an older upload or detail request.
            setPendingImport(null);
            if (summaryOnly) setDetailPaperId(null);
            openImport(action);
            return;
        }
        setDetailPaperId(null);
        setPendingImport(action);
    };
    useEffect(() => {
        if (summaryOnly || !detailPaperId || !snapshotReady || !isCurrentScope()) return;
        if (!dataRef.current.papers.some(p => p.id === detailPaperId)) {
            setDetailPaperId(null);
            message.warning('该论文已不在当前论文集，请刷新后重试');
            return;
        }
        void markPaperOpened(detailPaperId);
    }, [detailPaperId, summaryOnly, snapshotReady]);
    const deleteCollectionTag = async (tag: string) => {
        await mutate(() => deleteLibraryTag(datasetId, tag), { id: `delete-tag:${tag}`, title: '论文集标签删除失败' });
        setFilters(current => ({ ...current, tags: current.tags.filter(item => item !== tag) }));
    };
    const updatePaperTags = (paper: PaperRecord, change: PaperTagChange) => mutate(() => {
        const current = dataRef.current.papers.find(item => item.id === paper.id);
        if (!current) throw new Error('此论文不存在，请刷新列表');
        const tags = 'add' in change
            ? [...current.tags, ...change.add.filter(tag => !current.tags.includes(tag))]
            : current.tags.filter(tag => tag !== change.remove);
        return patchLibraryPaper(datasetId, current, { tags });
    }, { id: `paper-tags:${paper.id}`, title: `《${paper.metadata.title}》标签保存失败` });
    const updateReadingStatuses = async (papers: PaperRecord[], status: ReadingStatus) => {
        const failed: { paper: PaperRecord; message: string }[] = [];
        const succeeded = new Set<string>();
        try {
            await mutate(async () => {
                for (const paper of papers) {
                    if (!isCurrentScope()) break;
                    try {
                        const changes = await patchLibraryPaper(datasetId, paper, { status });
                        if (!isCurrentScope()) break;
                        applySnapshot(mergeLibraryChanges(dataRef.current, changes));
                        succeeded.add(paper.id);
                    } catch (error) {
                        if (needsAccessCheck(error)) throw error;
                        failed.push({ paper, message: error instanceof Error ? error.message : '保存失败，请重试' });
                    }
                }
                return { data: emptyLibrary() };
            }, { id: 'reading-status-batch', title: '批量阅读状态保存失败' }, true);
            if (!isCurrentScope()) return;
            setSelected(current => current.filter(id => !succeeded.has(id)));
            if (failed.length) {
                notify({ id: 'reading-status-batch', title: `阅读状态：${succeeded.size} 篇成功，${failed.length} 篇失败`,
                    message: failed.map(({ paper, message }) => `《${paper.metadata.title}》：${message}`).join('；'),
                    action: { label: '仅重试失败项', onClick: () => updateReadingStatuses(failed.map(item => item.paper), status) } });
                setActiveTool('imports');
            } else message.success(`已将 ${succeeded.size} 篇论文标为${statusLabel[status]}`);
        } catch { /* Mutation notification retains the failure. */ }
    };
    useEffect(() => {
        if (syncRevision > 0)
            void reload();
    }, [syncRevision, reload]);
    useEffect(() => {
        if (!saving && !confirmingImport && refreshPendingRef.current)
            void reload();
    }, [saving, confirmingImport, reload]);
    useEffect(() => {
        const active = libraryActive || importPage.notification.active > 0
            || dataState.attachments.some(attachment => ['parsing', 'queued'].includes(attachment.parse || '') && !pdfIRQuotaWaiting(attachment.pdf_structure))
            || dataState.attachments.some(attachment => ['pending', 'processing'].includes(attachment.academicState?.status || ''));
        if (!snapshotReady || loading || saving || confirmingImport || !active)
            return;
        const timer = setTimeout(() => { if (document.visibilityState !== 'hidden') void reload(); }, 12000);
        return () => clearTimeout(timer);
    }, [dataState, libraryActive, importPage, snapshotReady, loading, saving, confirmingImport, reload]);
    const libraryIndex = useMemo(() => indexLibrary(dataState), [dataState]);
    useEffect(() => {
        if (!snapshotReady) return;
        for (const notice of notifications.filter(item => item.id.startsWith('identity:'))) {
            const documentId = notice.id.slice('identity:'.length);
            if (!libraryIndex.failedIdentities.has(documentId)) resolve(notice.id);
        }
    }, [libraryIndex, snapshotReady, notifications, resolve]);
    const materialByPaper = libraryIndex.materials;
    const scoped = useMemo(() => libraryView === 'directory' ? papersInView(data, folderId) : data.papers, [data, folderId, libraryView]);
    const collectionTags = useMemo(() => getPaperTags([...(data.collectionTags || []), ...data.papers.flatMap(paper => paper.tags)]).sort(paperTagOrder.compare), [data.collectionTags, data.papers]);
    const viewed = useMemo(() => filterLibraryView(scoped, libraryView), [scoped, libraryView]);
    const waitingForContent = includeContent && (!contentVerified || summaryOnly);
    const scopedNotes = includeContent && !waitingForContent ? data.notes : undefined;
    const searchIndex = useMemo(() => indexPaperQuery(viewed, scopedNotes, materialByPaper), [viewed, scopedNotes, materialByPaper]);
    const query = useMemo(() => searchIndex(keyword), [searchIndex, keyword]);
    const matches = useMemo(() => filterPaperRecords(query.papers, libraryIndex.attachments, filters), [query, libraryIndex, filters]);
    const visible = useMemo(() => {
        if (waitingForContent) return [];
        if (sort === 'default') return matches;
        return [...matches].sort((a, b) => {
            if (sort === 'title') return paperTagOrder.compare(a.metadata.title, b.metadata.title);
            if (sort === 'year') return (b.metadata.year || 0) - (a.metadata.year || 0);
            return (b.metadata.citationCount ?? -1) - (a.metadata.citationCount ?? -1);
        });
    }, [matches, sort, waitingForContent]);
    const [listPage, setListPage] = useState(1);
    const listScrollRef = useRef<HTMLDivElement>(null);
    const pageSize = 50;
    const currentPage = Math.min(listPage, Math.max(1, Math.ceil(visible.length / pageSize)));
    const pagePapers = visible.slice((currentPage - 1) * pageSize, currentPage * pageSize);
    const restoreScroll = useRef<number | null>(null);
    const returning = useRef(false);
    useEffect(() => {
        if (returning.current) {
            returning.current = false;
            return;
        }
        setListPage(1);
        setSelected([]);
    }, [datasetId, libraryView, folderId, keyword, includeContent, filters, sort]);
    useEffect(() => {
        if (waitingForContent) return;
        if (listScrollRef.current) listScrollRef.current.scrollTop = restoreScroll.current ?? 0;
        restoreScroll.current = null;
    }, [currentPage, datasetId, libraryView, folderId, keyword, includeContent, waitingForContent, filters, sort]);
    useEffect(() => {
        if (!snapshotReady || !isCurrentScope()) return;
        const saved = takeReaderReturn(sessionIdentity, datasetId);
        if (!saved || (saved.folderId && !dataRef.current.folders.some(folder => folder.id === saved.folderId))) return;
        returning.current = true;
        restoreScroll.current = saved.scrollTop;
        setLibraryView(saved.view);
        setFolderId(saved.folderId);
        setFilters({ ...saved.filters });
        setKeyword(saved.keyword);
        setIncludeContent(saved.includeContent);
        setSort(saved.sort);
        setListPage(saved.page);
    }, [snapshotReady, sessionIdentity, datasetId]);
    const openReader = onOpenAttachment && ((documentId: string) => {
        rememberReaderReturn(sessionIdentity, datasetId, {
            folderId, view: libraryView, filters, keyword, includeContent, sort, page: currentPage,
            scrollTop: listScrollRef.current?.scrollTop ?? 0,
        });
        onOpenAttachment(documentId);
    });
    // Background refreshes can remove a paper from a filtered result. No
    // action (including export and workflow launch) should receive hidden IDs.
    const resultIds = useMemo(() => new Set(visible.map(item => item.id)), [visible]);
    const selected = useMemo(() => selection.filter(id => resultIds.has(id)), [selection, resultIds]);
    useEffect(() => {
        if (selected.length !== selection.length) setSelected(current => current.filter(id => resultIds.has(id)));
    }, [selection, selected]);
    const selectedIds = useMemo(() => new Set(selected), [selected]);
    const selectedPapers = useMemo(() => visible.filter(item => selectedIds.has(item.id)), [visible, selectedIds]);
    const selectedPageCount = pagePapers.filter(item => selectedIds.has(item.id)).length;
    const allOnPage = pagePapers.length > 0 && selectedPageCount === pagePapers.length;
    const togglePage = (checked: boolean) => {
        const next = new Set(selected);
        for (const { id } of pagePapers) {
            if (checked) next.add(id);
            else next.delete(id);
        }
        if (next.size > batchLimit) return void message.warning(`一次最多选择 ${batchLimit} 篇，请先缩小筛选范围`);
        setSelected([...next]);
    };
    const exportPapers = selectedPapers.length ? selectedPapers : visible;
    const downloadBackup = async () => {
        if (backingUp || !isCurrentScope()) return;
        setBackingUp(true);
        try {
            const full = await readLibraryBackup(datasetId);
            if (isCurrentScope()) downloadLibraryJson(full, title, true, datasetId);
        } catch {
            if (isCurrentScope()) message.error('未能获取完整的论文集备份，请重试');
        } finally {
            if (isCurrentScope()) setBackingUp(false);
        }
    };
    const getSavedPapers = async (selection: PaperRecord[]) => {
        const library = await loadPaperLibraryForExport(datasetId);
        if (!isCurrentScope()) throw new Error('论文集已切换');
        const { papers: byId, materials } = indexLibrary(library);
        const papers = selection.map(paper => {
            const saved = byId.get(paper.id);
            if (!saved) throw new Error(`《${paper.metadata.title}》已移出论文集，请刷新后重试`);
            const current = citationRecord(saved, materials.get(saved.id)?.primary);
            const viewedCitation = citationRecord(paper, materialByPaper.get(paper.id)?.primary);
            if (citationArxiv(current) !== citationArxiv(viewedCitation)) {
                throw new Error(`《${paper.metadata.title}》的 arXiv 编号或版本已变化，请刷新后核对`);
            }
            return current;
        });
        return { papers, library };
    };
    const withSavedPapers = async (selection: PaperRecord[], action: (papers: PaperRecord[], library: PaperLibraryData) => void) => {
        try {
            const { papers, library } = await getSavedPapers(selection);
            action(papers, library);
        } catch (error) {
            if (isCurrentScope()) Modal.warning({ title: '无法导出引用', content: error instanceof Error ? error.message : '读取已保存的题录失败，请重试' });
        }
    };
    const copyCitation = async (item: PaperRecord, style: CitationStyle) => {
        try {
            const text = getSavedPapers([item]).then(({ papers }) => formatCitation(papers[0], style));
            await copySavedCitation(text, '复制失败，请重试');
            if (isCurrentScope()) message.success(`已复制${citationLabel[style]}引用`);
        } catch (error) {
            if (isCurrentScope()) Modal.warning({ title: '无法复制引用', content: error instanceof Error ? error.message : '复制失败，请重试' });
        }
    };
    const hasFilters = hasPaperFilters(filters);
    const confirmedDocument = (id: string) => {
        const identity = libraryIndex.identities.get(id);
        const paper = libraryIndex.papers.get(id);
        if (paper?.associationConflict || (paper?.academicWorkId && identity?.state.paper_id && paper.academicWorkId !== identity.state.paper_id))
            return undefined;
        return identity?.state.kind === 'paper' && identity.state.paper_id ? identity.state.document_id : undefined;
    };
    const selectedDocuments = selectedPapers.map(item => confirmedDocument(item.id)).filter((id): id is string => !!id);
    const hasStoredPdf = (id: string) => !!materialByPaper.get(id)?.primary;
    const missingPrimary = (id: string) => !!materialByPaper.get(id)?.unavailablePrimary;
    const selectionError = [
        selectedPapers.some(item => missingPrimary(item.id)) ? '所选文献的主 PDF 暂不可用，请查看附件并核对版本' : '',
        selectedPapers.some(item => !hasStoredPdf(item.id) && !missingPrimary(item.id)) ? '所选文献尚未关联入库 PDF，请先添加 PDF' : '',
        selectedPapers.some(item => hasStoredPdf(item.id) && !confirmedDocument(item.id)) ? '所选文献的论文身份尚未确认，请先识别或手动确认' : '',
    ].filter(Boolean).join('；') || undefined;
    const stats = useMemo(() => ({
        total: data.papers.length,
        important: data.papers.filter((item) => item.important).length,
    }), [data.papers]);
    const addFolder = async () => {
        const name = folderName.trim();
        if (disabled || busyRef.current || !name)
            return;
        const parent = newFolderParent, id = uuidv4();
        try {
            await mutate(() => createLibraryFolder(datasetId, id, name, parent), { id: "folder-create", title: `目录「${name}」创建失败`, action: { label: "继续创建", onClick: () => { setActiveTool(null); setFolderDialogOpen(true); } } });
            setFolderError(false);
            setFolderName('');
            setFolderDialogOpen(false);
            setLibraryView('directory');
            setFolderId(id);
            setDetailPaperId(null);
            message.success('目录已创建');
        }
        catch (error) {
            setFolderError(true);
        }
    };
    const currentFolder = data.folders.find(folder => folder.id === folderId);
    useEffect(() => {
        if (snapshotReady && folderId && !currentFolder && libraryView === 'directory') {
            setFolderId(null);
            setLibraryView('all');
            message.info('原文件夹已不存在，已返回全部论文');
        }
    }, [snapshotReady, folderId, currentFolder, libraryView]);
    const selectView = (id: string | null, view: LibraryView) => { setPendingImport(null); setFolderId(view === 'directory' ? id : null); setLibraryView(view); setSelected([]); setDetailPaperId(null); };
    const openFolderDialog = (parentId: string | null) => { setNewFolderParent(parentId); setFolderName(''); setFolderError(false); setFolderDialogOpen(true); };
    const deleteFolder = (id: string) => {
        const folder = data.folders.find(f => f.id === id);
        if (!folder || disabled)
            return;
        const descendants = descendantFolderIds(data.folders, folder.id), count = data.papers.filter(p => paperBelongsToFolders(p, descendants)).length;
        modals.confirm({ title: `删除「${folder.name}」及其子目录？`, content: `将移除 ${descendants.size} 个目录，涉及 ${count} 篇论文。${folder.parentId ? '这些归属将移至上一级文件夹。' : '论文仍可在全部论文中找到。'}其他文件夹归属、原文件、附件、笔记和收藏均保留。`, okText: '删除目录', okButtonProps: { danger: true }, onOk: async () => { await mutate(() => deleteLibraryFolder(datasetId, folder), { id: `folder-delete:${folder.id}`, title: `目录「${folder.name}」删除失败` }); if (folderId && descendants.has(folderId)) selectView(folder.parentId || null, folder.parentId ? 'directory' : 'all'); } });
    };
    const dropPapers = async (papers: PaperRecord[]) => {
        if (disabled || busyRef.current)
            return;
        const ids = papers.map(paper => paper.id);
        await mutate(async () => {
            const changes = await deleteLibraryPapers(datasetId, papers);
            if (changes.cleanupPending)
                notify({ id: "paper-delete-cleanup", title: "论文已删除，文件清理未完成", message: "论文已从本库删除；部分源文件或检索数据清理失败，请联系管理员检查。" });
            return changes;
        }, { id: `paper-delete:${papers.map(paper => paper.id).sort().join(",")}`, title: `${papers.length} 篇论文删除失败` });
        setSyncRevision(value => value + 1);
        setSelected(current => current.filter(id => !ids.includes(id)));
        if (editing && ids.includes(editing.id))
            setEditing(null);
    };
    const activeParseDeleteReason = "有 PDF 解析或阅读准备任务正在排队或运行，请等待结束后再删除";
    const hasActiveParse = (paper: PaperRecord) => {
        const attachments = materialByPaper.get(paper.id)?.pdfs || [];
        return ["parsing", "queued"].includes(paper.parse) || attachments.some(attachment =>
            ["queued", "running"].includes(attachment.pdf_structure?.status || "") ||
            ["queued", "parsing"].includes(attachment.parse || "") ||
            (attachment.contentRef && pendingParses.has(JSON.stringify([datasetId, attachment.contentRef]))));
    };
    const selectedHasActiveParse = selectedPapers.some(hasActiveParse);
    const confirmDeletePapers = (ids: string[]) => {
        const papers = dataRef.current.papers.filter(p => ids.includes(p.id));
        if (!papers.length || papers.some(hasActiveParse)) return;
        modals.confirm({
            title: `彻底删除 ${papers.length} 篇论文？`,
            content: <><ul style={{ maxHeight: 180, overflow: 'auto', paddingLeft: 20 }}>{papers.map(paper =>
                <li key={paper.id}>{paper.metadata.title}</li>)}</ul>将删除这些论文在本库中的原文件、附件和笔记，无法撤销。其他知识库中的副本不受影响。若只想整理目录，请选择“从文件夹中移出”。</>,
            okText: '彻底删除', cancelText: '取消', okButtonProps: { danger: true },
            onOk: async () => {
                if (!isCurrentScope()) return;
                try {
                    await dropPapers(papers);
                } catch (error) {
                    if (!isCurrentScope()) return;
                    if ((error as {response?: {status?: number}})?.response?.status !== 409) throw error;
                    setSelected([]);
                    message.warning('论文、附件或笔记有变动，未执行删除。请核对最新内容后重新选择。');
                    revalidate();
                }
            },
        });
    };
    const placePapers = async (items: PaperRecord[], target: string | null, source = '') => {
        if (disabled || busyRef.current || !isCurrentScope() || source === target || (!source && !target)) return;
        const papers = items.filter(paper => source ? memberships(paper).has(source) : !memberships(paper).has(target!));
        if (!papers.length) {
            message.info('所选论文已在该文件夹中');
            return;
        }
        const ids = new Set(papers.map(paper => paper.id));
        const action = !target ? '移出' : source ? '移动' : '添加';
        try {
            await mutate(() => moveLibraryPapers(datasetId, papers, target, source), {
                id: `paper-move:${[...ids].sort().join(",")}`, title: `${papers.length} 篇论文${action}失败`,
            });
            setSelected(current => current.filter(id => !ids.has(id)));
            message.success(`已${action} ${papers.length} 篇文献`);
        } catch { /* The mutation notification retains the failure. */ }
    };
    const paths = useMemo(() => filingPaths(data.folders), [data.folders]);
    const [menuPaper, setMenuPaper] = useState<string | null>(null);
    const filingMenu = (items: PaperRecord[]) => {
        const { counts, source } = filingScope(items, libraryView === 'directory' ? folderId : null);
        const targets = (from = '') => [...paths].map(([id, label]) => ({
            key: `folder:${from}:${id}`, label, disabled: from ? from === id : counts.get(id) === items.length,
            onClick: () => void placePapers(items, id, from),
        }));
        const removals = [...counts].filter(([id]) => paths.has(id)).map(([id, count]) => ({
            key: `remove:${id}`, label: `${paths.get(id)}（${count} 篇）`, onClick: () => void placePapers(items, null, id),
        }));
        return [
            { key: 'add-to', label: '添加到文件夹', disabled: disabled || !paths.size, children: targets() },
            ...(source && paths.has(source) && paths.size > 1 ? [{
                key: 'move', label: `从「${paths.get(source)}」移动到`, disabled, children: targets(source),
            }] : []),
            ...(removals.length ? [{ key: 'unfile', label: '从文件夹中移出', disabled, children: removals }] : []),
        ];
    };
    const endPaperDrag = () => {
        setDraggedIds([]);
        setDropFolderId(null);
    };
    const saveEdits = async (edits: PaperEdits) => {
        if (summaryOnly || disabled || busyRef.current || !editing)
            return false;
        const latest = dataRef.current.papers.find(p => p.id === editing.id);
        if (!latest) {
            setEditError('论文已被移除，请重新加载');
            return false;
        }
        const next = applyPaperEdits(latest, edits);
        setEditError(null);
        try {
            await mutate(() => patchLibraryPaper(datasetId, { ...latest, revision: editingRevisionRef.current || editing.revision }, { metadata: next.metadata, tags: next.tags }), { id: `paper-edit:${latest.id}`, title: `《${latest.metadata.title}》题录保存失败`, action: { label: "查看论文", onClick: () => openDetail(latest.id) } });
            const saved = dataRef.current.papers.find(p => p.id === editing.id)!;
            editingRevisionRef.current = saved.revision;
            setEditing(saved);
            message.success('文献信息已保存');
            return true;
        }
        catch (error) {
            setEditError('修改尚未保存，已保留当前输入；请重试或查看通知。');
            return false;
        }
    };
    const primaryAttachment = (paperId: string) => materialByPaper.get(paperId)?.primary;
    const primaryDocument = (paperId: string) => primaryAttachment(paperId)?.contentRef;
    const originalUrl = (item: PaperRecord) => safePaperUrl(primaryAttachment(item.id)?.sourceUrl) || safePaperUrl(item.sourceUrl) || paperLink(item);
    const parseRequestKey = (document: string) => JSON.stringify([datasetId, document]);
    const reparseDisabledReason = (document?: string) => !canWrite ? '当前文档为只读'
        : !canParse ? '文档解析服务当前不可用'
        : !document ? '请先添加 PDF 附件'
        : pendingParses.has(parseRequestKey(document)) ? '正在提交解析请求'
        : undefined;
    const menuParseDisabledReason = (item: PaperRecord) => reparseDisabledReason(primaryDocument(item.id)) ||
        (['parsing', 'queued'].includes(item.parse) && !pdfIRQuotaWaiting(primaryAttachment(item.id)?.pdf_structure) ? 'PDF 结构正在解析' : undefined);
    const submitPaperParse = async (document: string, force: boolean) => {
        const key = parseRequestKey(document);
        if (!isCurrentScope() || disabled || !canWriteRef.current || busyRef.current)
            throw new Error('当前文档暂不可编辑');
        const reason = reparseDisabledReason(document);
        if (reason || submittingParses.current.has(key))
            throw new Error(reason || '正在提交解析请求');
        submittingParses.current.add(key);
        setPendingParses(new Set(submittingParses.current));
        try {
            const state = await requestPdfIR(datasetId, document, force);
            if (isCurrentScope()) {
                resolve(`reparse:${document}`);
                await reload();
            }
            return state;
        } catch (error) {
            if (isCurrentScope()) notify({ id: `reparse:${document}`, title: 'PDF 解析任务提交失败', message: pdfIRSubmissionMessage(error) });
            throw error;
        } finally {
            submittingParses.current.delete(key);
            if (datasetScope.active) setPendingParses(new Set(submittingParses.current));
        }
    };
    const reparseFromMenu = (item: PaperRecord) => {
        const document = primaryDocument(item.id);
        if (!document || disabled || menuParseDisabledReason(item)) return;
        void submitPaperParse(document, true).catch(() => {});
    };
    const renderImportance = (item: PaperRecord) => (<PaperImportanceButton important={item.important} disabled={personalDisabled} onError={error => {
        if (isCurrentScope()) notify({ id: `paper-star:${item.id}`, title: `《${item.metadata.title}》重点标记保存失败`, message: error instanceof Error ? error.message : '标记保存失败，请重试' });
    }} onToggle={async (important) => {
        await mutate(async () => {
            if (!item.academicWorkId) throw new Error('论文身份尚未保存');
            await setPaperImportance(datasetId, item.academicWorkId, important, true);
            const current = dataRef.current;
            return { data: { ...emptyLibrary(), papers: current.papers.filter(p => p.id === item.id).map(p => ({ ...p, important })),
                attachments: current.attachments.filter(a => a.paperId === item.id), notes: current.notes.filter(n => n.paperId === item.id) } };
        }, { id: `paper-star:${item.id}`, title: `《${item.metadata.title}》重点标记保存失败` }, true);
    }}/>);
    const detailPaper = !summaryOnly && detailPaperId ? libraryIndex.papers.get(detailPaperId) : undefined;
    const noteScope = { dataset: datasetId, isCurrentScope, onAccessFailure: revalidate };
    const detailContent = detailPaper && (<PaperDetailDrawer noteScope={noteScope} datasetId={datasetId} mode={detailPresentation} importanceControl={renderImportance(detailPaper)} key={`${detailPaperId}:${detailTab}:${detailEditing}`} initialTab={detailTab} searchMatch={searchMatch} initialEditing={detailEditing} academic={libraryIndex.identities.get(detailPaper.id)} editError={editError} onBibliographyUpdated={() => { void reload(); }} onEdit={() => { editingRevisionRef.current = detailPaper.revision; setEditing(data.papers.find(item => item.id === detailPaperId)!); setEditError(null); }} onSave={saveEdits} onRetryIdentification={async () => {
                const document = paperDocument(dataRef.current, detailPaper.id)?.state.document_id;
                if (!document)
                    throw new Error("请先关联 PDF 附件");
                try {
                    await updatePaperIdentity(document, { reidentify: true }, true);
                    if (isCurrentScope()) resolve(`identity:${document}`);
                } catch (error) {
                    if (needsAccessCheck(error)) revalidate();
                    if (isCurrentScope()) notify({ id: `identity:${document}`, title: `《${detailPaper.metadata.title}》自动识别重试失败`, message: error instanceof Error ? error.message : "重试提交失败，请重试", action: { label: "查看论文", onClick: () => openDetail(detailPaper.id) } });
                    throw error;
                }
                if (isCurrentScope()) revalidate();
            }} onOpenAttachment={openReader} paper={detailPaper} onReparse={submitPaperParse} reparseDisabledReason={reparseDisabledReason} data={dataState} onNotification={notify} onNotificationResolved={resolve} onClose={() => setDetailPaperId(null)} onAddNote={async (id, content) => { await mutate(() => addLibraryNote(datasetId, detailPaper.id, id, content), { id: `paper-note:${detailPaper.id}`, title: `《${detailPaper.metadata.title}》笔记保存失败`, action: { label: "查看笔记", onClick: () => openDetail(detailPaper.id, "notes") } }); }} disabled={disabled} personalDisabled={personalDisabled} onStatusChange={status => updatePaper(detailPaper.id, { status })} onSetPrimaryAttachment={async attachment => {
                await mutate(() => patchLibraryPaper(datasetId, detailPaper, { primary_attachment_id: attachment.id }), { id: `paper-primary:${detailPaper.id}`, title: '主附件设置失败', action: { label: '查看附件', onClick: () => openDetail(detailPaper.id, 'attachments', detailPresentation) } });
            }} onOpenPaper={id => openDetail(id, 'relations', detailPresentation)} onAddPdf={() => openImport('upload', detailPaper.id)} onDetachAttachment={async (attachment) => { await mutate(() => detachLibraryAttachment(datasetId, detailPaper, attachment.id), { id: `paper-attachment:${attachment.id}`, title: `附件「${attachment.name}」移除关联失败`, action: { label: "查看附件", onClick: () => openDetail(detailPaper.id, "attachments") } }); }}/>);
    const libraryNotices: PaperNotification[] = [
        ...(persistenceError ? [{ id: "library-load", title: "论文库加载失败", message: persistenceError,
            action: { label: "重新加载", disabled: loading || saving, onClick: () => { void reload(); } } }] : []),
        ...Array.from(libraryIndex.failedIdentities.values(), attachment => ({
                id: `identity:${attachment.contentRef}`,
                title: `《${libraryIndex.papers.get(attachment.paperId)?.metadata.title || attachment.name}》自动识别失败`,
                message: attachment.academicState?.error || "PDF 已保存，请重试自动识别或手动确认论文信息。",
                action: { label: "查看论文", onClick: () => openDetail(attachment.paperId) },
            })),
        ...notifications,
    ];
    if (accessLost) return <Alert type="warning" showIcon message="当前无法访问此论文集" description="访问权限已变化或论文集已移除。"
        action={<Button onClick={() => window.location.reload()}>重新加载</Button>} />;
    return (<DndContext sensors={dragSensors} collisionDetection={pointerWithin} accessibility={{
            screenReaderInstructions: { draggable: "拖到左侧文件夹以添加文献，保留原有归属。键盘操作请使用文献操作菜单中的添加到文件夹。" },
            announcements: {
                onDragStart: () => "已开始拖动文献，请移到左侧文件夹。",
                onDragOver: ({ over }: DragOverEvent) => over ? `目标文件夹：${data.folders.find((folder) => folder.id === over.id)?.name || ""}` : "请移到左侧文件夹。",
                onDragEnd: () => "拖动结束。",
                onDragCancel: () => "已取消拖动。",
            },
        }} onDragStart={({ active }: DragStartEvent) => {
            if (disabled || busyRef.current)
                return;
            const item = data.papers.find((paper) => paper.id === (active.data.current?.paperId || active.id));
            if (!item)
                return;
            const ids = selectedIds.has(item.id) ? selectedPapers.map((paper) => paper.id) : [item.id];
            setDraggedIds(ids);
        }} onDragEnd={({ over }: DragEndEvent) => {
            if (over && data.folders.some(folder => folder.id === over.id))
                void placePapers(draggedIds.flatMap(id => resultIds.has(id) ? libraryIndex.papers.get(id) ?? [] : []), String(over.id));
            endPaperDrag();
        }} onDragCancel={endPaperDrag}>
    <section className="paper-library">
      {modalHost}
      <header className="paper-library-head">
        <div className="paper-library-heading">
          {onBack && <Button className="paper-library-back" type="text" icon={<ArrowLeftOutlined />} aria-label={backLabel} title={backLabel} onClick={onBack} />}
          <PaperBreadcrumb libraryName={title} onKnowledgeClick={onBack} listHref={listHref} listLabel={listLabel} backLabel={backLabel} />

        </div>
        <div className="paper-library-tools" role="toolbar" aria-label="文献工具">
          <PaperSearch open={activeTool === "search"} value={keyword} onChange={changeKeyword} onOpenChange={setSearchOpen}/>
          <Popover trigger="click" placement="bottomRight" align={{ overflow: { adjustX: true, adjustY: true, shiftX: true, shiftY: true } }} arrow={false} destroyOnHidden overlayClassName="paper-library-tool-popover" open={activeTool === "filter"} onOpenChange={(open: boolean) => setActiveTool((current) => open ? "filter" : current === "filter" ? null : current)} content={<div role="dialog" aria-label="筛选文献" onKeyDown={(event) => {
                if (event.key === "Escape")
                    setActiveTool(null);
            }}>
              <PaperFilterPanel papers={data.papers} tags={collectionTags} value={filters} onChange={setFilters}/>
            </div>}>
            <Button type="text" className={`paper-library-tool ${hasFilters ? "is-active" : ""}`} icon={<FilterOutlined />} aria-label="筛选" aria-expanded={activeTool === "filter"}>筛选{hasFilters && <span className="paper-library-tool-dot" aria-hidden="true"/>}</Button>
          </Popover>
          <Dropdown trigger={["click"]} placement="bottomRight" onOpenChange={(open: boolean) => {
            if (open)
                setActiveTool(null);
        }} menu={{ items: [{
                    type: "group", label: `${selectedPapers.length ? "已选文献" : "当前结果"} · ${exportPapers.length} 篇`,
                    children: [...(["bib", "ris", "csv"] as const).map((exportFormat) => ({ key: exportFormat, disabled: !exportPapers.length, label: exportFormat === "bib" ? "BibTeX（.bib）· LaTeX 写作" : exportFormat === "ris" ? "RIS（.ris）· 文献管理" : "CSV（.csv）· 表格整理",
                        onClick: () => withSavedPapers(exportPapers, (papers, library) => downloadPaperCitations({ papers, folders: library.folders }, exportFormat, title)),
                    })), { key: 'csl', disabled: !exportPapers.length, label: 'CSL JSON（.json）', onClick: () => withSavedPapers(exportPapers, (papers, library) => downloadLibraryJson({ ...library, papers }, title)) }],
                }, { type: 'divider' }, { key: 'backup', label: '完整数据备份（JSON，不含 PDF 文件）', disabled: saving || confirmingImport, onClick: downloadBackup }] }}>
            <Button type="text" className="paper-library-tool" icon={<ExportOutlined />} aria-label="导出" loading={backingUp} title="导出题录或包含笔记、批注与附件引用的数据备份" disabled={!snapshotReady}>导出</Button>
          </Dropdown>
          <Tooltip title="预设 / AI 阅读准备"><Button type="text" className="paper-library-tool" icon={<SettingOutlined />} aria-label="预设 / AI 阅读准备" onClick={() => { setActiveTool(null); setReadingPreferencesOpen(true); }}>预设</Button></Tooltip>
          <ReadingPreferencesModal open={readingPreferencesOpen} onClose={() => setReadingPreferencesOpen(false)} />
          <PaperImportStatus key={datasetId} datasetId={datasetId} page={importPage} currentPage={currentImportPage} notifications={libraryNotices} syncError={syncError} refreshing={loading} onRefresh={() => { void reload(); }} canWrite={canWrite} onOpenPaper={id => openDetail(id)} onResumeAssociation={queueImport} open={activeTool === "imports"} onOpenChange={open => setActiveTool(current => open ? "imports" : current === "imports" ? null : current)} onRetry={async (batch, key) => { await retryAcademicImport(batch, true, key); setSyncRevision(value => value + 1); }}/>
        </div>
      </header>
      {(needsFullRead || waitingForContent) && <Alert showIcon type={persistenceError ? "error" : "info"}
        message={persistenceError ? "摘要、笔记和批注加载失败，请重试" : "正在加载摘要、笔记和批注…"}
        action={<>{persistenceError && <Button size="small" aria-label="重试" disabled={loading} onClick={() => { void reload(); }}>重试</Button>}
          <Button type="text" size="small" onClick={() => { setPendingImport(null); setDetailPaperId(null); setIncludeContent(false); }}>取消</Button></>}/>}
      {!loading && !canWrite && !persistenceError && <Alert type="info" showIcon message="当前文献库为只读；你仍可修改自己的阅读状态和重要标记"/>}
      <div className="paper-library-layout">
        <nav className="paper-library-rail" aria-label="文献浏览">
          <Dropdown trigger={["click"]} placement="bottomLeft" menu={{ items: [
                { key: "upload", icon: <UploadOutlined />, label: "直接上传", onClick: () => queueImport("upload") },
                { key: "identifier", icon: <LinkOutlined />, label: "arXiv / DOI 链接", onClick: () => queueImport("identifier") },
                { key: "bibliography", icon: <FileTextOutlined />, label: "BibTeX / RIS / CSV", onClick: () => queueImport("bibliography") },
                { type: 'divider' },
                { key: 'zotero', icon: <FolderOutlined />, label: '从 Zotero 导入', onClick: () => queueImport('zotero') },
                { key: 'restore', icon: <UploadOutlined />, label: '恢复文献库备份', onClick: () => queueImport('restore') },
            ] }}>
            <Button className="paper-library-import-button" disabled={disabled} type="primary" icon={<PlusOutlined />}>导入<DownOutlined /></Button>
          </Dropdown>
          <div className="paper-library-browse">
            <div className="paper-library-browse-head"><span className="paper-library-rail-label">浏览视图</span></div>
            <FolderButton icon={<FileTextOutlined />} name="全部" count={data.papers.length} current={libraryView === "all"} onClick={() => selectView(null, 'all')}/>
            <FolderButton icon={<StarOutlined />} name="收藏" count={stats.important} current={libraryView === "important"} onClick={() => selectView(null, "important")}/>
          </div>
          <div className="paper-library-directory">
            <div className="paper-library-browse-head"><span className="paper-library-rail-label">目录</span><Tooltip title="新建文件夹"><Button type="text" size="small" icon={<PlusOutlined />} aria-label="新建顶层文件夹" disabled={disabled} onClick={() => openFolderDialog(null)} /></Tooltip></div>
            <div className="paper-library-directory-scroll">
              <PaperDirectoryTree key={datasetId} data={data} title={title} active={libraryView === 'directory'} folderId={folderId} disabled={disabled} draggedIds={draggedIds} dropFolderId={dropFolderId} onSelectFolder={id => selectView(id, 'directory')} onCreateFolder={openFolderDialog} onDeleteFolder={deleteFolder}/>
            </div>
            {!!draggedIds.length && <p className="paper-library-drag-hint" role="status">添加 {draggedIds.length} 篇文献<br />保留原有文件夹</p>}
          </div>
          <div ref={setHistoryContainer} className="paper-library-task-actions-slot"/>
        </nav>
        <div ref={listScrollRef} className="paper-library-board" data-density={compact ? "compact" : "standard"}>
          {migrationId && canWrite && <Alert type="info" showIcon message="本浏览器有旧版资料，尚未合并到当前论文集。" action={<Button size="small" disabled={disabled} onClick={confirmBrowserMigration}>核对归属</Button>}/>}
          {detailPresentation === 'page' && detailContent}
          <div hidden={detailPresentation === 'page' && !!detailPaper}>
          <div className="paper-library-view-heading">
            <h2>{libraryView === 'all' ? '全部论文' : libraryView === 'important' ? '重点论文' : currentFolder?.name || title}</h2>
            <Button className="paper-library-density" type="text" size="small" icon={<CompressOutlined />}
              aria-label="紧凑列表" aria-pressed={compact} title={compact ? "恢复标准列表" : "缩小行距，显示更多论文"}
              onClick={toggleDensity}>紧凑列表</Button>
            <Dropdown trigger={['click']} menu={{ selectable: true, selectedKeys: [sort], items:
              Object.entries(paperSortLabels).map(([key, label]) => ({ key, label, onClick: () => setSort(key as PaperSort) })) }}>
              <Button type="text" size="small" aria-label={`排序：${paperSortLabels[sort]}`}>{paperSortLabels[sort]}<DownOutlined /></Button>
            </Dropdown>
          </div>
          <PaperQuerySummary allVersions={query.allVersions} filters={filters} keyword={keyword} count={waitingForContent ? undefined : visible.length} onFilters={setFilters} onKeyword={changeKeyword} includeContent={includeContent} onIncludeContent={setIncludeContent} contentVerified={contentVerified}/>
          <PaperTasks key={datasetId} dataset={datasetId} historyContainer={historyContainer} selected={selectedDocuments} selectedTitles={selectedPapers.map(item => item.metadata.title)} selectionError={selectionError} canImport={canWrite} onImportSubmitted={() => setSyncRevision(value => value + 1)} onNotification={notify} onNotificationResolved={resolve}/>
          {selectedPapers.length > 0 && (<div className="paper-library-selection-bar" role="region" aria-label="已选论文">
          <div className="paper-library-selection-summary"><Button type="text" size="small" aria-label="取消选择" icon={<CloseOutlined />} onClick={() => setSelected([])}/><span>已选 <strong>{selectedPapers.length}</strong> 篇</span>
            {selected.length >= batchLimit && <span>已达单次选择上限</span>}
            {selected.length > selectedPageCount && <span>其他页 {selected.length - selectedPageCount} 篇</span>}
            {allOnPage && selected.length < visible.length && visible.length <= batchLimit &&
              <Button type="link" size="small" onClick={() => setSelected([...resultIds])}>选择全部 {visible.length} 篇</Button>}
          </div>
          {contentVerified && <PaperNoteExport scope={noteScope} paperIds={selectedPapers.map(p => p.id)}
            key={JSON.stringify(selectedPapers.map(p => p.id))}/>}
          <Dropdown trigger={["click"]} menu={{ items: (Object.keys(statusLabel) as ReadingStatus[]).map(status => ({ key: status, label: `标为${statusLabel[status]}`, onClick: () => void updateReadingStatuses(selectedPapers, status) })) }}><Button type="text" size="small" disabled={personalDisabled}>阅读状态<DownOutlined/></Button></Dropdown>
          <Dropdown trigger={["click"]} menu={{ items: filingMenu(selectedPapers) }}>
            <Button type="text" size="small" disabled={disabled || !paths.size} icon={<FolderOutlined />}>整理文件夹<DownOutlined /></Button>
          </Dropdown>
          <Button type="text" size="small" disabled={disabled || selectedHasActiveParse} aria-label="彻底删除" danger icon={<DeleteOutlined />} onClick={() => confirmDeletePapers(selected)}>彻底删除</Button>
          {selectedHasActiveParse && <span>{activeParseDeleteReason}</span>}
          </div>)}
          <div className="paper-library-table-scroll" aria-busy={initialLoading || loading}>
          <table className="paper-library-table" aria-label="论文列表">
            <colgroup><col className="paper-library-controls-col"/><col /><col className="paper-library-actions-col"/></colgroup>
            <thead>
              <tr>
                <th scope="col" className={`paper-library-selection-head ${selectedPageCount ? "has-selection" : ""}`}>
                  <input type="checkbox" className="paper-library-checkbox" aria-label="选择本页全部论文" disabled={!pagePapers.length} checked={allOnPage}
                    ref={element => { if (element) element.indeterminate = selectedPageCount > 0 && !allOnPage; }}
                    onChange={event => togglePage(event.target.checked)}/>
                </th>
                <th scope="col">{libraryView === 'directory' ? '论文（含子文件夹）' : '论文'}</th><th scope="col"><span className="paper-library-visually-hidden">文献操作</span></th>
              </tr>
            </thead>
            <tbody>
          {initialLoading && <tr><td colSpan={3}><div className="paper-library-loading" role="status"><Spin size="small"/>正在加载文献…</div></td></tr>}
          {!initialLoading && !waitingForContent && !visible.length && <tr><td colSpan={3}><div className="paper-library-empty">{persistenceError && !snapshotReady ? "论文库尚未加载成功，请打开右上角的通知重新加载。" : query.allVersions ? "未找到符合条件的主 PDF 或题录版本。可查看所有版本，再到附件中核对其他 PDF。" : hasFilters || keyword.trim() ? "没有符合条件的论文。请调整上方的搜索词或筛选条件。" : libraryView === "important" ? "还没有收藏的论文。点击论文标题旁的星标即可收藏。" : libraryView === "directory" ? "此文件夹暂无论文。" : "暂无论文。可以导入 DOI、arXiv、BibTeX、RIS、CSV，或上传 PDF。"}</div></td></tr>}
          {!initialLoading && pagePapers.map((item) => (<tr className={`paper-library-row ${selectedIds.has(item.id) ? "selected" : ""} ${draggedIds.includes(item.id) ? "is-dragging" : ""}`} key={item.id}>
              <td className="paper-library-controls-cell"><div className="paper-library-row-controls">
              <input type="checkbox" className="paper-library-checkbox" aria-label={`选择 ${item.metadata.title}`} checked={selectedIds.has(item.id)} disabled={selected.length >= batchLimit && !selectedIds.has(item.id)} onChange={(event: ChangeEvent<HTMLInputElement>) => setSelected(event.target.checked ? [...selected, item.id] : selected.filter((id) => id !== item.id))}/>
              <PaperDragHandle disabled={disabled} item={item}/>
              </div></td>
              <td className="paper-library-main">
                  <div className="paper-library-title-line"><h2 className="paper-library-title">{(() => {
                    const primary = primaryAttachment(item.id);
                    return openReader && primary?.contentRef ? <a className="paper-library-title-button" href={`/lib/knowledge/knowledge/${encodeURIComponent(datasetId)}/${encodeURIComponent(primary.contentRef)}`} onClick={event => { void markPaperOpened(item.id); if (!event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) { event.preventDefault(); openReader(primary.contentRef!); } }}>{item.metadata.title}</a> : <button type="button" className="paper-library-title-button" onClick={() => openDetail(item.id)}>{item.metadata.title}</button>;
                  })()}</h2>
                    {renderImportance(item)}

                  </div>
                <div className="paper-library-bibliographic-line">
                  <p className="paper-library-cite"><PaperAuthors authors={item.metadata.authors} empty="作者待补全" fitToWidth /></p>
                  {(item.metadata.year || venueName(item) || item.associationConflict) && <div className="paper-library-meta">
                    {!!item.metadata.year && <span className="paper-library-year">{item.metadata.year}</span>}
                    {!!venueName(item) && <span className="paper-library-venue" title={venueName(item)}>{venueName(item)}</span>}
                    {item.associationConflict && <button type="button" className="paper-library-warn" onClick={() => openDetail(item.id, 'attachments')}>附件归属待核对</button>}
                  </div>}
                  <div className="paper-library-materials">
                    {query.showEdition && <span>{primaryDocument(item.id)
                      ? '主 PDF · ' + (primaryReference(item, primaryAttachment(item.id)) || '版号未核实')
                      : '题录 · ' + citationArxiv(item)}</span>}
                    <button type="button" className="paper-library-material" onClick={() => openDetail(item.id, "attachments")}>{missingPrimary(item.id) ? '主 PDF 暂不可用 · 查看附件' : materialByPaper.get(item.id)?.pdfs.length ? `PDF · ${materialByPaper.get(item.id)!.pdfs.length} 份` : materialByPaper.get(item.id)?.links.length ? '原文链接' : materialByPaper.get(item.id)?.supplements.length ? '无 PDF' : '暂无 PDF'}</button>
                    {primaryDocument(item.id) && <DocumentPdfParseStatus dataset={datasetId} document={primaryDocument(item.id)!} observeOnMount={false}
                      initial={primaryAttachment(item.id)?.pdf_structure} fallback={item.parse} fallbackError={item.processingError}
                      onSubmit={submitPaperParse} disabledReason={reparseDisabledReason(primaryDocument(item.id)) || (disabled ? '暂不可操作' : undefined)} />}
                    {!!materialByPaper.get(item.id)?.supplements.length && <button type="button" className="paper-library-material" onClick={() => openDetail(item.id, 'attachments')}>补充材料 · {materialByPaper.get(item.id)!.supplements.length} 份</button>}
                    {!!materialByPaper.get(item.id)?.notes && <button type="button" className="paper-library-material" onClick={() => openDetail(item.id, "notes")}>{materialByPaper.get(item.id)?.notes} 条笔记</button>}
                    {(() => {
                      const labels = [...memberships(item)].map(id => paths.get(id)).filter(Boolean);
                      return labels.length ? <span className="paper-row-folders" title={labels.join('、')}>
                        <FolderOutlined /> {labels[0]}{labels.length > 1 && ` 等 ${labels.length} 个文件夹`}
                      </span> : null;
                    })()}
                    <PaperTags paper={item} collectionTags={collectionTags} canWrite={canWrite} disabled={disabled} onChange={change => updatePaperTags(item, change)} onDelete={deleteCollectionTag} />
                  </div>
                  {includeContent && <PaperExcerpts key={keyword} hits={query.excerpts(item)}
                      onOpen={match => openDetail(item.id, match.source === 'abstract' ? 'overview' : 'notes', 'drawer', match)} />}
                  {(() => {
                      const identity = libraryIndex.identities.get(item.id);
                      const status = identity?.state.status;
                      return status && status !== 'succeeded' ? <button type="button" className="paper-library-state" onClick={() => openDetail(item.id)}>{status === 'failed' ? '论文信息识别失败' : '论文信息识别中'}</button> : null;
                  })()}
                </div>
              </td>
              <td><div className="paper-library-row-actions">
                    <Select className="paper-library-status" variant="filled" size="small" value={item.status} disabled={personalDisabled} aria-label={`${item.metadata.title} 的阅读状态`} options={(Object.keys(statusLabel) as ReadingStatus[]).map((key) => ({ value: key, label: statusLabel[key] }))} onChange={(value: ReadingStatus) => void updatePaper(item.id, { status: value })}/>
                  <Dropdown onOpenChange={(open: boolean) => setMenuPaper(current => open ? item.id : current === item.id ? null : current)} menu={{ items: [
                    { key: "detail", label: "查看详情", onClick: () => openDetail(item.id) },
                    { key: "citation", label: "复制引用", children: (Object.keys(citationLabel) as CitationStyle[]).map(style => ({
                            key: style, label: citationLabel[style], onClick: () => copyCitation(item, style),
                        })) },
                    { key: "link", label: "打开原文", disabled: !originalUrl(item), onClick: () => {
                            const href = originalUrl(item);
                            if (href)
                                if (externalWebURL(href)) void openExternalUrl(href);
                                else window.open(href, "_blank", "noopener");
                        } },
                    { key: "reparse", label: "重新解析", disabled: disabled || !!menuParseDisabledReason(item),
                        title: menuParseDisabledReason(item), onClick: () => reparseFromMenu(item) },
                    { type: "divider" },
                    ...(menuPaper === item.id ? filingMenu([item]) : []),
                    { key: "delete", label: hasActiveParse(item) ? "彻底删除（PDF 处理中）" : "彻底删除",
                        disabled: disabled || hasActiveParse(item), title: hasActiveParse(item) ? activeParseDeleteReason : undefined,
                        danger: true, onClick: () => confirmDeletePapers([item.id]) },
                ] }}>
                    <button type="button" className="paper-library-more" aria-label={`${item.metadata.title} 的更多操作`}><EllipsisOutlined /></button>
                  </Dropdown>
              </div></td>
            </tr>))}
            </tbody>
          </table>
          </div>
          {visible.length > pageSize && <Pagination className="paper-library-pagination" size="small" current={currentPage} pageSize={pageSize} total={visible.length} showSizeChanger={false} showTotal={(total: number) => `共 ${total} 篇`} onChange={setListPage} />}
          </div>
        </div>
      </div>
      <Modal title="新建文件夹" open={folderDialogOpen} onCancel={() => {
            if (!saving)
                setFolderDialogOpen(false);
        }} onOk={addFolder} okText="创建" cancelText="取消" confirmLoading={saving} okButtonProps={{ disabled: disabled || !folderName.trim() }} width={400} centered destroyOnHidden>
        {folderError && <p role="status">目录尚未创建，请重试或查看通知。</p>}
        <label className="paper-library-folder-form">文件夹名称
          <Input autoFocus maxLength={80} value={folderName} placeholder="例如：长上下文研究" onChange={(event: ChangeEvent<HTMLInputElement>) => setFolderName(event.target.value)} onPressEnter={addFolder}/>
        </label>
      </Modal>
      <PaperBackupRestore open={backupOpen} datasetId={datasetId} disabled={disabled} onCancel={() => setBackupOpen(false)} onRestore={restoreBackup}/>
      <ZoteroImportModal persistedPapers={data.papers} open={zoteroOpen} datasetId={datasetId} canWrite={canWrite} initialFolderId={libraryView === 'directory' ? folderId : null} onCancel={() => { setZoteroOpen(false); zoteroKey.current = { signature: '', key: '' }; }} onImport={importZotero}/>
      <PaperImportDialog imports={imports} data={data} disabled={disabled} loading={loading} saving={saving} confirmingImport={confirmingImport} fileImportDisabled={fileImportDisabled}/>
      {detailPresentation === 'drawer' && detailContent}
    </section>
    <DragOverlay dropAnimation={null}>{draggedIds.length > 0 && <div className="paper-library-drag-preview"><HolderOutlined /><span><strong>添加 {draggedIds.length} 篇文献，保留原有归属</strong><small>{data.papers.find(p => p.id === draggedIds[0])?.metadata.title}</small></span></div>}</DragOverlay>
    </DndContext>);
}
function PaperDragHandle({ item, disabled }: {
    item: PaperRecord;
    disabled: boolean;
}) {
    const { attributes, listeners, setNodeRef } = useDraggable({ id: item.id, disabled });
    return <button {...attributes} {...listeners} ref={setNodeRef} type="button" className="paper-library-drag-handle" disabled={disabled} aria-label={`拖动 ${item.metadata.title}`} title="拖到左侧文件夹" onClick={event => event.stopPropagation()}><HolderOutlined /></button>;
}
function FolderButton({ name, icon, count, current, onClick }: {
    name: string;
    icon: ReactNode;
    count: number;
    current: boolean;
    onClick: () => void;
}) {
    return <div className={`paper-library-folder ${current ? 'current' : ''}`}><button className="paper-library-folder-select" type="button" aria-current={current ? 'true' : undefined} onClick={onClick}><span className="paper-library-folder-name">{icon}<span title={name}>{name}</span></span><span className="paper-library-folder-count">{count}</span></button></div>;
}

function PaperExcerpts({ hits, onOpen }: {
    hits: { match: PaperMatch; text: string }[];
    onOpen: (match: PaperMatch) => void;
}) {
    const [expanded, setExpanded] = useState(false);
    return <>
        {hits.slice(0, expanded ? hits.length : 2).map(({ match, text }) => {
            const part = paperMatchText(text, match.term, true);
            if (!part) return null;
            const abstract = match.source === 'abstract';
            const format = (value: string) => abstract && value.includes('$') ? <PaperGuideText text={value} mapSource={false} /> : value;
            return <button type="button" className="paper-content-hit" key={JSON.stringify([match.source, match.noteId])}
                onClick={() => onOpen(match)}>
                <span>{abstract ? '摘要' : match.source === 'noteQuote' ? '原文摘录' : '笔记'}</span>
                <span>{format(part.before)}<mark className="paper-content-highlight">{part.hit}</mark>{format(part.after)}</span>
            </button>;
        })}
        {hits.length > 2 && <button type="button" className="paper-content-more" aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}>{expanded ? '收起摘录' : `展开其余 ${hits.length - 2} 条摘录`}</button>}
    </>;
}
