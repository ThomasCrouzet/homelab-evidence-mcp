import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import test from 'node:test';

import {
  convertLanding,
  convertPage,
  firstParagraph,
  githubSlug,
  headingIds,
  LLMS_FULL_SOURCES,
  runSync,
  SyncError,
  walk,
} from './sync-docs-lib.mjs';

const BASE = '/homelab-evidence-mcp';
const PREVIEW = `${BASE}/preview`;
const REPO = 'https://github.com/ThomasCrouzet/homelab-evidence-mcp';
const BLOB = `${REPO}/blob/main`;

const preview = { name: 'preview', base: PREVIEW, ref: 'main' };
const release = {
  name: 'release',
  version: 'v1.2.3',
  base: BASE,
  ref: 'v1.2.3',
  previewSlugs: new Set(['a', 'release-status', 'platforms', 'release-verification', 'verification-records']),
};

function context(extra = {}) {
  return {
    channel: preview,
    docsFiles: new Set(['a.md', 'b.md', 'sub/c.md', 'diagrams/x.svg']),
    anchors: new Map([
      ['a', new Set(['intro'])],
      ['b', new Set(['target-heading'])],
      ['sub/c', new Set()],
    ]),
    repoExists: (rel) => ['README.md', 'cmd/main.go', 'examples'].includes(rel),
    repoIsDir: (rel) => rel === 'examples',
    ...extra,
  };
}

test('githubSlug follows the heading id rules', () => {
  assert.equal(githubSlug('Logs / Loki compatibility'), 'logs--loki-compatibility');
  assert.equal(githubSlug('`go test` and Make'), 'go-test-and-make');
  assert.equal(githubSlug('A [link](x.md) here'), 'a-link-here');
  assert.equal(githubSlug('Under_score, 2.0!'), 'under_score-20');
});

test('headingIds numbers duplicates and ignores fenced lines', () => {
  const ids = headingIds('## One\n\n```\n## Not a heading\n```\n\n## One\n');
  assert.deepEqual([...ids], ['one', 'one-1']);
});

test('firstParagraph skips lists, code, tables, and headings', () => {
  const body = '- Status: x\n\n```\ncode\n```\n\n| a | b |\n\n## Head\n\nThis is the **first** [real](a.md) paragraph.\nIt spans lines.\n\nSecond.\n';
  assert.equal(firstParagraph(body), 'This is the first real paragraph. It spans lines.');
});

test('firstParagraph truncates at a sentence or word boundary', () => {
  const long = `${'Word '.repeat(10)}ends here. ${'More '.repeat(60)}`;
  const text = firstParagraph(`${long}\n`);
  assert.ok(text.length <= 200);
  assert.ok(text.endsWith('.'));
});

test('convertPage moves the H1 into frontmatter and drops it', () => {
  const page = convertPage('a.md', '# The `Title`: one\n\nBody text here.\n\n## Intro\n', context());
  assert.equal(page.title, 'The Title: one');
  assert.match(page.content, /^---\ntitle: "The Title: one"\ndescription: "Body text here\."\neditUrl: https:\/\/github\.com\/ThomasCrouzet\/homelab-evidence-mcp\/edit\/main\/docs\/a\.md\n---\n/);
  assert.ok(!/^# /m.test(page.content));
  assert.deepEqual(page.errors, []);
});

test('convertPage labels every preview page as preview content', () => {
  const page = convertPage('a.md', '# T\n\nBody text here.\n', context());
  assert.deepEqual(page.errors, []);
  assert.ok(
    page.content.includes(
      '> **Preview.** This page tracks the default branch. It can describe unreleased behavior.',
    ),
  );
  assert.ok(page.content.includes(`](${PREVIEW}/release-status/)`));
  // A blank line separates the banner from the body. Without it, the first
  // paragraph of the page renders inside the preview callout.
  assert.ok(page.content.includes('current development schema bundle.\n\nBody text here.'));
  // The banner stays behind the frontmatter, so the page keeps its title.
  assert.match(page.content, /^---\ntitle: "T"\n/);
});

test('the release status page of the preview carries no link to itself', () => {
  const page = convertPage('release-status.md', '# Release status\n\nBody text here.\n', context());
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes('> **Preview.** This page tracks the default branch.'));
  assert.ok(!page.content.includes('/release-status/)'));
});

