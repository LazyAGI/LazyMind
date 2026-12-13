import type { ModelProbeResult } from "./modelProbe";

const records = new Map<string, { configurationKey: string; result: ModelProbeResult }>();

/** Keep results for the same saved connection when its rows are filtered. */
export function takeProbeHealth(modelId: string, configurationKey: string) {
  const entry = records.get(modelId);
  if (!entry) return undefined;
  if (entry.configurationKey === configurationKey) return entry.result;
  records.delete(modelId);
  return undefined;
}

export function saveProbeHealth(modelId: string, configurationKey: string, result: ModelProbeResult) {
  records.set(modelId, { configurationKey, result });
}

export function resetProbeHealthForTests() {
  records.clear();
}
