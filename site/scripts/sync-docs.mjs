import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { sidebar } from '../nav.mjs';
import { seo } from '../seo.mjs';
import { runSync, SyncError } from './sync-docs-lib.mjs';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
try {
  const result = runSync({ repoRoot, sidebar, seo });
  console.log(`docs sync: ${result.slugs.length} pages, ${result.assets} assets, llms.txt, llms-full.txt`);
} catch (error) {
  if (error instanceof SyncError) {
    console.error(error.message);
    process.exit(1);
  }
  throw error;
}