test('a release page names the version and links to its preview page', () => {
  const ctx = context({ channel: release });
  const page = convertPage('a.md', '# T\n\nBody text here.\n', ctx);
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes('> **Release v1.2.3.** This page describes v1.2.3.'));
  assert.ok(page.content.includes(`](${PREVIEW}/a/)`));
  assert.ok(!page.content.includes('**Preview.**'));
  assert.ok(!page.content.includes('default branch. It can'));
  assert.ok(page.content.includes('\neditUrl: false\n'));
  assert.ok(page.content.includes('.\n\nBody text here.'));
  // A page that the default branch no longer has links to the preview landing page.
  const removed = convertPage('b.md', '# T\n\nBody text here.\n', ctx);
  assert.ok(removed.content.includes(`](${PREVIEW}/)`));
});

test('a release page links to the repository files of the tag', () => {
  const src = '# T\n\n[readme](../README.md#x), [dir](../examples), and [b](b.md).\n';
  const page = convertPage('a.md', src, context({ channel: release }));
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes(`[readme](${REPO}/blob/v1.2.3/README.md#x)`));
  assert.ok(page.content.includes(`[dir](${REPO}/tree/v1.2.3/examples)`));
  assert.ok(page.content.includes(`[b](${BASE}/b/)`));
  assert.ok(!page.content.includes('/main/'));
});

test('a page that names the latest release says at a tag that it can be late', () => {
  for (const slug of ['release-status', 'platforms', 'release-verification', 'verification-records']) {
    const page = convertPage(`${slug}.md`, '# T\n\nBody text here.\n', context({ channel: release }));
    assert.deepEqual(page.errors, []);
    assert.ok(page.content.includes('> **Release v1.2.3.**'), slug);
    assert.ok(page.content.includes('names the previous release'), slug);
    assert.ok(page.content.includes(`](${PREVIEW}/${slug}/)`), slug);
  }
});

test('convertPage refuses an absolute link to a file of the default branch', () => {
  // Such a link stays on the default branch after the release, and a tag
  // cannot be corrected.
  const page = convertPage('a.md', `# T\n\nSee [x](${BLOB}/README.md).\n`, context());
  assert.ok(page.errors.some((e) => e.includes('relative link')));
});

// The landing page of v0.5.0 has a hand-written preview banner and an edit
// link. A tag cannot change, so the tooling must handle that text.
const oldLanding = [
  '---',
  'title: Home',
  'template: splash',
  `editUrl: ${REPO}/edit/main/site/src/content/docs/index.mdx`,
  '---',
  '',
  "import { Card } from '@astrojs/starlight/components';",
  '',
  '> **Preview.** This site tracks the default branch. Its pages can describe',
  '> unreleased behavior. The [release status](release-status/) page names the',
  '> latest release and the current development schema bundle.',
  '',
  '## What it is',
  '',
  'Text.',
  '',
].join('\n');

test('convertLanding replaces the hand-written banner of an old tag', () => {
  const { content, errors } = convertLanding(oldLanding, context({ channel: release }));
  assert.deepEqual(errors, []);
  assert.ok(!content.includes('**Preview.**'));
  assert.ok(!content.includes('tracks the default branch'));
  assert.ok(!content.includes('unreleased behavior'));
  assert.ok(!content.includes('/edit/main/'));
  assert.ok(content.includes('\neditUrl: false\n---\n'));
  assert.ok(content.includes(`components';\n\n> **Release v1.2.3.**`));
  assert.ok(content.includes(`](${PREVIEW}/)`));
  assert.ok(content.includes('\n\n## What it is\n'));
});

test('convertLanding gives the landing page one preview banner', () => {
  const current = oldLanding.replace(/^> .*\n/gm, '').replace(/^editUrl: .*\n/m, '');
  for (const text of [oldLanding, current]) {
    const { content, errors } = convertLanding(text, context());
    assert.deepEqual(errors, []);
    assert.equal(content.split('**Preview.**').length, 2);
    assert.ok(content.includes(`](${PREVIEW}/release-status/)`));
    assert.ok(content.includes(`\neditUrl: ${REPO}/edit/main/site/src/content/docs/index.mdx\n`));
  }
});

test('convertLanding fails on a preview statement that it cannot remove', () => {
  const text = oldLanding.replace('Text.', 'This site tracks the default branch.');
  assert.ok(convertLanding(text, context({ channel: release })).errors.length > 0);
  assert.ok(convertLanding('No frontmatter.\n', context()).errors.length > 0);
});

test('the landing page of this branch leaves the banner to the tooling', () => {
  const repoRoot = path.resolve(import.meta.dirname, '..', '..');
  const text = readFileSync(path.join(repoRoot, 'site', 'src', 'content', 'docs', 'index.mdx'), 'utf8');
  assert.ok(!/^>/m.test(text));
  assert.ok(!text.includes('editUrl'));
  for (const channel of [preview, release]) {
    assert.deepEqual(convertLanding(text, context({ channel })).errors, []);
  }
});

