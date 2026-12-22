package tailscale

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

func testClient(t *testing.T, handler http.HandlerFunc) (*Client, *evidence.Item) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	httpClient := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := httpClient.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	return &Client{
		HTTP:     httpClient,
		DestName: "upstream",
		Headers:  map[string]string{"Authorization": "Bearer " + strings.Repeat("ts", 6)},
		Redact:   engine,
		Now:      func() time.Time { return now },
		MaxItems: 200,
	}, nil
}

func testDeviceJSON(nodeID, name, hostname, user string, connected *bool, lastSeen, expires string, expiryDisabled, authorized bool) string {
	connectedText := "null"
	if connected != nil {
		connectedText = fmt.Sprintf("%t", *connected)
	}
	lastSeenText := ""
	if lastSeen != "" {
		lastSeenText = `,"lastSeen":"` + lastSeen + `"`
	}
	expiresText := ""
	if expires != "" {
		expiresText = `,"expires":"` + expires + `"`
	}
	return fmt.Sprintf(`{"id":"92960230385","nodeId":%q,"name":%q,"hostname":%q,"user":%q,`+
		`"addresses":["198.51.100.103"],"tags":["tag:server"],"machineKey":"mkey:secret",`+
		`"nodeKey":"nodekey:secret","distro":{"name":"debian","version":"13","codeName":"trixie"},`+
		`"clientConnectivity":{"endpoints":["203.0.113.7:41641"],"latency":{"Paris":{"latencyMs":12.5}}},`+
		`"connectedToControl":%s%s%s,"keyExpiryDisabled":%t,"authorized":%t,"updateAvailable":false,`+
		`"isExternal":false,"os":"linux"}`,
		nodeID, name, hostname, user, connectedText, lastSeenText, expiresText, expiryDisabled, authorized)
}

func devicesBody(records ...string) string {
	return `{"devices":[` + strings.Join(records, ",") + `]}`
}

func byNodeID(items []evidence.Item, object string) map[string]evidence.Item {
	out := map[string]evidence.Item{}
	for _, item := range items {
		if id, _ := item.Attributes["device"].(string); id != "" {
			out[id] = item
		}
	}
	return out
}

func TestSnapshotReadsDevicesAndDropsIdentity(t *testing.T) {
	connected := true
	disconnected := false
	var requests int
	var path, rawQuery, auth string
	body := devicesBody(
		// Online device: connected, and lastSeen is absent. The upstream client
		// says that lastSeen is nil while connectedToControl is true.
		testDeviceJSON("nmedia0001CNTRL", "media.tail.example.ts.net", "media", "owner@example.com",
			&connected, "", "2027-01-01T00:00:00Z", false, true),
		// Offline device: disconnected with an old lastSeen. lastSeen is not a state.
		testDeviceJSON("noffline002CNTRL", "nas.tail.example.ts.net", "nas", "owner@example.com",
			&disconnected, "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", false, true),
		// Contradiction: connected with an old lastSeen. This is unknown.
		testDeviceJSON("nconflict03CNTRL", "stale.tail.example.ts.net", "stale", "owner@example.com",
			&connected, "2026-12-01T00:00:00Z", "2026-01-01T00:00:00Z", false, true),
		// Incomplete expiry and missing connectivity.
		testDeviceJSON("nincomplete4CNTRL", "incomplete.tail.example.ts.net", "incomplete", "owner@example.com",
			nil, "", "", false, false),
	)
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		path, rawQuery, auth = r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		if r.Method != http.MethodGet {
			t.Errorf("method %s", r.Method)
		}
		_, _ = w.Write([]byte(body))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{
		Tailnet: "-",
		Devices: []string{"nmedia0001CNTRL", "noffline002CNTRL", "nconflict03CNTRL", "nincomplete4CNTRL"},
	}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || path != "/tailnet/-/devices" || rawQuery != "" {
		t.Fatalf("requests=%d path=%q query=%q", requests, path, rawQuery)
	}
	if auth != "Bearer "+strings.Repeat("ts", 6) {
		t.Fatalf("authorization header %q", auth)
	}
	if len(result.Items) != 4 || result.Truncated || result.MissingExpected || result.Discarded != 0 {
		t.Fatalf("result %+v", result)
	}
	var serialized strings.Builder
	for _, item := range result.Items {
		data, _ := json.Marshal(item)
		serialized.Write(data)
		if item.Kind != evidence.KindResourceState {
			t.Fatalf("kind %s", item.Kind)
		}
	}
	all := serialized.String()
	for _, forbidden := range []string{
		"media.tail.example.ts.net", "owner@example.com", "198.51.100.103", "tag:server",
		"mkey:secret", "nodekey:secret", "debian", "203.0.113.7", "92960230385",
	} {
		if strings.Contains(all, forbidden) {
			t.Fatalf("evidence contains %q: %s", forbidden, all)
		}
	}
	items := byNodeID(result.Items, "device")
	media := items["nmedia0001CNTRL"]
	if media.Severity != evidence.SeverityInfo || media.Attributes["state"] != "control_connected" {
		t.Fatalf("online item %+v", media.Attributes)
	}
	if _, ok := media.Attributes["last_seen"]; ok {
		t.Fatalf("absent lastSeen must stay absent: %+v", media.Attributes)
	}
	offline := items["noffline002CNTRL"]
	if offline.Severity != evidence.SeverityError || offline.Attributes["state"] != "control_disconnected" {
		t.Fatalf("offline item %+v", offline.Attributes)
	}
	if offline.Attributes["last_seen"] != "2026-12-01T00:00:00Z" {
		t.Fatalf("last_seen attribute %+v", offline.Attributes["last_seen"])
	}
	conflict := items["nconflict03CNTRL"]
	if conflict.Severity != evidence.SeverityWarning || conflict.Attributes["state"] != "unknown" {
		t.Fatalf("conflict item %+v", conflict.Attributes)
	}
	if conflict.Attributes["last_seen_conflict"] != true || conflict.Attributes["key_expiry"] != "expired" {
		t.Fatalf("conflict attributes %+v", conflict.Attributes)
	}
	incomplete := items["nincomplete4CNTRL"]
	if incomplete.Attributes["state"] != "unknown" || incomplete.Attributes["key_expiry"] != "unknown" {
		t.Fatalf("incomplete attributes %+v", incomplete.Attributes)
	}
	if incomplete.Severity != evidence.SeverityWarning {
		t.Fatalf("incomplete severity %s", incomplete.Severity)
	}
}

