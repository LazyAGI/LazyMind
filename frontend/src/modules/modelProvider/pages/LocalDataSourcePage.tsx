import { useMemo } from "react";
import { Alert, Button, Empty, Modal, Space, Spin, Tree, Typography } from "antd";
import type { DataNode } from "antd/es/tree";
import {
  ArrowLeftOutlined,
  FolderOpenOutlined,
  FolderAddOutlined,
  SettingOutlined,
} from "@ant-design/icons";
import { useNavigate } from "react-router-dom";
import SyncKnowledgeBaseCreationFlow, {
  useSyncKnowledgeBaseCreation,
} from "@/modules/knowledge/components/SyncKnowledgeBaseCreationFlow";
import LocalDirectoryDocuments from "../components/LocalDirectoryDocuments";
import { markCloudDocumentConnectionSuccess } from "../utils/cloudDocumentOnboarding";
import { useLocalDataSourceSettings } from "../hooks/useLocalDataSourceSettings";
import { CLOUD_DOCUMENTS_PATH } from "../utils/cloudDocumentUrls";

const { Paragraph, Text } = Typography;

export default function LocalDataSourcePage() {
  const navigate = useNavigate();
  const {
    t,
    loading,
    canCreateLocalSource,
    directories,
    directoryLoadFailed,
    localChatSources,
    chatSettingsLoading,
    chatSettingsLoadFailed,
    chatSettingsSaving,
    chatSettingsModalOpen,
    selectedBindingIds,
    setSelectedBindingIds,
    setChatSettingsModalOpen,
    handleOpenChatSettings,
    handleRetryChatSettings,
    handleSaveChatSettings,
    refreshDirectories,
  } = useLocalDataSourceSettings();
  const bindingIdSet = useMemo(
    () =>
      new Set(
        localChatSources.flatMap((source) =>
          source.bindings.map((binding) => binding.binding_id),
        ),
      ),
    [localChatSources],
  );
  const treeData = useMemo<DataNode[]>(
    () =>
      localChatSources.map((source) => ({
        key: `source:${source.source_id}`,
        title: source.name,
        selectable: false,
        children: source.bindings.map((binding) => ({
          key: binding.binding_id,
          title: binding.target_ref,
          isLeaf: true,
        })),
      })),
    [localChatSources],
  );
  const directoryWizard = useSyncKnowledgeBaseCreation({
    localOnly: true,
    onSuccess: async () => {
      markCloudDocumentConnectionSuccess("local");
      await refreshDirectories();
    },
  });

  return (
    <div className="model-provider-page-content model-provider-service-page model-provider-cloud-doc-local-page">
      <button
        type="button"
        className="model-provider-cloud-doc-breadcrumb"
        onClick={() => navigate(CLOUD_DOCUMENTS_PATH)}
      >
        <ArrowLeftOutlined />
        <span>{t("modelProvider.cloudDocuments.backToProviders")}</span>
      </button>

      <Spin spinning={loading}>
        <section className="model-provider-service-category model-provider-cloud-doc-local-section">
          <div className="model-provider-service-category-top">
            <div className="model-provider-service-category-head">
              <span className="model-provider-cloud-doc-local-logo">
                <FolderOpenOutlined />
              </span>
              <div>
                <h3>{t("modelProvider.cloudDocuments.localDetailTitle")}</h3>
                <p>{t("modelProvider.cloudDocuments.localDetailSubtitle")}</p>
              </div>
            </div>
          </div>

          <div className="model-provider-cloud-doc-setting-card is-directory-config">
            <div className="model-provider-cloud-doc-setting-head">
              <div className="model-provider-cloud-doc-setting-copy">
                <h4>{t("modelProvider.cloudDocuments.localDirectoriesTitle")}</h4>
                <Paragraph>{t("modelProvider.cloudDocuments.localDirectoriesHint")}</Paragraph>
              </div>
              {canCreateLocalSource && (
                <Space wrap>
                  <Button
                    type="primary"
                    icon={<FolderAddOutlined />}
                    onClick={() => directoryWizard.handleCreateFromCloudDocuments("local")}
                  >
                    {t("modelProvider.cloudDocuments.localChatDirectoriesConfigure")}
                  </Button>
                  {directories.length > 0 && (
                    <Button
                      icon={<SettingOutlined />}
                      onClick={() => void handleOpenChatSettings()}
                    >
                      {t("modelProvider.cloudDocuments.localChatDirectoriesTitle")}
                    </Button>
                  )}
                </Space>
              )}
            </div>

            {directoryLoadFailed && (
              <Alert
                showIcon
                type="error"
                message={t("modelProvider.cloudDocuments.localDirectoriesLoadFailed")}
                action={
                  <Button size="small" onClick={() => void refreshDirectories()}>
                    {t("common.retry")}
                  </Button>
                }
              />
            )}
            {directories.length > 0 ? (
              <Space direction="vertical" size="middle" style={{ width: "100%" }}>
                {directories.map(({ sourceId, sourceName, binding }) => (
                  <section
                    className="model-provider-local-chat-directory-overview"
                    key={binding.binding_id}
                    aria-label={binding.target_ref}
                  >
                    <Space direction="vertical" size={4} style={{ width: "100%" }}>
                      <Text strong>{binding.target_ref}</Text>
                      <Text type="secondary">{sourceName}</Text>
                      <LocalDirectoryDocuments sourceId={sourceId} binding={binding} />
                    </Space>
                  </section>
                ))}
              </Space>
            ) : !loading && !directoryLoadFailed && (
              <Text type="secondary" className="model-provider-local-chat-empty-text">
                {t(canCreateLocalSource
                  ? "modelProvider.cloudDocuments.localDirectoriesEmpty"
                  : "modelProvider.cloudDocuments.localDirectoriesEmptyReadOnly")}
              </Text>
            )}
          </div>
        </section>
      </Spin>

      <SyncKnowledgeBaseCreationFlow vm={directoryWizard} localOnly />

      <Modal
        open={chatSettingsModalOpen}
        title={t("modelProvider.cloudDocuments.localChatDirectoriesModalTitle")}
        okText={t("common.save")}
        cancelText={t("common.cancel")}
        confirmLoading={chatSettingsSaving}
        okButtonProps={{
          disabled:
            !canCreateLocalSource ||
            chatSettingsLoading ||
            chatSettingsLoadFailed,
        }}
        cancelButtonProps={{ disabled: chatSettingsSaving }}
        maskClosable={!chatSettingsSaving}
        onCancel={() => {
          if (!chatSettingsSaving) setChatSettingsModalOpen(false);
        }}
        onOk={() => void handleSaveChatSettings()}
        width={680}
        destroyOnClose
      >
        <div className="model-provider-local-chat-directory-modal">
          <Alert
            showIcon
            type="info"
            message={t("modelProvider.cloudDocuments.localChatDirectoriesModalHint")}
          />

          {chatSettingsLoading ? (
            <div className="model-provider-local-chat-tree-state">
              <Spin size="small" />
              <span>{t("common.loading")}</span>
            </div>
          ) : chatSettingsLoadFailed ? (
            <Alert
              showIcon
              type="error"
              message={t("modelProvider.cloudDocuments.localChatDirectoriesLoadFailed")}
              action={
                <Button size="small" onClick={() => void handleRetryChatSettings()}>
                  {t("common.retry")}
                </Button>
              }
            />
          ) : treeData.length > 0 ? (
            <div
              className="model-provider-local-chat-tree"
              role="region"
              aria-label={t("modelProvider.cloudDocuments.localChatDirectoriesTreeAria")}
            >
              <Tree
                blockNode
                checkable
                defaultExpandAll
                checkedKeys={selectedBindingIds}
                treeData={treeData}
                onCheck={(keys) => {
                  const checkedKeys = Array.isArray(keys) ? keys : keys.checked;
                  setSelectedBindingIds(
                    checkedKeys
                      .map((key) => `${key}`)
                      .filter((key) => bindingIdSet.has(key)),
                  );
                }}
              />
            </div>
          ) : (
            <Empty
              image={Empty.PRESENTED_IMAGE_SIMPLE}
              description={t("modelProvider.cloudDocuments.localChatDirectoriesNoBindings")}
            />
          )}
        </div>
      </Modal>
    </div>
  );
}
