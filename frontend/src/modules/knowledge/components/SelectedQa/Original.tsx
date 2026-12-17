import { useEffect, useState, type ReactNode } from "react";
import { Alert, Button, Spin } from "antd";
import { useTranslation } from "react-i18next";
import { AgentAppsAuth, AUTH_LOGOUT_EVENT, AUTH_USER_CHANGE_EVENT } from "@/components/auth";
import { readSelectedBindings } from "../../api/selectedQa";

export interface OriginalBinding {
  name: string;
  sha256: string;
  reject: () => void;
  extension: "pdf" | "md" | "markdown" | "txt";
}

interface Props {
  conversation: string;
  dataset: string;
  documentId: string;
  children: (binding: OriginalBinding) => ReactNode;
}

// Validate in the destination tab, including keyboard, middle-click and copied
// URLs. The parent keys this boundary by conversation, dataset and document.
export default function Original({ conversation, dataset, documentId, children }: Props) {
  const { i18n } = useTranslation();
  const zh = !i18n?.language?.startsWith("en");
  const [attempt, retry] = useState(0);
  const [verified, setVerified] = useState<OriginalBinding>();
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    const session = AgentAppsAuth.getSessionIdentity();
    const deny = () => {
      controller.abort();
      setVerified(undefined);
      setFailed(true);
    };
    const checkSession = () => {
      if (session !== AgentAppsAuth.getSessionIdentity()) deny();
    };
    window.addEventListener(AUTH_USER_CHANGE_EVENT, checkSession);
    window.addEventListener(AUTH_LOGOUT_EVENT, deny);
    void readSelectedBindings(conversation, controller.signal).then(items => {
      if (controller.signal.aborted) return;
      const item = items.find(source => source.dataset_id === dataset && source.document_id === documentId);
      const extension = item?.file_name?.split(".").pop()?.toLowerCase();
      if (!item?.source_sha256 || session !== AgentAppsAuth.getSessionIdentity()
        || (extension !== "pdf" && extension !== "md" && extension !== "markdown" && extension !== "txt")) {
        deny();
        return;
      }
      setVerified({name:item.file_name, sha256:item.source_sha256.toLowerCase(), extension, reject:deny});
    }).catch(() => { if (!controller.signal.aborted) deny(); });
    return () => {
      controller.abort();
      window.removeEventListener(AUTH_USER_CHANGE_EVENT, checkSession);
      window.removeEventListener(AUTH_LOGOUT_EVENT, deny);
    };
  }, [conversation, dataset, documentId, attempt]);
  if (failed) return <div style={{maxWidth:640, margin:"64px auto", padding:16}}>
    <Alert type="warning" showIcon message={zh ? "无法核对原件" : "Cannot verify this original"}
      description={zh ? "材料版本、访问权限或问答记录可能已变化，未打开文件。" : "The files, permissions or chat may have changed. The file was not opened."}
      action={<Button onClick={() => { setFailed(false); retry(value => value + 1); }}>{zh ? "重新核对" : "Check again"}</Button>}/>
  </div>;
  if (verified) return children(verified);
  return <div role="status" style={{padding:48,textAlign:"center"}}><Spin/> {zh ? "正在核对原件和访问权限…" : "Checking originals and access…"}</div>;
}
