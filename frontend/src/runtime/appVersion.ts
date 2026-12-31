// Keep the updater's full build identity separate from the public version.
export function numericAppVersion(value?: string | null): string | undefined {
  return value?.trim().match(/^v?(\d+\.\d+(?:\.\d+)?)(?:[-+][\w.+-]+)?$/i)?.[1];
}
