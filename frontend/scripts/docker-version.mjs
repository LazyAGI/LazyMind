import { createRequire } from 'node:module';
import { normalizeReleaseTag } from '../../desktop/scripts/resolve-release-version.mjs';

const { version } = createRequire(import.meta.url)('../../desktop/electron/package.json');
const tag = process.env.LAZYMIND_IMAGE_TAG || 'latest';
const main = /^main-([a-f0-9]{7,40})$/i.exec(tag);

if (main) {
  console.log(`${version.split(/[-+]/, 1)[0]}-dev.${main[1].slice(0, 7)}`);
} else if (/^v?\d+\.\d+\.\d+/i.test(tag)) {
  console.log(normalizeReleaseTag(tag).packageVersion);
} else {
  console.log(version);
}
