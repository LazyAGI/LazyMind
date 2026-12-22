import { useEffect, useMemo, useState } from "react";
import { message, Modal, TreeSelect } from "antd";
import { useTranslation } from "react-i18next";
import type { DefaultOptionType } from "antd/es/select";
import {
  TaskServiceApi,
} from "@/modules/knowledge/utils/request";
import type { LibraryFolder } from "../DocumentFolders";
import { DocTypeEnum } from "@/api/generated/knowledge-client";
import type { BatchMoveDocument } from "../KnowledgeTable";
import { localizeErrorCode } from "@/components/request";
import { getImportErrorMessage } from "@/modules/knowledge/utils/importError";

type TreeOption = Omit<DefaultOptionType, "label"> & {
  title: string;
  value: string;
  key: string;
  type?: string;
};

interface BatchMoveModalProps {
  folders: LibraryFolder[];
  open: boolean;
  datasetId: string;
  selectedFileCount: number;
  documents: BatchMoveDocument[];
  onCancel: () => void;
  onSuccess: () => void;
}

const BatchMoveModal = ({
  folders,
  open,
  datasetId,
  selectedFileCount,
  documents,
  onCancel,
  onSuccess,
}: BatchMoveModalProps) => {
  const { t } = useTranslation();
  const [selectedTarget, setSelectedTarget] = useState<TreeOption | null>(null);
  const [loading, setLoading] = useState(false);

  const rootNode = useMemo<TreeOption>(
    () => ({
      title: t("knowledge.currentKnowledgeBase"),
      value: datasetId,
      key: datasetId,
      dataset_id: datasetId,
      isLeaf: false,
    }),
    [datasetId],
  );

  useEffect(() => {
    if (!open || !datasetId) {
      return;
    }
    setSelectedTarget(null);
  }, [open, datasetId]);

  const handleOk = async () => {
    if (!selectedFileCount || documents.length === 0) {
      message.warning(t("knowledge.selectAtLeastOneFile"));
      return;
    }
    if (!selectedTarget?.value) {
      message.warning(t("knowledge.selectMoveTarget"));
      return;
    }
    const targetPid =
      selectedTarget.value === datasetId ? "" : selectedTarget.value;
    const allAlreadyInTarget = documents.every(
      (doc) => doc.parentId === targetPid,
    );
    if (allAlreadyInTarget) {
      message.warning(t("knowledge.alreadyInTarget"));
      return;
    }
    const dataSourceTypes = new Set(
      documents.map((doc) => doc.dataSourceType).filter(Boolean),
    );
    const moveDataSourceType =
      dataSourceTypes.size === 1
        ? Array.from(dataSourceTypes)[0]
        : "DATA_SOURCE_TYPE_UNSPECIFIED";

    try {
      setLoading(true);
      const createRes = await TaskServiceApi().createTasks(datasetId, {
        parent: `datasets/${datasetId}`,
        items: [
          {
            upload_file_id: "",
            task: {
              task_type: "TASK_TYPE_MOVE",
              data_source_type: moveDataSourceType,
              document_ids: documents.map((doc) => doc.documentId),
              target_dataset_id: datasetId,
              target_pid: targetPid,
              target_path:
                selectedTarget.type === DocTypeEnum.Folder
                  ? selectedTarget.title
                  : "",
              display_name: t("knowledge.batchMoveTaskName", { count: documents.length }),
            },
          },
        ],
      });

      const tasks = createRes.data.tasks || [];
      const taskIds = tasks.map((t) => t.task_id).filter((id): id is string => Boolean(id));
      if (!taskIds.length) {
        message.error(localizeErrorCode("2000509"));
        return;
      }

      await TaskServiceApi().startTasks(datasetId, { task_ids: taskIds });
      message.info(t("knowledge.movingWait"));
      onSuccess();
      onCancel();
    } catch (error) {
      console.error("Failed to create batch move task:", error);
      message.error(getImportErrorMessage(error));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Modal
      open={open}
      title={t("knowledge.batchMoveTitle")}
      centered
      width={720}
      maskClosable={false}
      onCancel={onCancel}
      onOk={handleOk}
      okButtonProps={{ loading }}
      cancelButtonProps={{ disabled: loading }}
    >
      <div style={{ marginBottom: 16, color: "var(--color-text-description)" }}>
        {t("knowledge.selectedDocCount", { count: selectedFileCount })}
      </div>
      <div style={{ display: "flex", alignItems: "center", gap: 12 }}>
        <span style={{ minWidth: 60 }}>{t("knowledge.moveToLabel")}</span>
        <TreeSelect
          style={{ width: "100%" }}
          treeData={[{ ...rootNode, children: folders }]}
          value={selectedTarget?.value}
          treeDefaultExpandedKeys={[datasetId]}
          placeholder={t("knowledge.inputOrSelect")}
          onSelect={(_value: string, option: TreeOption) => setSelectedTarget(option)}
          onClear={() => setSelectedTarget(null)}
          allowClear
        />
      </div>
    </Modal>
  );
};

export default BatchMoveModal;
