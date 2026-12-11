import ScopedConversationList from "../components/RecordList/ScopedConversationList";
import { moveConversationItems } from "../components/RecordList/conversationReorder";
import { readConversationSelection } from "../components/RecordList/conversationSelection";
import { ChatServiceApi } from "@/modules/chat/utils/request";
import ConversationPreview from "../components/ConversationPreview";
import { useConversationMenuDismissal } from "../components/useConversationMenuDismissal";
import { MessageOutlined, FolderOpenOutlined, PlusOutlined, EllipsisOutlined, EditOutlined, DeleteOutlined, PushpinFilled, PushpinOutlined, LoadingOutlined } from "@ant-design/icons";
import { Button, Checkbox, Dropdown, Tooltip, message } from "antd";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import dayjs from "dayjs";
import type { ConversationGroupMember } from "@/api/generated/core-client";
import { getChatConversationPath } from "@/modules/chat/constants/chat";
import { assignConversation, getConversationGroup, listConversationGroups, updateGroupPlacement, emitConversationGroupsChanged, type ConversationGroup } from "./api";
import ConversationMembership from "./ConversationMembership";
import ConversationTitleEditor from "../components/ConversationTitleEditor";
import ConversationGroupDropZone from "./ConversationGroupDropZone";
import { CONVERSATION_DRAG, GROUP_DRAG, readConversationDrag, startConversationDrag } from "./drag";
const isGroupPinned = (group: ConversationGroup) => Boolean(group.pinned);
const uniqueMembers = (members: ConversationGroupMember[]) => [...new Map(members.map(member => [member.conversation_id, member])).values()];
type GroupPageRequest = { groupId: string; kind: "more" | "select" };

