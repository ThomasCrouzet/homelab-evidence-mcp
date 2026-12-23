#!/usr/bin/env bash

set -euo pipefail

# analyze_log gives the started TestStdio tests, their skips, and the skips
# that the script expects. A go test run exits 0 when no test matches, so the
# gate reads the log and not only the exit code.
analyze_log() {
  local log=$1
  local started skips expected
  started=$(grep -cE '^=== RUN   TestStdio' "$log" || true)
  skips=$(grep -cE '^[[:space:]]*--- SKIP: TestStdio' "$log" || true)
  expected=$(grep -cE '^[[:space:]]+[^[:space:]]+_test\.go:[0-9]+: (ulimit is not available|captured )' "$log" || true)
  printf '%s %s %s\n' "$started" "$skips" "$expected"
}

# log_flags gives no_tests and unexpected_skip for one go test log. The only
# expected skips are the platform guard for ulimit and the golden capture mode.
log_flags() {
  local log=$1
  local started skips expected no_tests=false unexpected_skip=false
  read -r started skips expected <<<"$(analyze_log "$log")"
  if [ "$started" -eq 0 ]; then
    no_tests=true
  fi
  if [ "$skips" -ne "$expected" ]; then
    unexpected_skip=true
  fi
  printf '%s %s\n' "$no_tests" "$unexpected_skip"
}

self_test() {
  local dir failures=0 case_log flags
  dir=$(mktemp -d)
  self_test_log() {
    printf '%s\n' "$2" > "$dir/$1.log"
  }
  check_log() {
    local name=$1 want=$2
    flags=$(log_flags "$dir/$name.log")
    if [ "$flags" != "$want" ]; then
      printf 'self-test: %s gave "%s", want "%s"\n' "$name" "$flags" "$want" >&2
      failures=$((failures + 1))
    fi
  }
  self_test_log empty 'ok  	example/pkg	0.001s [no tests to run]'
  check_log empty 'true false'
  self_test_log passed '=== RUN   TestStdioOne
--- PASS: TestStdioOne (0.01s)'
  check_log passed 'false false'
  self_test_log ulimit '=== RUN   TestStdioInitWriteFailure
    init_stdio_e2e_test.go:363: ulimit is not available
--- SKIP: TestStdioInitWriteFailure (0.00s)'
  check_log ulimit 'false false'
  self_test_log capture '=== RUN   TestStdioIncidentServiceScopeCompatibility
    scope_stdio_test.go:924: captured testdata/incident_service_base.json from the executable
--- SKIP: TestStdioIncidentServiceScopeCompatibility (0.04s)'
  check_log capture 'false false'
  self_test_log unexpected '=== RUN   TestStdioProxyExamples
    proxyallowlist_test.go:759: the caddy binary is absent
--- SKIP: TestStdioProxyExamples (0.00s)'
  check_log unexpected 'false true'
  self_test_log silent '=== RUN   TestStdioQuiet
--- SKIP: TestStdioQuiet (0.00s)'
  check_log silent 'false true'
  if [ "$failures" -ne 0 ]; then
    rm -rf "$dir"
    return 1
  fi
  rm -rf "$dir"
  printf 'e2e log self-test ok\n'
}

if [ "${1:-}" = "--self-test" ]; then
  self_test
  exit $?
fi

repo_root=$(git rev-parse --show-toplevel)
repo_root=$(cd "$repo_root" && pwd -P)
artifact_dir=${HEM_E2E_ARTIFACT_DIR:-${TMPDIR:-/tmp}/homelab-evidence-mcp-e2e}
mkdir -p "$artifact_dir"
artifact_dir=$(cd "$artifact_dir" && pwd -P)

