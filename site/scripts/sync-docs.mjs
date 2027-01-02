import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { loadContent, resolveChannel } from '../channel.mjs';
import { runSync, SyncError } from './sync-docs-lib.mjs';

const siteDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
try {
  const channel = resolveChannel();
  const result = runSync({ channel, siteDir, ...(await loadContent(channel)) });
  for (const rel of result.skipped) console.warn(`docs sync: ${channel.version} has no ${rel}, so llms-full.txt omits it`);
  console.log(
    `docs sync: ${channel.name} channel at ${channel.ref}, ${result.slugs.length} pages, ${result.assets} assets, llms.txt, llms-full.txt`,
  );
} catch (error) {
  if (error instanceof SyncError) {
    console.error(error.message);
    process.exit(1);
  }
  throw error;
}
