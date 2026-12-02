import { expect, it, vi } from 'vitest';
import { repairAdaptiveVersion } from './workflowAdaptiveApi';
const post = vi.hoisted(() => vi.fn());
vi.mock('@/components/request', () => ({ BASE_URL: '', axiosInstance: { post } }));
it('lets the server bound model repair duration while retaining explicit cancellation', async () => {
  const result = { expectedVersion: 4, valid: false, diagnostics: [{ severity: 'error', message: 'Invalid graph' }] };
  post.mockResolvedValue({ data: { data: result } });
  const controller = new AbortController();
  const request = { expectedVersion: 4, target: 'ui', hint: '修复预览' };
  expect(await repairAdaptiveVersion('session', 'version', request, controller.signal)).toEqual(result);
  expect(post).toHaveBeenCalledWith('/api/core/workflow-sessions/session/adaptive-versions/version/repair', request,
    { signal: controller.signal, timeout: 0 });
});