export type GroupBatchSelection = {
  checkedIds: string[];
  // Defined only after a complete selection snapshot has been read; excludes pinned members.
  matchingGroupMemberIds?: Readonly<Record<string, readonly string[]>>;
  onToggle: (id: string, checked: boolean) => void;
  onToggleMany: (ids: string[], checked: boolean) => void;
  onInvalidate?: () => void;
  beginSelection?: () => (() => boolean);
};
type Props = { assistants?: string; projectsOnly?: boolean; isTaskConv?: boolean; includeProjects?: boolean; showTypeHeading?: boolean; batchSelection?: GroupBatchSelection; namesLocked?: boolean; groups: ConversationGroup[]; searchText?: string; currentConversationId?: string; onNew?: (id: string) => void; onEdit: (group: ConversationGroup | "new" | "new-project") => void; onRemove: (group: ConversationGroup) => void };
export default function SidebarGroups({ assistants, groups, searchText = "", currentConversationId, onNew, onEdit, onRemove, namesLocked = false, batchSelection, isTaskConv = false, includeProjects = true, showTypeHeading = false, projectsOnly = false }: Props) {
  const keyword = searchText.trim();
  const { t } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set(groups.filter(g => g.collapsed).map(g => g.id)));
  useEffect(() => { setCollapsed(new Set(groups.filter(g => g.collapsed).map(g => g.id))); }, [groups]);
  const collapsePending = useRef(false);
  const toggleCollapsed = async (id: string) => {
    if (collapsePending.current || busy) return;
    collapsePending.current = true;
    setBusy(true);
    try {
      const updated = await updateGroupPlacement(id, { collapsed: !collapsed.has(id) });
      const group = updated.find(g => g.id === id);
      if (group) setCollapsed(previous => {
        const next = new Set(previous);
        if (group.collapsed) next.add(id); else next.delete(id);
        return next;
      });
      emitConversationGroupsChanged();
    } catch { /* The shared request interceptor displays the error; retain the saved state. */ }
    finally { collapsePending.current = false; setBusy(false); }
  };
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const [members, setMembers] = useState<Record<string, ConversationGroupMember[]>>({});
  const membersRef = useRef(members);
  membersRef.current = members;
  const batchSelectionRef = useRef(batchSelection);
  batchSelectionRef.current = batchSelection;
  const checkedIds = useMemo(() => new Set(batchSelection?.checkedIds), [batchSelection?.checkedIds]);
  const pageCounts = useRef<Record<string, number>>({});
  const [tokens, setTokens] = useState<Record<string, string>>({});
  const [matches, setMatches] = useState<Set<string> | null>(null);
  // A later global snapshot supersedes earlier local group snapshots, including
  // transitions back to an unknown global set. A subsequent group read can still
  // supply a newer local set without retaining an entire old global map.
  const groupSnapshotVersion = useMemo(() => ({}), [batchSelection?.matchingGroupMemberIds]);
  const [selectedGroupSnapshots, setSelectedGroupSnapshots] = useState<Record<string, { version: object; ids: string[] }>>({});
  const localGroupIds = (id: string) => selectedGroupSnapshots[id]?.version === groupSnapshotVersion
    ? selectedGroupSnapshots[id].ids : undefined;
  useEffect(() => {
    pageCounts.current = {};
    setMembers({}); setTokens({}); setMatches(null);
    setSelectedGroupSnapshots({});
  }, [keyword, assistants, isTaskConv]);
  const [dropTarget, setDropTarget] = useState("");
  const [memberDropTarget, setMemberDropTarget] = useState<{ id: string; position: 'before' | 'after' } | null>(null);
  const [busy, setBusy] = useState(false);
  const memberSaveRef = useRef(false);
  const refreshPendingRef = useRef(false);
  const [refreshing, setRefreshing] = useState(false);
  const pageRequestRef = useRef<GroupPageRequest | null>(null);
  const [pageRequest, setPageRequest] = useState<GroupPageRequest | null>(null);
  const beginPageRequest = (groupId: string, kind: GroupPageRequest["kind"]) => {
    if (pageRequestRef.current || refreshPendingRef.current) return null;
    const request = { groupId, kind };
    pageRequestRef.current = request;
    setPageRequest(request);
    return request;
  };
  const finishPageRequest = (request: GroupPageRequest) => {
    if (pageRequestRef.current !== request) return;
    pageRequestRef.current = null;
    setPageRequest(null);
  };
  const selectionVersion = useRef(0);
  const load = useCallback(async () => {
    const matched = keyword ? (await listConversationGroups(keyword, isTaskConv, assistants)).filter(g => projectsOnly ? g.kind === "project" : includeProjects || g.kind !== "project") : groups;
    const details = await Promise.all(matched.map(async g => {
      const detail = await getConversationGroup(g.id, "", keyword, assistants);
      for (let page = 1; page < (pageCounts.current[g.id] || 1) && detail.nextPageToken; page++) {
        const next = await getConversationGroup(g.id, detail.nextPageToken, keyword, assistants);
        detail.conversations.push(...next.conversations);
        detail.nextPageToken = next.nextPageToken;
      }
      detail.conversations = uniqueMembers(detail.conversations);
      return [g.id, detail] as const;
    }));
    return { matched, details };
  }, [groups, keyword, isTaskConv, includeProjects, projectsOnly, assistants]);
  const refreshVersion = useRef(0);
  const refresh = useCallback(async () => {
    const version = ++refreshVersion.current;
    refreshPendingRef.current = true;
    setRefreshing(true);
    pageRequestRef.current = null;
    setPageRequest(null);
    try {
      const { matched, details } = await load();
      if (version !== refreshVersion.current) return;
      setSelectedGroupSnapshots({});
      // Loaded pages cannot reveal changes to off-page members. Revalidate the
      // complete selection on refresh, even when the visible rows are unchanged.
      if (Object.keys(membersRef.current).length || batchSelectionRef.current?.matchingGroupMemberIds) {
        batchSelectionRef.current?.onInvalidate?.();
      }
      setMatches(new Set(matched.map(g => g.id)));
      setMembers(Object.fromEntries(details.map(([id, detail]) => [id, detail.conversations])));
      setTokens(Object.fromEntries(details.map(([id, detail]) => [id, detail.nextPageToken])));
    } catch { /* Keep the current query's members available for retry. */ }
    finally {
      if (version === refreshVersion.current) {
        refreshPendingRef.current = false;
        setRefreshing(false);
      }
    }
  }, [load]);
  useEffect(() => { void refresh(); return () => { ++refreshVersion.current; }; }, [refresh]);
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [openMenuId, setOpenMenuId] = useState<string | null>(null);
  useConversationMenuDismissal(openMenuId, setOpenMenuId);
  const batchMode = Boolean(batchSelection);
  useEffect(() => {
    pageRequestRef.current = null;
    setPageRequest(null);
    setSelectedGroupSnapshots({});
    return () => { pageRequestRef.current = null; };
  }, [batchMode]);
  useEffect(() => {
    if (pageRequestRef.current?.kind === "select") {
      pageRequestRef.current = null;
      setPageRequest(null);
    }
    memberSaveRef.current = false; setBusy(false);
    return () => { selectionVersion.current++; };
  }, [load, batchMode, batchSelection?.checkedIds, batchSelection?.matchingGroupMemberIds]);
  const toggle = (setter: typeof setCollapsed, id: string) => setter(old => { const next = new Set(old); if (next.has(id)) next.delete(id); else next.add(id); return next; });
  const placement = async (id: string, input: { pinned?: boolean; before_group_id?: string }) => {
    setBusy(true);
    try { await updateGroupPlacement(id, input); emitConversationGroupsChanged(); } finally { setBusy(false); }
  };
  const more = async (g: ConversationGroup) => {
    if (!batchSelection && !keyword && expanded.has(g.id) && !tokens[g.id]) { toggle(setExpanded, g.id); return; }
    if (!batchSelection && !keyword && !expanded.has(g.id)) { toggle(setExpanded, g.id); return; }
    if (!tokens[g.id]) return;
    const request = beginPageRequest(g.id, "more");
    if (!request) return;
    const version = refreshVersion.current;
    try {
      const detail = await getConversationGroup(g.id, tokens[g.id], keyword, assistants);
      if (pageRequestRef.current !== request || version !== refreshVersion.current) return;
      pageCounts.current[g.id] = (pageCounts.current[g.id] || 1) + 1;
      setMembers(old => ({ ...old, [g.id]: uniqueMembers([...(old[g.id] || []), ...detail.conversations]) }));
      setTokens(old => ({ ...old, [g.id]: detail.nextPageToken }));
    } catch { /* Keep the current page and cursor so the user can retry. */ }
    finally { finishPageRequest(request); }
  };
  const moveMember = async (groupId: string, id: string, target?: { target_conversation_id: string; position: 'before' | 'after' }, sameGroup = false) => {
    if (memberSaveRef.current) return;
    const version = selectionVersion.current;
    memberSaveRef.current = true; setBusy(true);
    try {
      if (sameGroup && target) {
        const move = { movedId: id, targetId: target.target_conversation_id, position: target.position };
        setMembers(previous => ({ ...previous, [groupId]: moveConversationItems(previous[groupId] || [], move) }));
        await ChatServiceApi().conversationServiceReorder(id, target.target_conversation_id, target.position);
        if (version === selectionVersion.current) await refresh();
      } else {
        if (target) await assignConversation(groupId, id, target);
        else await assignConversation(groupId, id);
        if (version === selectionVersion.current) emitConversationGroupsChanged();
      }
    } catch {
      if (sameGroup && version === selectionVersion.current) { message.error(t("chat.reorderConversationFailed")); await refresh(); }
    } finally {
      if (version === selectionVersion.current) { memberSaveRef.current = false; setBusy(false); }
    }
  };
  const selectGroup = async (g: ConversationGroup, checked: boolean) => {
    if (!batchSelection) return;
    const request = beginPageRequest(g.id, "select");
    if (!request) return;
    const intentCurrent = batchSelection.beginSelection?.() ?? (() => true);
    const version = selectionVersion.current;
    const refreshGeneration = refreshVersion.current;
    const isCurrent = () => intentCurrent() && pageRequestRef.current === request && version === selectionVersion.current && refreshGeneration === refreshVersion.current;
    try {
      // The complete map is a rendering cache, not authority for a later action.
      // Refresh the group snapshot even when global selection populated that map.
      const conversations = await readConversationSelection(keyword, isTaskConv, assistants, g.id);
      if (!isCurrent()) return;
      const ids = conversations.filter(c => !c.pinned_at).map(c => c.conversation_id!);
      const idSet = new Set(ids);
      setSelectedGroupSnapshots(previous => ({ ...previous, [g.id]: { version: groupSnapshotVersion, ids } }));
      batchSelection.onToggleMany(ids, checked);
      const cached = localGroupIds(g.id) ?? batchSelection.matchingGroupMemberIds?.[g.id];
      const knownIds = cached ?? (members[g.id] || []).filter(c => !c.pinned_at).map(c => c.conversation_id);
      if ((cached && cached.length !== ids.length) || knownIds.some(id => !idSet.has(id))) batchSelection.onInvalidate?.();
    } catch { if (isCurrent()) message.error(t('chat.fork.historyLoadFailed')); }
    finally { finishPageRequest(request); }
  };
  const block = (g: ConversationGroup) => {
    const all = (members[g.id] || []).filter(c => !c.pinned_at);
    const completeIds = localGroupIds(g.id) ?? (batchSelection?.matchingGroupMemberIds === undefined
      ? undefined : batchSelection.matchingGroupMemberIds[g.id] || []);
    const selectableIds = completeIds ?? all.map(c => c.conversation_id);
    const selectedCount = selectableIds.filter(id => checkedIds.has(id)).length;
    const allSelected = selectableIds.length > 0 && selectedCount === selectableIds.length && (completeIds !== undefined || !tokens[g.id]);
    const canSelectGroup = completeIds === undefined ? Boolean(members[g.id]) && (all.length > 0 || Boolean(tokens[g.id])) : selectableIds.length > 0;
    const open = Boolean(keyword) || !collapsed.has(g.id);
    const visible = batchSelection || keyword || expanded.has(g.id) ? all : all.slice(0, 5);
    const moreLabel = t(!batchSelection && !keyword && expanded.has(g.id) && !tokens[g.id] ? "conversationOrganizer.showLess" : "conversationOrganizer.showMore");
    const selected = location.pathname.endsWith(`/groups/${g.id}`);
    const renderMember = (c: ConversationGroupMember) => <ConversationPreview key={c.conversation_id} conversationId={c.conversation_id} title={c.display_name || c.conversation_id} summary={c.summary} updateTime={c.updated_at} isTask={Boolean(c.is_task_conv)} groupName={g.name} disabled={Boolean(batchSelection) || renamingId === c.conversation_id || openMenuId === c.conversation_id}><div className={`conversation-group-member ${c.conversation_id === currentConversationId ? "active" : ""} ${memberDropTarget?.id === c.conversation_id ? `member-drop-${memberDropTarget.position}` : ''}`} draggable={g.kind !== "project" && renamingId !== c.conversation_id && !batchSelection && !searchText && !busy}
          data-conversation-actions={c.conversation_id}
          onContextMenu={event => { if (batchSelection || renamingId) return; event.preventDefault(); event.stopPropagation(); setOpenMenuId(c.conversation_id); }}
          onDragStart={e => startConversationDrag(e, c.conversation_id, g.id, Boolean(c.is_task_conv))}
          onDragEnd={() => { setDropTarget(''); setMemberDropTarget(null); }}
          onDragOver={e => {
            if (g.kind === "project" || batchSelection || searchText || busy || !e.dataTransfer.types.includes(CONVERSATION_DRAG)) return;
            e.preventDefault(); e.stopPropagation(); setDropTarget('');
            const row = e.currentTarget.getBoundingClientRect();
            setMemberDropTarget({ id: c.conversation_id, position: e.clientY > row.top + row.height / 2 ? 'after' : 'before' });
          }}
          onDragLeave={e => { if (!e.currentTarget.contains(e.relatedTarget as Node)) setMemberDropTarget(null); }}
          onDrop={e => {
            if (!e.dataTransfer.types.includes(CONVERSATION_DRAG)) return;
            e.preventDefault(); e.stopPropagation(); setMemberDropTarget(null); setDropTarget('');
            if (g.kind === "project" || batchSelection || searchText || busy) return;
            const source = readConversationDrag(e);
            if (!source || source.id === c.conversation_id || Boolean(source.isTaskConv) !== Boolean(g.is_task_conv)) return;
            const row = e.currentTarget.getBoundingClientRect();
            void moveMember(g.id, source.id, { target_conversation_id: c.conversation_id, position: e.clientY > row.top + row.height / 2 ? 'after' : 'before' }, source.groupId === g.id);
          }}>
          {batchSelection ? <Checkbox className="conversation-group-batch-checkbox" disabled={refreshing} checked={checkedIds.has(c.conversation_id)} onChange={event => batchSelection.onToggle(c.conversation_id, event.target.checked)}><Tooltip title={c.display_name}><span>{c.display_name || c.conversation_id}</span></Tooltip></Checkbox> : <button data-conversation-title onClick={() => navigate(getChatConversationPath(c.conversation_id))}>{c.display_name || c.conversation_id}</button>}
          {c.updated_at && dayjs(c.updated_at).isValid() && <time className="conversation-group-member-time" dateTime={c.updated_at}>{dayjs(c.updated_at).format("MM/DD")}</time>}
          {!batchSelection && <ConversationMembership onRename={() => setRenamingId(c.conversation_id)} pinned={Boolean(c.pinned_at)} isTaskConv={Boolean(c.is_task_conv)} conversationId={c.conversation_id} groupId={g.id} groupKind={g.kind} title={c.display_name}
            menuOpen={!renamingId && openMenuId === c.conversation_id} onMenuOpenChange={open => setOpenMenuId(current => open && !renamingId ? c.conversation_id : current === c.conversation_id ? null : current)} />}

        </div></ConversationPreview>;
    return <ConversationGroupDropZone key={g.id} groupId={g.id} groupName={g.name} isTaskConv={Boolean(g.is_task_conv)} disabled={g.kind === "project" || Boolean(batchSelection || searchText || busy)} className={`conversation-group ${dropTarget === g.id ? "group-drop-target" : ""}`} onDragOver={e => { if (!batchSelection && !searchText && !busy && ((g.kind !== "project" && e.dataTransfer.types.includes(CONVERSATION_DRAG)) || e.dataTransfer.types.includes(GROUP_DRAG))) { e.preventDefault(); setDropTarget(g.id); } }} onDragLeave={e => { if (!e.currentTarget.contains(e.relatedTarget as Node)) setDropTarget(""); }} onDrop={async e => {
      e.preventDefault(); e.stopPropagation(); setDropTarget(""); if (batchSelection || searchText || busy) return;
      const source = e.dataTransfer.getData(GROUP_DRAG), conversation = readConversationDrag(e);
      try {
        if (source && source !== g.id) {
          const sourceGroup = groups.find(group => group.id === source);
          if (!sourceGroup || Boolean(sourceGroup.is_task_conv) !== Boolean(g.is_task_conv)) return;
          const bucket = groups.filter(group => Boolean(group.is_task_conv) === Boolean(g.is_task_conv) && isGroupPinned(group) === isGroupPinned(g) && group.id !== source);
          const row = e.currentTarget.querySelector(".conversation-group-row")!.getBoundingClientRect();
          const after = e.clientY > row.top + row.height / 2;
          const anchor = after ? bucket[bucket.findIndex(group => group.id === g.id) + 1]?.id || "" : g.id;
          await placement(source, { pinned: isGroupPinned(g), before_group_id: anchor });
        }
        else if (g.kind !== "project" && conversation && Boolean(conversation.isTaskConv) === Boolean(g.is_task_conv) && !groups.some(group => group.id === conversation.groupId && group.kind === "project") && conversation.groupId !== g.id) { await moveMember(g.id, conversation.id); }
      } catch { /* The shared request interceptor displays the API error. */ }
    }}>
      <div className={`conversation-group-row ${selected ? "is-selected" : ""}`} draggable={!batchSelection && !searchText && !busy} onDragStart={e => { e.dataTransfer.setData(GROUP_DRAG, g.id); e.dataTransfer.effectAllowed = "move"; }} onDragEnd={() => { setDropTarget(''); setMemberDropTarget(null); }}>
        {batchSelection && <Tooltip title={t('conversationOrganizer.selectAllInGroup', { name: g.name })}><Checkbox aria-label={t('conversationOrganizer.selectAllInGroup', { name: g.name })} checked={allSelected} indeterminate={selectedCount > 0 && !allSelected} disabled={refreshing || Boolean(pageRequest) || !canSelectGroup} onChange={event => void selectGroup(g, event.target.checked)} /></Tooltip>}
        <Tooltip title={g.path || t(open ? "conversationOrganizer.collapseGroup" : "conversationOrganizer.expandGroup", { name: g.name })}><button className="conversation-group-name" aria-label={g.name} aria-expanded={open} disabled={busy} onClick={() => void toggleCollapsed(g.id)}>{g.kind === "project" ? <FolderOpenOutlined /> : <MessageOutlined />}<span>{g.name}</span></button></Tooltip>
        {pageRequest?.groupId === g.id && pageRequest.kind === "select" && <LoadingOutlined aria-label={t('common.loading')} />}
        {!batchSelection && <><Tooltip title={t("conversationOrganizer.newChatInNamedGroup", { name: g.name })}><Button type="text" size="small" icon={<PlusOutlined />} aria-label={t("conversationOrganizer.newChatInNamedGroup", { name: g.name })} onClick={() => onNew?.(g.id)} /></Tooltip>
        <Dropdown trigger={["click"]} menu={{ items: [
          ...(g.kind === "project" ? [{ key: "open", icon: <FolderOpenOutlined aria-hidden />, label: t("conversationProject.open"), onClick: () => navigate(`/agent/chat/groups/${g.id}`) }] : []),
          { key: "pin", icon: g.pinned ? <PushpinFilled aria-hidden /> : <PushpinOutlined aria-hidden />, label: t(g.kind === "project" ? (g.pinned ? "conversationProject.unpin" : "conversationProject.pin") : (g.pinned ? "conversationOrganizer.unpinGroup" : "conversationOrganizer.pinGroup")), onClick: () => void placement(g.id, { pinned: !g.pinned }) },
          { key: "edit", icon: <EditOutlined aria-hidden />, label: t(g.kind === "project" ? "conversationProject.edit" : "conversationOrganizer.editGroup"), onClick: () => onEdit(g) },
          { key: "remove", icon: <DeleteOutlined aria-hidden />, danger: true, label: t(g.kind === "project" ? "conversationProject.remove" : "conversationOrganizer.removeGroup"), onClick: () => onRemove(g) },
        ] }}><Tooltip title={t("conversationOrganizer.groupMore", { name: g.name })}><Button type="text" size="small" icon={<EllipsisOutlined />} aria-label={t("conversationOrganizer.groupMore", { name: g.name })} /></Tooltip></Dropdown></>}
      </div>
      {open && <div className="conversation-group-members">
        {batchSelection ? visible.map(renderMember) : <ScopedConversationList items={visible} scope={`${g.id}:${isTaskConv}:${assistants || ""}:${searchText}`}
          disabled={Boolean(searchText || busy || renamingId)}
          onSavingChange={saving => { if (saving) ++refreshVersion.current; setBusy(saving); }}
          onCommitted={move => setMembers(previous => ({ ...previous, [g.id]: moveConversationItems(previous[g.id] || [], move) }))}
          onRefresh={refresh}>{renderMember}</ScopedConversationList>}

        {(batchSelection || keyword ? Boolean(tokens[g.id]) : all.length > 5 || tokens[g.id]) && <Tooltip title={moreLabel}><Button type="link" size="small" className="conversation-group-more" disabled={refreshing || Boolean(pageRequest)} loading={pageRequest?.groupId === g.id && pageRequest.kind === "more"} onClick={() => void more(g)}>{moreLabel}</Button></Tooltip>}
      </div>}
    </ConversationGroupDropZone>;
  };
  const visibleGroups = groups.filter(g => !matches || matches.has(g.id));
  return <>
    {renamingId && <ConversationTitleEditor key={renamingId} conversationId={renamingId}
      initialTitle={Object.values(members).flat().find(item => item.conversation_id === renamingId)?.display_name}
      onClose={() => { setOpenMenuId(null); setRenamingId(null); }} />}
    {showTypeHeading && <div className="conversation-groups-heading">{t(isTaskConv ? "chat.taskConversation" : "chat.normalConversation")}</div>}
    {visibleGroups.some(isGroupPinned) && <><div className="conversation-groups-heading">{t("conversationOrganizer.pinnedGroups")}</div>{visibleGroups.filter(isGroupPinned).map(block)}</>}
    <div className="conversation-groups-heading"><span>{t("conversationOrganizer.groups")}</span>{!batchSelection && <Dropdown trigger={["click"]} menu={{ items: [
      ...(!projectsOnly ? [{ key: "group", label: t("conversationOrganizer.newGroup"), disabled: namesLocked, onClick: () => onEdit("new") }] : []),
      ...(includeProjects ? [{ key: "project", label: t("conversationProject.new"), onClick: () => onEdit("new-project") }] : []),
    ] }}><Tooltip title={t("conversationOrganizer.newGroup")}><Button type="text" size="small" icon={<PlusOutlined />} aria-label={t("conversationOrganizer.newGroup")} /></Tooltip></Dropdown>}</div>
    {visibleGroups.filter(g => !isGroupPinned(g)).map(block)}
    {!visibleGroups.length && <div className="conversation-group-empty" title={t(searchText ? "conversationOrganizer.noSearchResults" : "conversationOrganizer.emptyGroups")}>{t(searchText ? "conversationOrganizer.noSearchResults" : "conversationOrganizer.emptyGroups")}</div>}
  </>;
}
