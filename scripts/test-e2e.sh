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
  self_test_log mixed '=== RUN   TestStdioInitWriteFailure
    init_stdio_e2e_test.go:363: ulimit is not available
--- SKIP: TestStdioInitWriteFailure (0.00s)
=== RUN   TestStdioQuiet
--- SKIP: TestStdioQuiet (0.00s)'
  check_log mixed 'false true'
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

# Refuse an unknown HEM_E2E_KIND before any build. The kind table of
# scripts/test-adapter.sh is the single source of valid kinds. The Go tests
# TestTestAdapterScriptListsEveryKind and
# TestTestAdapterScriptMapsKindToItsAdapter guard it against the catalog and
# the adapter packages.
if [ -n "${HEM_E2E_KIND:-}" ]; then
  kind_status=0
  ( source "$repo_root/scripts/test-adapter.sh"; validate_kind "$HEM_E2E_KIND" ) || kind_status=$?
  if [ "$kind_status" -ne 0 ]; then
    exit "$kind_status"
  fi
fi

artifact_dir=${HEM_E2E_ARTIFACT_DIR:-${TMPDIR:-/tmp}/homelab-evidence-mcp-e2e}
mkdir -p "$artifact_dir"
artifact_dir=$(cd "$artifact_dir" && pwd -P)

build_dir=""
test_build_dir=""
cleanup() {
  if [ -n "$build_dir" ]; then
    rm -rf "$build_dir"
  fi
  if [ -n "$test_build_dir" ]; then
    rm -rf "$test_build_dir"
  fi
}
trap cleanup EXIT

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
    git ls-files -z --others --exclude-standard | LC_ALL=C sort -z |
      while IFS= read -r -d '' file_path; do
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
  command_text="HEM_E2E_BINARY=$binary GOMAXPROCS=2 go test -race ./internal/mcpserver -run ^TestStdio over 3 processes"
else
  # Build one time. Without this binary, each test links its own copy.
  build_dir=$(mktemp -d)
  HEM_E2E_BINARY="$build_dir/homelab-evidence-mcp"
  if [ "$(go env GOOS)" = windows ]; then
    HEM_E2E_BINARY="$HEM_E2E_BINARY.exe"
  fi
  GOMAXPROCS=2 GOFLAGS=-p=1 go build -race -o "$HEM_E2E_BINARY" ./cmd/homelab-evidence-mcp
  export HEM_E2E_BINARY
  binary=built-from-source-with-race
  binary_sha256=$(sha256_file "$HEM_E2E_BINARY")
  binary_version=source-default-version
  command_text="GOMAXPROCS=2 go test -race ./internal/mcpserver -run ^TestStdio over 3 processes"
fi

# Compile the test binary once, list the stdio tests, and run them in 3
# processes. Separate processes keep the package-global state isolated.
test_build_dir=$(mktemp -d)
test_binary="$test_build_dir/mcpserver.test"
GOMAXPROCS=2 GOFLAGS=-p=1 go test -race -c -o "$test_binary" ./internal/mcpserver

mapfile -t listed_tests < <(
  cd "$repo_root/internal/mcpserver"
  "$test_binary" -test.list '^TestStdio' | grep '^TestStdio' | LC_ALL=C sort
)

