import assert from 'node:assert/strict';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import test from 'node:test';

import { checkSite, listPages, writeRedirects } from './finish-site-lib.mjs';

const ORIGIN = 'https://thomascrouzet.github.io';
const BASE = '/homelab-evidence-mcp';
const VERSION = 'v1.2.3';

function page(route, { body = '', robots = route.startsWith('preview/') ? 'noindex' : '', canonical } = {}) {
  const label = route.startsWith('preview/') ? 'Preview.' : `Release ${VERSION}.`;
  return [
    '<!DOCTYPE html><html><head>',
    `<link rel="canonical" href="${canonical ?? `${ORIGIN}${BASE}/${route}`}"/>`,
    robots && `<meta name="robots" content="${robots}"/>`,
    `</head><body><p><strong>${label}</strong></p><h2 id="top">T</h2>${body}</body></html>`,
  ].join('');
}

function put(dist, file, text) {
  mkdirSync(path.dirname(path.join(dist, file)), { recursive: true });
  writeFileSync(path.join(dist, file), text);
}

function sitemap(...routes) {
  return `<urlset>${routes.map((route) => `<url><loc>${ORIGIN}${BASE}/${route}</loc></url>`).join('')}</urlset>`;
}

// A combined site: two shared pages, and one page that only the preview has.
function fixtureSite() {
  const dist = mkdtempSync(path.join(tmpdir(), 'finish-site-'));
  put(dist, 'index.html', page('', { body: `<a href="a/#top">a</a><a href="${BASE}/preview/">p</a>` }));
  put(dist, 'a/index.html', page('a/', { body: `<a href="${BASE}/preview/a/">p</a><img src="${BASE}/x.svg">` }));
  put(dist, 'x.svg', '<svg/>');
  put(dist, '404.html', page('404/'));
  put(dist, 'sitemap-0.xml', sitemap('', 'a/'));
  put(dist, 'llms.txt', `- [A](${ORIGIN}${BASE}/a/#top): x\n`);
  put(dist, 'llms-full.txt', `See [A](${ORIGIN}${BASE}/a/).\n`);
  put(dist, 'preview/index.html', page('preview/', { body: '<a href="new/">n</a>' }));
  put(dist, 'preview/a/index.html', page('preview/a/'));
  put(dist, 'preview/new/index.html', page('preview/new/'));
  return dist;
}

test('a complete combined site has no problem', () => {
  const dist = fixtureSite();
  assert.deepEqual(listPages(dist), { release: ['a/', ''], preview: ['a/', '', 'new/'] });
  assert.deepEqual(checkSite(dist, VERSION), []);
});

test('a page that only the preview has gets a redirect at the root', () => {
  const dist = fixtureSite();
  assert.deepEqual(writeRedirects(dist), ['new/']);
  const stub = readFileSync(path.join(dist, 'new', 'index.html'), 'utf8');
  assert.ok(stub.includes(`content="0; url=${BASE}/preview/new/"`));
  assert.ok(stub.includes('noindex'));
  // The release page keeps its own content.
  assert.ok(!readFileSync(path.join(dist, 'a', 'index.html'), 'utf8').includes('http-equiv'));
  assert.deepEqual(checkSite(dist, VERSION), []);
});

test('the check reports each broken reference', () => {
  const cases = {
    'href="gone/"': /a\/index\.html: broken link gone\//,
    'href="/quickstart/"': /outside the site base/,
    'href="../#nope"': /broken anchor/,
    'href="#nope"': /broken anchor/,
    'href="../preview/a"': /broken link/,
    'href="https://github.com/ThomasCrouzet/homelab-evidence-mcp/blob/main/README.md"': /default branch/,
  };
  for (const [attribute, expected] of Object.entries(cases)) {
    const dist = fixtureSite();
    put(dist, 'a/index.html', page('a/', { body: `<a ${attribute}>x</a>` }));
    const problems = checkSite(dist, VERSION);
    assert.equal(problems.length, 1, attribute);
    assert.match(problems[0], expected);
  }
  const dist = fixtureSite();
  put(dist, 'a/index.html', page('a/', { body: '<img alt="" src="gone.png">' }));
  assert.match(checkSite(dist, VERSION).join('\n'), /broken link gone\.png/);
});

test('the check ignores scripts and comments and decodes entities', () => {
  const dist = fixtureSite();
  put(dist, 'a/b&c.txt', 'x');
  const body = '<script>const x = `<a href="gone/">`;</script><!-- <a href="gone/"> --><a href="b&amp;c.txt">x</a>';
  put(dist, 'a/index.html', page('a/', { body }));
  assert.deepEqual(checkSite(dist, VERSION), []);
});

test('the check keeps the two channels apart', () => {
  const cases = [
    ['preview/a/index.html', page('preview/a/', { robots: '' }), /no noindex/],
    ['preview/a/index.html', page('preview/a/', { body: `<a href="${BASE}/a/">x</a>` }), /leaves the preview/],
    ['preview/a/index.html', page('preview/a/', { canonical: `${ORIGIN}${BASE}/a/` }), /canonical/],
    ['preview/a/index.html', page('preview/a/').replace('Preview.', ''), /no preview banner/],
    ['a/index.html', page('a/', { robots: 'noindex' }), /noindex/],
    ['a/index.html', page('a/', { body: '<strong>Preview.</strong>' }), /preview banner/],
    ['a/index.html', page('a/').replace(VERSION, 'v1.2.2'), /no release banner/],
    ['sitemap-0.xml', sitemap('', 'a/', 'preview/a/'), /sitemap/],
    ['sitemap-0.xml', sitemap(''), /sitemap/],
    ['preview/sitemap-0.xml', sitemap(''), /preview has a sitemap/],
    ['llms.txt', `[x](${ORIGIN}${BASE}/gone/)`, /llms\.txt: broken link/],
  ];
  for (const [file, text, expected] of cases) {
    const dist = fixtureSite();
    put(dist, file, text);
    assert.match(checkSite(dist, VERSION).join('\n'), expected, `${file} ${expected}`);
  }
});

test('the check fails when a channel is absent', () => {
  const dist = fixtureSite();
  rmSync(path.join(dist, 'preview'), { recursive: true });
  assert.ok(!existsSync(path.join(dist, 'preview')));
  assert.match(checkSite(dist, VERSION).join('\n'), /no preview page/);
});
