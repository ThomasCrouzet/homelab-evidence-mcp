# Configuration templates

The binary includes stack templates for common local stacks.
A template is a starting configuration file.
Set its environment variables. Replace its `base_url` values, and the example
names under `services`, with the values of your stack.
`--validate` checks the file, and `--doctor` checks the sources.
`--validate` accepts the example names, because it sends no request.

The initializer runs on the local host and sends no network request.
It needs no source access and no credential.

## List templates

```bash
homelab-evidence-mcp --list-templates
```

The command prints each template name with one line of description, sorted by
name. It exits `0`.
Use `--list-templates` alone. It refuses `--config`, `--validate`, `--doctor`,
`--lint`, `--migrate`, `--json`, `--redact-test`, `--redact-cases`,
`--redact-rules`, `--init`, `--output`, and `--force` with exit code `2`.

## Create a configuration file

```bash
homelab-evidence-mcp --init containers --output /path/config.yaml
```

`--init` requires `--output`. It exits `0` after it writes the file and prints
these next steps on standard output:

- The environment variables to set.
- The `base_url` values to change.
- The example names to change under `services`, and each `username` and
  `token_id`.
- The `--validate` command for the written file. The path has quotes when the
  shell needs them. On Windows, run this command in PowerShell.

`--init` refuses `--config`, `--validate`, `--doctor`, `--lint`, `--migrate`,
`--json`, `--redact-test`, `--redact-cases`, and `--redact-rules` with exit
code `2`.
An unknown template exits `2` and lists the valid template names.
A control character in the `--output` path exits `2` for `--init` and
`--migrate`.
`--output` or `--force` without `--init` or `--migrate` exits `2`.
A `--force` with `--migrate` and no `--output` exits `2` too.
An input or output fault exits `1`.
An error gives one line on standard error and no local path.

`config.example.yaml` in the repository is the complete reference.
It lists every optional section. The templates contain only the sections that
their sources need.

### Existing files and file mode

Without `--force`, the command refuses an existing file with exit code `2` and
does not change it. It writes a temporary file with mode `0600` in the same
directory and syncs it, then makes a hard link from the temporary file to the
output path. The link fails if the output path exists, so a target that
appears during the write is not replaced. An interrupted write leaves no
partial file at the output path. The command removes the temporary file after
a failure and after a success. On a file system without hard links, an
interrupted write can leave a partial file at the output path.
If the removal fails after a success, the command still succeeds, because the
output file is complete. The leftover file keeps mode `0600` and the name
`.homelab-evidence-mcp-*.tmp`. On a file system without hard links, the
command uses an exclusive create instead. That create removes a partial file
after a failure.

With `--force`, the command writes a temporary file in the same directory,
syncs it, and renames it over the old file.
A failure leaves the old file in place and removes the temporary file.

The command refuses a symbolic link, a directory, and a non-regular file in
both cases.
It does not create a missing parent directory.

On Unix, the new file has mode `0600` at creation.
On Windows, the initializer sets a protected access control list on the new
file. The list has one allow entry for the current user with full control. The
file inherits no entry from its directory, so a shared directory cannot grant
access to another account. The credential file check trusts the owner, SYSTEM,
and Administrators. SYSTEM and Administrators can take ownership of the file,
so the list needs no entry for them.

## Template content

Every template uses the conservative limits block of the quickstart
configuration:

```yaml
limits:
  default_window: 1h
  max_incident_window: 24h
  max_cron_window: 24h
  max_log_lines: 20
  max_evidence_items: 50
  per_source_timeout: 2s
  total_timeout: 5s
  max_tool_calls_per_minute: 60
  max_concurrent_tools: 2
```

Every template contains one example service and no real host name.
Each remote `base_url` uses an `https://<name>.example.invalid` host.
Each credential uses an environment variable reference. No template contains a
secret, an inline token, or secret-like text.

The default redaction engine stays active.
Every resolved credential becomes an exact redaction rule.
Built-in redaction applies to source-derived text.
The templates leave the optional `audit`, `retry`, and `redact` sections unset.
The binary does not load `.env` files. Export the named variables in the
environment that starts the server.

## Template placeholder check

A template names each credential by an environment variable.
The binary refuses a resolved credential that is the literal name of one of
these variables, or the same name in angle brackets.
The names are `ALERTMANAGER_PASSWORD`, `LOKI_TOKEN`, `PBS_TOKEN_SECRET`,
`PROMETHEUS_PASSWORD`, and `PROXMOX_TOKEN_SECRET`.
A test reads the names from the templates and fails when the command accepts
one.
The check also looks behind a leading `Bearer` or `Basic` scheme.

The match is case sensitive.
Any other value is a real credential, also a value in angle brackets.
For example, `<AUTH_TOKEN>`, `<abc12345>`, and `<loki_token>` are accepted.
The binary also refuses `REPLACE_ME` and `REPLACE-ME` in any letter case.

The error names the source and the credential key, for example
`source loki auth: token_env`, and never prints the value.
The check does not refuse other weak values, so an existing configuration can
still start.
Other checks stay active: an empty variable and a credential file that breaks
the file rules. For an `auth` block, the binary also refuses a secret shorter
than 8 characters, a control character, and a space in a value other than a
password.

## Templates

### `containers`

Use this template for a container host.
It contains sources `gatus`, `docker`, and `loki`, and the service
`containers`.

- **Gatus:** No credential is set. Add an `auth` block only if the status route
  requires authentication. The adapter sends `GET /api/v1/endpoints/statuses`
  only. It adds a final slash if the first request gives no response or a `404`.
  Endpoint text is redacted. Gatus keeps a bounded result count for each
  endpoint, so a windowed read reports `retention_limited`.
