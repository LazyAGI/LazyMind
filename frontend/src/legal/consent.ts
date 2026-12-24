import {
  fetchUserUiPreferences,
  patchUserUiPreferences,
} from '@/modules/user/uiPreferencesApi';
import { numericAppVersion } from '@/runtime/appVersion';

const USER_AGREEMENT_READ_SESSION_KEY = 'lazymind:user-agreement-read';

export async function syncUserAgreementFromServer(version: string): Promise<boolean> {
  const prefs = await fetchUserUiPreferences();
  const accepted = numericAppVersion(prefs.accepted_user_agreement_version);
  return accepted !== undefined && accepted === numericAppVersion(version);
}

export async function persistUserAgreementAccepted(version: string): Promise<void> {
  await patchUserUiPreferences({
    accepted_user_agreement_version: version,
  });
}

export function markUserAgreementRead(): void {
  try {
    sessionStorage.setItem(USER_AGREEMENT_READ_SESSION_KEY, '1');
  } catch {
    // The user can still select the consent checkbox manually.
  }
}

export function consumeUserAgreementReadFlag(): boolean {
  try {
    const read = sessionStorage.getItem(USER_AGREEMENT_READ_SESSION_KEY) === '1';
    sessionStorage.removeItem(USER_AGREEMENT_READ_SESSION_KEY);
    return read;
  } catch {
    return false;
  }
}
