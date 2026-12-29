#!/usr/bin/env bash

set -euo pipefail

# Run the tests of one adapter kind: its package tests, its conformance
# cases, and the stdio tests that configure a source of the kind. The command
# uses local fixtures only and needs no credential. It does not replace
# make test, which runs every package and the full executable E2E suite.

# kind_table lists every accepted kind and its adapter package directory.
# The Go test TestTestAdapterScriptListsEveryKind reads this table and
# refuses a drift with the source kind catalog.
kind_table() {
  cat <<'EOF'
adguard_home adguardhome
alertmanager alertmanager
beszel beszel
docker docker
gatus gatus
gotify gotify
grafana grafana
healthchecks healthchecks
home_assistant homeassistant
kubernetes kubernetes
loki loki
metrics metrics
ntfy ntfy
opensearch opensearch
opnsense opnsense
prometheus prometheus
proxmox proxmox
proxmox_backup proxmoxbackup
scrutiny scrutiny
tailscale tailscale
unifi unifi
uptime_kuma uptimekuma
EOF
}

# kind_dir prints the adapter package directory of one kind. It returns 1
# when the kind is unknown.
kind_dir() {
  kind_table | awk -v k="$1" '$1 == k {print $2; found=1} END {exit !found}'
}

# valid_kinds prints every accepted kind on one line.
valid_kinds() {
  kind_table | awk '{print $1}' | LC_ALL=C sort | tr '\n' ' '
}

# validate_kind sets the global dir to the adapter package directory of the
# kind. It returns 2 with a message on stderr when the kind is unknown or
# empty, and 0 when the kind is valid.
validate_kind() {
  local kind=$1
  if [ -z "$kind" ]; then
    printf 'usage: %s <kind>\n' "$0" >&2
    printf 'valid kinds: %s\n' "$(valid_kinds)" >&2
    return 2
  fi
  if ! dir=$(kind_dir "$kind"); then
    printf 'unknown adapter kind: %s\n' "$kind" >&2
    printf 'valid kinds: %s\n' "$(valid_kinds)" >&2
    return 2
  fi
  return 0
}

# phase_adapter runs the package tests of one adapter directory.
phase_adapter() {
  go test "./internal/adapters/$1/..." -race -count=1
}

# phase_conformance runs the conformance cases of one kind. Both -run
# elements are anchored, so one kind never runs the cases of a kind whose
# name starts with its own, like proxmox and proxmox_backup.
phase_conformance() {
  go test ./internal/mcpserver -run "^TestAdapterConformance$/^$1\$" -race -count=1
}

# phase_e2e runs the stdio tests that configure a source of one kind.
phase_e2e() {
  HEM_E2E_KIND=$1 ./scripts/test-e2e.sh
}

# run_phases runs the three test phases of one kind. The first phase that
# fails stops the run and gives its exit code.
run_phases() {
  local kind=$1 dir=$2 status
  printf '== adapter tests: %s ==\n' "$dir"
  status=0
  phase_adapter "$dir" || status=$?
  if [ "$status" -ne 0 ]; then return "$status"; fi
  printf '== conformance cases: %s ==\n' "$kind"
  status=0
  phase_conformance "$kind" || status=$?
  if [ "$status" -ne 0 ]; then return "$status"; fi
  printf '== stdio e2e: %s ==\n' "$kind"
  status=0
  phase_e2e "$kind" || status=$?
  if [ "$status" -ne 0 ]; then return "$status"; fi
  return 0
}