test('convertPage rewrites links between pages and keeps anchors', () => {
  const src = '# T\n\nSee [b](b.md#target-heading), [c](sub/c.md), and [self](#intro).\n\n## Intro\n';
  const page = convertPage('a.md', src, context());
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes('[b](/homelab-evidence-mcp/preview/b/#target-heading)'));
  assert.ok(page.content.includes('[c](/homelab-evidence-mcp/preview/sub/c/)'));
  assert.ok(page.content.includes('[self](#intro)'));
});

test('convertPage resolves links from a nested page', () => {
  const page = convertPage('sub/c.md', '# C\n\nBack to [a](../a.md#intro).\n', context());
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes('[a](/homelab-evidence-mcp/preview/a/#intro)'));
});

test('convertPage rewrites and checks a link that wraps over two lines', () => {
  const page = convertPage('sub/c.md', '# C\n\nSee [the first\npage](../a.md#intro) and [`b`](../b.md).\n', context());
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes('[the first\npage](/homelab-evidence-mcp/preview/a/#intro)'));
  assert.ok(page.content.includes('[`b`](/homelab-evidence-mcp/preview/b/)'));
  const bad = convertPage('a.md', '# T\n\nSee [a missing\npage](missing.md).\n', context());
  assert.ok(bad.errors.some((e) => e.includes('missing.md')));
});

test('convertPage sends links outside docs to GitHub', () => {
  const src = '# T\n\n[readme](../README.md#quick-start) and [src](../cmd/main.go) and [dir](../examples).\n';
  const page = convertPage('a.md', src, context());
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes(`[readme](${BLOB}/README.md#quick-start)`));
  assert.ok(page.content.includes(`[src](${BLOB}/cmd/main.go)`));
  assert.ok(page.content.includes('[dir](https://github.com/ThomasCrouzet/homelab-evidence-mcp/tree/main/examples)'));
});

test('convertPage reports broken page links and anchors', () => {
  const src = '# T\n\n[x](missing.md) [y](b.md#nope) [z](#nope) [o](../../outside.md) [r](../gone.md)\n';
  const page = convertPage('a.md', src, context());
  assert.equal(page.errors.length, 5);
  assert.ok(page.errors.some((e) => e.includes('missing.md')));
  assert.ok(page.errors.some((e) => e.includes('#nope')));
  assert.ok(page.errors.some((e) => e.includes('outside.md')));
  assert.ok(page.errors.some((e) => e.includes('gone.md')));
});

test('convertPage leaves external links, code, and fences alone', () => {
  const src = '# T\n\n[e](https://example.com/x) `[no](missing.md)`\n\n```\n[no](missing.md)\n```\n';
  const page = convertPage('a.md', src, context());
  assert.deepEqual(page.errors, []);
  assert.ok(page.content.includes('`[no](missing.md)`'));
  assert.ok(page.content.includes('```\n[no](missing.md)\n```'));
});

test('convertPage maps images to the public path and needs alt text', () => {
  const ok = convertPage('a.md', '# T\n\nText.\n\n![Diagram text](diagrams/x.svg)\n', context());
  assert.deepEqual(ok.errors, []);
  assert.ok(ok.content.includes('![Diagram text](/homelab-evidence-mcp/preview/docs-files/diagrams/x.svg)'));
  const bad = convertPage('a.md', '# T\n\nText.\n\n![](diagrams/x.svg)\n', context());
  assert.ok(bad.errors.some((e) => e.includes('alt text')));
});

test('convertPage requires one H1, a paragraph, and no heading jump', () => {
  assert.ok(convertPage('a.md', 'No heading.\n', context()).errors.some((e) => e.includes('H1')));
  assert.ok(convertPage('a.md', '# T\n\n- only list\n', context()).errors.some((e) => e.includes('paragraph')));
  const jump = convertPage('a.md', '# T\n\nText.\n\n## A\n\n#### B\n', context());
  assert.ok(jump.errors.some((e) => e.includes('heading level')));
});

