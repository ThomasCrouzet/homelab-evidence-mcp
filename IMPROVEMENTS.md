# Improvement priorities

These items extend the read-only contract in [SECURITY.md](SECURITY.md).

## P2: Bound evidence-cache memory by bytes

Status: implemented. The cache enforces an entry limit and a serialized-payload
byte budget. See `internal/evidence/cache.go`.

## P2: Expand adapter compatibility fixtures

Status: implemented for documented replays. The versioned corpus, provenance,
offline replay tests, and matrix are under `internal/adapters/upstream` and
[docs/upstream-fixtures.md](docs/upstream-fixtures.md). 21 adapters
have a live-verified record for release v0.4.0, and every adapter has at least
one documented replay. The UniFi check read no device state.

## P2: Define source-cache cancellation semantics

Status: implemented. The HTTP client and source collector check the caller
context before a cache read or network request. See `internal/httpx/client.go`.
