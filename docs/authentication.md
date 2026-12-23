# Authentication

The optional `auth` block gives one source a declarative authentication
scheme. Every secret comes from an environment variable or an owner-only file.
A literal secret in the YAML is refused. Only the `X-Scope-OrgID` header
accepts a long word-segment tenant name. The block replaces the older
`token_env`, `token_file`, and `token_header` keys for that source.

## Schemes

### bearer

The client sends `Authorization: Bearer TOKEN`.

```yaml
auth:
  scheme: bearer
  token_env: LOKI_TOKEN
```

Use a read-only token from the upstream. A bearer token inherits the full
permissions of its subject, so create a dedicated read-only subject.

### basic

The client sends `Authorization: Basic BASE64(USER_NAME:PASSWORD)`.

```yaml
auth:
  scheme: basic
  username: loki-reader
  password_file: /run/secrets/loki_reader_password
```

`username` is a literal value and must not contain a colon. The password is a
secret. Use a dedicated user with read-only access if the upstream has one.

AdGuard Home uses HTTP basic authentication. Its OpenAPI document defines one
`basicAuth` scheme for all routes and no read-only scope. Assume that this
credential can also change the AdGuard Home configuration. See the
[AdGuard Home OpenAPI document](https://github.com/AdguardTeam/AdGuardHome/blob/master/openapi/openapi.yaml).
The example `docs/examples/adguard-home.caddy` gives the credential the
authority of three GET routes.

OPNsense uses an API key and an API secret as an HTTP basic credential. Put the
key in `username` and the secret in `password_env` or `password_file`. See
[Use the API](https://docs.opnsense.org/development/how-tos/api.html). Create a
separate key for this server, and give its user only the necessary privileges.
An API key inherits the privileges of its user, and the adapter reads four GET
routes. The example `docs/examples/opnsense.caddy` limits the key to those
routes.

### header

The client sends a custom header with the token as the full value.

```yaml
auth:
  scheme: header
  header: X-Api-Key
  token_env: HEALTHCHECKS_API_TOKEN
```

The name must be a valid header name. It must not be a reserved name, and it
must not repeat a static `headers` entry. Do not add a scheme prefix: the token
value goes into the header unchanged.

Healthchecks accepts an API key on the `X-Api-Key` header. Use the read-only key
of the project. That key works only with the list and get routes for checks,
status changes, and badges. See the
[Management API](https://healthchecks.io/docs/api/).

### pve_api_token

The client sends `Authorization: PVEAPIToken=TOKEN_ID=SECRET`.

```yaml
auth:
  scheme: pve_api_token
  token_id: monitoring@pve!readonly
  secret_env: PVE_TOKEN_SECRET
```

The Proxmox VE documentation gives the header value as
`PVEAPIToken=USER@REALM!TOKENID=UUID`. See the
[Proxmox VE API](https://pve.proxmox.com/wiki/Proxmox_VE_API). The separator is
an equals sign, not a space.

`token_id` is a literal value and has the form `user@realm!tokenname`. The
`PVEAuditor` role gives read-only access. Assign it only on the paths that the
token must read: `/nodes/{node}` for the node state and the tasks, `/vms/{vmid}`
for a guest, and `/storage/{storage}` for a storage. Keep privilege separation
on, which is the default. The effective permissions are then the intersection of
the user and token permissions, so the user and the token both need the role.
See
[User Management](https://pve.proxmox.com/wiki/User_Management).

### pbs_api_token

The client sends `Authorization: PBSAPIToken TOKEN_ID:SECRET`.

```yaml
auth:
  scheme: pbs_api_token
  token_id: backup@pbs!client1
  secret_env: PBS_TOKEN_SECRET
```

The Proxmox Backup Server documentation sets the `Authorization` header with
method `PBSAPIToken` to the value `TOKENID:TOKENSECRET`. See
[User Management](https://pbs.proxmox.com/docs/user-management.html). The
separator is a colon, and the header uses a space after the method name.

`token_id` is a literal value. A new token has no permissions. Assign the
`DatastoreAudit` role on the datastore for metrics, settings, and content lists.
The wider `Audit` role gives a view of all status and configuration on its path.
A token cannot have more permissions than its user.

## Secret references

Each scheme uses one secret part. Each part needs exactly one reference:

- `bearer` and `header` use `token_env` or `token_file`.
- `basic` uses `password_env` or `password_file`.
- `pve_api_token` and `pbs_api_token` use `secret_env` or `secret_file`.

The binary refuses a key that the scheme does not use, including `header`,
`username`, and `token_id`. It also refuses an `auth` key with no content. A
silent misconfiguration can leave a source unauthenticated.

A file reference has these rules. The binary refuses a file that breaks one:

- The path must name a regular file.
- The path must not be a symlink.
- The size must not be more than 4 KiB.
- Only the owner may access the file. Use mode `0600` or tighter. On Windows,
  the binary refuses an allow entry for an identity other than the current user,
  SYSTEM, or Administrators.
- A `file://` URL must not contain a host, userinfo, query, or fragment.

The binary trims each value. It refuses an empty value, a control character, and
a space in a value other than a password. It gives no part of the value in the
error.

A secret must have at least 8 characters. Each secret becomes an exact redaction
rule, and a shorter rule removes unrelated evidence text. This minimum applies
only to the `auth` block. The older token fields accept a shorter token, so use
a longer one there also.

## Validation and startup

`Parse` validates the block: scheme, keys, name shapes, and reference shapes.
`NewApp` resolves every secret before it makes a client. It refuses a missing
environment variable, an unreadable file, and an insecure file mode. A failed
resolution stops startup, so no upstream request can occur.

Tests: `TestAuthScheme_RejectsIncompleteConfiguration`,
`TestNewAppAuthFailureMakesNoRequest`,
`TestAuthSchemeSecretFileFailureMakesNoRequest`.

`config.schema.json` gives the same rules for the `auth` block to an editor. Two
rules are in the binary only: a reserved header name, and a header name that
repeats a static header. Test: `TestAuthScheme_SchemaRuntimeParity`. The binary
stays authoritative, so run `--validate` before you start a server.

`auth` together with `token_env`, `token_file`, or `token_header` is refused.
That refusal is in `TestParse_RejectsAuthWithLegacyTokenFields`.

## Redaction

`NewApp` registers every secret part and its derived forms with the redaction
engine. The redaction engine then covers evidence text and any upstream echo.

- `bearer` registers the token and `Bearer TOKEN`.
- `basic` registers the password, `USER_NAME:PASSWORD`, the base64 value, and
  `Basic BASE64`. The base64 value has the standard and the URL-safe alphabet,
  with and without padding.
- `header` registers the token.
- `pve_api_token` registers the secret, `TOKEN_ID=SECRET`, and
  `PVEAPIToken=TOKEN_ID=SECRET`.
- `pbs_api_token` registers the secret, `TOKEN_ID:SECRET`, and
  `PBSAPIToken TOKEN_ID:SECRET`.

The engine also gets the URL-escaped and the JSON-escaped form of each value.
Other transformations, such as a hash, a partial value, or a second encoding, are
not covered. Add a `redact` rule if an upstream emits one.

Tests: `TestAuthScheme_RedactionCoversEverySecretForm` and
`TestAuthSchemeHostileUpstreamDisclosesNothing`. The second test replays an
upstream that echoes the credential in evidence, an error page, a malformed body,
and a redirect.

## Where a credential cannot appear

- A URL. `base_url` refuses userinfo, a query, and a fragment. The auth block
  sets request headers only.
- An error. The messages give the configuration path and the problem. Tests:
  `TestSourceAuth_RefusesUnusableSecretWithoutDisclosure`,
  `TestAuthScheme_RejectsLiteralSecret`, and
  `TestParse_YAMLErrorNeverContainsLiteralSecret`.
- Another host. The client refuses each redirect.
- A log. The server and audit logs hold source names and identifiers, not
  header values. Test: `TestAuthSchemeStartupLogHasNoCredential`.
- A cache key. `internal/httpx` builds one key from the destination name, a
  keyed fingerprint of the request path, and a keyed fingerprint of each header
  name and value. `keyedFingerprint` uses HMAC-SHA256 with a random 32-byte key
  for each client process, and it writes 12 bytes as `<keyed:HEX>`. The plain
  value never enters the key. Two different credentials give two cache entries,
  and one credential gives one entry.
  Existing tests: `TestGet_CacheKeyDoesNotLeakCustomTokenHeader`,
  `TestGet_CacheKeyDoesNotLeakQueryText`, and
  `TestHeaderFingerprint_DistinguishesSecretValues`. The client deactivates the
  cache when it cannot read the random key.

## Unauthenticated sources

The Scrutiny server has no authentication and no read-only account. Bind its
`base_url` to a loopback address, or put an authenticating read-only proxy in
front of it. Put no write route behind that `base_url`. The adapter sends only
`GET /api/summary` and `GET /api/health`, but the server itself accepts write
routes from any client that can reach it. The example
`docs/examples/scrutiny.caddy` publishes those two routes and denies the rest.
The doctor checks the configured
`base_url` shape and makes no request. It cannot prove that the exposed server
is loopback-only or behind a proxy.

## Read-only proxy examples

Three sources give a credential more authority than the adapter needs, and a
fourth, Scrutiny, accepts requests without any credential. A GET-only proxy
reduces that authority. Each example is a Caddyfile with an
exact route allowlist. The source `base_url` points at the proxy, and the proxy
holds the upstream credential in its own environment. The MCP configuration
then holds no upstream secret.

- AdGuard Home: `docs/examples/adguard-home.caddy`.
- UniFi Network: `docs/examples/unifi-network.caddy`.
- Scrutiny: `docs/examples/scrutiny.caddy`.
- OPNsense: `docs/examples/opnsense.caddy`.

Each example permits GET only, one exact path or one path expression, and the
query parameters that the adapter always sends. Every other method, path, and
incomplete query string gets HTTP 403. Put each product behind the proxy only.
A stolen key still reaches the product, so the port of the product must accept
this proxy only.

The proxy is not an access control for the MCP host. It sends its own credential
to every local client that reaches its port, so any process that can connect to
that port reads the same routes. Two limits reduce this exposure. Keep the
listener on a loopback address, or add a `basic_auth` directive to the site
block. The route allowlist does not change in either case.

Two of the examples use an `https://` upstream, because UniFi Network and
OPNsense serve the API over HTTPS only. They trust the product certificate from
a file with `tls_trust_pool file` and verify it, so the credential never travels
in clear text. Each route sends `header_up Host {upstream_hostport}`, so a user
writes the product name in the upstream address only.

The examples have two limits. Caddy checks that the listed query parameters are
present, and it does not reject an extra parameter. A path with a site or
device identifier uses a regular
expression for one segment, and the expression does not cross a slash.

References:

- Caddy `reverse_proxy`, the HTTP transport and its certificate options,
  including `tls_trust_pool`:
  <https://caddyserver.com/docs/caddyfile/directives/reverse_proxy#the-http-transport>.
- Caddy `header_up` and the `Host` header rule for an HTTPS upstream:
  <https://caddyserver.com/docs/caddyfile/directives/reverse_proxy#headers>.

Tests: `TestProxyExamplesMatchAdapterRequests` compares each route list with
the requests that the adapter sends to a local `httptest` server, in both
directions. `TestProxyExamplesDenyWritesAndUnlistedPaths` runs the Caddy
binary on the example. It proves that a permitted request passes and that a
write method, an unlisted path, and an incomplete query string are denied. The
second test skips when the binary is absent, so it is not proof in that run.

## Compatibility

An existing source with `token_env`, `token_file`, or `token_header` keeps its
behaviour. A legacy token with an internal horizontal tab stays valid. Each
other control character is refused. `config.example.yaml` still validates, and
`TestSourceAuth_LegacyTokenBehaviourUnchanged` covers the legacy path.

## Verification limits

The fixtures are synthetic coverage against local `httptest` servers. No live
homelab source was read, so the vendor schemes are verified against the cited
documentation and the local fixtures only.
