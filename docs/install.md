# Installation

Install the latest published release with Go:

```bash
go install github.com/ThomasCrouzet/homelab-evidence-mcp/cmd/homelab-evidence-mcp@latest
```

`@latest` resolves to the newest published tag. It does not install `main`.
These pages describe the default branch. See
[release status](release-status.md) for the contents of the newest release
and the development build path.

Add the Go binary directory to `PATH`, or use the installed binary's absolute
path. Alternatively, build from the cloned repository:

```bash
make build
./bin/homelab-evidence-mcp --version
```

Prebuilt binaries are available in
[GitHub Releases](https://github.com/ThomasCrouzet/homelab-evidence-mcp/releases).
They target Linux and macOS on amd64/arm64, and Windows on amd64.
See the [platform validation matrix](platforms.md) for the test level of
each target. See [release verification](release-verification.md) for
signing, checksums, draft publication, and attestation steps.
Go is unnecessary when you use a prebuilt binary.

The release workflow signs the two macOS binaries with an Apple Developer ID
certificate and notarizes them with Apple. This signing starts with version
0.3.0; version 0.2.1 and earlier are unsigned. A bare executable cannot hold
a stapled notarization ticket, so Gatekeeper checks the ticket with Apple
online on the first launch. An offline first launch reports that Gatekeeper
cannot verify the binary.

## Configure your sources

1. Generate a starting configuration from a stack template:

   ```bash
   homelab-evidence-mcp --list-templates
   homelab-evidence-mcp --init containers --output /path/config.yaml
   ```

   Set the environment variables and `base_url` values from the next steps.
   See [configuration templates](configuration-templates.md).
2. Alternatively, copy [config.example.yaml](../config.example.yaml) outside the
   repository.
   `config.example.yaml` is the complete reference for every section.
3. On Unix, restrict configuration access with `chmod 600 /path/config.yaml`.
4. On Windows, `--init` sets a user-only access control list on the file that
   it writes. Set the same list on a file that you create by hand. The binary
   does not examine the access control list of the configuration file. For a
   `token_file`, it refuses an allow entry for an identity other than the
   current user, SYSTEM, or Administrators.
5. Set source URLs and service bindings for your environment.
6. Supply tokens through `token_env` or an owner-only `token_file`. For another
   scheme, use an `auth` block. See [authentication](authentication.md).
7. For Healthchecks, supply a read-only API key.
8. Validate the configuration:

```bash
homelab-evidence-mcp --config /path/config.yaml --validate
```

Success prints `config ok`.
Validation resolves credentials and checks configuration and destination
settings. It sends no HTTP requests and does not prove source connectivity.

Check source connectivity and bindings:

```bash
homelab-evidence-mcp --config /path/config.yaml --doctor
homelab-evidence-mcp --config /path/config.yaml --doctor --json
```

The doctor command uses fixed adapter paths, per-source deadlines, and the
configured destinations. Exit code `0` means complete, `1` means an incomplete
source or binding, and `2` means a usage or configuration error.
See [doctor command](doctor.md) for output and limits.
