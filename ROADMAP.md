# Roadmap

This document gives possible directions. It does not give commitments or
dates.

## Version 0.1 and 0.2

The version 0.1 scope was:

- Six read-only source families.
- A canonical service registry.
- Seven MCP tools that use stdio transport.
- A deterministic evidence model and timeline.
- Validation that does not accept incorrect data.
- Redaction, caches, and budgets.
- Binary releases for multiple platforms.

Version 0.2 adds:

- `--doctor` source diagnostics with human and JSON output.
- Typed output schemas for every tool.
- Compact incident context with an explicit byte budget.
- Source coverage, omission, and truncation fields.
- An evidence cache byte budget.
- Fuzz targets, repeatable benchmarks, and an opt-in live lane.

## Version 0.3

Version 0.3 adds:

- Developer ID signing, the hardened runtime, and notarization for the two macOS
  binaries.
- A dedicated signing job that holds the Apple secrets and runs no repository
  code.
- A separate checksum job that writes `SHA256SUMS` over the signed set.
- A `workflow_dispatch` dry run that signs and checksums without publishing.
- A repository test that rejects a secret reference in a workflow shell line or
  a job environment.

## Version 0.4

Version 0.4 adds:

- Read-only adapters for metrics, alerts, clusters, virtualization, backups,
  networks, disks, and notifications.
- Host and dependency-group scopes in `incident_context`.
- Starting configurations and an offline redaction check.
- One `auth` block, request limits, and optional retries for each source.
- Timestamp quality and order confidence in the evidence.

## Possible evolutions

Possible future changes include:

- Beszel time series when a stable historical API is available.
- Other notification systems that use the same evidence model.
- Homebrew or Nix packages when users request them.
- Optional OpenTelemetry traces that contain durations and no business
  content.

## Permanent non-goals

The project will not:

- Change Docker, hosts, DNS, or notifications.
- Become a request proxy for general observability.
- Identify root causes.
- Supply access secrets or a private topology.
- Accept the Docker Unix socket.
- Supply a CLI option that deactivates TLS verification.
