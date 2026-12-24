import {
  TaskServiceApi,
} from "@/modules/knowledge/utils/request";
import { CommonModal } from "@/components/ui";
import { message, TreeSelect } from "antd";
import { DefaultOptionType } from "antd/es/select";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { localizeErrorCode } from "@/components/request";
import { getImportErrorMessage } from "@/modules/knowledge/utils/importError";
import type { LibraryFolder } from "../DocumentFolders";
import { TreeNode } from "../KnowledgeTable";

type ITreeData = Omit<DefaultOptionType, "label">;
interface CopyMoveModalProps {
  folders: LibraryFolder[];
  cancelFn: () => void;
  currentData: TreeNode;
  action: "copy" | "move";
  onSuccess?: () => void;
}

function CopyMoveModal(props: CopyMoveModalProps) {
  const { cancelFn, currentData, action, onSuccess } = props;
  const { t } = useTranslation();
  const {
    dataset_id = "",
    data_source_type = "DATA_SOURCE_TYPE_UNSPECIFIED",
    document_id = "",
  } = currentData ?? {};
  const [selectTreeData, setSelectTreeData] = useState<ITreeData>({});

  function successFn() {
    const taskType = action === "move" ? "TASK_TYPE_MOVE" : "TASK_TYPE_COPY";
    const targetDatasetId = (selectTreeData?.dataset_id as string) || dataset_id;
    const targetPid =
      selectTreeData?.value === targetDatasetId
        ? ""
        : (selectTreeData?.value as string);

    TaskServiceApi()
      .createTasks(dataset_id, {
        parent: `datasets/${dataset_id}`,
        items: [
          {
            upload_file_id: "",
            task: {
              task_type: taskType,
              data_source_type,
              document_id: document_id,
              target_dataset_id: targetDatasetId,
              target_pid: targetPid,
              target_path:
                selectTreeData?.type === "FOLDER"
                  ? (selectTreeData?.display_name as string)
                  : "",
              display_name: `${action === "move" ? t("knowledge.moveTo") : t("knowledge.copyTo")} ${currentData.display_name}`,
            },
          },
        ],
      })
      .then((createRes) => {
        const tasks = createRes.data.tasks || [];
        const taskIds = tasks.map((t) => t.task_id).filter((id): id is string => Boolean(id));
        if (!taskIds.length) {
          message.error(localizeErrorCode("2000509"));
          return;
        }
        return TaskServiceApi()
          .startTasks(dataset_id, { task_ids: taskIds })
          .then(() => {
            message.info(
              action === "move"
                ? t("knowledge.movingWait")
                : t("knowledge.copyingWait"),
            );
            onSuccess?.();
            cancelFn();
          });
      })
      .catch((error) => {
        console.error(error);
        message.error(getImportErrorMessage(error));
      });
  }

  function renderContentFn() {
    return (
      <TreeSelect
        style={{ width: "100%" }}
        value={selectTreeData?.value}
        treeDefaultExpandedKeys={[dataset_id]}
        styles={{
          popup: { root: { maxHeight: 400, overflow: "auto" } },
        }}
        placeholder={t("knowledge.selectPlease")}
        onSelect={(_id: string, opt: ITreeData) => setSelectTreeData(opt)}
        treeData={[{
          title: t("knowledge.currentKnowledgeBase"), value: dataset_id, key: dataset_id,
          dataset_id, children: props.folders,
        }]}
      />
    );
  }

  return (
    <CommonModal
      title={action === "move" ? t("knowledge.moveTo") : t("knowledge.copyTo")}
      contentText={renderContentFn()}
      successFn={successFn}
      cancelFn={cancelFn}
    />
  );
}

export default CopyMoveModal;
