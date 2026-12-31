import { beforeEach, describe, expect, it, vi } from 'vitest';

const api = vi.hoisted(() => ({ fetch: vi.fn(), patch: vi.fn() }));
vi.mock('@/modules/user/uiPreferencesApi', () => ({
  fetchUserUiPreferences: api.fetch,
  patchUserUiPreferences: api.patch,
}));

beforeEach(() => {
  vi.clearAllMocks();
});

describe('agreement consent follows the application version', () => {
  it.each(['v0.5.0-rc.1', 'v0.5.0', 'V0.3', 'v0.3.0', '', null])('requires confirmation for the saved version %s', async (version) => {
    const { syncUserAgreementFromServer } = await import('./consent');
    api.fetch.mockResolvedValue({ accepted_user_agreement_version: version });
    expect(await syncUserAgreementFromServer('v0.5.1')).toBe(false);
    expect(api.patch).not.toHaveBeenCalled();
  });

  it.each(['v0.5.1-alpha.3', 'v0.5.1-beta.2', 'v0.5.1-rc.1', 'v0.5.1-dev.abc1234'])('recognizes previous consent for %s without rewriting it', async (saved) => {
    const { syncUserAgreementFromServer } = await import('./consent');
    api.fetch.mockResolvedValue({ accepted_user_agreement_version: saved });
    expect(await syncUserAgreementFromServer('v0.5.1')).toBe(true);
    expect(api.patch).not.toHaveBeenCalled();
  });

  it('requires confirmation after upgrading from v0.5.1 to v0.6.0', async () => {
    const { syncUserAgreementFromServer } = await import('./consent');
    api.fetch.mockResolvedValue({ accepted_user_agreement_version: 'v0.5.1' });
    expect(await syncUserAgreementFromServer('v0.6.0')).toBe(false);
    expect(api.patch).not.toHaveBeenCalled();
  });

  it.each(['v0.5.123', 'v0.5.1'])('uses %s for both languages, confirmation and persistence', async (version) => {
    const { syncUserAgreementFromServer, persistUserAgreementAccepted } = await import('./consent');
    const { getUserAgreementMarkdown } = await import('./agreementContent');
    for (const language of ['zh-CN', 'en-US']) {
      const agreement = getUserAgreementMarkdown(language, version);
      expect(agreement.split(version)).toHaveLength(3);
      expect(agreement).not.toContain('{{USER_AGREEMENT_VERSION}}');
    }
    api.fetch.mockResolvedValueOnce({ accepted_user_agreement_version: version });
    expect(await syncUserAgreementFromServer(version)).toBe(true);
    await persistUserAgreementAccepted(version);
    expect(api.patch).toHaveBeenCalledWith({ accepted_user_agreement_version: version });
  });
});
