import type { ChangeEvent } from "react";
import { PlusOutlined, ReloadOutlined, SearchOutlined } from "@ant-design/icons";
import { Button, Input, Tooltip } from "antd";
import { useTranslation } from "react-i18next";

interface ProviderModelToolbarProps {
  count: number;
  search: string;
  onSearch: (query: string) => void;
  loading?: boolean;
  disabled?: boolean;
  onRefresh?: () => void;
  onAdd?: () => void;
}

export function ProviderModelToolbar({ count, search, onSearch, loading, disabled, onRefresh, onAdd }: ProviderModelToolbarProps) {
  const { t } = useTranslation();
  const label = (name: string) => t(`modelProvider.workspace.${name}`);
  return (
    <div className="provider-workspace-section-heading provider-workspace-model-heading">
      <h3>
        {label("models")} <span className="provider-workspace-count">{count}</span>
      </h3>
      <div className="provider-workspace-model-toolbar">
        <Input
          allowClear
          prefix={<SearchOutlined aria-hidden="true" />}
          aria-label={label("searchModel")}
          placeholder={label("searchModel")}
          value={search}
          onChange={(event: ChangeEvent<HTMLInputElement>) => onSearch(event.target.value)}
          disabled={!onRefresh && !count}
        />
        <Tooltip title={label("syncModels")}>
          <Button
            className="provider-workspace-action provider-workspace-fetch-models"
            aria-label={label("getModelList")}
            icon={<ReloadOutlined aria-hidden="true" />}
            loading={loading}
            disabled={!onRefresh || disabled || loading}
            onClick={onRefresh}
          >
            {label("getModelList")}
          </Button>
        </Tooltip>
        {onAdd && (
          <Tooltip title={t("modelProvider.customModel")}>
            <Button
              type="text"
              className="provider-workspace-icon-button"
              aria-label={t("modelProvider.customModel")}
              icon={<PlusOutlined aria-hidden="true" />}
              disabled={disabled || loading}
              onClick={onAdd}
            />
          </Tooltip>
        )}
      </div>
    </div>
  );
}
