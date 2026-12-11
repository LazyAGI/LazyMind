import { normalizeProviderKey, type ProviderOption } from "../hooks/useDefaultModelConfig";

export default function ProviderLogo({
  provider,
  logoUrl,
  compact = false,
}: {
  provider: Pick<ProviderOption, "name" | "source" | "isCustom" | "brand" | "logoUrl">;
  logoUrl?: string;
  compact?: boolean;
}) {
  return (
    <span
      aria-hidden="true"
      className={`model-provider-logo is-${provider.isCustom ? "custom" : normalizeProviderKey(provider.source || provider.name)}${compact ? " is-compact" : ""}`}
    >
      <span className="model-provider-logo-fallback">{provider.brand}</span>
      {logoUrl || provider.logoUrl ? (
        <img
          alt=""
          loading="lazy"
          src={logoUrl || provider.logoUrl}
          onLoad={(event) => { event.currentTarget.style.display = ""; }}
          onError={(event) => {
            event.currentTarget.style.display = "none";
          }}
        />
      ) : null}
    </span>
  );
}
