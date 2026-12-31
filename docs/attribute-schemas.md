# Attribute schemas

Each source kind declares the attribute keys that its adapter can emit. The
server enforces this contract at collection, before an item enters the evidence
cache or an output. The text redaction engine stays a separate defense layer
for the values that pass. See [redaction](redaction-test.md) for that layer.

## The contract

A schema belongs to one source kind and one evidence kind. It has a version
and a set of rules. Each rule names one attribute key and gives:

- the value shape: `string`, `boolean`, `number`, `string list`, `string map`,
  `object`, or `list`
- the provenance: `upstream` when the source response supplies the value, or
  `derived` when the server computes it

A rule can allow a key prefix, such as `label_` for Loki labels or `field_`
for OpenSearch fields. The rest of the key is then dynamic. An exact key
always wins over a prefix rule. An `object` rule holds nested rules for its
keys. A `list` rule holds one element rule. The filter applies both rules
recursively, so nested objects and nested lists keep the same contract. The
server admits every key with a prefix, so the adapter must allowlist the
dynamic part before it builds the key.

The schemas live in `internal/mcpserver/kind_attributes.go`. Each kind
descriptor carries them in `registry.Kind.AttributeSchemas`.
`Catalog.Validate` refuses a kind without a schema. See
[adding an adapter](adding-an-adapter.md).

## Enforcement

The server applies the schema in `App.RunSource`. Every collector calls that
function, so every item passes it before the cache and before any output.

- An undocumented key is omitted. The server counts the omission.
- A key with a value of the wrong shape is omitted and counted.
- A nested key that its object rule does not declare is omitted and counted.
- A list element that its element rule refuses is omitted and counted.
- A source kind without a descriptor, or an evidence kind without a schema,
  fails closed. The server omits every attribute and counts the top-level keys.

The count goes to `attributes_omitted` on the item. The count never names an
omitted key or value, so a hostile key cannot reach a log or an output through
the count. The filtered attributes are a deep copy. Later mutations of the
adapter maps cannot change the stored item.

The evidence cache stores the filtered item. A cache read and a compaction
keep the same attributes and the same count, because the decision was made
before the cache entry. See [evidence model](evidence-model.md).

## Schema changes

