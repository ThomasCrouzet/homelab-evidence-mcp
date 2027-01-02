import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { requireVersion } from '../channel.mjs';
import { checkSite, listPages, writeRedirects } from './finish-site-lib.mjs';

const dist = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', 'dist');
const version = requireVersion();
const redirects = writeRedirects(dist);
const problems = checkSite(dist, version);
if (problems.length) {
  console.error(`site check failed:\n  ${problems.join('\n  ')}`);
  process.exit(1);
}
const { release, preview } = listPages(dist);
console.log(
  `site check: ${release.length - redirects.length} pages of ${version}, ${preview.length} preview pages, redirects: ${redirects.join(', ') || 'none'}`,
);
