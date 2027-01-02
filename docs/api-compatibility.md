# API compatibility

Project support covers the data structures in local `httptest` fixtures.
The executable E2E suite connects the real stdio binary to every adapter.
It uses local fixtures and does not contact live upstream services.
Other versions can be compatible without project support.

The versioned corpus and its verification levels are in
[upstream fixtures](upstream-fixtures.md). Each adapter row that claims live
verification names the tested release and a record on
[verification records](verification-records.md). The read-only credential scope
is an operator responsibility and a documented gap, not a result that HTTP GET
alone provides.

The adapter gives an error when a JSON collection is `null`. It also gives an
error when an envelope does not contain the expected array. For the two cases,
the adapter does not give an empty array without an error.

The shared HTTP client decodes a gzip response body and applies the body limit
to the decoded size. It rejects a configured
`X-Loki-Response-Encoding-Flags` header because the adapter does not decode the
categorized 3-tuple response. A snapshot-only adapter skips a wholly historical
window before a GET and reports `unsupported_history`.

## Behavior of each source

Each source page describes the requests, the evidence, and the limits:

- [AdGuard Home](sources/adguard-home.md)
- [Alertmanager](sources/alertmanager.md)
- [Beszel](sources/beszel.md)
- [Docker Engine](sources/docker.md)
- [Gatus](sources/gatus.md)
- [Gotify](sources/gotify.md)
- [Grafana](sources/grafana.md)
- [Healthchecks](sources/healthchecks.md)
- [Home Assistant](sources/home-assistant.md)
- [Kubernetes](sources/kubernetes.md)
- [Loki](sources/loki.md)
- [Metrics](sources/metrics.md)
- [ntfy](sources/ntfy.md)
- [OpenSearch](sources/opensearch.md)
- [OPNsense](sources/opnsense.md)
- [Prometheus](sources/prometheus.md)
- [Proxmox Backup Server](sources/proxmox-backup.md)
- [Proxmox VE](sources/proxmox.md)
- [Scrutiny](sources/scrutiny.md)
- [Tailscale](sources/tailscale.md)
- [UniFi Network](sources/unifi.md)
- [Uptime Kuma](sources/uptime-kuma.md)

## Schema bundle

The public schema contract has its own version, independent of the project
version. `evidence_capabilities` reports it as `schema_version`. The bundle
at `schemas/v2/` holds the configuration schema and every tool input and
output schema. Its manifest records the schema version, the SHA-256 hash of
each file, and the deprecation list. The file `released.sha256` records the
digest of each file of the bundle, and a test refuses a change of a recorded file
under an unchanged schema version. A second test pins the digest of
`released.sha256` itself, so a deletion and a regeneration cannot move the
recorded digests. `make schema-bundle` regenerates the bundle, and a test
fails when the committed bundle differs from the code. The generator writes
`released.sha256` only in a version directory that holds no other file, and
it refuses a non-empty directory without the file.

From the next release, each release tag keeps its own copy of `schemas/` and
`docs/`. A tag never changes, so the bundle and the documentation at a
release tag are immutable and match that source revision. The
[release status](release-status.md) page names the links.

A compatibility test validates the current wire responses against the
published schemas of the bundle.

## Deprecation policy

- A deprecated field keeps its type and its behavior until its removal
  version.
- The published schema of a deprecated field marks its property with
  `deprecated: true`. The manifest of the bundle lists each deprecated
  field. Each entry names the schema file that holds the field, the field,
  its removal version, and a migration note. The schema file is part of the
  identity of the field, because two schema files can hold properties with
  the same name. A test refuses an entry without the marker and a marker
  without an entry.
- A deprecation entry needs a new public schema version. The required
  `deprecated: true` marker changes a recorded schema file, and a test
  refuses a change of a recorded file under an unchanged version. The entry
  joins the manifest of the new version directory.
- The removal version is a release tag, for example `v1.0.0`. The field
  works in every release before that tag and is absent from it.
- A removal is a breaking change. It follows the compatibility policy of
  [tool output schemas](tool-output-schemas.md#compatibility-policy).
- This page names each deprecated field on one line with its removal
  version, next to its migration note.

## Deprecated fields

No field of the public schema contract is deprecated today. This section
holds one line per deprecated field, with its removal version and its
migration note, when an entry exists.
