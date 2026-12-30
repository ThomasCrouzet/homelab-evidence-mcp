# Generic integration example

This example uses only fictional names, domains, and identifiers.

## Topology

This example has this topology:

- The MCP client host runs `homelab-evidence-mcp` as a stdio process.
- The monitoring host gives access to Gatus, Loki, Healthchecks, Beszel, ntfy,
  Prometheus, Alertmanager, the metrics endpoints, the Kubernetes API, Proxmox
  VE, Proxmox Backup Server, OPNsense, AdGuard Home, Home Assistant, the
  Tailscale API, UniFi Network, OpenSearch, Uptime Kuma, Scrutiny, Grafana, and
  Gotify.
- Each Docker host gives access through a read-limited socket proxy.

## Pilot services

Use these pilot service connections:

- **`reverse-proxy`**: Use the Gatus endpoint key `infra_proxy`, container `caddy`,
  and Loki selector `{container="caddy"}`. Use the Healthchecks tag `proxy`,
  Beszel system `proxy-host`, ntfy topic `proxy-alerts`, and the Prometheus
  query `proxy_up`.
- **`media`**: Use the Gatus endpoint key `media_app`, container `media`, and Loki
  selector `{container="media"}`. Use the Healthchecks tag `media`. Beszel and
  ntfy are optional.
- **`git-forge`**: Use the Gatus endpoint key `forge_web` and container
  `gitea`. Use Loki selector `{container="gitea"}`. Healthchecks, Beszel, and
  ntfy are optional.
- **`monitoring`**: Use the Gatus endpoint key `monitoring_grafana` and
  container `grafana`. Use Loki selector `{container="grafana"}` and the
  Healthchecks name `monitoring-heartbeat`. Beszel and ntfy are optional.

Start with some services. This method limits noise and makes the source map
easy to examine.

## Loki selectors

A Loki selector uses equality labels and optional `|=` or `|~` filters.
Each label key can occur once. The binary rejects a repeated key in
`--validate` and in the adapter. A repeated key is ambiguous, so the binary
does not choose the first or the last value.

The error names the selector field and does not echo the label keys or values.
Two distinct labels stay supported, for example
`{app="media",host="media-01"}`.

## Minimal configuration

```yaml
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
  loki:
    kind: loki
    base_url: https://loki.example.internal
  docker-main:
    kind: docker
    base_url: http://docker-proxy.example.internal:2375
  healthchecks:
    kind: healthchecks
    base_url: https://healthchecks.example.internal
    token_env: HEALTHCHECKS_API_TOKEN
  beszel:
    kind: beszel
    base_url: https://beszel.example.internal
  ntfy:
    kind: ntfy
    base_url: https://ntfy.example.internal
  alertmanager:
    kind: alertmanager
    base_url: https://alertmanager.example.internal
  kubernetes:
    kind: kubernetes
    base_url: https://kubernetes.example.internal:6443
  proxmox:
    kind: proxmox
    base_url: https://pve.example.internal:8006/api2/json
    auth:
      scheme: pve_api_token
      token_id: monitoring@pve!readonly
      secret_env: PROXMOX_TOKEN_SECRET
  proxmox-backup:
    kind: proxmox_backup
    base_url: https://pbs.example.internal:8007/api2/json
    auth:
      scheme: pbs_api_token
      token_id: backup-reader@pbs!evidence
      secret_env: PBS_API_TOKEN_SECRET
  opnsense:
    kind: opnsense
    base_url: https://opnsense.example.internal
    auth:
      scheme: basic
      username: evidence-reader-key
      password_env: OPNSENSE_API_SECRET
  adguard-home:
    kind: adguard_home
    base_url: http://adguard.example.internal:3000
    # auth:
    #   scheme: basic
    #   username: evidence-reader
    #   password_file: /run/secrets/adguard_password
  home-assistant:
    kind: home_assistant
    base_url: http://homeassistant.example.internal:8123
    auth:
      scheme: bearer
      token_env: HOME_ASSISTANT_TOKEN
  tailscale:
    kind: tailscale
    base_url: https://api.tailscale.com/api/v2
    auth:
      scheme: bearer
      token_env: TAILSCALE_API_TOKEN
  unifi:
    kind: unifi
    base_url: https://console.example.internal/proxy/network/integration
    auth:
      scheme: header
      header: X-API-KEY
      token_env: UNIFI_API_KEY
  opensearch:
    kind: opensearch
    base_url: https://opensearch.example.internal:9200
    auth:
      scheme: basic
      username: evidence-reader
      password_env: OPENSEARCH_PASSWORD
  uptime-kuma:
    kind: uptime_kuma
    base_url: http://uptime-kuma.example.internal:3001
    # The public status page needs no credential. A reverse proxy with HTTP
    # basic or a static header can protect it; use the matching scheme here.
    # auth:
    #   scheme: header
    #   header: X-Proxy-Key
    #   token_env: UPTIME_KUMA_PROXY_KEY
  scrutiny:
    kind: scrutiny
    base_url: http://scrutiny.example.internal:8080
    # Scrutiny has no authentication. Use a loopback address or an
    # authenticating read-only proxy.
  grafana:
    kind: grafana
    base_url: http://grafana.example.internal:3000
    auth:
      scheme: bearer
      token_env: GRAFANA_TOKEN
  gotify:
    kind: gotify
    base_url: https://gotify.example.internal
    auth:
      scheme: header
      header: X-Gotify-Key
      token_env: GOTIFY_CLIENT_TOKEN
services:
  - id: media
    display_name: Media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
      docker: { source: docker-main, container_name: media }
      loki: { source: loki, selector: '{container="media"}' }
      healthchecks: { source: healthchecks, check_tags: [media] }
      beszel: { source: beszel, system_name: media-host }
      ntfy: { source: ntfy, topic: media-alerts }
      alertmanager:
        source: alertmanager
        alert_filter: ['alertname="ServiceDown"']
        silence_filter: ['alertname="ServiceDown"']
      kubernetes:
        source: kubernetes
        namespaces: [media]
        label_selector: app=media
        page_limit: 200
        restart_warning: 5
        include_message: false
        event_retention: 1h
      proxmox:
        source: proxmox
        nodes: [example-a]
        guests: [101]
        storages: [local]
      proxmox_backup: { source: proxmox-backup, datastore: store-a }
      opnsense:
        source: opnsense
        gateways: [WAN_GW]
        interfaces: [wan]
        services: [openssh, unbound]
      adguard_home: { source: adguard-home, query_log: false }
      home_assistant:
        source: home-assistant
        entities: [sensor.media_cpu_temperature]
      tailscale: { source: tailscale, tailnet: "-", devices: [nmedia0001CNTRL] }
      unifi:
        source: unifi
        site: default
        devices: [media-switch]
        client_count: false
      opensearch:
        source: opensearch
        indices: [app-logs]
        query: "level:ERROR AND service:media"
        time_field: "@timestamp"
        message_field: message
        fields: ["@timestamp", message, level]
      uptime_kuma:
        source: uptime-kuma
        slug: public-status
        monitors: [api, "2"]
      scrutiny:
        source: scrutiny
        stale_after: 24h
        disks:
          - scrutiny_uuid: "00000000-0000-4000-8000-000000000001"
            label: pool-a
      grafana: { source: grafana, tags: ["env:prod"], include_text: false }
      gotify:
        source: gotify
        application_id: 7
        include_title: true
        include_message: false
```

