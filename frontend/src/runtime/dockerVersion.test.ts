import { execFileSync } from 'node:child_process';
import { describe, expect, it } from 'vitest';
import { version } from '../../../desktop/electron/package.json';

describe('Docker application version', () => {
  it.each([
    [undefined, version],
    ['latest', version],
    ['main-abc1234', `${version.split(/[-+]/, 1)[0]}-dev.abc1234`],
    ['v0.6.2rc1', '0.6.2-rc.1'],
    ['v0.6.2', '0.6.2'],
  ])('resolves image tag %s', (tag, expected) => {
    const result = execFileSync(process.execPath, ['scripts/docker-version.mjs'], {
      encoding: 'utf8',
      env: { ...process.env, LAZYMIND_IMAGE_TAG: tag },
    });
    expect(result.trim()).toBe(expected);
  });
});
