// Join the two channels: the release in dist/ and the preview in
// dist/preview/. Then prove that the combined output is complete.
import { existsSync, mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import path from 'node:path';

import { BASE, BRANCH, PREVIEW_BASE, REPO, SITE } from '../site.constants.mjs';
import { walk } from './walk.mjs';

const PREVIEW_DIR = 'preview/';
const REDIRECT = '<meta http-equiv="refresh"';

// List the routes of each channel. A route is the directory of an index.html.
export function listPages(dist) {
  const pages = { release: [], preview: [] };
  for (const file of walk(dist)) {
    if (path.posix.basename(file) !== 'index.html') continue;
    const route = file.slice(0, -'index.html'.length);
    if (route.startsWith(PREVIEW_DIR)) pages.preview.push(route.slice(PREVIEW_DIR.length));
    else pages.release.push(route);
  }
  return pages;
}

// A page can be in the preview only: the release predates it, or an old site
// served it at the root. Its root address then leads to the preview page.
export function writeRedirects(dist) {
  const { release, preview } = listPages(dist);
  const missing = preview.filter((route) => !release.includes(route));
  for (const route of missing) {
    const target = `${PREVIEW_BASE}/${route}`;
    mkdirSync(path.join(dist, route), { recursive: true });
    writeFileSync(
      path.join(dist, route, 'index.html'),
      `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<title>Redirect to the preview</title>
<meta name="robots" content="noindex">
<link rel="canonical" href="${SITE}${target}">
<script>location.replace(${JSON.stringify(target)} + location.hash);</script>
${REDIRECT} content="0; url=${target}">
<p>The latest release does not have this page. Read the <a href="${target}">preview page</a>.</p>
</html>
`,
    );
  }
  return missing;
}

function decode(text) {
  const named = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'" };
  return text.replace(/&(?:#x([0-9a-f]+)|#(\d+)|(amp|lt|gt|quot|apos));/gi, (_, hex, dec, name) =>
    name ? named[name.toLowerCase()] : String.fromCodePoint(hex ? parseInt(hex, 16) : Number(dec)),
  );
}

// List the tags of a generated page. Scripts, styles, and comments hold no
// markup that a browser follows.
function parseTags(html) {
  const markup = html
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/(<(script|style)\b[^>]*>)[\s\S]*?<\/\2>/gi, '$1');
  const tags = [];
  for (const [, name, rest] of markup.matchAll(/<([a-z][a-z0-9-]*)((?:"[^"]*"|'[^']*'|[^'">])*)>/gi)) {
    const attrs = {};
    for (const [, key, double, single, bare] of rest.matchAll(/([^\s=/]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"']+)))?/g)) {
      attrs[key.toLowerCase()] = decode(double ?? single ?? bare ?? '');
    }
    tags.push({ name: name.toLowerCase(), attrs });
  }
  return tags;
}

// Return a list of problems. An empty list means that each link, asset, and
// anchor of the combined site resolves and that the channels stay apart.
export function checkSite(dist, version) {
  const problems = [];
  const files = walk(dist);
  const html = new Map();
  for (const file of files.filter((name) => name.endsWith('.html'))) {
    const text = readFileSync(path.join(dist, file), 'utf8');
    const tags = parseTags(text);
    html.set(file, { text, tags, ids: new Set(tags.flatMap(({ attrs }) => [attrs.id, attrs.name].filter(Boolean))) });
  }

  // Return a problem for one URL, or an empty string.
  const broken = (url, raw) => {
    if (url.origin !== SITE) return '';
    if (!url.pathname.startsWith(`${BASE}/`)) return `link outside the site base ${raw}`;
    let file = decodeURIComponent(url.pathname.slice(BASE.length + 1));
    if (file === '' || file.endsWith('/')) file += 'index.html';
    const full = path.join(dist, file);
    if (!existsSync(full) || !statSync(full).isFile()) return `broken link ${raw}`;
    const anchor = decodeURIComponent(url.hash.slice(1));
    if (anchor && html.has(file) && !html.get(file).ids.has(anchor)) return `broken anchor ${raw}`;
    return '';
  };

  for (const [file, { text, tags }] of html) {
    const fail = (message) => problems.push(`${file}: ${message}`);
    const pageUrl = `${SITE}${BASE}/${file.replace(/index\.html$/, '')}`;
    const inPreview = file.startsWith(PREVIEW_DIR);
    const isRedirect = text.includes(REDIRECT);
    const isError = path.posix.basename(file) === '404.html';
    const canonical = tags.find(({ name, attrs }) => name === 'link' && attrs.rel === 'canonical')?.attrs.href;

    for (const { name, attrs } of tags) {
      const sources = (attrs.srcset ?? '').split(',').map((item) => item.trim().split(/\s+/)[0]);
      for (const raw of [attrs.href, attrs.src, ...sources].filter(Boolean)) {
        // The canonical address of an error page is not a page.
        if (isError && raw === canonical) continue;
        const url = new URL(raw, pageUrl);
        const problem = broken(url, raw);
        if (problem) fail(problem);
        if (inPreview && url.origin === SITE && !url.pathname.startsWith(`${PREVIEW_BASE}/`) && attrs.rel !== 'sitemap') {
          fail(`link leaves the preview ${raw}`);
        }
        if (!inPreview && name === 'a' && new RegExp(`^${REPO}/(blob|tree|edit)/${BRANCH}/`).test(raw)) {
          fail(`link to a file of the default branch ${raw}`);
        }
      }
    }
    if (isRedirect) continue;

    const noindex = tags.some(({ name, attrs }) => name === 'meta' && attrs.name === 'robots' && /noindex/.test(attrs.content));
    if (inPreview && !noindex) fail('no noindex');
    if (!inPreview && noindex) fail('noindex on a release page');
    if (isError) continue;
    if (canonical !== pageUrl) fail(`canonical address is ${canonical}`);
    const previewBanner = text.includes('<strong>Preview.</strong>');
    if (inPreview && !previewBanner) fail('no preview banner');
    if (!inPreview && previewBanner) fail('preview banner on a release page');
    if (!inPreview && !text.includes(`<strong>Release ${version}.</strong>`)) fail(`no release banner for ${version}`);
  }

  const pages = listPages(dist);
  if (!pages.release.length) problems.push('no release page');
  if (!pages.preview.length) problems.push('no preview page');

  // The sitemap holds each release page, and nothing else.
  const locations = files
    .filter((file) => /^sitemap-\d+\.xml$/.test(file))
    .flatMap((file) => [...readFileSync(path.join(dist, file), 'utf8').matchAll(/<loc>([^<]*)<\/loc>/g)])
    .map(([, location]) => decode(location));
  const expected = pages.release
    .filter((route) => !html.get(`${route}index.html`).text.includes(REDIRECT))
    .map((route) => `${SITE}${BASE}/${route}`);
  for (const location of locations.filter((item) => !expected.includes(item))) problems.push(`sitemap: unexpected ${location}`);
  for (const location of expected.filter((item) => !locations.includes(item))) problems.push(`sitemap: missing ${location}`);
  if (files.some((file) => /^preview\/sitemap.*\.xml$/.test(file))) problems.push('the preview has a sitemap');

  for (const file of ['llms.txt', 'llms-full.txt']) {
    if (!files.includes(file)) {
      problems.push(`no ${file}`);
      continue;
    }
    for (const [, raw] of readFileSync(path.join(dist, file), 'utf8').matchAll(/\]\((https:[^)\s]+)/g)) {
      const problem = broken(new URL(raw), raw);
      if (problem) problems.push(`${file}: ${problem}`);
    }
  }
  return problems;
}
