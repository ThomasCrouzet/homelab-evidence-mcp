# API compatibility

Project support covers the data structures in local `httptest` fixtures.
The executable E2E suite connects the real stdio binary to every adapter.
It uses local fixtures and does not contact live upstream services.
Other versions can be compatible without project support.

The versioned corpus and its verification levels are in
[upstream fixtures](upstream-fixtures.md). Ten adapters are live verified for
release v0.4.0, and each claim names a record on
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