func TestSnapshotExpiryAndMissingDevice(t *testing.T) {
	connected := true
	body := devicesBody(
		testDeviceJSON("nexpired001CNTRL", "n", "h", "u@example.com", &connected, "", "2026-01-01T00:00:00Z", false, true),
		testDeviceJSON("ndisabled2CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", true, true),
		testDeviceJSON("nfuture003CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true),
	)
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{
		Tailnet: "-",
		Devices: []string{"nexpired001CNTRL", "ndisabled2CNTRL", "nfuture003CNTRL", "nabsent0004CNTRL"},
	}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 4 || !result.MissingExpected {
		t.Fatalf("result %+v", result)
	}
	items := byNodeID(result.Items, "device")
	expired := items["nexpired001CNTRL"]
	if expired.Severity != evidence.SeverityWarning || expired.Attributes["key_expiry"] != "expired" {
		t.Fatalf("expired %+v", expired.Attributes)
	}
	disabled := items["ndisabled2CNTRL"]
	if disabled.Severity != evidence.SeverityInfo || disabled.Attributes["key_expiry"] != "disabled" {
		t.Fatalf("disabled %+v", disabled.Attributes)
	}
	future := items["nfuture003CNTRL"]
	if future.Severity != evidence.SeverityInfo || future.Attributes["key_expiry"] != "future" {
		t.Fatalf("future %+v", future.Attributes)
	}
	if _, ok := future.Attributes["expires_in_seconds"]; !ok {
		t.Fatalf("future expiry needs remaining seconds: %+v", future.Attributes)
	}
	absent := items["nabsent0004CNTRL"]
	if absent.Freshness != evidence.FreshnessMissing || absent.Attributes["state"] != "missing" {
		t.Fatalf("absent %+v", absent)
	}
}

func TestSnapshotBoundsRecordsAndReportsTruncation(t *testing.T) {
	connected := true
	body := devicesBody(
		testDeviceJSON("ndevice001CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true),
		testDeviceJSON("ndevice002CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true),
		testDeviceJSON("ndevice003CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true),
	)
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{
		Tailnet: "-",
		Devices: []string{"ndevice001CNTRL", "ndevice002CNTRL"},
	}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated || result.MissingExpected {
		t.Fatalf("bounded result %+v", result)
	}
	client.MaxItems = 2
	result, err = (&Client{HTTP: client.HTTP, DestName: client.DestName, Now: client.Now, MaxItems: 2}).Snapshot(context.Background(), "media", Binding{
		Tailnet: "-",
		Devices: []string{"ndevice001CNTRL", "ndevice002CNTRL", "ndevice003CNTRL"},
	}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("record bound result %+v", result)
	}
}

func TestSnapshotRejectsNullList(t *testing.T) {
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"devices":null}`))
	})
	if _, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"ndevice001CNTRL"}}, 200); err == nil {
		t.Fatal("null device list is not an empty tailnet")
	}
}

func TestSnapshotDiscardsInvalidRecord(t *testing.T) {
	connected := true
	body := devicesBody(
		testDeviceJSON("ndevice001CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true),
		`{"nodeId":"ninvalid02CNTRL","connectedToControl":"yes"}`,
	)
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"ndevice001CNTRL"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Discarded != 1 || !result.Partial {
		t.Fatalf("partial result %+v", result)
	}
}
