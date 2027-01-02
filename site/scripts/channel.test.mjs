import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import test from 'node:test';

import { loadContent, resolveChannel } from '../channel.mjs';

function contentRoot(version = '1.2.3') {
  const root = mkdtempSync(path.join(tmpdir(), 'channel-'));
  mkdirSync(path.join(root, 'internal', 'version'), { recursive: true });
  mkdirSync(path.join(root, 'site'));
  writeFileSync(path.join(root, 'internal', 'version', 'version.txt'), `${version}\n`);
  writeFileSync(path.join(root, 'site', 'nav.mjs'), "export const sidebar = [{ label: 'Old', items: [] }];\n");
  writeFileSync(path.join(root, 'site', 'seo.mjs'), 'export const seo = { old: {} };\n');
  return root;
}

test('the default channel is the preview of this repository', () => {
  const channel = resolveChannel({});
  assert.equal(channel.name, 'preview');
  assert.equal(channel.base, '/homelab-evidence-mcp/preview');
  assert.equal(channel.ref, 'main');
  assert.equal(channel.contentRoot, path.resolve(import.meta.dirname, '..', '..'));
  assert.equal(channel.distDir, path.resolve(import.meta.dirname, '..', 'dist', 'preview'));
});

test('the release channel serves the tag at the root', () => {
  const root = contentRoot();
  const channel = resolveChannel({ DOCS_CHANNEL: 'release', DOCS_VERSION: 'v1.2.3', DOCS_CONTENT_ROOT: root });
  assert.equal(channel.base, '/homelab-evidence-mcp');
  assert.equal(channel.ref, 'v1.2.3');
  assert.equal(channel.contentRoot, root);
  assert.equal(channel.distDir, path.resolve(import.meta.dirname, '..', 'dist'));
  // The default branch decides which preview page a release page can link to.
  assert.ok(channel.previewSlugs.has('release-status'));
  assert.ok(!channel.previewSlugs.has('no-such-page'));
});

test('the release channel refuses a missing, malformed, or different version', () => {
  const root = contentRoot();
  const release = (version, content = root) => () =>
    resolveChannel({ DOCS_CHANNEL: 'release', DOCS_VERSION: version, DOCS_CONTENT_ROOT: content });
  for (const bad of [undefined, '', '1.2.3', 'v1.2', 'v1.2.3-rc.1', 'v1.2.3\n', 'main', '../v1.2.3']) {
    assert.throws(release(bad), /DOCS_VERSION/, String(bad));
  }
  assert.throws(release('v1.2.4'), /holds version 1\.2\.3/);
  assert.throws(release('v1.2.3', ''), /DOCS_CONTENT_ROOT/);
  assert.throws(() => resolveChannel({ DOCS_CHANNEL: 'stable' }), /DOCS_CHANNEL/);
});

test('the sidebar and the search titles come from the content root', async () => {
  const channel = resolveChannel({ DOCS_CHANNEL: 'release', DOCS_VERSION: 'v1.2.3', DOCS_CONTENT_ROOT: contentRoot() });
  const { sidebar, seo } = await loadContent(channel);
  assert.equal(sidebar[0].label, 'Old');
  assert.deepEqual(Object.keys(seo), ['old']);
});