- **Docker:** Use a Docker socket proxy that permits only
  `GET /containers/json`. Other GET routes of the Docker API show environment
  values and container files to each client of the proxy. The adapter sends
  `GET /containers/json?all=true` only, and it cannot use a Unix socket directly.
  Container state text and labels are redacted. Container commands, environment
  values, and mounts never reach the evidence. The optional `api_version` value
  selects a versioned route, and the proxy must permit that exact read route.
- **Loki:** Set `LOKI_TOKEN`. Loki has no user accounts: a proxy or a gateway in
  front of it checks the token. Use a token with query permission only, and
  remove the `auth` block if no proxy asks for one. The adapter sends
  `GET /loki/api/v1/query_range` only. Labels and log text are redacted, and
  labels outside the allowlist stay out. Log lines are `untrusted` and size
  limited. Set the optional `retention` value of the binding to the retention
  span of your Loki server, such as `720h`. Without it, every windowed read
  reports `unknown_history_coverage` and `complete: false`.

### `metrics`

Use this template for metrics and alerting.
It contains sources `gatus`, `prometheus`, and `alertmanager`, and the service
`metrics`.

- **Gatus:** No credential is set. Add an `auth` block only if the status route
  requires authentication. The adapter sends `GET /api/v1/endpoints/statuses`
  only. It adds a final slash if the first request gives no response or a `404`.
  Endpoint text is redacted, and a windowed read reports
  `retention_limited`.
- **Prometheus:** Set `PROMETHEUS_PASSWORD`. This template uses basic
  authentication. Prometheus has no roles: each user can read every series.
  Use a dedicated read-only user if the upstream has one. The adapter sends
  `GET /api/v1/query`, `GET /api/v1/query_range`, `GET /api/v1/rules`, and
  `GET /api/v1/alerts` only.
  Labels and rule names are redacted. Annotations never reach the evidence, and
  only the metrics and labels named in the binding reach it. The binding sets a
  `1m` step, a `720h` retention window, and limits of 100 series and 100
  samples.
- **Alertmanager:** Set `ALERTMANAGER_PASSWORD` when the deployment protects the
  v2 routes, and remove the `auth` block if the routes are open. Use a dedicated
  read-only user if the upstream has one. The
  adapter sends `GET /api/v2/status`, `GET /api/v2/alerts`, and
  `GET /api/v2/silences` only, with the matcher filters from the binding. The
  alertname value is redacted. Other label names and values, annotations,
  receivers, the generator URL, the silence comment, and the creator stay out of
  the evidence. Every windowed read reports `retention_limited`, because the
  API cannot return a resolved alert.
- **Exporter profiles:** For a ZFS storage or a NUT UPS exporter, see the
  evidence profiles in [the metrics source page](sources/metrics.md#evidence-profiles).
  They give starting allowlists for the same fixed `GET /metrics` read.

### `proxmox`

Use this template for Proxmox VE and Proxmox Backup Server.
It contains sources `gatus`, `proxmox`, and `proxmox-backup`, and the service
`proxmox`.

- **Gatus:** No credential is set. Add an `auth` block only if the status route
  requires authentication. The adapter sends `GET /api/v1/endpoints/statuses`
  only. It adds a final slash if the first request gives no response or a `404`.
  Endpoint text is redacted, and a windowed read reports
  `retention_limited`.
- **Proxmox VE:** Set `PROXMOX_TOKEN_SECRET` for the API token
  `monitoring@pve!readonly`. Assign the `PVEAuditor` role on the paths of the
  objects in the binding: `/nodes/{node}`, `/vms/{vmid}`, and
  `/storage/{storage}`. A role on `/vms` only hides the node state and the
  storage rows. Keep privilege separation on: the user and the token both need
  the role. The adapter sends
  `GET /cluster/resources`, `GET /nodes/{node}/status`,
  `GET /nodes/{node}/storage`, and `GET /nodes/{node}/tasks` only. A tool
  argument cannot select another node, guest, or storage. The API filters each
  list with the token access control list. Task type text is redacted; the
  UPID, user, node free text, and status message stay out. Every task window
  reports `retention_limited`. Task history is not a backup history.
- **Proxmox Backup Server:** Set `PBS_TOKEN_SECRET` for the API token
  `backup-reader@pbs!evidence`. Assign the `DatastoreAudit` role on
  `/datastore/{store}`. For the tasks of other users, also assign the `Audit`
  role on `/system/tasks`: it holds the `Sys.Audit` privilege. A token cannot
  have more permissions than its user, so both need the roles. The adapter sends
  `GET /status/datastore-usage`, `GET /admin/datastore`, and
  `GET /nodes/{node}/tasks` only, and it never calls a write route. Built-in
  redaction stays active. The datastore comment, source error text, task status
  text, UPID, user, and worker id stay out of the evidence. The template uses
  the default `task_limit` of 100 and `task_window` of 168h. Every task read
  reports `retention_limited`, because the task log rotates.

## Check a generated file

Run these commands after you replace the example values:

```bash
homelab-evidence-mcp --config /path/config.yaml --validate
homelab-evidence-mcp --config /path/config.yaml --doctor
```

`--validate` resolves credentials and checks the configuration without an HTTP
request. It prints `config ok` on success.
`--doctor` sends the fixed GET requests of each source and reports coverage.
Read [doctor command](doctor.md) and [source limits](source-limits.md) for the
bounds.
