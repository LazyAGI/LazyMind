import { FC } from "react";
import DataSourceWizardModal from "@/modules/dataSource/components/DataSourceWizardModal";
import DataSourceManagementModals from "@/modules/dataSource/components/management/DataSourceManagementModals";
import {
  useSyncKnowledgeBaseCreation,
  type SyncKnowledgeBaseCreationVm,
} from "@/modules/knowledge/hooks/useSyncKnowledgeBaseCreation";
import "@/modules/dataSource/index.scss";
import "./index.scss";

interface Props {
  onSuccess?: () => void | Promise<void>;
  vm?: SyncKnowledgeBaseCreationVm;
  hideProviderModal?: boolean;
  localOnly?: boolean;
}

const SyncKnowledgeBaseCreationFlowInner: FC<{
  vm: SyncKnowledgeBaseCreationVm;
  hideProviderModal?: boolean;
  localOnly?: boolean;
}> = ({ vm, hideProviderModal = false, localOnly = false }) => {
  const {
    t,
    form,
    wizardOpen,
    wizardStep,
    setWizardStep,
    wizardMode,
    selectedType,
    syncMode,
    wizardSaving,
    wizardSavingMode,
    isFeishuSetupReady,
    isNotionSetupReady,
    localPathOptions,
    localPathLoading,
    loadLocalPathOptions,
    handleSearchLocalPathOptions,
    handleLoadLocalPathChildren,
    resetLocalPathBrowseOptions,
    localPathRecommendations,
    localPathRecommendationsLoading,
    localPathRecommendationsError,
    localDiscoveryAccess,
    localDiscoveryChoosing,
    chooseLocalDiscoveryLocations,
    loadLocalPathRecommendations,
    feishuTargetTreeData,
    feishuTargetLoading,
    loadFeishuTargetOptions,
    handleSearchFeishuTargetOptions,
    handleLoadFeishuTargetChildren,
    handleCloseWizard,
    handleNextStep,
    requestSaveWithSyncConfirm,
    handleSelectType,
    handleResetFeishuSetup,
    handleResetNotionSetup,
  } = vm;

  return (
    <>
      {!localOnly && <DataSourceManagementModals
        vm={vm}
        titleKey="knowledge.createFromCloudDocumentsTitle"
        introKey="knowledge.createFromCloudDocumentsIntro"
        hideProviderModal={hideProviderModal}
      />}

      <DataSourceWizardModal
        t={t}
        wizardMode={wizardMode}
        wizardOpen={wizardOpen}
        wizardStep={wizardStep}
        form={form}
        selectedType={selectedType}
        isFeishuSetupReady={isFeishuSetupReady}
        isNotionSetupReady={isNotionSetupReady}
        syncMode={syncMode}
        saving={wizardSaving}
        savingMode={wizardSavingMode || undefined}
        localPathOptions={localPathOptions}
        localPathLoading={localPathLoading}
        localPathRecommendations={localPathRecommendations}
        localPathRecommendationsLoading={localPathRecommendationsLoading}
        localPathRecommendationsError={localPathRecommendationsError}
        localDiscoveryAccess={localDiscoveryAccess}
        localDiscoveryChoosing={localDiscoveryChoosing}
        feishuTargetLoading={feishuTargetLoading}
        feishuTargetTreeData={feishuTargetTreeData}
        allowTypeSelection={false}
        requireInitialSync={localOnly}
        onClose={handleCloseWizard}
        onPrev={() => setWizardStep((step) => step - 1)}
        onNext={handleNextStep}
        onSave={(mode) => {
          requestSaveWithSyncConfirm(mode);
        }}
        onSelectType={handleSelectType}
        onResetFeishuSetup={handleResetFeishuSetup}
        onResetNotionSetup={handleResetNotionSetup}
        onLoadLocalPathOptions={(path) => {
          void loadLocalPathOptions(path);
        }}
        onSearchLocalPathOptions={handleSearchLocalPathOptions}
        onLoadLocalPathChildren={handleLoadLocalPathChildren}
        onResetLocalPathBrowseOptions={resetLocalPathBrowseOptions}
        onLoadLocalPathRecommendations={() => {
          void loadLocalPathRecommendations(true);
        }}
        onChooseLocalDiscoveryLocations={() => {
          void chooseLocalDiscoveryLocations();
        }}
        onLoadFeishuTargetOptions={() => {
          void loadFeishuTargetOptions();
        }}
        onSearchFeishuTargetOptions={handleSearchFeishuTargetOptions}
        onLoadFeishuTargetChildren={handleLoadFeishuTargetChildren}
      />
    </>
  );
};

const SyncKnowledgeBaseCreationFlowWithHook: FC<
  Pick<Props, "onSuccess" | "hideProviderModal" | "localOnly">
> = ({ onSuccess, hideProviderModal, localOnly }) => {
  const vm = useSyncKnowledgeBaseCreation({ onSuccess, localOnly });
  return (
    <SyncKnowledgeBaseCreationFlowInner
      vm={vm}
      hideProviderModal={hideProviderModal}
      localOnly={localOnly}
    />
  );
};

const SyncKnowledgeBaseCreationFlow: FC<Props> = ({
  onSuccess,
  vm,
  hideProviderModal,
  localOnly,
}) => {
  if (vm) {
    return (
      <SyncKnowledgeBaseCreationFlowInner
        vm={vm}
        hideProviderModal={hideProviderModal}
        localOnly={localOnly}
      />
    );
  }

  return (
    <SyncKnowledgeBaseCreationFlowWithHook
      onSuccess={onSuccess}
      hideProviderModal={hideProviderModal}
      localOnly={localOnly}
    />
  );
};

export { useSyncKnowledgeBaseCreation };
export default SyncKnowledgeBaseCreationFlow;