The Uptime Kuma public status page is the default read mode. If a reverse proxy
protects the page, use source `auth` with `scheme: basic` or
`scheme: header`; the adapter does not log in to Uptime Kuma.

On Unix, store the configuration file in a directory that is not in the
repository. Set its mode to `0600`. The file must be a regular file. The binary
refuses a symbolic link. On Windows, the `--init` command sets a
protected access control list with one allow entry for the current user. For a
file that you write yourself, set the same list. The binary does not examine
the ACL of the configuration file.

## Scope members and empty bindings

`limits.max_scope_members` accepts `1` through `64` and bounds the member
services that one host or dependency-group call reads. A missing value and `0`
both resolve to the effective value `16`. See
[incident-context.md](incident-context.md#member-and-item-limits).

`limits.warn_empty_bindings` defaults to `true`. The server then writes a
warning to stderr at start for each service without a source binding, and for a
configuration without services. Set it to `false` to stop these warnings.

## Collection concurrency

`limits.max_concurrent_sources` accepts `1` through `64` and bounds the
collection goroutines of one tool call or doctor run. A missing value and `0`
both resolve to the effective value `8`. A negative value or a value above `64`
fails `--validate` with `limits.max_concurrent_sources`. `evidence_capabilities`
reports the effective value, not the configured sentinel. See
[source-limits.md](source-limits.md).

## Source request rate

`limits.max_source_requests_per_minute` accepts `1` through `1000`.
A missing value and `0` both resolve to the effective value `100`.
A negative value or a value above `1000` fails `--validate` with
`limits.max_source_requests_per_minute`.
`evidence_capabilities` reports the effective value, not the configured
sentinel.

Every source kind enforces this bound for one source instance in a sliding
minute. A source can override the bound with its own
`max_requests_per_minute`. See [source-limits.md](source-limits.md).

## Source concurrency and retries

`limits.max_concurrent_source_requests` accepts `1` through `64`.
A missing value and `0` both resolve to the effective value `8`.
A source can override the bound with `max_concurrent_requests`.

A source `retry` block enables retries. Retries are disabled when the block is
absent. `max_attempts` accepts `2` through `5`. `base_delay` defaults to
`200ms`, `max_delay` to `1500ms`, and `total_timeout` to `2s`. See
[source-limits.md](source-limits.md) for the full rules.

## Source response cache budget

`limits.source_cache_max_bytes` sets one shared cached-body budget for every
source response cache in one server process. The default is 32 MiB. A missing
value and `0` use the default. Explicit values range from 64 KiB through
256 MiB. A value below 64 KiB or above 256 MiB fails `--validate` with
`limits.source_cache_max_bytes`.

The budget counts cached response body bytes. It does not count map overhead,
active requests, connection buffers, the evidence cache, or exact process
memory. One server process creates one App, so the budget is process-wide
there. Separate Apps do not share it.

`limits.source_cache_ttl: 0` still disables source response storage. The byte
budget is inactive then, but `evidence_capabilities` still reports it.

## Verification sequence

Use this verification sequence:

1. Make read-only access secrets.
2. Make sure that the Docker proxy has only the necessary `GET` routes.
3. Validate the configuration with `--validate`.
4. Compare `service_status` to the source UIs.
5. Do a redaction test with a test secret.
6. Do an incident test that does not interrupt production.
7. Expand coverage only after you validate the pilot services.

The binary stays a stdio child process. Permanent network exposure is not
necessary.