# When HEM_E2E_KIND is set, keep only the tests whose source file configures
# a source of this kind. The pattern matches the conformance checkE2E rule.
# A kind that no test file configures leaves an empty list, and the no_tests
# gate below refuses the run.
if [ -n "${HEM_E2E_KIND:-}" ]; then
  kind_pattern="kind: *\"?${HEM_E2E_KIND}\\b"
  filtered_tests=()
  for test_name in "${listed_tests[@]}"; do
    test_file=$(grep -l "^func ${test_name}(" "$repo_root"/internal/mcpserver/*_test.go 2>/dev/null | head -1)
    if [ -n "$test_file" ] && grep -qE "$kind_pattern" "$test_file"; then
      filtered_tests+=("$test_name")
    fi
  done
  listed_tests=("${filtered_tests[@]}")
  command_text="$command_text filtered to kind $HEM_E2E_KIND"
fi

tests_listed=${#listed_tests[@]}
groups=3
if [ "$tests_listed" -lt "$groups" ]; then
  groups=$tests_listed
fi

group_pattern=()
group_logs=()
for ((g = 0; g < groups; g++)); do
  group_pattern+=("")
  group_logs+=("$log_file.part-$((g + 1))")
done
for ((i = 0; i < tests_listed; i++)); do
  g=$((i % groups))
  if [ -z "${group_pattern[$g]}" ]; then
    group_pattern[$g]=${listed_tests[$i]}
  else
    group_pattern[$g]="${group_pattern[$g]}|${listed_tests[$i]}"
  fi
done

set +e
pids=()
group_statuses=()
for ((g = 0; g < groups; g++)); do
  (cd "$repo_root/internal/mcpserver" &&
    GOMAXPROCS=2 "$test_binary" -test.timeout=10m -test.count=1 -test.v \
      -test.run "^(${group_pattern[$g]})$") >"${group_logs[$g]}" 2>&1 &
  pids+=($!)
done
for pid in "${pids[@]}"; do
  wait "$pid"
  group_statuses+=($?)
done
set -e

test_status=0
for status in "${group_statuses[@]}"; do
  if [ "$test_status" -eq 0 ] && [ "$status" -ne 0 ]; then
    test_status=$status
  fi
done

: >"$log_file"
for group_log in "${group_logs[@]}"; do
  if [ -f "$group_log" ]; then
    cat "$group_log" >>"$log_file"
  fi
done

read -r tests_started skipped_tests expected_skips <<<"$(analyze_log "$log_file")"
mapfile -t started_tests < <(
  sed -n 's/^=== RUN   \(TestStdio[^/]*\)$/\1/p' "$log_file" | LC_ALL=C sort -u
)
tests_started_top_level=${#started_tests[@]}
no_tests=false
unexpected_skip=false
names_mismatch=false
if [ "$tests_started" -eq 0 ]; then
  no_tests=true
fi
if [ "$skipped_tests" -ne "$expected_skips" ]; then
  unexpected_skip=true
fi
if [ "$tests_started_top_level" -ne "$tests_listed" ]; then
  names_mismatch=true
else
  for ((i = 0; i < tests_listed; i++)); do
    if [ "${started_tests[$i]}" != "${listed_tests[$i]}" ]; then
      names_mismatch=true
      break
    fi
  done
fi

if [ "$test_status" -eq 0 ] &&
  [ "$no_tests" = false ] && [ "$unexpected_skip" = false ] &&
  [ "$names_mismatch" = false ]; then
  result=pass
  result_status=0
else
  result=fail
  if [ "$test_status" -ne 0 ]; then
    result_status=$test_status
  else
    # A green run that proves nothing, or runs another set than the list, is
    # a gate failure.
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
  printf 'kind_filter: %s\n' "${HEM_E2E_KIND:-none}"
  printf 'tests_listed: %s\n' "$tests_listed"
  printf 'tests_started: %s\n' "$tests_started"
  printf 'tests_started_top_level: %s\n' "$tests_started_top_level"
  printf 'skipped_tests: %s\n' "$skipped_tests"
  printf 'expected_skips: %s\n' "$expected_skips"
  printf 'no_tests: %s\n' "$no_tests"
  printf 'unexpected_skip: %s\n' "$unexpected_skip"
  printf 'names_mismatch: %s\n' "$names_mismatch"
  printf 'result: %s\n' "$result"
  printf 'test_exit_code: %s\n' "$test_status"
  printf 'group_exit_codes: %s\n' "${group_statuses[*]}"
  printf 'result_exit_code: %s\n' "$result_status"
  printf 'log: %s\n' "$log_file"
} > "$metadata_file"

printf 'E2E metadata: %s\n' "$metadata_file"
exit "$result_status"
