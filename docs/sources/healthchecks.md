# Healthchecks

Read the state of cron jobs and heartbeats from Healthchecks, with optional
dated transitions.

These tools read this source: `service_status`, `failed_crons`, and
`incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  healthchecks:
    kind: healthchecks
    base_url: https://healthchecks.example.internal
    # Set a read-only key through the environment or a private token_file.
    token_env: HEALTHCHECKS_API_TOKEN
    # token_file: /run/secrets/healthchecks_api_token

services:
  - id: example
    display_name: Example
    sources:
      healthchecks:
        source: healthchecks
        check_tags: [proxy]
        # With a read-only API key, bind the check by its unique_key:
        # check_unique_key: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
        # Use transitions to include dated down/up history in windowed reads.
        # history_mode: transitions
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Create a read-only API key. Bind the check with `check_unique_key` when the
response omits `uuid`.

## Behavior

The Healthchecks adapter reads check statuses. The live record VR-0003 checked
release v0.4.0 against a real server. The adapter has this behavior:

- The adapter sends a `GET /api/v3/checks/` request.
- The adapter uses the authentication header in the configuration. The default
  header is
  `X-Api-Key`.
- The adapter reads `name`, `slug`, `tags`, `status`, `grace`, `last_ping`,
  `next_ping`, `uuid`, and `unique_key`.
- The adapter does not include ping URLs, UUIDs, or unique keys in its output.
- The adapter accepts wrapped responses and raw arrays.
- A read-only API key omits `uuid` and supplies `unique_key`. Bind the service
  with `check_unique_key` in that case.
- A full-access key can supply `uuid`. Existing `check_uuid` configurations keep
  their behavior. The adapter does not derive one identity from the other.
- `check_uuid` and `check_unique_key` cannot be set together. `check_name`,
  `check_tags`, and one identity field combine with AND semantics.
- A binding that selects no check gives a source error. It does not look like a
  successful empty result.
- A configured check that exists but does not match `status_filter` reports
  `status_filter_no_match` with `complete: true` and no items. It is not
  `unmatched_binding`.
- `source_id` is a bounded process-local HMAC of the check unique identity when
  one exists. Two checks that share a slug keep distinct provenance, and raw
  unique keys or UUIDs never appear in output. A check without a unique
  identity sets `identity_unverified` and makes coverage incomplete.
- The adapter keeps one checks inventory per source instance for a global
  `failed_crons` call. A sliding request budget of
  `limits.max_source_requests_per_minute` (default 100) bounds each source.
  `limits.max_concurrent_source_requests` (default 8) bounds the in-flight
  requests of each source. See [source-limits.md](../source-limits.md).
  An exhausted budget gives `request_budget_exceeded` with partial evidence.
  A budget rejection before the checks-list request reports
  `request_budget_exceeded` with `status: error` and makes no upstream request.
  Wait for the sliding minute to pass before you retry. For `ambiguous_binding`,
  bind one object with an exact identity instead of retrying.
  The budget counts real upstream GET requests, not logical collection
  attempts. A warm source cache hit and a coalesced wait send no request and
  consume no slot. A cold, changed, or expired request still needs a slot
  before any GET.
- A `check_name` that matches more than one check, by name or by slug, gives an
  `ambiguous_binding` source error. A name does not identify one check across
  collisions. Use `check_unique_key` or `check_uuid` for a single check, or
  `check_tags` for deliberate aggregation.
- `failed_crons` without `service_id` reads only the Healthchecks bindings in
  the service registry. It never enumerates unbound checks. A source without a
  registered binding reports `outside_registry_scope` and makes the result
  incomplete.
- `history_mode: snapshot` is the default. It keeps the current list behavior.
- `history_mode: transitions` reads
  `GET /api/v3/checks/<unique_key>/flips/?start=<unix>&end=<unix>` for
  windowed `failed_crons` and `incident_context`. Both bounds are Unix
  seconds. The upstream start bound is inclusive and the upstream end bound is
  exclusive. The adapter widens each bound by one second, then applies the
  requested inclusive window to the returned flips locally. As a result, a
  flip exactly on `start` or `end` stays in the result.
- Transition mode keeps both failure and recovery events, with source
  timestamps, even when the current state is healthy.
- A selection reads at most 32 checks and 200 flips per check. Checks that are
  `down`, then `grace`, go first. The other checks keep their order. It reports
  `omitted` and `truncated` when it applies those bounds.
- A check without a validated `unique_key` is skipped and reported as
  `missing_identity`.
- Per-check history failures are reported as `partial_fetch`; successful
  transitions from other checks remain available.
- Hosted Healthchecks documents flip retention for the current month and the
  two complete preceding months, subject to periodic cleanup. Self-hosted
  deployments and older versions can differ. A transition window that starts
  before that horizon is not fully provable. The adapter does not know the
  horizon of the server. Transition results therefore report
  `unknown_history_coverage`, or a more specific loss, and keep
  `complete: false` for every window. An empty result never proves that no
  incident occurred.
- `service_status` remains a current snapshot. A historical window in a
  snapshot-only mode gives `unsupported_history` before any GET and does not
  include the current state.
