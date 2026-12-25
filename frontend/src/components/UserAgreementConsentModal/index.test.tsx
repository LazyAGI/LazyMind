import { act, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react';
import { ConfigProvider } from 'antd';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import UserAgreementConsentModal, { useUserAgreementConsentGate } from './index';

const mocks = vi.hoisted(() => ({
  sync: vi.fn(),
  persist: vi.fn(),
  isLocal: vi.fn(),
  restore: vi.fn(),
}));

vi.mock('@/legal/consent', () => ({
  syncUserAgreementFromServer: mocks.sync,
  consumeUserAgreementReadFlag: () => false,
  persistUserAgreementAccepted: mocks.persist,
}));
vi.mock('@/runtime/localSession', () => ({
  isLocalSessionEnabled: mocks.isLocal,
  restoreLocalSessionAndGetToken: mocks.restore,
}));

beforeEach(() => {
  mocks.sync.mockReset().mockRejectedValueOnce(new Error('Service unavailable'));
  mocks.isLocal.mockReset().mockReturnValue(true);
  mocks.restore.mockReset().mockResolvedValue('renewed-token');
  vi.spyOn(console, 'error').mockImplementation(() => {});
});

afterEach(() => vi.restoreAllMocks());

it('saves the same version that the consent dialog displays', async () => {
  const onAccepted = vi.fn();
  render(
    <MemoryRouter>
      <ConfigProvider theme={{ token: { motion: false } }}>
        <UserAgreementConsentModal open version="v0.6.0" onAccepted={onAccepted} />
      </ConfigProvider>
    </MemoryRouter>,
  );
  await waitFor(() => expect(screen.getByText(/v0\.6\.0/)).toBeVisible());
  fireEvent.click(screen.getByRole('checkbox'));
  fireEvent.click(screen.getByRole('button', { name: /同意并继续|Agree and continue/ }));
  await waitFor(() => expect(onAccepted).toHaveBeenCalledOnce());
  expect(mocks.persist).toHaveBeenCalledWith('v0.6.0');
});

describe('user agreement status retry', () => {
  it('waits for the application version before checking consent', async () => {
    mocks.sync.mockReset().mockResolvedValue(false);
    const { result, rerender } = renderHook(
      (version: string | undefined) => useUserAgreementConsentGate(true, version),
      { initialProps: undefined as string | undefined },
    );
    expect(result.current.loading).toBe(true);
    expect(mocks.sync).not.toHaveBeenCalled();
    rerender('v0.5.1');
    await waitFor(() => expect(result.current.needsConsent).toBe(true));
    expect(mocks.sync).toHaveBeenCalledWith('v0.5.1');
  });

  it('renews the local session before rechecking consent after a service restart', async () => {
    mocks.sync.mockImplementation(async () => {
      if (!mocks.restore.mock.calls.length) throw new Error('Session expired');
      return true;
    });
    const { result } = renderHook(() => useUserAgreementConsentGate(true, 'v0.5.1'));
    await waitFor(() => expect(result.current.checkFailed).toBe(true));
    expect(mocks.restore).not.toHaveBeenCalled();

    act(() => result.current.retryCheck());
    await waitFor(() => {
      expect(result.current.loading).toBe(false);
      expect(result.current.checkFailed).toBe(false);
      expect(result.current.needsConsent).toBe(false);
    });
    expect(mocks.restore).toHaveBeenCalledTimes(1);
    expect(mocks.sync).toHaveBeenCalledTimes(2);
  });

  it('keeps retry available if the service cannot renew the local session yet', async () => {
    mocks.restore.mockRejectedValueOnce(new Error('Service unavailable'));
    mocks.sync.mockResolvedValue(false);
    const { result } = renderHook(() => useUserAgreementConsentGate(true, 'v0.5.1'));
    await waitFor(() => expect(result.current.checkFailed).toBe(true));

    act(() => result.current.retryCheck());
    await waitFor(() => expect(result.current.checkFailed).toBe(true));
    expect(mocks.sync).toHaveBeenCalledTimes(1);

    act(() => result.current.retryCheck());
    await waitFor(() => expect(result.current.needsConsent).toBe(true));
    expect(mocks.restore).toHaveBeenCalledTimes(2);
  });

  it('rechecks consent directly for a cloud session', async () => {
    mocks.isLocal.mockReturnValue(false);
    mocks.sync.mockResolvedValue(true);
    const { result } = renderHook(() => useUserAgreementConsentGate(true, 'v0.5.1'));
    await waitFor(() => expect(result.current.checkFailed).toBe(true));

    act(() => result.current.retryCheck());
    await waitFor(() => expect(result.current.loading || result.current.checkFailed).toBe(false));
    expect(mocks.sync).toHaveBeenCalledTimes(2);
    expect(mocks.restore).not.toHaveBeenCalled();
  });
});
