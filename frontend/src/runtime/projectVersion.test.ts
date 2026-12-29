import { expect, it } from 'vitest';
import { version } from '../../project-version.json';
import { numericAppVersion } from './appVersion';

it('ships a usable project version in standalone frontend builds', () => {
  expect(numericAppVersion(version)).toMatch(/^\d+\.\d+\.\d+$/);
});

// Only the full source checkout has the Electron manifest.
const [desktopVersion] = Object.values(
  import.meta.glob<string>('../../../desktop/electron/package.json', { eager: true, import: 'version' }),
);

it.skipIf(!desktopVersion)('keeps the frontend snapshot in sync with the desktop source version', () => {
  expect(version, 'Run node desktop/scripts/sync-project-version.mjs').toBe(desktopVersion);
});