The attribute schema version follows the compatibility policy of
[tool output schemas](tool-output-schemas.md#compatibility-policy):

- An added key or an added prefix rule is additive. It keeps the attribute
  schema version and needs a minor release.
- A removed or renamed key, or a changed value shape, is breaking. It needs a
  new attribute schema version and a major release.
- The current attribute schema version is `AttributeSchemaVersion` in
  `internal/evidence/allowlist.go`.

## Schemas by source kind

The tables list every permitted key. A key that an adapter adds later must
enter its table and its schema in the same change. Otherwise the allowlist
omits the attribute and counts the omission.

### Gatus (endpoint_check)

| Key | Shape | Provenance |
| --- | --- | --- |
| `endpoint_key` | string | upstream |
| `name` | string | upstream |
| `group` | string | upstream |
| `found` | boolean | derived |
| `results` | number | derived |
| `success_known` | boolean | derived |
| `source_time_known` | boolean | derived |
| `success` | boolean | upstream |
| `http_status` | number | upstream |
| `collection_time_derived` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `duration` | string | upstream |
| `errors` | string list | upstream |

### Docker (container_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `container_name` | string | upstream |
| `names` | string list | upstream |
| `state` | string | upstream |
| `status` | string | upstream |
| `image` | string | upstream |
| `found` | boolean | derived |
| `snapshot` | boolean | derived |
| `health` | string | upstream |
| `health_readiness` | string | derived |
| `compose_service` | string | upstream |
| `compose_project` | string | upstream |
| `created_at` | string | upstream |

### Loki (log_line)

| Key | Shape | Provenance |
| --- | --- | --- |
| `line` | string | upstream |
| `severity_source` | string | derived |
| `label_` prefix | string | upstream |

The adapter allowlists the label names before it adds the `label_` prefix.

### Healthchecks (cron_check)

| Key | Shape | Provenance |
| --- | --- | --- |
| `name` | string | upstream |
| `slug` | string | upstream |
| `transition` | string | upstream |
| `current` | boolean | derived |
| `status` | string | upstream |
| `grace` | number | upstream |
| `identity_unverified` | boolean | derived |
| `tags` | string list | upstream |
| `last_ping` | string | upstream |
| `next_ping` | string | upstream |

### Beszel (metric_sample)

| Key | Shape | Provenance |
| --- | --- | --- |
| `system_name` | string | upstream |
| `status` | string | upstream |
| `found` | boolean | derived |
| `snapshot` | boolean | derived |
| `cpu_percent` | number | upstream |
| `cpu_source` | string | derived |
| `cpu` | number | upstream |
| `cpu_invalid` | boolean | derived |
| `cpu_legacy` | number | upstream |
| `cpu_unit` | string | derived |
| `memory_percent` | number | upstream |
| `memory_source` | string | derived |
| `mem` | number | upstream |
| `memory_invalid` | boolean | derived |
| `memory_legacy` | number | upstream |
| `memory_unit` | string | derived |
| `pages` | number | derived |
| `mixed_page_age` | boolean | derived |
| `pagination_overlap` | boolean | derived |
| `pagination_unverified` | boolean | derived |

### ntfy (notification)

| Key | Shape | Provenance |
| --- | --- | --- |
| `topic` | string | upstream |
| `priority` | number | upstream |
| `message` | string | upstream |
| `priority_valid` | boolean | derived |
| `tags` | string list | upstream |

### Gotify (notification)

| Key | Shape | Provenance |
| --- | --- | --- |
| `application_id` | number | derived |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `priority` | number | upstream |
| `priority_valid` | boolean | derived |
| `title` | string | upstream |
| `message` | string | upstream |

### Prometheus (metric_sample)

| Key | Shape | Provenance |
| --- | --- | --- |
| `result_type` | string | upstream |
| `value` | string | upstream |
| `value_state` | string | derived |
| `time_basis` | string | derived |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `metric` | string | upstream |
| `labels_dropped` | number | derived |
| `warning_below` | number | derived |
| `labels` | string map | upstream |

### Prometheus (alert_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `object` | string | derived |
| `state` | string | upstream |
| `type` | string | derived |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `name` | string | upstream |
| `labels` | string map | upstream |
| `value` | string | upstream |
| `value_state` | string | derived |

### Alertmanager (alert_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `state` | string | upstream |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `alertname` | string | upstream |
| `ends_at` | string | upstream |
| `ends_at_passed` | boolean | derived |
| `labels_dropped` | number | derived |
| `silenced_by` | string list | derived |
| `silenced_by_count` | number | derived |
| `inhibited_by_count` | number | derived |
| `muted_by_count` | number | derived |
| `started_before_window` | boolean | derived |
| `matcher_count` | number | derived |
| `matcher_alertname_kind` | string | upstream |

The `silenced_by` values are process-local references, not upstream identifiers.

### Metrics (metric_sample)

| Key | Shape | Provenance |
| --- | --- | --- |
| `family` | string | upstream |
| `type` | string | upstream |
| `value_text` | string | upstream |
| `value_state` | string | derived |
| `labels` | string map | upstream |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `value` | number | upstream |
| `labels_dropped` | number | derived |

### Kubernetes (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `state` | string | upstream |
| `ready` | boolean | upstream |
| `restart_count` | number | upstream |
| `restarting` | boolean | derived |
| `container_count` | number | derived |
| `terminating` | boolean | upstream |
| `labels_dropped` | number | derived |
| `annotations_dropped` | number | derived |
| `exit_code` | number | upstream |
| `restart_reason` | string | derived |
| `termination_reason` | string | derived |
| `waiting_reason` | string | derived |
| `init_container` | boolean | derived |

### Kubernetes (event)

| Key | Shape | Provenance |
| --- | --- | --- |
| `event_type` | string | derived |
| `reason` | string | derived |
| `observed_at_field` | string | derived |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `involved_object_kind` | string | derived |
| `stored_at` | string | upstream |
| `count` | number | upstream |
| `message` | string | upstream |
| `message_dropped` | boolean | derived |

### Proxmox VE (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `state` | string | upstream |
| `found` | boolean | derived |
| `acl_filtered` | boolean | derived |
| `source_time_known` | boolean | derived |
| `load1` | number | upstream |
| `vmid` | number | upstream |
| `active` | boolean | upstream |
| `enabled` | boolean | upstream |

### Proxmox VE (event)

| Key | Shape | Provenance |
| --- | --- | --- |
| `state` | string | upstream |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `current` | boolean | derived |
| `started_before_window` | boolean | derived |

### Proxmox Backup Server (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `source_time_known` | boolean | derived |
| `datastore` | string | derived |
| `total_bytes` | number | upstream |
| `used_bytes` | number | upstream |
| `avail_unknown` | boolean | derived |
| `avail_unavailable` | boolean | derived |
| `avail_bytes` | number | upstream |
| `backend_type` | string | upstream |
| `datastore_error` | boolean | derived |
| `estimated_full_invalid` | boolean | derived |
| `estimated_full_past` | boolean | derived |
| `estimated_full_at` | string | upstream |
| `maintenance_known` | boolean | derived |
| `maintenance` | string | upstream |

### Proxmox Backup Server (event and cron_check)

| Key | Shape | Provenance |
| --- | --- | --- |
| `task_type` | string | derived |
| `state` | string | upstream |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `backup_window_start` | string | derived |
| `backup_window_end` | string | derived |
| `history_scope` | string | derived |
| `window_clamped` | boolean | derived |
| `current` | boolean | derived |
| `started_before_window` | boolean | derived |
| `last_successful_backup` | string | derived |
| `last_successful_backup_at` | string | upstream |
| `last_successful_backup_age_seconds` | number | derived |

### OPNsense (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `object` | string | upstream |
| `state` | string | upstream |
| `found` | boolean | derived |
| `missing` | boolean | derived |
| `reported_status` | string | upstream |
| `firmware_check_age_unknown` | boolean | derived |
| `check_run` | boolean | derived |
| `version` | string | upstream |
| `reboot_required` | boolean | upstream |
| `delay_known` | boolean | derived |
| `loss_known` | boolean | derived |
| `stddev_known` | boolean | derived |
| `delay_ms` | number | upstream |
| `loss_percent` | number | upstream |
| `stddev_ms` | number | upstream |
| `enabled` | boolean | upstream |
| `reported_running` | boolean | upstream |
| `locked` | boolean | upstream |

### AdGuard Home (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `source_time_known` | boolean | derived |
| `status_present` | boolean | derived |
| `running_known` | boolean | derived |
| `protection` | string | upstream |
| `statistics_present` | boolean | derived |
| `running` | boolean | upstream |
| `protection_enabled` | boolean | upstream |
| `statistics_empty` | boolean | derived |
| `protection_paused_remaining_ms` | number | upstream |
| `dhcp_available` | boolean | upstream |
| `web_started_at` | string | upstream |
| `statistics_time_units` | string | upstream |
| `statistics_bucket_count` | number | derived |
| `top_queried_domains_count` | number | derived |
| `top_clients_count` | number | derived |
| `top_blocked_domains_count` | number | derived |
| `top_upstreams_responses_count` | number | derived |
| `top_upstreams_avg_time_count` | number | derived |
| `num_dns_queries` | number | upstream |
| `num_blocked_filtering` | number | upstream |
| `num_replaced_safebrowsing` | number | upstream |
| `num_replaced_safesearch` | number | upstream |
| `num_replaced_parental` | number | upstream |
| `avg_processing_time_seconds` | number | upstream |

### AdGuard Home (log_line)

| Key | Shape | Provenance |
| --- | --- | --- |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `status` | string | upstream |
| `reason` | string | upstream |
| `cached` | boolean | upstream |
| `answer_dnssec` | boolean | upstream |
| `client_proto` | string | upstream |
| `elapsed_ms` | number | upstream |
| `elapsed_ms_unknown` | boolean | derived |
| `domain_key` | string | derived |
| `domain_present` | boolean | derived |
| `client_key` | string | derived |
| `client_present` | boolean | derived |

The `domain_key` and `client_key` values are process-local references.

### Home Assistant (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `entity` | string | upstream |
| `domain` | string | derived |
| `state` | string | upstream |
| `source_time_known` | boolean | derived |
| `unit_of_measurement` | string | upstream |
| `device_class` | string | upstream |
| `found` | boolean | derived |
| `denied` | boolean | derived |

### Home Assistant (event)

| Key | Shape | Provenance |
| --- | --- | --- |
| `entity` | string | upstream |
| `domain` | string | derived |
| `state` | string | upstream |
| `source_time_known` | boolean | derived |

A logbook entry omits `state`.

### Tailscale (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `device` | string | derived |
| `found` | boolean | derived |
| `source_time_known` | boolean | derived |
| `connected_to_control` | boolean | upstream |
| `last_seen` | string | upstream |
| `last_seen_invalid` | boolean | derived |
| `state` | string | derived |
| `authorized` | boolean | upstream |
| `update_available` | boolean | upstream |
| `is_external` | boolean | upstream |
| `os` | string | upstream |
| `key_expiry_disabled` | boolean | upstream |
| `expires_at` | string | upstream |
| `expires_in_seconds` | number | derived |
| `expires_invalid` | boolean | derived |
| `key_expiry` | string | derived |

### UniFi Network (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `found` | boolean | derived |
| `state` | string | upstream |
| `firmware_updatable` | boolean | upstream |
| `supported` | boolean | upstream |
| `source_time_known` | boolean | derived |
| `heartbeat_status` | string | derived |
| `firmware_version` | string | upstream |
| `application_version` | string | upstream |
| `heartbeat_age_unknown` | boolean | derived |
| `last_heartbeat` | string | upstream |
| `heartbeat_age_seconds` | number | derived |
| `heartbeat_time_future` | boolean | derived |
| `heartbeat_stale` | boolean | derived |
| `cpu_utilization_pct` | number | upstream |
| `memory_utilization_pct` | number | upstream |
| `load_average_1m` | number | upstream |
| `load_average_5m` | number | upstream |
| `load_average_15m` | number | upstream |
| `uptime_sec` | number | upstream |
| `client_count` | number | derived |

### OpenSearch (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `status` | string | upstream |
| `source_time_known` | boolean | derived |
| `timed_out` | boolean | upstream |
| `number_of_nodes` | number | upstream |
| `number_of_data_nodes` | number | upstream |
| `active_primary_shards` | number | upstream |
| `active_shards` | number | upstream |
| `relocating_shards` | number | upstream |
| `initializing_shards` | number | upstream |
| `unassigned_shards` | number | upstream |
| `delayed_unassigned_shards` | number | upstream |
| `number_of_pending_tasks` | number | upstream |
| `number_of_in_flight_fetch` | number | upstream |
| `task_max_waiting_in_queue_millis` | number | upstream |
| `discovered_cluster_manager` | boolean | upstream |
| `active_shards_percent_as_number` | number | upstream |

### OpenSearch (log_line)

| Key | Shape | Provenance |
| --- | --- | --- |
| `line` | string | upstream |
| `severity_source` | string | derived |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `severity_field` | string | derived |
| `field_` prefix | string | upstream |

The binding names the fields behind the `field_` prefix.

### Uptime Kuma (endpoint_check)

| Key | Shape | Provenance |
| --- | --- | --- |
| `monitor` | string | upstream |
| `found` | boolean | derived |
| `state` | string | upstream |
| `source_status` | number | upstream |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `change` | boolean | derived |
| `ping_ms` | number | upstream |
| `route_failed` | boolean | derived |

### Scrutiny (resource_state)

| Key | Shape | Provenance |
| --- | --- | --- |
| `disk` | string | upstream |
| `state` | string | upstream |
| `found` | boolean | derived |
| `archived` | boolean | upstream |
| `device_status` | number | upstream |
| `failed_smart` | boolean | derived |
| `failed_scrutiny` | boolean | derived |
| `passed_override` | boolean | derived |
| `unknown_status_bits` | boolean | derived |
| `smart_present` | boolean | upstream |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `collector_date` | string | upstream |
| `collector_age_seconds` | number | derived |
| `collector_stale` | boolean | derived |
| `collector_date_future` | boolean | derived |
| `temperature_c` | number | upstream |
| `power_on_hours` | number | upstream |
| `record_valid` | boolean | derived |

### Grafana (event)

| Key | Shape | Provenance |
| --- | --- | --- |
| `source_time_known` | boolean | derived |
| `source_zone_known` | boolean | derived |
| `time_end_invalid` | boolean | derived |
| `time_end` | string | upstream |
| `tags` | string list | upstream |
| `annotation_type` | string | derived |
| `history_only` | boolean | derived |
| `new_state` | string | upstream |
| `prev_state` | string | upstream |
| `alert_state_known` | boolean | derived |
| `text` | string | upstream |
