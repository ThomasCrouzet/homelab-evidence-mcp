// Copy docs/**/*.md into the Starlight content directory at build time.
// docs/ stays the only source. Generated files are gitignored.
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import path from 'node:path';

import { uncoveredSlugs } from '../nav.mjs';
import { BASE, BRANCH, REPO, SITE } from '../site.constants.mjs';

export class SyncError extends Error {
  constructor(errors) {
    super(`docs sync failed:\n  ${errors.join('\n  ')}`);
    this.name = 'SyncError';
    this.errors = errors;
  }
}

const FENCE = /^\s*(```|~~~)/;
const HEADING = /^(#{1,6})\s+(.*?)\s*#*\s*$/;
const LINK = /(!?)\[([^\]]*)\]\(([^)\s]+)((?:\s+"[^"]*")?)\)/g;
const MAX_DESCRIPTION = 200;
const MIN_SEO_DESCRIPTION = 50;
const MAX_SEO_DESCRIPTION = 160;
// Hand-written files in the content directory. The sync step keeps them.
const KEEP = new Set(['index.mdx']);

export function stripMarkdown(text) {
  return text
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/`/g, '')
    .replace(/\*\*|\*/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

export function githubSlug(text) {
  return stripMarkdown(text)
    .toLowerCase()
    .replace(/[^\p{L}\p{M}\p{N}_ -]/gu, '')
    .replace(/ /g, '-');
}

// Yield [line, inFence] pairs. Fence delimiter lines count as in-fence.
function* scan(text) {
  let inFence = false;
  for (const line of text.split('\n')) {
    if (FENCE.test(line)) {
      inFence = !inFence;
      yield [line, true];
    } else {
      yield [line, inFence];
    }
  }
}

export function headingIds(body) {
  const seen = new Map();
  const ids = [];
  for (const [line, fenced] of scan(body)) {
    if (fenced) continue;
    const match = HEADING.exec(line);
    if (!match) continue;
    const base = githubSlug(match[2]);
    const count = seen.get(base) ?? 0;
    seen.set(base, count + 1);
    ids.push(count === 0 ? base : `${base}-${count}`);
  }
  return new Set(ids);
}

export function firstParagraph(body) {
  const block = [];
  const blocks = [];
  for (const [line, fenced] of scan(body)) {
    if (fenced || line.trim() === '') {
      if (block.length) blocks.push(block.splice(0));
      continue;
    }
    block.push(line);
  }
  if (block.length) blocks.push(block);
  const skip = /^(#|[-*+]\s|\d+[.)]\s|\||>|<|!|\s{4})/;
  const prose = blocks.find((lines) => !skip.test(lines[0]));
  if (!prose) return '';
  const plain = stripMarkdown(prose.join(' '));
  if (plain.length <= MAX_DESCRIPTION) return plain;
  const head = plain.slice(0, MAX_DESCRIPTION);
  const sentence = Math.max(head.lastIndexOf('. '), head.lastIndexOf('.') === head.length - 1 ? head.length - 1 : -1);
  if (sentence >= 40) return head.slice(0, sentence + 1);
  const word = head.slice(0, MAX_DESCRIPTION - 3).lastIndexOf(' ');
  return `${head.slice(0, word)}...`;
}

function splitTarget(target) {
  const hashAt = target.indexOf('#');
  const hash = hashAt === -1 ? '' : target.slice(hashAt + 1);
  const rest = hashAt === -1 ? target : target.slice(0, hashAt);
  return [rest.split('?')[0], hash];
}

// Convert one docs page. Return { slug, title, description, content, errors }.
export function convertPage(relPath, text, ctx) {
  const errors = [];
  const fail = (message) => errors.push(`docs/${relPath}: ${message}`);
  const slug = relPath.replace(/\.md$/, '');
  const lines = text.replace(/\r\n/g, '\n').split('\n');

  let title = '';
  let h1Count = 0;
  let h1Index = -1;
  for (const [index, [line, fenced]] of [...scan(lines.join('\n'))].entries()) {
    if (!fenced && /^# /.test(line)) {
      h1Count += 1;
      if (h1Index === -1) {
        h1Index = index;
        title = stripMarkdown(line.slice(2));
      }
    }
  }
  if (h1Count !== 1) fail(`expected one H1 heading, found ${h1Count}`);
  if (h1Index !== -1) {
    lines.splice(h1Index, lines[h1Index + 1] === '' ? 2 : 1);
  }
  const rest = lines.join('\n');
  const description = firstParagraph(rest);
  if (!description) fail('no prose paragraph for the page description');

  const ownAnchors = ctx.anchors.get(slug) ?? new Set();
  const dir = path.posix.dirname(relPath);

  const rewrite = (match, bang, label, target, title2) => {
    const keep = (value) => `${bang}[${label}](${value}${title2})`;
    if (/^(https?:|mailto:|<)/.test(target)) return match;
    if (bang && label.trim() === '') fail(`image without alt text: ${target}`);
    if (target.startsWith('#')) {
      const hash = target.slice(1);
      if (hash && !ownAnchors.has(hash)) fail(`broken anchor ${target}`);
      return match;
    }
    const [targetPath, hash] = splitTarget(target);
    if (!targetPath) return match;
    const repoPath = path.posix.normalize(path.posix.join('docs', dir, targetPath));
    if (repoPath.startsWith('..') || path.posix.isAbsolute(repoPath)) {
      fail(`link leaves the repository: ${target}`);
      return match;
    }
    const suffix = hash ? `#${hash}` : '';
    if (repoPath.startsWith('docs/')) {
      const inner = repoPath.slice('docs/'.length);
      if (!ctx.docsFiles.has(inner)) {
        fail(`link to a missing docs file: ${target}`);
        return match;
      }
      if (inner.endsWith('.md')) {
        const targetSlug = inner.replace(/\.md$/, '');
        if (hash && !(ctx.anchors.get(targetSlug) ?? new Set()).has(hash)) {
          fail(`broken anchor in ${target}`);
        }
        return keep(`${ctx.base}/${targetSlug}/${suffix}`);
      }
      return keep(`${ctx.base}/docs-files/${inner}${suffix}`);
    }
    if (bang) {
      fail(`image must live in docs/: ${target}`);
      return match;
    }
    if (!ctx.repoExists(repoPath)) {
      fail(`link to a missing repository file: ${target}`);
      return match;
    }
    const kind = ctx.repoIsDir(repoPath) ? 'tree' : 'blob';
    return keep(`${ctx.repoUrl}/${kind}/${ctx.branch}/${repoPath}${suffix}`);
  };

  let previousLevel = 1;
  const out = [];
  for (const [line, fenced] of scan(rest)) {
    if (fenced) {
      out.push(line);
      continue;
    }
    const heading = HEADING.exec(line);
    if (heading) {
      const level = heading[1].length;
      if (level > previousLevel + 1) {
        fail(`heading level jumps from ${previousLevel} to ${level}: ${heading[2]}`);
      }
      previousLevel = level;
    }
    out.push(
      line
        .split('`')
        .map((part, index) => (index % 2 === 0 ? part.replace(LINK, rewrite) : part))
        .join('`'),
    );
  }

  // An optional entry of site/seo.mjs replaces the title and the description.
  // The H1 text then stays as the sidebar label.
  const override = ctx.seo?.[slug] ?? {};
  for (const text of [override.title, override.description]) {
    if (text !== undefined && /[^\x20-\x7e]/.test(text)) fail('seo text must be printable ASCII');
  }
  const length = override.description?.length ?? MIN_SEO_DESCRIPTION;
  if (length < MIN_SEO_DESCRIPTION || length > MAX_SEO_DESCRIPTION) {
    fail(`seo description has ${length} characters, expected ${MIN_SEO_DESCRIPTION} to ${MAX_SEO_DESCRIPTION}`);
  }
  const pageTitle = override.title ?? title;
  const pageDescription = override.description ?? description;
  const front = [
    '---',
    `title: ${JSON.stringify(pageTitle)}`,
    `description: ${JSON.stringify(pageDescription)}`,
    ...(override.title ? ['sidebar:', `  label: ${JSON.stringify(title)}`] : []),
    `editUrl: ${ctx.repoUrl}/edit/${ctx.branch}/docs/${relPath}`,
    '---',
    '',
  ].join('\n');
  return { slug, title: pageTitle, description: pageDescription, content: front + out.join('\n'), errors };
}

function walk(dir, base = dir) {
  const files = [];
  for (const entry of readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) files.push(...walk(full, base));
    else files.push(path.relative(base, full).split(path.sep).join('/'));
  }
  return files;
}

// List slugs per top-level sidebar group, in sidebar order.
function groupSlugs(sidebar, slugs) {
  return sidebar.map((group) => {
    const found = [];
    const visit = (items) => {
      for (const item of items) {
        if (item.slug && slugs.includes(item.slug)) found.push(item.slug);
        if (item.autogenerate) {
          const dir = `${item.autogenerate.directory}/`;
          found.push(...slugs.filter((slug) => slug.startsWith(dir)).sort());
        }
        if (item.items) visit(item.items);
      }
    };
    visit(group.items ?? []);
    return { label: group.label, slugs: found };
  });
}

function llmsText(sidebar, pages) {
  const bySlug = new Map(pages.map((page) => [page.slug, page]));
  const out = [
    '# homelab-evidence-mcp',
    '',
    '> Read-only stdio MCP server that turns homelab monitoring into one bounded, redacted incident timeline.',
    '',
    `Source: ${REPO}`,
    `Releases: ${REPO}/releases/latest`,
    '',
  ];
  for (const group of groupSlugs(sidebar, [...bySlug.keys()])) {
    if (!group.slugs.length) continue;
    out.push(`## ${group.label}`, '');
    for (const slug of group.slugs) {
      const page = bySlug.get(slug);
      out.push(`- [${page.title}](${SITE}${BASE}/${slug}/): ${page.description}`);
    }
    out.push('');
  }
  return out.join('\n');
}

// Turn one relative markdown target in a source file into an absolute URL.
// Generated pages already do this; llms-full.txt starts from the raw sources,
// so it needs the same mapping without the validation of convertPage.
function absoluteTarget(sourceRel, target, ctx) {
  if (/^(https?:|mailto:|<)/.test(target)) return target;
  if (target.startsWith('#')) return target;
  const [targetPath, hash] = splitTarget(target);
  if (!targetPath) return target;
  const resolved = path.posix.normalize(
    path.posix.join(path.posix.dirname(sourceRel), targetPath),
  );
  if (resolved.startsWith('..') || path.posix.isAbsolute(resolved)) return target;
  const suffix = hash ? `#${hash}` : '';
  if (resolved.startsWith('docs/')) {
    const inner = resolved.slice('docs/'.length);
    if (inner.endsWith('.md')) {
      return `${SITE}${BASE}/${inner.replace(/\.md$/, '')}/${suffix}`;
    }
    return `${SITE}${BASE}/docs-files/${inner}${suffix}`;
  }
  if (!ctx.repoExists(resolved)) return target;
  const kind = ctx.repoIsDir(resolved) ? 'tree' : 'blob';
  return `${REPO}/${kind}/${BRANCH}/${resolved}${suffix}`;
}

// Rewrite inline links outside code spans and fences. The raw sources use
// relative paths, which do not resolve in a single concatenated file.
function absoluteLinks(text, sourceRel, ctx) {
  const out = [];
  for (const [line, fenced] of scan(text)) {
    if (fenced) {
      out.push(line);
      continue;
    }
    out.push(
      line
        .split('`')
        .map((part, index) =>
          index % 2 === 0
            ? part.replace(LINK, (match, bang, label, target, title) => {
                const absolute = absoluteTarget(sourceRel, target, ctx);
                return absolute === target ? match : `${bang}[${label}](${absolute}${title})`;
              })
            : part,
        )
        .join('`'),
    );
  }
  return out.join('\n');
}

// Concatenate the key sources into one plain markdown file for assistants that
// follow the llms.txt convention. The build reads the repository sources every
// time, so the file cannot describe an older tool set.
function llmsFullText(entries, ctx) {
  const out = [
    '# homelab-evidence-mcp full documentation',
    '',
    '> Read-only stdio MCP server that turns homelab monitoring into one bounded, redacted incident timeline.',
    '',
    `Source: ${REPO}`,
    `Releases: ${REPO}/releases/latest`,
    '',
    'This file concatenates the README, the quickstarts, the permission reference, the security model, and the tool inventory. The build generates it from the repository sources. Do not edit it.',
    '',
  ];
  for (const [rel, text] of entries) {
    out.push('---', '', absoluteLinks(text.trim(), rel, ctx), '');
  }
  return out.join('\n');
}

// The pages that a machine reader needs to install, configure, and inspect the
// server. Order follows the reader path. A missing page is skipped here; the
// sidebar and link checks already reject a missing docs page.
function llmsFullSources(repoRoot, files) {
  const paths = [
    'README.md',
    'docs/quickstart.md',
    ...files.filter((file) => file.startsWith('quickstart/') && file.endsWith('.md')).sort(),
    'docs/agent-hosts.md',
    'docs/security.md',
    'docs/architecture.md',
  ].map((rel) => (rel.startsWith('docs/') || rel === 'README.md' ? rel : `docs/${rel}`));
  return paths
    .filter((rel, index) => paths.indexOf(rel) === index)
    .filter((rel) => existsSync(path.join(repoRoot, rel)))
    .map((rel) => [rel, readFileSync(path.join(repoRoot, rel), 'utf8')]);
}


export function runSync({ repoRoot, sidebar, seo = {} }) {
  const docsDir = path.join(repoRoot, 'docs');
  const siteDir = path.join(repoRoot, 'site');
  const outDir = path.join(siteDir, 'src', 'content', 'docs');
  const publicDir = path.join(siteDir, 'public');
  const files = walk(docsDir);
  const markdown = files.filter((file) => file.endsWith('.md'));

  const sources = new Map(markdown.map((file) => [file, readFileSync(path.join(docsDir, file), 'utf8')]));
  const anchors = new Map();
  for (const [file, text] of sources) {
    const lines = text.replace(/\r\n/g, '\n').split('\n');
    const h1 = lines.findIndex((line, index) => /^# /.test(line) && !FENCE.test(lines[index]));
    if (h1 !== -1) lines.splice(h1, 1);
    anchors.set(file.replace(/\.md$/, ''), headingIds(lines.join('\n')));
  }

  const ctx = {
    base: BASE,
    repoUrl: REPO,
    branch: BRANCH,
    docsFiles: new Set(files),
    anchors,
    seo,
    repoExists: (rel) => existsSync(path.join(repoRoot, rel)),
    repoIsDir: (rel) => statSync(path.join(repoRoot, rel)).isDirectory(),
  };

  const errors = [];
  const pages = [];
  for (const [file, text] of sources) {
    if (file === 'index.md' || file === '404.md') errors.push(`docs/${file} would replace a site page`);
    const page = convertPage(file, text, ctx);
    errors.push(...page.errors);
    pages.push(page);
  }
  for (const slug of Object.keys(seo)) {
    if (!sources.has(`${slug}.md`)) errors.push(`site/seo.mjs names a missing page: ${slug}`);
  }
  for (const slug of uncoveredSlugs(pages.map((page) => page.slug), sidebar)) {
    errors.push(`docs/${slug}.md is not in the sidebar (site/nav.mjs)`);
  }
  if (errors.length) throw new SyncError(errors);

  // Remove old generated pages. Keep the hand-written site pages.
  mkdirSync(outDir, { recursive: true });
  for (const entry of readdirSync(outDir)) {
    if (!KEEP.has(entry)) rmSync(path.join(outDir, entry), { recursive: true, force: true });
  }
  for (const page of pages) {
    const target = path.join(outDir, `${page.slug}.md`);
    mkdirSync(path.dirname(target), { recursive: true });
    writeFileSync(target, page.content);
  }

  const assetDir = path.join(publicDir, 'docs-files');
  rmSync(assetDir, { recursive: true, force: true });
  for (const file of files.filter((name) => !name.endsWith('.md'))) {
    const target = path.join(assetDir, file);
    mkdirSync(path.dirname(target), { recursive: true });
    copyFileSync(path.join(docsDir, file), target);
  }

  mkdirSync(publicDir, { recursive: true });
  writeFileSync(path.join(publicDir, 'llms.txt'), llmsText(sidebar, pages));
  const llmsFull = llmsFullText(llmsFullSources(repoRoot, files), ctx);
  if (!/^[\x09\x0a\x20-\x7e]*$/.test(llmsFull)) {
    throw new SyncError(['llms-full.txt contains a character outside printable ASCII']);
  }
  writeFileSync(path.join(publicDir, 'llms-full.txt'), llmsFull);
  return { slugs: pages.map((page) => page.slug), assets: files.length - markdown.length };
}
