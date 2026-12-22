package mcpserver

import (
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/tailscale"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

func init() {
	registerConformanceCase(conformanceCase{
		Kind: tailscale.Kind,
		Binding: func(source string) config.Binding {
			return config.TailscaleRef{
				Source:  source,
				Tailnet: "-",
				Devices: []string{"nmedia0001CNTRL"},
			}
		},
		Path:                 "/tailnet/-/devices",
		Fixture:              conformanceFixture("tailscale/devices-client-v2.13.0.json"),
		RequestsPerRead:      1,
		NoTextReason:         "the adapter emits closed state words, closed key-expiry words, and parsed timestamps only; it drops names, addresses, user, tags, keys, endpoints, and distro",
		CollectionTimeReason: "the device list is a current snapshot with no collection time; observed_at is the read time",
		WrongTypes:           `{"devices":[{"nodeId":"nmedia0001CNTRL","connectedToControl":"yes"}]}`,
		Partial: `{"devices":[{"nodeId":"nmedia0001CNTRL","connectedToControl":true,"authorized":true,"expires":"2027-01-15T10:00:00Z"},` +
			`{"nodeId":"ninvalid02CNTRL","connectedToControl":"yes"}]}`,
		ManyReason:          "the binding names one device, so the snapshot has at most one device item",
		ErrorBodyReason:     "Tailscale reports a failed call with a non-200 status; a 200 body without the devices member is a decode error",
		PaginationReason:    "the Tailscale devices route has no pagination parameters; the adapter sends one GET",
		NoSourceCacheReason: "the device list holds the personal data of the whole tailnet, so the adapter sends each read with the source cache disabled",
		E2E:                 "TestStdioTailscaleEvidence",
	})
}
