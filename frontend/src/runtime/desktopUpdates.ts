export interface DesktopUpdateState {
  revision: number;
  phase: "idle" | "checking" | "disabled" | "available" | "up_to_date" | "blocked" | "downloading" | "cancelling" | "downloaded" | "interrupted" | "error" | "preparing" | "waiting" | "countdown" | "installing" | "installed" | "repair";
  currentVersion: string;
  reason?: string;
  channel?: string;
  releaseId?: string;
  choices?: { releaseId: string; version: string }[];
  nextVersion?: string;
  targetVersion?: string;
  route?: string[];
  downloadedBytes?: number;
  totalBytes?: number;
  canInstall: boolean;
  pendingDownload?: boolean;
  pendingUpdate?: boolean;
  pendingCancellation?: boolean;
  updating?: boolean;
  packageAvailable?: boolean;
  secondsRemaining?: number;
  notice?: { id: string; dismissed: boolean };
}

type UpdateBridge = {
  updateStatus?: () => Promise<unknown>;
  updateCheck?: () => Promise<unknown>;
  updateDismissNotice?: (noticeId: string) => Promise<unknown>;
  updateDownload?: (releaseId: string) => Promise<unknown>;
  updateResume?: () => Promise<unknown>;
  updateInstall?: (releaseId?: string) => Promise<unknown>;
  updateLater?: () => Promise<unknown>;
  updateCancel?: () => Promise<unknown>;
  updateReveal?: () => Promise<unknown>;
  onUpdateState?: (listener: (state: unknown) => void) => (() => void);
};

const phases = new Set(["idle", "checking", "disabled", "available", "up_to_date", "blocked", "downloading", "cancelling", "downloaded", "interrupted", "error", "preparing", "waiting", "countdown", "installing", "installed", "repair"]);
function bridge(): UpdateBridge | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as Window & { lazymindDesktop?: UpdateBridge }).lazymindDesktop;
}
function state(value: unknown): DesktopUpdateState {
  const candidate = value as Partial<DesktopUpdateState> | null;
  if (!candidate || !Number.isSafeInteger(candidate.revision) || (candidate.revision as number) < 0
    || !phases.has(candidate.phase || "") || typeof candidate.currentVersion !== "string" || typeof candidate.canInstall !== "boolean"
    || (candidate.pendingDownload !== undefined && typeof candidate.pendingDownload !== "boolean")
    || (candidate.choices !== undefined && (!Array.isArray(candidate.choices) || !candidate.choices.length
      || candidate.choices.some(choice => typeof choice?.releaseId !== "string" || typeof choice.version !== "string")))
    || (candidate.pendingCancellation !== undefined && typeof candidate.pendingCancellation !== "boolean")
    || (candidate.notice !== undefined && (!candidate.notice || typeof candidate.notice.id !== "string" || typeof candidate.notice.dismissed !== "boolean"))) throw new Error("desktop_update_invalid_state");
  return candidate as DesktopUpdateState;
}
export async function desktopUpdateStatus(): Promise<DesktopUpdateState | null> {
  const api = bridge(); return api?.updateStatus ? state(await api.updateStatus()) : null;
}
export async function desktopUpdateCheck(): Promise<DesktopUpdateState> {
  const api = bridge(); if (!api?.updateCheck) throw new Error("desktop_update_unavailable");
  return state(await api.updateCheck());
}
export async function desktopUpdateDismissNotice(noticeId: string): Promise<DesktopUpdateState> {
  const api = bridge(); if (!api?.updateDismissNotice) throw new Error("desktop_update_unavailable");
  return state(await api.updateDismissNotice(noticeId));
}
export async function desktopUpdateDownload(releaseId: string): Promise<DesktopUpdateState> {
  const api = bridge(); if (!api?.updateDownload) throw new Error("desktop_update_unavailable");
  return state(await api.updateDownload(releaseId));
}
export async function desktopUpdateCancel(): Promise<DesktopUpdateState> {
  const api = bridge(); if (!api?.updateCancel) throw new Error("desktop_update_unavailable");
  return state(await api.updateCancel());
}
export async function desktopUpdateResume(): Promise<DesktopUpdateState> {
  const api = bridge(); if (!api?.updateResume) throw new Error("desktop_update_unavailable");
  return state(await api.updateResume());
}
export async function desktopUpdateReveal(): Promise<void> {
  const api = bridge(); if (!api?.updateReveal) throw new Error("desktop_update_unavailable");
  await api.updateReveal();
}
export async function desktopUpdateInstall(releaseId?: string): Promise<DesktopUpdateState> {
  const api = bridge(); if (!api?.updateInstall) throw new Error("desktop_update_unavailable");
  return state(await api.updateInstall(releaseId));
}
export async function desktopUpdateLater(): Promise<DesktopUpdateState> {
  const api = bridge(); if (!api?.updateLater) throw new Error("desktop_update_unavailable");
  return state(await api.updateLater());
}
export function onDesktopUpdateState(listener: (state: DesktopUpdateState) => void): () => void {
  return bridge()?.onUpdateState?.((value) => { try { listener(state(value)); } catch { /* Ignore malformed events; a later explicit status read can retry. */ } }) || (() => {});
}
