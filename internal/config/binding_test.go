package config

import (
	"reflect"
	"strings"
	"testing"
)

// bindingDocument puts service entries below six valid sources. The first
// service line is line 10 of the document.
func bindingDocument(services string) []byte {
	return []byte(`version: 1
sources:
  gatus: {kind: gatus, base_url: "http://127.0.0.1:9"}
  docker: {kind: docker, base_url: "http://127.0.0.1:9"}
  loki: {kind: loki, base_url: "http://127.0.0.1:9"}
  hc: {kind: healthchecks, base_url: "http://127.0.0.1:9", token_env: HC_TOKEN}
  beszel: {kind: beszel, base_url: "http://127.0.0.1:9"}
  ntfy: {kind: ntfy, base_url: "http://127.0.0.1:9"}
services:
` + services)
}

// TestBindingsAcceptStandardYAML proves that a binding uses the same decoder as
// the rest of the document. A null binding stays unbound, and an anchor of a
// different service resolves.
func TestBindingsAcceptStandardYAML(t *testing.T) {
	tests := map[string]struct {
		services string
		want     ServiceSources
	}{
		"null binding": {`  - id: b
    display_name: B
    sources:
      gatus:
      docker: {source: docker, container_name: c}
`, Sources(DockerRef{Source: "docker", ContainerName: "c"})},
		"binding alias": {`  - id: a
    display_name: A
    sources:
      gatus: &g {source: gatus, endpoint_key: k}
  - id: b
    display_name: B
    sources:
      gatus: *g
`, Sources(GatusRef{Source: "gatus", EndpointKey: "k"})},
		"scalar alias": {`  - id: a
    display_name: A
    sources:
      gatus: {source: &s gatus, endpoint_key: k}
  - id: b
    display_name: B
    sources:
      gatus: {source: *s, endpoint_key: z}
`, Sources(GatusRef{Source: "gatus", EndpointKey: "z"})},
		"merged binding": {`  - id: a
    display_name: A
    sources:
      gatus: &g {source: gatus, endpoint_key: k}
  - id: b
    display_name: B
    sources:
      gatus:
        <<: *g
        endpoint_key: z
`, Sources(GatusRef{Source: "gatus", EndpointKey: "z"})},
		"merged sources": {`  - id: a
    display_name: A
    sources: &all
      gatus: {source: gatus, endpoint_key: k}
  - id: b
    display_name: B
    sources:
      <<: *all
      docker: {source: docker, container_name: c}
`, Sources(GatusRef{Source: "gatus", EndpointKey: "k"}, DockerRef{Source: "docker", ContainerName: "c"})},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			cfg, err := Parse(bindingDocument(test.services))
			if err != nil {
				t.Fatal(err)
			}
			got := cfg.Services[len(cfg.Services)-1].Sources
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("bindings %+v, want %+v", got, test.want)
			}
		})
	}
}

// TestBindingErrorsKeepTextAndOrder pins the operator-facing errors: the line
// of the document, the position without the rejected key, and the kind order.
func TestBindingErrorsKeepTextAndOrder(t *testing.T) {
	service := "  - id: b\n    display_name: B\n    sources:\n"
	const parse = ".: yaml parse error: yaml: unmarshal errors:\n  "
	tests := map[string]struct{ bindings, want string }{
		"unknown key": {"      gatus:\n        source: gatus\n        endpoint_key: k\n        extra: 1\n",
			parse + "line 16: unknown key in services[0].sources.gatus; permitted keys: source, endpoint_key"},
		"unknown kind": {"      nope: {source: gatus}\n",
			parse + "line 13: unknown key in services[0].sources; permitted keys: gatus, docker, loki, healthchecks, beszel, ntfy, prometheus, alertmanager, metrics, kubernetes, proxmox, proxmox_backup, opnsense, adguard_home, home_assistant, tailscale, unifi, opensearch, uptime_kuma, scrutiny, grafana, gotify"},
		"unknown kind without a binding": {"      nope:\n",
			parse + "line 13: unknown key in services[0].sources; permitted keys: gatus, docker, loki, healthchecks, beszel, ntfy, prometheus, alertmanager, metrics, kubernetes, proxmox, proxmox_backup, opnsense, adguard_home, home_assistant, tailscale, unifi, opensearch, uptime_kuma, scrutiny, grafana, gotify"},
		"padded kind": {"      ' gatus': {source: gatus, endpoint_key: k}\n",
			parse + "line 13: unknown key in services[0].sources; permitted keys: gatus, docker, loki, healthchecks, beszel, ntfy, prometheus, alertmanager, metrics, kubernetes, proxmox, proxmox_backup, opnsense, adguard_home, home_assistant, tailscale, unifi, opensearch, uptime_kuma, scrutiny, grafana, gotify"},
		"duplicate kind": {"      gatus: {source: gatus, endpoint_key: k}\n      gatus: {source: gatus, endpoint_key: z}\n",
			parse + "line 14: mapping key \"gatus\" already defined at line 13"},
		"list": {"      - gatus\n",
			parse + "line 13: cannot unmarshal !!seq into config.fileServiceSources"},
		"scalar": {"      gatus: misplaced-secret\n",
			parse + "line 13: cannot unmarshal !!value [REDACTED] into config.fileGatusRef"},
		"kind order": {"      ntfy: {source: ntfy, topic: '!'}\n      beszel: {source: beszel}\n      gatus: {source: gatus}\n",
			"services[0].sources.gatus.endpoint_key: required; services[0].sources.beszel.system_name: required; " +
				"services[0].sources.ntfy.topic: must match " + topicRe.String()},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(bindingDocument(service + test.bindings))
			if err == nil {
				t.Fatal("expected an error")
			}
			if err.Error() != test.want {
				t.Fatalf("error\n%s\nwant\n%s", err, test.want)
			}
		})
	}
}

// TestUnknownSourceKindListsRegisteredKinds proves that the message names the
// registered kinds in rank order.
func TestUnknownSourceKindListsRegisteredKinds(t *testing.T) {
	_, err := Parse([]byte("version: 1\nsources:\n  x: {kind: prom, base_url: \"http://127.0.0.1:9\"}\n"))
	want := "sources.x.kind: must be " + orList(BindingKinds())
	if err == nil || err.Error() != want {
		t.Fatalf("error %v, want %s", err, want)
	}
	if first := "sources.x.kind: must be gatus, docker, loki, healthchecks, beszel, "; !strings.HasPrefix(want, first) {
		t.Fatalf("kind order %s", want)
	}
	if got := orList([]string{"gatus", "docker", "ntfy"}); got != "gatus, docker, or ntfy" {
		t.Fatalf("list %q", got)
	}
}

// TestBindingCodecRejectsDuplicateKind proves that a second registration of
// one kind panics, so two codecs cannot disagree.
func TestBindingCodecRejectsDuplicateKind(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic on a duplicate registration")
		}
	}()
	registerBindingCodec(BindingCodecFor("gatus"))
}
