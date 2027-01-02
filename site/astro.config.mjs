// @ts-check
import path from 'node:path';

import starlight from '@astrojs/starlight';
import { defineConfig } from 'astro/config';

import { loadContent, resolveChannel } from './channel.mjs';
import { BASE, BRANCH, REPO, SITE } from './site.constants.mjs';

const channel = resolveChannel();
const { sidebar } = await loadContent(channel);
const preview = channel.name === 'preview';

// Only the release pages belong in a sitemap. Starlight adds the sitemap
// integration unless an integration has this name.
const noSitemap = { name: '@astrojs/sitemap', hooks: {} };

export default defineConfig({
  site: SITE,
  base: channel.base,
  srcDir: path.join(channel.buildDir, 'src'),
  publicDir: path.join(channel.buildDir, 'public'),
  cacheDir: path.join(channel.buildDir, 'cache'),
  outDir: channel.distDir,
  integrations: [
    ...(preview ? [noSitemap] : []),
    starlight({
      title: 'homelab-evidence-mcp',
      description:
        'Read-only MCP server that turns homelab monitoring into one redacted incident timeline.',
      favicon: '/favicon.svg',
      social: [{ icon: 'github', label: 'GitHub', href: REPO }],
      // A tag cannot change, so a release page has no edit link.
      ...(preview ? { editLink: { baseUrl: `${REPO}/edit/${BRANCH}/site/` } } : {}),
      head: preview
        ? [
            { tag: 'meta', attrs: { name: 'robots', content: 'noindex' } },
            { tag: 'link', attrs: { rel: 'sitemap', href: `${BASE}/sitemap-index.xml` } },
          ]
        : [],
      lastUpdated: false,
      // Long lines wrap, so no comment of an example is cut.
      expressiveCode: { defaultProps: { wrap: true } },
      sidebar,
    }),
  ],
});
