# Documentation site

This directory holds the Starlight (Astro) site published at
<https://thomascrouzet.github.io/homelab-evidence-mcp/>. The pages come from `docs/`.
That directory stays the only source. Do not edit generated files.

## Commands

Use Node.js 22 or later (see `.nvmrc`). Run the commands in `site/`.

```bash
npm ci          # install the locked dependencies
npm run dev     # sync docs/, then start a local server
npm run build   # sync docs/, then build into dist/
npm run preview # serve the built site
npm test        # test the sync step
```

Set `ASTRO_TELEMETRY_DISABLED=1` to turn Astro telemetry off.

## How the build works

`scripts/sync-docs.mjs` runs before `dev` and `build`. It does these steps:

- Copy `docs/**/*.md` to `src/content/docs/`.
- Take the page title from the H1 heading and the description from the first
  paragraph. Remove the H1 heading from the body.
- Apply `seo.mjs`: an optional search title and meta description for a page.
  A page with a search title keeps its H1 text as the sidebar label.
- Rewrite links between pages to site routes. Rewrite links that leave
  `docs/` to GitHub URLs.
- Copy images and other files to `public/docs-files/`.
- Write `public/llms.txt`.

The step fails on a broken link or anchor, an image without alt text, a
heading level jump, a page without a description, and a page that is not in
the sidebar. Generated files are in `.gitignore`.

## Add a page

1. Add the Markdown file to `docs/`. Start it with one H1 heading.
2. Add its slug to `nav.mjs`, unless a directory entry already covers it.
3. Run `npm run build`.

The landing page is `src/content/docs/index.mdx`. It is the only page that
you write in this directory.

## Deployment

`.github/workflows/docs.yml` builds the site on every change to `docs/` or
`site/`. It deploys to GitHub Pages only from `main`.

## Preview labeling and release versioning

The sync step adds a preview banner to every generated page. The banner
states that the page tracks the default branch and can describe unreleased
behavior. It links to the release status page, which names the latest
release and the current development schema bundle. The banner of the release
status page carries no link to itself.

The site deploys from `main` only, so the deployed site is the preview today.
The release-versioned scheme keeps the existing deep links valid:

- The latest release documentation becomes the default landing path.
- The default-branch documentation moves under a preview path and keeps the
  preview banner.
- A redirect sends each old deep link to the correct release page.

That scheme needs a release tag that carries the site tooling, because the
deploy builds the documentation of the latest release tag. It also needs a
change of `.github/workflows/docs.yml` that builds that tag at the root path
and the default branch under a preview path. Until both land, the banner
states the preview status of every page.