self_test() {
  local failures=0 status got count listed capture_dir pattern

  # A known kind gives its adapter directory.
  got=$(kind_dir gatus)
  if [ "$got" != "gatus" ]; then
    printf 'self-test: kind_dir gatus gave "%s", want "gatus"\n' "$got" >&2
    failures=$((failures + 1))
  fi
  got=$(kind_dir proxmox_backup)
  if [ "$got" != "proxmoxbackup" ]; then
    printf 'self-test: kind_dir proxmox_backup gave "%s", want "proxmoxbackup"\n' "$got" >&2
    failures=$((failures + 1))
  fi

  # An unknown kind fails.
  status=0
  kind_dir unknown_kind >/dev/null 2>&1 || status=$?
  if [ "$status" -eq 0 ]; then
    printf 'self-test: kind_dir accepted an unknown kind\n' >&2
    failures=$((failures + 1))
  fi

  # The valid kinds list holds every table row.
  count=$(kind_table | wc -l | tr -d ' ')
  listed=$(valid_kinds | wc -w | tr -d ' ')
  if [ "$count" != "$listed" ]; then
    printf 'self-test: valid_kinds lists %s kinds, the table has %s\n' "$listed" "$count" >&2
    failures=$((failures + 1))
  fi

  # An empty kind fails validation with exit code 2.
  status=0
  validate_kind "" 2>/dev/null || status=$?
  if [ "$status" -ne 2 ]; then
    printf 'self-test: validate_kind empty gave exit %s, want 2\n' "$status" >&2
    failures=$((failures + 1))
  fi

  # An unknown kind fails validation with exit code 2.
  status=0
  validate_kind "not_a_kind" 2>/dev/null || status=$?
  if [ "$status" -ne 2 ]; then
    printf 'self-test: validate_kind unknown gave exit %s, want 2\n' "$status" >&2
    failures=$((failures + 1))
  fi

  # A known kind passes validation and sets dir.
  dir=""
  status=0
  validate_kind "gatus" 2>/dev/null || status=$?
  if [ "$status" -ne 0 ]; then
    printf 'self-test: validate_kind rejected a known kind\n' >&2
    failures=$((failures + 1))
  elif [ "$dir" != "gatus" ]; then
    printf 'self-test: validate_kind gatus set dir=%s, want gatus\n' "$dir" >&2
    failures=$((failures + 1))
  fi

  # The conformance phase anchors both -run elements, so one kind never runs
  # the cases of a kind whose name starts with its own. A mock go function
  # captures the arguments for this check.
  capture_dir=$(mktemp -d)
  go() { printf '%s\n' "$@" > "$capture_dir/go-args"; }
  phase_conformance proxmox
  unset -f go
  pattern=$(sed -n '4p' "$capture_dir/go-args")
  rm -rf "$capture_dir"
  if [ "$pattern" != '^TestAdapterConformance$/^proxmox$' ]; then
    printf 'self-test: phase_conformance proxmox used -run "%s", want ^TestAdapterConformance$/^proxmox$\n' "$pattern" >&2
    failures=$((failures + 1))
  fi

  # A phase failure propagates: the first failing phase stops the run and
  # gives its exit code. The mocks replace the phase functions.
  phase_adapter() { return 3; }
  phase_conformance() { return 0; }
  phase_e2e() { return 0; }
  status=0
  run_phases gatus gatus >/dev/null 2>&1 || status=$?
  if [ "$status" -ne 3 ]; then
    printf 'self-test: run_phases gave exit %s for an adapter failure, want 3\n' "$status" >&2
    failures=$((failures + 1))
  fi

  phase_adapter() { return 0; }
  phase_conformance() { return 4; }
  phase_e2e() { return 0; }
  status=0
  run_phases gatus gatus >/dev/null 2>&1 || status=$?
  if [ "$status" -ne 4 ]; then
    printf 'self-test: run_phases gave exit %s for a conformance failure, want 4\n' "$status" >&2
    failures=$((failures + 1))
  fi

  phase_adapter() { return 0; }
  phase_conformance() { return 0; }
  phase_e2e() { return 5; }
  status=0
  run_phases gatus gatus >/dev/null 2>&1 || status=$?
  if [ "$status" -ne 5 ]; then
    printf 'self-test: run_phases gave exit %s for an e2e failure, want 5\n' "$status" >&2
    failures=$((failures + 1))
  fi

  if [ "$failures" -ne 0 ]; then
    return 1
  fi
  printf 'test-adapter self-test ok\n'
}

# The entry point runs only when the script is executed. Another script can
# source this file for the kind table, like scripts/test-e2e.sh does, without
# it starting a run.
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  if [ "$#" -gt 1 ]; then
    printf 'usage: %s <kind>\n' "$0" >&2
    printf 'valid kinds: %s\n' "$(valid_kinds)" >&2
    exit 2
  fi
  if [ "${1:-}" = "--self-test" ]; then
    self_test
    exit $?
  fi

  repo_root=$(git rev-parse --show-toplevel)
  cd "$repo_root"

  kind=${1:-}
  dir=""
  status=0
  validate_kind "$kind" || status=$?
  if [ "$status" -ne 0 ]; then
    exit "$status"
  fi

  run_phases "$kind" "$dir"
fi