case "$artifact_dir" in
  "$repo_root"|"$repo_root"/*)
    printf 'HEM_E2E_ARTIFACT_DIR must be outside the repository.\n' >&2
    exit 2
    ;;
esac

sha256_stream() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum | awk '{print $1}'
  else
    shasum -a 256 | awk '{print $1}'
  fi
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

cd "$repo_root"
run_id=$(date -u +%Y%m%dT%H%M%SZ)-$$
log_file="$artifact_dir/stdio-e2e-$run_id.log"
metadata_file="$artifact_dir/stdio-e2e-$run_id.txt"
source_revision=$(git rev-parse HEAD)
tracked_diff_sha256=$(git diff --binary HEAD | sha256_stream)
working_tree_identity_sha256=$(
  {
    git diff --binary HEAD
    git ls-files --others --exclude-standard | LC_ALL=C sort |
      while IFS= read -r file_path; do
        printf '%s  %s\n' "$(git hash-object "$file_path")" "$file_path"
      done
  } | sha256_stream
)
fixture_sha256=$(sha256_file internal/mcpserver/stdio_e2e_test.go)
stdio_fixtures_identity_sha256=$(
  for file_path in internal/mcpserver/*stdio*_test.go; do
    printf '%s  %s\n' "$(sha256_file "$file_path")" "$file_path"
  done | sha256_stream
)
if [ -n "${HEM_E2E_BINARY:-}" ]; then
  binary=$HEM_E2E_BINARY
  case "$binary" in
    /*) ;;
    *) binary="$repo_root/$binary" ;;
  esac
  binary_dir=$(cd "$(dirname "$binary")" && pwd -P)
  binary="$binary_dir/$(basename "$binary")"
  if [ ! -f "$binary" ] || [ ! -x "$binary" ]; then
    printf 'HEM_E2E_BINARY must be an executable regular file: %s\n' "$binary" >&2
    exit 2
  fi
  export HEM_E2E_BINARY=$binary
  binary_sha256=$(sha256_file "$binary")
  binary_version=$("$binary" --version)
  source_version=$(tr -d '[:space:]' < internal/version/version.txt)
  if [ "$binary_version" != "$source_version" ]; then
    printf 'HEM_E2E_BINARY reports version %s, version.txt holds %s\n' "$binary_version" "$source_version" >&2
    exit 2
  fi
  command_text="HEM_E2E_BINARY=$binary GOMAXPROCS=2 GOFLAGS=-p=1 go test -race ./internal/mcpserver -run ^TestStdio -count=1 -v"
else
  # Build one time. Without this binary, each test links its own copy.
  build_dir=$(mktemp -d)
  trap 'rm -rf "$build_dir"' EXIT
  HEM_E2E_BINARY="$build_dir/homelab-evidence-mcp"
  if [ "$(go env GOOS)" = windows ]; then
    HEM_E2E_BINARY="$HEM_E2E_BINARY.exe"
  fi
  GOMAXPROCS=2 GOFLAGS=-p=1 go build -race -o "$HEM_E2E_BINARY" ./cmd/homelab-evidence-mcp
  export HEM_E2E_BINARY
  binary=built-from-source-with-race
  binary_sha256=$(sha256_file "$HEM_E2E_BINARY")
  binary_version=source-default-version
  command_text="GOMAXPROCS=2 GOFLAGS=-p=1 go test -race ./internal/mcpserver -run ^TestStdio -count=1 -v"
fi

set +e
GOMAXPROCS=2 GOFLAGS=-p=1 \
  go test -race ./internal/mcpserver -run '^TestStdio' -count=1 -v 2>&1 |
  tee "$log_file"
pipeline_status=("${PIPESTATUS[@]}")
test_status=${pipeline_status[0]}
tee_status=${pipeline_status[1]}
set -e

read -r tests_started skipped_tests expected_skips <<<"$(analyze_log "$log_file")"
no_tests=false
unexpected_skip=false
if [ "$tests_started" -eq 0 ]; then
  no_tests=true
fi
if [ "$skipped_tests" -ne "$expected_skips" ]; then
  unexpected_skip=true
fi

if [ "$test_status" -eq 0 ] && [ "$tee_status" -eq 0 ] &&
  [ "$no_tests" = false ] && [ "$unexpected_skip" = false ]; then
  result=pass
  result_status=0
else
  result=fail
  if [ "$test_status" -ne 0 ]; then
    result_status=$test_status
  elif [ "$tee_status" -ne 0 ]; then
    result_status=$tee_status
  else
    # A green go test run that proves nothing is a gate failure.
    result_status=2
  fi
fi

{
  printf 'command: %s\n' "$command_text"
  printf 'source_revision: %s\n' "$source_revision"
  printf 'tracked_diff_sha256: %s\n' "$tracked_diff_sha256"
  printf 'working_tree_identity_sha256: %s\n' "$working_tree_identity_sha256"
  printf 'fixture_sha256: %s\n' "$fixture_sha256"
  printf 'stdio_fixtures_identity_sha256: %s\n' "$stdio_fixtures_identity_sha256"
  printf 'environment: %s; %s\n' "$(uname -a)" "$(go version)"
  printf 'binary: %s\n' "$binary"
  printf 'binary_sha256: %s\n' "$binary_sha256"
  printf 'binary_version: %s\n' "$binary_version"
  printf 'fixtures: internal/mcpserver/*stdio*_test.go; local httptest HTTP services\n'
  printf 'tests_started: %s\n' "$tests_started"
  printf 'skipped_tests: %s\n' "$skipped_tests"
  printf 'expected_skips: %s\n' "$expected_skips"
  printf 'no_tests: %s\n' "$no_tests"
  printf 'unexpected_skip: %s\n' "$unexpected_skip"
  printf 'result: %s\n' "$result"
  printf 'test_exit_code: %s\n' "$test_status"
  printf 'tee_exit_code: %s\n' "$tee_status"
  printf 'result_exit_code: %s\n' "$result_status"
  printf 'log: %s\n' "$log_file"
} > "$metadata_file"

printf 'E2E metadata: %s\n' "$metadata_file"
exit "$result_status"
