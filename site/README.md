# Documentation site

This directory holds the Starlight (Astro) site published at
<https://thomascrouzet.github.io/homelab-evidence-mcp/>. The pages come from `docs/`.
That directory stays the only source. Do not edit generated files.

## Channels

The site has two channels:

| Channel | Path | Content |
| --- | --- | --- |
| `release` | `/homelab-evidence-mcp/` | tag of the latest release |
| `preview` | `/homelab-evidence-mcp/preview/` | default branch |

The tooling always comes from this directory. Only the content comes from the
release tag: `docs/`, `README.md`, `SECURITY.md`, `site/nav.mjs`,
`site/seo.mjs`, and `site/src/content/docs/index.mdx`. The link check also
reads the repository tree of that tag. The oldest usable tag is `v0.5.0`.

A tag cannot change. A new rule in the tooling must accept the content of the
latest release. A pull request builds both channels, so it shows a conflict.

`channel.mjs` reads these environment variables:

- `DOCS_CHANNEL`: `release` or `preview`. The default is `preview`.
- `DOCS_VERSION`: the release tag, such as `v0.5.0`. The release channel and
  the site check need it.
- `DOCS_CONTENT_ROOT`: the repository tree that holds the content. The release
  channel needs it. The default is this repository.

The release build fails when `DOCS_VERSION` differs from the version file of
the content.

## Commands

Use Node.js 22 or later (see `.nvmrc`). Run the commands in `site/`.

```bash
npm ci          # install the locked dependencies
npm run dev     # sync the preview channel, then start a local server
npm run build   # sync and build one channel, by default the preview
npm run finish  # write the redirects, then check the two channels together
npm run preview # serve the output of one channel
npm test        # test the site tooling
```

Set `ASTRO_TELEMETRY_DISABLED=1` to turn Astro telemetry off.

`npm run dev` does not read a changed page again. Run `npm run sync` in a
second terminal after an edit.

To build and serve the complete site, export the tag and build the release
first. The release build empties `dist/`.

```bash
export DOCS_VERSION=v0.5.0
content="$(mktemp -d)"
git -C .. archive "$DOCS_VERSION" | tar -x -C "$content"
DOCS_CHANNEL=release DOCS_CONTENT_ROOT="$content" npm run build
DOCS_CHANNEL=preview npm run build
npm run finish
DOCS_CHANNEL=release DOCS_CONTENT_ROOT="$content" npm run preview
```

## How the build works

`scripts/sync-docs.mjs` runs before `dev` and `build`. It writes the source
tree of the channel to `.build/<channel>/` and changes no tracked file. It
does these steps:

- Copy `docs/**/*.md` and the landing page.
- Take the page title from the H1 heading and the description from the first
  paragraph. Remove the H1 heading from the body.
- Apply `seo.mjs`: an optional search title and meta description for a page.
  A page with a search title keeps its H1 text as the sidebar label.
- Add the banner of the channel.
- Rewrite links between pages to routes of the channel. Rewrite links that
  leave `docs/` to GitHub URLs of the tag or of the default branch.
- Copy images and other files to the public path `docs-files/`.
- Write `llms.txt` and `llms-full.txt`.

The step fails on a broken link or anchor, an image without alt text, a
heading level jump, a page without a description, and a page that is not in
the sidebar. It also fails on an absolute link to a repository file of the
default branch. Use a relative link, because the tooling then selects the tag.

`scripts/finish-site.mjs` reads the combined output in `dist/`. It fails when
an internal link, an asset, or an anchor does not resolve. It also fails when
a page has the banner, the canonical address, or the robots rule of the other
channel, and when the sitemap differs from the release pages.

## Add a page

1. Add the Markdown file to `docs/`. Start it with one H1 heading.
2. Add its slug to `nav.mjs`, unless a directory entry already covers it.
3. Run `npm run build`.

The landing page is `src/content/docs/index.mdx`. It is the only page that
you write in this directory. Do not add a banner or an `editUrl` to it. The
sync step adds both.

## Banners and search engines

- A release page has a banner that names the release and links to the preview
  page. It has no edit link. Its repository links point to the tag. It is in
  the sitemap.
- A preview page has a banner that says that it can describe unreleased
  behavior. Its edit link and its repository links point to the default branch.
  It has a `noindex` rule and is not in the sitemap.

The pages `release-status`, `platforms`, `release-verification`, and
`verification-records` name the previous release at a tag, because the commit
after the release updates them.
Their release banner says so and links to the current page of the preview.

## Deep links

Each release page has its address at the site root. When only the preview has
a page, `scripts/finish-site.mjs` writes a redirect from the root address to
the preview page. The next release with that page replaces the redirect. An
address stops when neither channel has the page.

## Deployment

`.github/workflows/docs.yml` builds both channels on every change to `docs/`
or `site/`. It deploys to GitHub Pages only from `main`. The workflow asks the
GitHub API for the latest published release and stops without a valid answer.
A tag alone is not sufficient, because a tag exists before its release run
passes.

A published release does not start the workflow. The commit that updates
`docs/` after the release deploys the new site root. To deploy without a
commit, start the workflow manually on `main`.
