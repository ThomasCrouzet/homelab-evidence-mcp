// @ts-check
import starlight from '@astrojs/starlight';
import { defineConfig } from 'astro/config';

import { sidebar } from './nav.mjs';
import { BASE, BRANCH, REPO, SITE } from './site.constants.mjs';

export default defineConfig({
  site: SITE,
  base: BASE,
  integrations: [
    starlight({
      title: 'homelab-evidence-mcp',
      description:
        'Read-only MCP server that turns homelab monitoring into one redacted incident timeline.',
      favicon: '/favicon.svg',
      social: [{ icon: 'github', label: 'GitHub', href: REPO }],
      editLink: { baseUrl: `${REPO}/edit/${BRANCH}/site/` },
      lastUpdated: false,
      // Long lines wrap, so no comment of an example is cut.
      expressiveCode: { defaultProps: { wrap: true } },
      sidebar,
    }),
  ],
});