function fixtureRepo() {
  const root = mkdtempSync(path.join(tmpdir(), 'sync-docs-'));
  mkdirSync(path.join(root, 'docs', 'diagrams'), { recursive: true });
  mkdirSync(path.join(root, 'docs', 'decisions'), { recursive: true });
  writeFileSync(path.join(root, 'README.md'), '# R\n\nOverview with [page\none](docs/one.md).\n');
  for (const rel of LLMS_FULL_SOURCES.filter((name) => name !== 'README.md')) {
    writeFileSync(path.join(root, rel), `# ${path.basename(rel, '.md')}\n\nText.\n`);
  }
  writeFileSync(path.join(root, 'docs', 'one.md'), '# One\n\nFirst page. See [two](decisions/0001-x.md) and [r](../README.md).\n');
  writeFileSync(path.join(root, 'docs', 'decisions', '0001-x.md'), '# 0001 X\n\nDecision text.\n');
  writeFileSync(path.join(root, 'docs', 'diagrams', 'x.svg'), '<svg xmlns="http://www.w3.org/2000/svg"/>');
  mkdirSync(path.join(root, 'site', 'src', 'content', 'docs'), { recursive: true });
  writeFileSync(path.join(root, 'site', 'src', 'content', 'docs', 'index.mdx'), '---\ntitle: Home\n---\n');
  return root;
}

// The tooling directory is not the content root, as in the release build.
function fixtureTooling() {
  const siteDir = mkdtempSync(path.join(tmpdir(), 'sync-site-'));
  mkdirSync(path.join(siteDir, 'src', 'content', 'i18n'), { recursive: true });
  mkdirSync(path.join(siteDir, 'public'));
  writeFileSync(path.join(siteDir, 'src', 'content.config.ts'), 'export const collections = {};\n');
  writeFileSync(path.join(siteDir, 'src', 'content', 'i18n', 'en.json'), '{}\n');
  writeFileSync(path.join(siteDir, 'public', 'favicon.svg'), '<svg/>');
  return siteDir;
}

function sync(root, { channel = preview, sidebar = nav, seo, siteDir = fixtureTooling() } = {}) {
  const buildDir = path.join(siteDir, '.build', channel.name);
  return { buildDir, ...runSync({ channel: { ...channel, contentRoot: root, buildDir }, siteDir, sidebar, seo }) };
}

function snapshot(dir) {
  return walk(dir).map((file) => [file, readFileSync(path.join(dir, file), 'utf8')]);
}

const nav = [
  { label: 'Main', items: ['one', 'quickstart', 'install', 'mcp-hosts', 'configuration', 'tools'].map((slug) => ({ slug })) },
  { label: 'D', items: [{ label: 'Decisions', autogenerate: { directory: 'decisions' } }] },
];

