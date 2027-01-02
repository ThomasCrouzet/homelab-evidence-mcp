<!-- markdownlint-configure-file
{"MD033":{"allowed_elements":["a"]},"MD013":false}
-->

# homelab-evidence-mcp

**Read-only MCP server for homelab incidents.** Ask your AI agent what happened, and it gets one redacted timeline from 22 sources, such as Gatus, Docker, Loki, Prometheus, Proxmox, and Home Assistant. One local Go binary for any MCP client.

[![CI status](https://github.com/ThomasCrouzet/homelab-evidence-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/ThomasCrouzet/homelab-evidence-mcp/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/ThomasCrouzet/homelab-evidence-mcp)](https://github.com/ThomasCrouzet/homelab-evidence-mcp/releases/latest)
[![MIT license](https://img.shields.io/github/license/ThomasCrouzet/homelab-evidence-mcp)](LICENSE)

`homelab-evidence-mcp` is a local program. Your MCP client starts it and talks to it over stdin and stdout (stdio). The program sends only HTTP `GET` requests, and only to the addresses in your configuration file. It cannot restart a container, change a host, or acknowledge an alert.

![Simulated chat with an agent that uses homelab-evidence-mcp. The data is fictional and the tool names are real. The user asks what happened to the media service at 2 AM. The agent calls list_services and incident_context, and shows a timeline of four items from Gatus and Loki: a successful check, an upstream timeout with a redacted credential, a marked hostile log line, and a failed check with status 503. The agent then calls failed_crons and shows that the media backup is down. The user asks for a restart, and the agent answers that this server only reads.](docs/assets/demo/homelab-evidence-mcp-chat-demo.svg)

## Quick start

<a id="quick-start"></a><a id="get-started"></a>

**Try it without a homelab.** With Git and Go 1.26.12 or later, the demo runs the seven tools against local fixtures. It needs no credentials.

```bash
git clone https://github.com/ThomasCrouzet/homelab-evidence-mcp.git
cd homelab-evidence-mcp
go run ./demo
```

**1. Install.** Download a binary for Linux, macOS, or Windows from the [latest release](https://github.com/ThomasCrouzet/homelab-evidence-mcp/releases/latest), or install with Go:

```bash
go install github.com/ThomasCrouzet/homelab-evidence-mcp/cmd/homelab-evidence-mcp@latest
```

See [installation](docs/install.md) for each platform, and [release verification](docs/release-verification.md) for checksums and attestations.

**2. Describe your services.** Start from a template, then set your addresses, service names, and tokens:

```bash
homelab-evidence-mcp --list-templates
homelab-evidence-mcp --init containers --output /path/config.yaml
homelab-evidence-mcp --config /path/config.yaml --validate   # checks the file, sends no request
homelab-evidence-mcp --config /path/config.yaml --lint       # warns about risky choices, offline
homelab-evidence-mcp --config /path/config.yaml --migrate    # explains the schema form, offline
homelab-evidence-mcp --config /path/config.yaml --doctor     # checks each source
```

Each [source page](#sources) has a configuration example and the narrowest access to grant. See also the [configuration templates](docs/configuration-templates.md).

**3. Connect your client.** Add this entry to the MCP configuration of your client, with absolute paths:

```json
{
  "mcpServers": {
    "homelab-evidence": {
      "command": "/path/homelab-evidence-mcp",
      "args": ["--config", "/path/config.yaml"]
    }
  }
}
```

Restart the client, then ask: "What happened to the media service in the last hour?" See [client configuration](docs/mcp-hosts.md) for Claude Desktop and token variables.

## Why homelab-evidence-mcp

- **One timeline, not one tool for each product.** You map each service once to its Gatus endpoint, container, log selector, and backup job. One call then reads all of them.
- **Read-only by design.** The server has no write tool and sends only `GET` requests. A tool call cannot supply a URL, a container name, a log selector, or a topic.
- **Gaps are visible.** Each answer states which source failed, which one has no history, and what a limit removed. An empty result never claims that a service is healthy.
- **Secrets are redacted.** Log lines and notifications pass redaction before they reach the client. Text that looks like an instruction gets an `[UNTRUSTED_LOG_DATA]` mark.
- **Facts, not a diagnosis.** The server orders evidence by time. It does not name a root cause.
- **No runtime and no database.** One Go binary holds everything. Caches stay in memory and end with the process.

## Sources

| Area | Sources | Evidence |
| --- | --- | --- |
| Uptime and jobs | [Gatus](docs/sources/gatus.md), [Uptime Kuma](docs/sources/uptime-kuma.md), [Healthchecks](docs/sources/healthchecks.md) | Endpoint checks, cron states |
| Containers and clusters | [Docker Engine](docs/sources/docker.md), [Kubernetes](docs/sources/kubernetes.md) | Container and pod state, events |
| Logs and metrics | [Loki](docs/sources/loki.md), [OpenSearch](docs/sources/opensearch.md), [Prometheus](docs/sources/prometheus.md), [Metrics](docs/sources/metrics.md) | Log lines, samples, cluster health |
| Alerts and notifications | [Alertmanager](docs/sources/alertmanager.md), [Grafana](docs/sources/grafana.md), [ntfy](docs/sources/ntfy.md), [Gotify](docs/sources/gotify.md) | Alerts, silences, annotations, messages |
| Hosts and disks | [Beszel](docs/sources/beszel.md), [Scrutiny](docs/sources/scrutiny.md) | Host and disk health snapshots |
| Virtualization and backup | [Proxmox VE](docs/sources/proxmox.md), [Proxmox Backup Server](docs/sources/proxmox-backup.md) | Node, guest, storage, and datastore state, tasks |
| Network and DNS | [OPNsense](docs/sources/opnsense.md), [UniFi Network](docs/sources/unifi.md), [Tailscale](docs/sources/tailscale.md), [AdGuard Home](docs/sources/adguard-home.md) | Gateway, device, and DNS state |
| Home automation | [Home Assistant](docs/sources/home-assistant.md) | Entity state, history, logbook |

The server reads Pi-hole v6 and TrueNAS only [through a metrics exporter](docs/transport-blocked-sources.md). Compatibility comes from versioned fixtures for every adapter. 21 adapters also hold a live-verified row for release v0.4.0, the release that the live checks ran. The UniFi check ran on a console with no device, so it read no device state. The [upstream matrix](docs/upstream-fixtures.md) states the version and the proof for each source.

## Tools

<a id="mcp-tools"></a>

| Tool | Result |
| --- | --- |
| `incident_context` | The timeline of one service, host, or dependency group |
| `service_status` | The current state of one service |
| `search_logs` | Log lines from Loki or OpenSearch |
| `failed_crons` | Failing Healthchecks checks and Proxmox Backup Server tasks |
| `list_services` | Configured services and their sources |
| `get_evidence` | One item of a previous result |
| `evidence_capabilities` | Version, sources, limits, and runtime metrics |

See the [tool reference](docs/tools.md) for inputs and error codes, and the [incident playbook](docs/playbook.md) for a first investigation.

## Privacy and security

- **No telemetry.** The server has no telemetry or crash reporting. Logs and audit events go to stderr, with an optional local audit file.
- **Fixed destinations.** The server refuses redirects and ignores proxy variables. TLS verification stays active.
- **Your AI client sees the evidence.** Redacted results go to your MCP client, which can send them to a model provider. Redaction cannot remove every sensitive value.
- **Some upstream keys can also write.** AdGuard Home, UniFi Network, and Gotify have no read-only credential. Their source pages describe a proxy rule that limits the key.

Read the [security policy and threat model](SECURITY.md) and the [authentication guide](docs/authentication.md).

## Documentation

The [documentation site](https://thomascrouzet.github.io/homelab-evidence-mcp/) has every page, built from the `docs/` folder. Start with one of these:

- [Quickstart](docs/quickstart.md), [configuration reference](docs/configuration.md), and [complete example file](config.example.yaml)
- [Doctor command](docs/doctor.md) when a source does not answer
- [Evidence model](docs/evidence-model.md) and [compact incident context](docs/incident-context.md)
- [Operations and known limits](docs/operations.md), [release status](docs/release-status.md), and [changelog](CHANGELOG.md)

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and the [development commands](docs/development.md). Tests use local fixtures and need no homelab. The [adapter guide](docs/adding-an-adapter.md) shows how to add a source, and the [roadmap](ROADMAP.md) lists possible directions.

Report bugs in [GitHub Issues](https://github.com/ThomasCrouzet/homelab-evidence-mcp/issues), with the version and a redacted reproduction. Report vulnerabilities [privately](SECURITY.md#vulnerability-reports).

## License

[MIT](LICENSE). Copyright (c) 2026 Thomas Crouzet. See the [third-party notices](THIRD_PARTY_NOTICES.md).
