# Redaction test command

The server can test redaction rules offline. The command reads a rules file and
a cases file. It makes no network request. It prints no matched value.

Use it to check a custom rule before you deploy a configuration. Use it in CI to
detect a rule change that breaks one of your cases. A pass covers these cases
only.

## Usage

```bash
homelab-evidence-mcp --redact-test \
  --redact-cases internal/redactcheck/testdata/redaction-suite.json \
  --redact-rules internal/redactcheck/testdata/redaction-rules.json
```

The flags have these meanings:

- `--redact-test` runs the check and exits. Do not combine it with `--config`,
  `--validate`, `--doctor`, or `--json`.
- `--redact-cases` names the cases file. The default value `-` reads standard
  input.
- `--redact-rules` names the rules file. An empty value uses the built-in rules
  only.

The command reads no configuration file. It needs no secret and no token.

A pipe is a valid input:

```bash
homelab-evidence-mcp --redact-test < my-cases.json
```

## Cases file

The cases file is one JSON object. `version` must be `1`. Each case names the
hostile input and the values that must change.

| Field | Meaning |
| --- | --- |
| `id` | Stable case name of letters, digits, `.`, `_`, and `-`. |
| `input` | Hostile text. Use synthetic values only. |
| `removed` | Values of which no part may survive redaction. |
| `preserved` | Benign values that must survive redaction. |
| `expect_rules` | Rule indices that must match. |

Each case needs at least one entry in `removed`, `preserved`, or
`expect_rules`. The report prints the `id`, so do not put a secret in it. The
command rejects an `id` that holds a `removed` value.

The command removes control characters before it applies the rules. The server
does the same.

This example is a safe fixture. Every value is synthetic:

```json
{
  "version": 1,
  "cases": [
    {
      "id": "header-authorization",
      "input": "GET /status HTTP/1.1\nAuthorization: Bearer EXAMPLE-BEARER-VALUE-123\n",
      "removed": ["EXAMPLE-BEARER-VALUE-123"],
      "preserved": ["GET /status HTTP/1.1"]
    },
    {
      "id": "json-password",
      "input": "{\"user\":\"operator\",\"password\":\"EXAMPLE-PASSWORD-VALUE\"}",
      "removed": ["EXAMPLE-PASSWORD-VALUE"],
      "preserved": ["\"user\":\"operator\""]
    },
    {
      "id": "custom-session-id",
      "input": "request EXAMPLE-SESSION-ABC123 path=/admin",
      "removed": ["EXAMPLE-SESSION-ABC123"],
      "preserved": ["path=/admin"],
      "expect_rules": [0]
    }
  ]
}
```

Do not copy a real token, password, cookie, URL, or log line into a cases file.
The repository keeps a sanitized suite in
`internal/redactcheck/testdata/redaction-suite.json`.

## Rules file

The rules file is a JSON array. Its entries have the same `exact` and `regex`
fields as the `redact` key of the YAML configuration file.

```json
[
  { "regex": "(?i)example-session-[a-z0-9]{6}" },
  { "exact": "EXAMPLE-LOCAL-TOKEN-VALUE" }
]
```

The built-in rules stay active with a custom rule set.

## Rule numbering

A rule index is stable for one rule file:

- A configured rule keeps its position in the rules file. The first entry is
  rule `0`.
- A built-in rule follows the configured rules. With two configured rules, the
  first built-in rule is rule `2`.

The report gives this index. It never gives the matching text.

## Report

A passing case prints one line:

```text
rules: 2 configured, 9 built-in
case header-authorization: ok
case json-password: ok
case custom-session-id: ok
summary: 3 cases, 3 passed, 0 failed
```

A failing case prints the ordinal of the assertion and the rule indices that
matched:

```text
case json-password: FAIL
  removed 1: the value survives redaction (rules none)
summary: 1 cases, 0 passed, 1 failed
```

The report gives no matched value. An error gives a case or rule position, and
never the path, the pattern, or the text around a JSON error.

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Every case passed. |
| `1` | At least one assertion failed. |
| `2` | A usage, input, or rule error. No case was evaluated. |

## Limits

The command bounds its work:

- 512 cases.
- 128 rules, each at most 4096 characters.
- 65536 bytes for one input.
- 64 assertions in one case, with `expect_rules` included.
- 64 characters for one case id.
- 16 MiB for one file or standard input.

A file that exceeds a limit is an exit-code `2` error.

## Tests in CI

`internal/redactcheck` runs the sanitized suite from a Go test. The normal test
target includes it, so CI needs no workflow change:

```bash
go test ./internal/redactcheck
```

A guard test lists every dependency of the package. It fails when one of them is
a Go network package.
