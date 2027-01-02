// The site has two channels. "release" is the documentation of one release tag
// and has the site root. "preview" is the documentation of the default branch
// and has the path preview/. The tooling always comes from this directory.
// Only the content comes from DOCS_CONTENT_ROOT.
import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

import { walk } from './scripts/walk.mjs';
import { BASE, BRANCH, PREVIEW_BASE } from './site.constants.mjs';

const siteDir = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.dirname(siteDir);

export function resolveChannel(env = process.env) {
  const name = env.DOCS_CHANNEL || 'preview';
  const contentRoot = path.resolve(env.DOCS_CONTENT_ROOT || repoRoot);
  const buildDir = path.join(siteDir, '.build', name);
  if (name === 'preview') {
    return {
      name,
      base: PREVIEW_BASE,
      ref: BRANCH,
      contentRoot,
      buildDir,
      // The preview goes into the output of the release, so build it second.
      distDir: path.join(siteDir, 'dist', 'preview'),
    };
  }
  if (name !== 'release') throw new Error(`DOCS_CHANNEL must be release or preview, not ${name}`);

  const version = requireVersion(env);
  if (!env.DOCS_CONTENT_ROOT) {
    throw new Error('DOCS_CONTENT_ROOT must name a checkout of the release tag');
  }
  const versionFile = path.join(contentRoot, 'internal', 'version', 'version.txt');
  const found = existsSync(versionFile) ? readFileSync(versionFile, 'utf8').trim() : 'unknown';
  if (`v${found}` !== version) {
    throw new Error(`DOCS_CONTENT_ROOT holds version ${found}, but DOCS_VERSION is ${version}`);
  }
  return {
    name,
    version,
    base: BASE,
    ref: version,
    contentRoot,
    buildDir,
    distDir: path.join(siteDir, 'dist'),
    // A release page links to its preview page only when that page exists.
    previewSlugs: new Set(
      walk(path.join(repoRoot, 'docs'))
        .filter((file) => file.endsWith('.md'))
        .map((file) => file.replace(/\.md$/, '')),
    ),
  };
}

export function requireVersion(env = process.env) {
  const version = env.DOCS_VERSION ?? '';
  if (!/^v[0-9]+\.[0-9]+\.[0-9]+$/.test(version)) {
    throw new Error(`DOCS_VERSION must be a release tag such as v1.2.3, not ${JSON.stringify(version)}`);
  }
  return version;
}

// Read the sidebar and the search titles that belong to the content.
export async function loadContent(channel) {
  const load = (file) => import(pathToFileURL(path.join(channel.contentRoot, 'site', file)).href);
  const [{ sidebar }, { seo }] = await Promise.all([load('nav.mjs'), load('seo.mjs')]);
  return { sidebar, seo };
}
