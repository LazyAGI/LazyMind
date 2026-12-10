import { Alert, Button, Skeleton, Switch } from "antd";
import { useTranslation } from "react-i18next";
import { cloudServiceConfigs, useDefaultModelConfig } from "@/modules/modelProvider/hooks/useDefaultModelConfig";
import { SettingsOverviewRow } from "./SettingsOverviewCard";

const shareConfig = {
  cloudServiceSetupStates: { cloudParsing: "empty", searchEngine: "empty" },
  modelProviderSetupState: "empty",
  onModelSelectionChanged: () => {},
} as const;

export default function ModelSharingSettings() {
  const { t } = useTranslation();
  const {
    visibleModuleConfigs,
    defaultLoadState,
    defaultLoadFailed,
    selectedServicesLoadState,
    selectedModels,
    moduleModelOptions,
    selectedCloudServices,
    cloudServiceOptions,
    shareStatus,
    cloudServiceShareStatus,
    savingCapabilities,
    isUsable,
    toggleShareModel,
    toggleShareCloudService,
    retryDefaultModelState,
  } = useDefaultModelConfig(shareConfig);

  const sharingSwitch = (title: string, checked: boolean, saving: boolean, onChange: (share: boolean) => void) => (
    <Switch
      size="small"
      aria-label={t("modelProvider.shareToggleAria", { title })}
      checked={checked}
      loading={saving}
      onChange={onChange}
    />
  );

  const models = visibleModuleConfigs.flatMap(({ key, titleKey }) => {
    const option = moduleModelOptions[key]?.find(({ value }) => value === selectedModels[key]);
    const shared = Boolean(shareStatus[key]);
    if (!option || option.source === "cloud" || (!shared && !isUsable(key))) return [];
    const title = t(titleKey);
    return <SettingsOverviewRow
      key={key}
      title={title}
      description={option.model.name}
      control={key === "embed_main"
        ? t("settingsPage.organization.embeddingSharingStatus")
        : sharingSwitch(title, shared, savingCapabilities.has(key), (share) => void toggleShareModel(key, share))}
    />;
  });

  const services = cloudServiceConfigs.flatMap(({ key, titleKey }) => {
    const option = cloudServiceOptions[key]?.find(({ groupId }) => groupId === selectedCloudServices[key]);
    if (!option) return [];
    const title = t(titleKey);
    return <SettingsOverviewRow
      key={key}
      title={title}
      description={[option.providerName, option.groupName].filter(Boolean).join(" · ")}
      control={sharingSwitch(title, Boolean(cloudServiceShareStatus[key]), savingCapabilities.has(key),
        (share) => void toggleShareCloudService(key, share))}
    />;
  });

  const loading = defaultLoadState === "loading" || selectedServicesLoadState === "loading";
  return <>
    {defaultLoadFailed && <Alert
      type="error"
      showIcon
      message={t("settingsPage.organization.sharingLoadFailed")}
      action={<Button size="small" onClick={retryDefaultModelState}>{t("common.retry")}</Button>}
    />}
    {models}
    {services}
    {loading && <Skeleton active title={false} paragraph={{ rows: 2 }} />}
    {!loading && !defaultLoadFailed && !models.length && !services.length &&
      <SettingsOverviewRow title={t("settingsPage.organization.sharingEmpty")} />}
  </>;
}
