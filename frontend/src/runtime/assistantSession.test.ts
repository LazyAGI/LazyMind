import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { browserClientPlatform, clearLocalAssistantSession, retryAssistantBridgeDiscovery, syncLocalAssistantSession } from './assistantSession';

beforeEach(() => {
  retryAssistantBridgeDiscovery();
  vi.stubEnv('VITE_LAZYMIND_ASSISTANT_BRIDGE_URL', 'http://127.0.0.1:19091');
  vi.stubEnv('VITE_LAZYMIND_MODE', 'local');
  vi.spyOn(navigator, 'platform', 'get').mockReturnValue('Linux');
});
afterEach(() => { vi.unstubAllEnvs(); vi.restoreAllMocks(); Reflect.deleteProperty(window, 'lazymindDesktop'); });
const expected = { server_url: window.location.origin, access_token: 'old', refresh_token: 'old-refresh' };

it('does not infer permission to delete a connector login from an empty browser session', async () => {
  const request = vi.spyOn(globalThis, 'fetch');
  await syncLocalAssistantSession(null, expected.server_url, 1000);
  await clearLocalAssistantSession();
  expect(request).not.toHaveBeenCalled();
});

it('sends the failed credential snapshot with a browser cleanup request', async () => {
  const request = vi.spyOn(globalThis, 'fetch')
    .mockResolvedValueOnce(Response.json({ deployment_id: 'deployment' }))
    .mockResolvedValueOnce(new Response(JSON.stringify({
      service: 'lazymind-assistant-bridge', version: 'v15', deployment_id: 'deployment', scope: 'local', platform: browserClientPlatform(),
      origin: window.location.origin, home: '/test/bridge', pid: 600, instance_id: 'instance', build_id: 'build',
      desktop_owned_home: false, ready: true,
    })))
    .mockResolvedValueOnce(new Response('{"ok":true,"cleared":false}', { status: 200 }));
  await clearLocalAssistantSession(1000, expected);
  const init = request.mock.calls[2][1]!;
  expect(init.method).toBe('DELETE');
  expect(JSON.parse(String(init.body))).toEqual({ expected_session: expected, allow_renewed: false });
});

it('forwards explicit logout provenance through the same desktop bridge contract', async () => {
  const clear = vi.fn().mockResolvedValue({ ok: true, cleared: true });
  Object.defineProperty(window, 'lazymindDesktop', { configurable: true, value: { assistantSessionClear: clear } });
  await clearLocalAssistantSession(1000, expected, true);
  expect(clear).toHaveBeenCalledWith({ expected_session: expected, allow_renewed: true });
});
