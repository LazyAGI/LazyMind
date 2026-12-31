import OverflowTooltip from "@/modules/knowledge/components/OverflowTooltip";
import { useCallback, useEffect, useMemo, useState } from "react";
import { AppstoreOutlined, FolderOutlined, MoreOutlined } from "@ant-design/icons";
import { Button, Dropdown, Tree, type MenuProps } from "antd";
import { useTranslation } from "react-i18next";
import type { Doc } from "@/api/generated/core-client";
import { DocTypeEnum } from "@/api/generated/knowledge-client";
import { DocumentServiceApi } from "@/modules/knowledge/utils/request";

export interface LibraryFolder extends Doc {
  key: string;
  value: string;
  title: string;
  children: LibraryFolder[];
}

function folderTree(docs: Doc[]) {
  const folders = new Map<string, LibraryFolder>();
  for (const doc of docs) {
    if (doc.type !== DocTypeEnum.Folder || !doc.document_id) continue;
    folders.set(doc.document_id, {
      ...doc, key: doc.document_id, value: doc.document_id, title: doc.display_name, children: [],
    });
  }
  const roots: LibraryFolder[] = [];
  for (const folder of folders.values()) {
    const parent = folders.get(folder.p_id);
    (parent?.children ?? roots).push(folder);
  }
  return { roots, folders };
}

export function useDocumentFolders(dataset: string) {
  const [docs, setDocs] = useState<Doc[]>([]);
  const [activeId, select] = useState("");
  const [revision, setRevision] = useState(0);
  const [failed, setFailed] = useState(false);
  const { roots, folders } = useMemo(() => folderTree(docs), [docs]);
  useEffect(() => {
    if (!dataset) return;
    let cancelled = false;
    async function load() {
      const results: Doc[] = [];
      let token = "";
      do {
        const { data } = await DocumentServiceApi().documentServiceSearchDocuments({
          dataset,
          searchDocumentsRequest: {
            parent: "", entry_kind: "folder", recursive: true, page_size: 1000, page_token: token,
          },
        });
        if (cancelled) return;
        results.push(...(data.documents ?? []));
        token = data.next_page_token || "";
      } while (token);
      setDocs(results);
      setFailed(false);
    }
    void load().catch(() => { if (!cancelled) setFailed(true); });
    return () => { cancelled = true; };
  }, [dataset, revision]);
  const refresh = useCallback(() => setRevision(n => n + 1), []);
  return { roots, active: folders.get(activeId), select, failed, refresh };
}

export function DocumentFolders({ navigation, onAction }: {
  navigation: ReturnType<typeof useDocumentFolders>;
  onAction?: (key: string, folder: LibraryFolder) => void;
}) {
  const { t } = useTranslation();
  const { active, roots, select, failed, refresh } = navigation;
  return (
    <nav className="document-folders" aria-label={t("knowledge.folder")}>
      <div className="paper-library-browse-head">
        <span className="paper-library-rail-label">{t("knowledge.browseViews")}</span>
      </div>
      <div className="paper-library-folder">
        <button type="button" className="paper-library-folder-select" aria-current={!active || undefined} onClick={() => select("")}>
          <span className="paper-library-folder-name"><AppstoreOutlined /><span>{t("knowledge.documentList")}</span></span>
        </button>
      </div>
      <div className="paper-library-directory">
        <div className="paper-library-browse-head">
          <span className="paper-library-rail-label">{t("knowledge.folder")}</span>
        </div>
        <div className="paper-library-directory-scroll">
          {failed && <Button type="link" onClick={refresh}>{t("common.retry")}</Button>}
          {roots.length > 0 && <Tree<LibraryFolder>
            className="paper-directory-tree"
            blockNode
            treeData={roots}
            selectedKeys={active ? [active.key] : []}
            onSelect={(_, { node }) => select(node.key)}
            titleRender={folder => (
              <div className="paper-directory-folder-title">
                <FolderOutlined />
                <OverflowTooltip title={folder.title}><span className="paper-directory-node-name">{folder.title}</span></OverflowTooltip>
                {onAction && <Dropdown trigger={["click"]} menu={{
                  items: [
                    { key: "rename", label: t("paperTasks.editFolder") },
                    { key: "delete", label: t("common.delete"), danger: true },
                  ],
                  onClick: ({ key, domEvent }: Parameters<NonNullable<MenuProps["onClick"]>>[0]) => {
                    domEvent.stopPropagation();
                    onAction(key, folder);
                  },
                }}>
                  <Button type="text" size="small" aria-label={t("knowledge.more") + " " + folder.title}
                    icon={<MoreOutlined />} onClick={(event: React.MouseEvent) => event.stopPropagation()} />
                </Dropdown>}
              </div>
            )}
          />}
        </div>
      </div>
    </nav>
  );
}
