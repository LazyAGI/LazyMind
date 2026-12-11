import { EditOutlined, PushpinOutlined, PushpinFilled, FolderOutlined, InboxOutlined, DeleteOutlined } from "@ant-design/icons";
import { Button, Dropdown, Modal, message } from "antd";
import { ChatServiceApi } from "@/modules/chat/utils/request";
import ArchiveConversationModal from "@/modules/chat/components/ArchiveConversationModal";
import ConversationTrashConfirmContent from "@/modules/chat/components/ConversationTrashConfirmContent";
import { conversationGroupSubmenu } from "./ConversationGroupPicker";
import ConversationMembershipModal from "./ConversationMembershipModal";
import { useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { getChatConversationPath } from "@/modules/chat/constants/chat";
import { useTranslation } from "react-i18next";
import { emitConversationGroupsChanged } from "./api";
import { conversationMenuClassName } from "../components/useConversationMenuDismissal";

export default function ConversationMembership({ conversationId, groupId, groupKind, isTaskConv = false, title, disabled = false, pinned = false, onRename, menuOpen, onMenuOpenChange }: {
  conversationId: string; isTaskConv?: boolean; groupId?: string | null; groupKind?: string; title?: string; disabled?: boolean; pinned?: boolean; onRename: () => void;
  menuOpen?: boolean; onMenuOpenChange?: (open: boolean) => void;
}) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [modal, modalContextHolder] = Modal.useModal();
  const location = useLocation();
  const removed = () => { emitConversationGroupsChanged(); if (location.pathname === getChatConversationPath(conversationId)) navigate("/agent/chat/home", { replace: true }); };
  const [open, setOpen] = useState(false);
  const [archiveOpen, setArchiveOpen] = useState(false);
  return <>
    {modalContextHolder}
    <Dropdown destroyPopupOnHide overlayClassName={conversationMenuClassName(conversationId)} trigger={["hover", "click", "contextMenu"]} open={menuOpen} onOpenChange={onMenuOpenChange} menu={{ rootClassName: conversationMenuClassName(conversationId), onClick: ({ domEvent }) => { domEvent.stopPropagation(); onMenuOpenChange?.(false); }, items: [
      { key: "rename", icon: <EditOutlined aria-hidden />, label: t("conversationOrganizer.renameConversation"), onClick: onRename },
      ...(pinned || !groupId || groupKind === "project" ? [{ key: "pin", icon: pinned ? <PushpinFilled aria-hidden /> : <PushpinOutlined aria-hidden />, label: t(pinned ? "chat.unpinConversation" : "chat.pinConversation"), onClick: async () => { await ChatServiceApi().conversationServiceSetPinned(conversationId, !pinned); emitConversationGroupsChanged(); } }] : []),
      ...(groupKind === "project" ? [] : [{ key: "move", icon: <FolderOutlined aria-hidden />, label: t("conversationOrganizer.groups"), disabled, children: conversationGroupSubmenu({ conversationId, groupId, title, isTaskConv }, () => setOpen(true)) }]),
      { key: "archive", icon: <InboxOutlined aria-hidden />, label: t("settingsPage.recovery.archiveAction"), disabled, onClick: () => setArchiveOpen(true) },
      { key: "trash", icon: <DeleteOutlined aria-hidden />, label: t("common.delete"), disabled, danger: true, onClick: async () => { await modal.confirm({
        className: "conversation-trash-confirm",
        width: 420,
        title: t("settingsPage.recovery.moveToTrashTitle"),
        content: <ConversationTrashConfirmContent name={title} showForkNotice />,
        okText: t("common.delete"),
        cancelText: t("common.cancel"),
        okButtonProps: { danger: true },
        onOk: async () => {
          try {
            await ChatServiceApi().conversationServiceDeleteConversation({ conversation: conversationId });
            message.success(t("chat.deleteConversationSuccess"));
            removed();
          } catch (error) {
            message.error(t("settingsPage.recovery.operationFailed"));
            throw error;
          }
        },
      }); } },
    ] }}><Button size="small" type="text" aria-label={t("conversationOrganizer.conversationMore", { name: title })}>···</Button></Dropdown>
    <ArchiveConversationModal open={archiveOpen} conversationId={conversationId} title={title} onCancel={() => setArchiveOpen(false)} onArchived={() => { setArchiveOpen(false); message.success(t("settingsPage.recovery.archivedSuccess")); removed(); }} />
    <ConversationMembershipModal conversation={open ? { conversationId, groupId, title, isTaskConv } : null} onClose={() => setOpen(false)} />
  </>;
}
