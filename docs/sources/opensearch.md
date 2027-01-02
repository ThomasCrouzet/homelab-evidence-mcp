# OpenSearch

Read the cluster health of OpenSearch or Elasticsearch, and the results of one
fixed log search.

These tools read this source: `service_status`, `incident_context`, and
`search_logs`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  opensearch:
    kind: opensearch
    base_url: https://opensearch.example.internal:9200
    # Use a credential with cluster_monitor and read on the bound indices.
    auth:
      scheme: bearer
      token_env: OPENSEARCH_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      opensearch:
        source: opensearch
        # Cluster health is always read. A search needs the fixed query, time
        # field, message field, and _source allowlist below.
        indices: [app-logs]
        query: "level:ERROR AND service:api"
        time_field: "@timestamp"
        message_field: message
        # Optional. Declare the upstream product. opensearch is the default.
        # product: opensearch
        # Optional. Name one allowlisted field that holds the severity, for
        # example "log.level". A dotted path also reads an array of objects.
        # severity_field: log.level
        fields: ["@timestamp", message, level, service]
        size: 100
        timeout: 1s
        terminate_after: 10000
        max_window: 24h
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a credential with the `cluster_monitor` privilege and `read` on the bound
indices only.

## Behavior

The OpenSearch adapter is live-verified on v0.4.0 against OpenSearch 3.10.1;
see [verification records](../verification-records.md). The field names
follow OpenSearch 3.10.1. The binding can declare the product `opensearch` or
`elasticsearch`. The default is `opensearch`, and a configuration without the key
keeps its present output. The adapter has this behavior:

- It reads `GET /` first and refuses a server that proves it is another
  product. With `product: opensearch` the root document must report
  `version.distribution: opensearch`. With `product: elasticsearch` the root
  document must report the tagline `You Know, for Search`, a version number, and
  no `version.distribution` other than `elasticsearch`
  (`MainResponse.java:80` at 8.15.0 and `:81` at 9.6.0). The error names the
  declared product and carries no response content.
- Elasticsearch support covers 8.15.0 through 9.6.0, the range that the three
  routes were read against. A release outside the range keeps its read and
  reports `partial`. No live Elasticsearch read ran; the live record VR-0017
  covers OpenSearch only. Authentication is `basic` only. An API key needs the
  Authorization `ApiKey` scheme, which the configuration does not support yet.
- It reads `GET /_cluster/health` with `level=cluster` and a server timeout of
  one second. Status `green` is `info`, `yellow` is `warning`, and `red` is
  `error`. Another status is `unknown` and makes the read partial. A response
  without a status gives no item and a partial read. A health request that times
  out on the server answers HTTP 408. The read is then an error and gives no
  state.
- With an index list in the binding, it also sends one
  `GET /{indices}/_search`. The query, the time field, and the `_source` field
  list come from the binding only. The adapter adds the time window to the
  query. The binding `size` is the largest page. A smaller tool limit or evidence
  limit makes the page smaller. The request asks for one more record to find a
  cut. `fields` must contain the
  time field and the message field. A dotted field name matches a dotted key and
  nested objects.
- `max_window` accepts `1m` through `168h` and defaults to `24h`. A wider window
  is clamped to its end and reports `truncated`.
- The time field must hold an RFC 3339 text with a zone or an epoch in
  milliseconds. The adapter discards and counts a record with another time.
- Severity comes from the configured `severity_field` first. The adapter then
  reads an allowlisted `level` or `severity` field, then a small list of common
  names: `log.level`, `log_level`, `loglevel`, `severity_text`, `levelname`, and
  `@level`. It reads a name only when the binding allowlists that exact name.
  A dotted name matches a dotted key, nested objects, and an array of objects.
  The walk reads at most 16 elements of one array and stops after 6 levels. A
  value outside those bounds, two values that disagree, or a value that is not a
  known severity gives `unknown`. `attributes.severity_source` is `field` for
  one of these reads. `attributes.severity_field` names the path from the
  common list or from the binding. The two present names `level` and `severity`
  keep their present output and state no path. Without a severity field, the
  adapter reads a bounded `level=` field, then the text.
- It sends no request body, no scroll request, and no `source` parameter.
- A failed shard, a search without a shard, a search timeout, an early end, or a
  total that is only a lower bound makes the read incomplete. After an early end
  (`terminate_after`), the records are possibly not the newest ones. The read
  then reports `truncated: true`.
- It is a log source of `search_logs` when the binding names an index list. The
  tool sends the same fixed search and returns the `log_line` items only, not
  the cluster health item. The `text` and `regex` arguments filter one
  page of the binding `size` locally, on the redacted message and before the
  line cut, so they never reach the server. The `limit` argument then counts the
  matching lines. A filtered source is incomplete when the search has more hits
  than the page, or an unknown total. A binding without an index list is not a
  log source.
- Use a credential with the `cluster_monitor` privilege, and with read access to
  the bound indices only.