test('runSync writes the pages, the assets, and the llms files of each channel', () => {
  for (const channel of [preview, release]) {
    const root = fixtureRepo();
    const siteDir = fixtureTooling();
    const stale = path.join(siteDir, '.build', channel.name, 'src', 'content', 'docs', 'stale.md');
    mkdirSync(path.dirname(stale), { recursive: true });
    writeFileSync(stale, 'stale');
    const before = snapshot(root);
    const { buildDir, slugs } = sync(root, { channel, siteDir });
    const out = path.join(buildDir, 'src', 'content', 'docs');
    assert.ok(slugs.includes('decisions/0001-x') && slugs.includes('one'));
    assert.ok(existsSync(path.join(out, 'decisions', '0001-x.md')));
    assert.ok(readFileSync(path.join(out, 'one.md'), 'utf8').includes(`[r](${REPO}/blob/${channel.ref}/README.md)`));
    assert.ok(readFileSync(path.join(out, 'index.mdx'), 'utf8').includes(channel === release ? '**Release v1.2.3.**' : '**Preview.**'));
    assert.ok(!existsSync(stale));
    // The tooling comes from the site directory, also for an older content root.
    assert.ok(existsSync(path.join(buildDir, 'src', 'content.config.ts')));
    assert.ok(existsSync(path.join(buildDir, 'src', 'content', 'i18n', 'en.json')));
    assert.ok(existsSync(path.join(buildDir, 'public', 'favicon.svg')));
    assert.ok(existsSync(path.join(buildDir, 'public', 'docs-files', 'diagrams', 'x.svg')));
    const site = `https://thomascrouzet.github.io${channel.base}`;
    const llms = readFileSync(path.join(buildDir, 'public', 'llms.txt'), 'utf8');
    assert.match(llms, /^# homelab-evidence-mcp\n\n> /);
    assert.ok(llms.includes(`- [One](${site}/one/): First page.`));
    assert.ok(!/[^\x09\x0a\x20-\x7e]/.test(llms));
    const llmsFull = readFileSync(path.join(buildDir, 'public', 'llms-full.txt'), 'utf8');
    assert.match(llmsFull, /^# homelab-evidence-mcp full documentation\n\n> /);
    assert.ok(llmsFull.includes('# R'));
    assert.ok(llmsFull.includes(`[page\none](${site}/one/)`));
    assert.ok(llmsFull.includes('\n---\n'));
    assert.ok(!/[^\x09\x0a\x20-\x7e]/.test(llmsFull));
    for (const text of [llms, llmsFull]) {
      assert.ok(text.includes(channel === release ? 'documents release v1.2.3' : 'documents the default branch'));
    }
    // The sync step writes only in the build directory.
    assert.deepEqual(snapshot(root), before);
  }
});

test('runSync refuses a page under the path of the preview', () => {
  const root = fixtureRepo();
  writeFileSync(path.join(root, 'docs', 'preview.md'), '# P\n\nText.\n');
  const sidebar = [...nav, { label: 'P', items: [{ slug: 'preview' }] }];
  assert.throws(() => sync(root, { sidebar }), /would replace a site page/);
});

test('runSync fails when a source of llms-full.txt is missing', () => {
  const root = fixtureRepo();
  rmSync(path.join(root, 'SECURITY.md'));
  assert.throws(() => sync(root), /llms-full.txt names a missing file: SECURITY.md/);
  // The list comes from the default branch, so a tag can miss a newer file.
  const { buildDir, skipped } = sync(root, { channel: release });
  assert.deepEqual(skipped, ['SECURITY.md']);
  assert.ok(existsSync(path.join(buildDir, 'public', 'llms-full.txt')));
});

test('runSync fails on a broken link and on an uncovered page', () => {
  const root = fixtureRepo();
  writeFileSync(path.join(root, 'docs', 'one.md'), '# One\n\nText [bad](nope.md).\n');
  assert.throws(() => sync(root), SyncError);
  writeFileSync(path.join(root, 'docs', 'one.md'), '# One\n\nText.\n');
  writeFileSync(path.join(root, 'docs', 'extra.md'), '# Extra\n\nText.\n');
  assert.throws(() => sync(root), /not in the sidebar/);
});

test('convertPage applies a seo title and description and keeps the H1 as sidebar label', () => {
  const description = 'A search description that is long enough for the length rule.';
  const seo = { a: { title: 'Search title', description } };
  const page = convertPage('a.md', '# Short\n\nFirst paragraph.\n', context({ seo }));
  assert.deepEqual(page.errors, []);
  assert.equal(page.title, 'Search title');
  assert.equal(page.description, description);
  assert.match(page.content, /^---\ntitle: "Search title"\n/);
  assert.ok(page.content.includes('sidebar:\n  label: "Short"\n'));
  const plain = convertPage('a.md', '# Short\n\nFirst paragraph.\n', context({ seo: { a: { description } } }));
  assert.equal(plain.title, 'Short');
  assert.ok(!plain.content.includes('sidebar:'));
});

test('seo entries fail on a bad description and on a missing page', () => {
  const short = convertPage('a.md', '# T\n\nText.\n', context({ seo: { a: { description: 'Too short.' } } }));
  assert.ok(short.errors.some((e) => e.includes('seo description')));
  const text = `${'x'.repeat(60)}\u2014`;
  const ascii = convertPage('a.md', '# T\n\nText.\n', context({ seo: { a: { description: text } } }));
  assert.ok(ascii.errors.some((e) => e.includes('ASCII')));
  const root = fixtureRepo();
  const seo = { nope: { description: 'A search description that is long enough for the length rule.' } };
  assert.throws(() => sync(root, { seo }), /names a missing page: nope/);
});

test('every entry of site/seo.mjs has a valid description', async () => {
  const { seo } = await import('../seo.mjs');
  for (const [slug, entry] of Object.entries(seo)) {
    const page = convertPage('a.md', '# T\n\nText.\n', context({ seo: { a: entry } }));
    assert.deepEqual(page.errors, [], slug);
  }
});

test('every docs page appears in the sidebar of site/nav.mjs', async () => {
  // A docs page that misses the sidebar fails only the site build. This test
  // applies the sidebar rule to the real files, like the seo test above.
  const { sidebar, uncoveredSlugs } = await import('../nav.mjs');
  const repoRoot = path.resolve(import.meta.dirname, '..', '..');
  const slugs = walk(path.join(repoRoot, 'docs'))
    .filter((file) => file.endsWith('.md'))
    .map((file) => file.replace(/\.md$/, ''));
  assert.deepEqual(uncoveredSlugs(slugs, sidebar), []);
});
