# Docker Engine

Read the container state of one Docker Engine through a read-limited socket
proxy.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  docker-main:
    kind: docker
    # Use a Docker socket proxy that lets the client use only GET routes.
    # The client cannot use the unix:///var/run/docker.sock socket.
    base_url: http://docker-proxy.example.internal:2375
    # Optional. Use a versioned Engine API route and allow that exact read
    # route in the socket proxy. Unversioned routes are deprecated.
    # api_version: v1.56

services:
  - id: example
    display_name: Example
    sources:
      docker:
        source: docker-main
        container_name: caddy
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a socket proxy that permits only the required `GET` path. The server
refuses redirects and cannot change the method. The proxy is outside this
repository. The live record VR-0015 checked its policy: the proxy returned
403 for a POST and for a non-allowlisted route, and the basic auth proxy in
front returned 401 for a wrong credential.

## Behavior

The live record VR-0015 checked the Docker adapter of release v0.4.0 against a
real Engine API.
The adapter has this behavior:

- The adapter sends a `GET /containers/json?all=true` request.
- A docker source can set `api_version: v1.56` to send
  `GET /v1.56/containers/json?all=true`. Unversioned Engine API routes are
  deprecated. Do not put a version in both `base_url` and `api_version`.
- The adapter reads `Names`, `Image`, `State`, `Status`, some `Labels`, and
  `Created`.
- An exact-case match wins over a case-folded match. Within one case mode, a
  canonical `Names[0]` match wins over an alias. More than one distinct
  container in the winning stage gives an `ambiguous_binding` source error.
  Row order cannot select a container.
- A missing container gives a missing item, not an empty list.
- A network error or invalid JSON does not give an empty array without an error.
- The adapter sends no request to `inspect`, `create`, `start`, `stop`, or
  `exec` endpoints.
- `observed_at` contains the collection time.
- `attributes.snapshot` is `true`.
- `attributes.health_readiness` separates runtime state from health: `ready`,
  `starting`, `unhealthy`, or `unproven`. A running container with health
  `starting` is a warning, not ready. A running container with no healthcheck
  is `unproven`, not healthy.
- A historical window does not include the current snapshot.

The server does not support the Docker Unix socket. Evidence excludes
`Config.Env` and the raw mounts.
