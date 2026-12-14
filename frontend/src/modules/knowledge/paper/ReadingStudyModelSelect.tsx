import { useEffect, useState, type ReactNode } from 'react';
import { DownOutlined } from '@ant-design/icons';
import { Select } from 'antd';
import { useTranslation } from 'react-i18next';
import { fetchChatModelCatalog } from '@/modules/chat/components/ChatModelSelector/api';
import type { ChatModelProvider } from '@/modules/chat/store/modelSelection';
import ProviderLogo from '@/modules/modelProvider/components/ProviderLogo';
import { useFocusModality } from '@/modules/modelProvider/hooks/useFocusModality';
import { getProviderLogoUrl } from '@/modules/modelProvider/providerBranding';
import { getProviderDisplayName, getProviderSearchText } from '@/modules/modelProvider/providerDisplayNames';
import '@/modules/modelProvider/index.scss';
import '@/modules/modelProvider/components/DefaultModelSelect.scss';
import type { ReadingProviderSelection } from '../api/readingPreparation';

export default function ReadingStudyModelSelect({ open, disabled, value, metadata, onChange }: {
  open: boolean;
  disabled: boolean;
  value: string;
  metadata?: ReadingProviderSelection;
  onChange: (value: string) => void;
}) {
  const { i18n } = useTranslation();
  const focusModality = useFocusModality();
  const [providers, setProviders] = useState<ChatModelProvider[]>([]);
  const hasOptions = Boolean(metadata?.options.length);
  useEffect(() => {
    setProviders([]);
    if (!open || !hasOptions) return;
    const controller = new AbortController();
    void fetchChatModelCatalog(undefined, controller.signal).then(catalog => {
      if (!controller.signal.aborted) setProviders(catalog.providers ?? []);
    }).catch(() => {
      // Reading preferences still supply selectable labels if catalog decoration is unavailable.
    });
    return () => controller.abort();
  }, [open, hasOptions]);

  const ungrouped = new Map(metadata?.options.map(option => [option.id, option.label]));
  const missing = value && !ungrouped.has(value);
  const defaultLabel = `跟随默认${metadata?.default_label ? `（${metadata.default_label}）` : ''}`;
  const grouped = providers.flatMap(provider => {
    const name = getProviderDisplayName(provider, i18n?.language ?? 'zh-CN');
    const logo = {
      name, source: provider.name, isCustom: provider.is_custom, brand: name.slice(0, 2),
      logoUrl: provider.logo_data_url || getProviderLogoUrl(provider.name, provider.is_custom),
    };
    const options = provider.models.flatMap(model => {
      const ref = `${model.source || provider.source || 'own'}:${model.id}`;
      const fullLabel = ungrouped.get(ref);
      if (fullLabel === undefined) return [];
      ungrouped.delete(ref);
      return [{
        value: ref,
        searchText: `${fullLabel} ${getProviderSearchText(provider, i18n?.language ?? 'zh-CN')}`,
        label: <span className="model-provider-select-value" title={fullLabel}>
          <ProviderLogo provider={logo} logoUrl={model.logo_data_url} compact />
          <span className="model-provider-select-value-text">{model.name} · {name}</span>
        </span>,
        content: <span className="model-provider-select-option is-child" title={fullLabel}>
          <ProviderLogo provider={logo} logoUrl={model.logo_data_url} compact />
          <span className="model-provider-select-copy">
            <strong>{model.name}</strong>
            {model.group_name && <small>{model.group_name}</small>}
          </span>
        </span>,
        'aria-label': model.name,
      }];
    });
    if (!options.length) return [];
    return [{
      key: `${provider.source}:${provider.id}`,
      label: <span className="model-provider-supplier-group-heading">
        <ProviderLogo provider={logo} compact />
        <span className="model-provider-supplier-group-name">{name}</span>
        <span className="model-provider-supplier-group-count">{options.length}</span>
      </span>,
      options,
    }];
  });
  const choices = [
    { value: '', label: defaultLabel, searchText: defaultLabel },
    ...grouped,
    ...Array.from(ungrouped, ([value, label]) => ({ value, label, searchText: label })),
    ...(missing ? [{ value, label: '已选服务不可用', searchText: '已选服务不可用', disabled: true }] : []),
  ];

  return <Select
    aria-label="研读模型"
    className="model-provider-model-select model-defaults-select"
    classNames={{ popup: { root: `model-provider-select-dropdown model-defaults-select-dropdown${focusModality === 'keyboard' ? ' is-keyboard-navigation' : ''}` } }}
    suffixIcon={<DownOutlined className="model-provider-select-caret" />}
    showSearch
    optionFilterProp="searchText"
    optionRender={(option: { label?: ReactNode; data: { content?: ReactNode } }) => option.data.content ?? <span className="model-provider-select-option">
      <span className="model-provider-select-copy"><strong>{option.label}</strong></span>
    </span>}
    listHeight={340}
    virtual={false}
    disabled={disabled}
    value={value}
    onChange={onChange}
    options={choices}
  />;
}
