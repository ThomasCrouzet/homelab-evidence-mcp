# Beszel

Read the host snapshot of one system from the Beszel hub.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  beszel:
    kind: beszel
    base_url: https://beszel.example.internal
    # Get an optional Bearer token from the environment for the PocketBase API.
    # token_env: BESZEL_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      beszel:
        source: beszel
        system_name: proxy-host
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a token with read access to the systems collection.

## Behavior

The Beszel adapter reads system records. The live record VR-0004 checked
release v0.4.0 against a real server. The adapter has this behavior:

- The adapter first sends a request to
  `/api/collections/systems/records` (PocketBase).
- A PocketBase request uses `perPage=200` and a page number.
- The adapter reads at most 32 consistent pages and 6,400 records.
- Incomplete, changing, or excessive pagination causes a source error.
- It then tries `/api/systems`, `/api/beszel/systems`, and `/api/systems/`
  with a trailing slash.
- The adapter accepts arrays and `systems`, `items`, or `data` envelopes. It
  also accepts empty arrays and envelopes.
- The adapter applies pagination to every supported envelope. A `systems` or
  `data` response with `page`, `perPage`, `totalItems`, or `totalPages` follows
  the same page and record bounds as `items`. The adapter never treats page 1
  as the whole inventory when the metadata shows more pages.
- The first response must report page 1. A first response that reports page 2
  or higher is a source error, because the missing initial page stays unread.
- Malformed or inconsistent counters are a source error. Examples are a page
  below 1, a page after the last page, a negative total, or an empty page count
  with records.
- PocketBase documents the `items` envelope and its pagination fields. Upstream
  documentation does not guarantee paginated `systems` or `data` envelopes. The
  adapter handles those two as a compatibility contract for alternate routes.
  This contract is not a claim of a supported live API.
- An empty PocketBase collection is a complete result.
- Identity uses canonical `name` or `system` before the `host` or `info.h`
  alias. The adapter scans the complete collection for each tier. An exact
  canonical match wins regardless of row order. More than one match in the
  winning tier gives `ambiguous_binding`. A unique alias remains compatible.
- Paginated pages can come from different source-cache generations. The
  adapter uses the oldest page collection time as `observed_at`, sets
  `attributes.mixed_page_age`, and reports `mixed_page_age` with
  `complete: false`.
- Repeated record IDs across pages report `pagination_overlap`. A paginated
  collection with missing record IDs reports `pagination_unverified`. Both
  keep the evidence and make coverage incomplete.
- `info.cpu` and `info.mp` are percentages. The adapter writes `cpu_percent`
  and `memory_percent` with `cpu_source` or `memory_source`.
- Legacy top-level `cpu` and `mem` values keep an unknown unit. The adapter
  writes `cpu_legacy` or `memory_legacy` with `cpu_unit` or `memory_unit` set
  to `unknown`. It does not label them as percentages.
- A value outside 0 through 100, NaN, or infinity sets `cpu_invalid` or
  `memory_invalid`. The adapter does not clamp it or present it as a metric.
- Zero is a valid metric value. A missing metric stays missing.
- The response contains only a snapshot.
- A historical window does not include the current snapshot.
