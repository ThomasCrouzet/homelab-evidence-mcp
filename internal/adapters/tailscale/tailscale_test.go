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
	// The records hold fixed dates, so the clock is also fixed.
	clock := func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) }
	httpClient := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: clock})
	if err := httpClient.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		HTTP:     httpClient,
		DestName: "upstream",
		Headers:  map[string]string{"Authorization": "Bearer " + strings.Repeat("ts", 6)},
		Redact:   engine,
		Now:      clock,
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
			&disconnected, "2026-12-01T00:00:00.434Z", "2027-01-01T00:00:00.434Z", false, true),
		// Connected with an old lastSeen, as in the vendor example. The stated
		// connection stays a fact, and lastSeen stays beside it.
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
	if offline.Attributes["last_seen"] != "2026-12-01T00:00:00.434Z" || offline.Attributes["expires_at"] != "2027-01-01T00:00:00.434Z" {
		t.Fatalf("the times must keep the source precision: %+v", offline.Attributes)
	}
	conflict := items["nconflict03CNTRL"]
	if conflict.Severity != evidence.SeverityWarning || conflict.Attributes["state"] != "control_connected" {
		t.Fatalf("conflict item %+v", conflict.Attributes)
	}
	if conflict.Attributes["last_seen"] != "2026-12-01T00:00:00Z" || conflict.Attributes["key_expiry"] != "expired" {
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

// A bound that cuts a snapshot keeps the failed device and drops a healthy one.
func TestSnapshotBoundKeepsAFailedDevice(t *testing.T) {
	connected := true
	disconnected := false
	body := devicesBody(
		testDeviceJSON("nhealthy01CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true),
		testDeviceJSON("nhealthy02CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true),
		testDeviceJSON("noffline03CNTRL", "n", "h", "u@example.com", &disconnected, "", "2027-01-01T00:00:00Z", false, true),
	)
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	client.MaxItems = 2
	result, err := client.Snapshot(context.Background(), "tailnet", Binding{
		Tailnet: "example.ts.net",
		Devices: []string{"nhealthy01CNTRL", "nhealthy02CNTRL", "noffline03CNTRL"},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	items := byNodeID(result.Items, "device")
	if offline, ok := items["noffline03CNTRL"]; !ok || offline.Severity != evidence.SeverityError {
		t.Fatalf("the bound cut the failed device: %+v", result.Items)
	}
	if healthy, ok := items["nhealthy01CNTRL"]; !ok || healthy.Severity != evidence.SeverityInfo {
		t.Fatalf("the bound cut the first healthy device: %+v", result.Items)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("items=%d truncated=%t", len(result.Items), result.Truncated)
	}
	if result.Items[0].Attributes["device"] != "nhealthy01CNTRL" {
		t.Fatalf("the kept items lost the published order: %+v", result.Items)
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
	for _, test := range []struct {
		name      string
		devices   []string
		limit     int
		items     int
		truncated bool
		missing   bool
	}{
		{"last record with a small bound", []string{"ndevice003CNTRL"}, 1, 1, false, false},
		{"absent device with a small bound", []string{"nabsent0004CNTRL"}, 1, 1, false, true},
		{"items at the bound", []string{"ndevice001CNTRL", "ndevice003CNTRL"}, 2, 2, false, false},
		{"items above the bound", []string{"ndevice001CNTRL", "ndevice002CNTRL", "ndevice003CNTRL"}, 2, 2, true, false},
	} {
		client.MaxItems = test.limit
		result, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: test.devices}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != test.items || result.Truncated != test.truncated || result.MissingExpected != test.missing {
			t.Fatalf("%s: %d items, truncated=%t, missing=%t", test.name, len(result.Items), result.Truncated, result.MissingExpected)
		}
	}
}

// A record that does not decode can be the configured device, so the list
// cannot prove that the device is absent.
func TestSnapshotInvalidRecordDoesNotProveAbsence(t *testing.T) {
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(devicesBody(`{"nodeId":"ndevice001CNTRL","connectedToControl":"yes"}`)))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"ndevice001CNTRL"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if result.MissingExpected || len(result.Items) != 0 || result.Discarded != 1 {
		t.Fatalf("an unreadable device is not an absent device: %+v", result)
	}
}

// A zero time is not a date, so it is not an expired key.
func TestSnapshotZeroTimesAreUnknown(t *testing.T) {
	connected := true
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(devicesBody(testDeviceJSON("ndevice001CNTRL", "n", "h", "u@example.com", &connected, "0001-01-01T00:00:00Z", "0001-01-01T00:00:00Z", false, true))))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"ndevice001CNTRL"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	attrs := result.Items[0].Attributes
	if attrs["key_expiry"] != "unknown" || attrs["last_seen"] != nil || attrs["expires_at"] != nil {
		t.Fatalf("a zero time became a date: %+v", attrs)
	}
}

// A binding can name one device with its two identifiers.
func TestSnapshotMatchesBothIdentifiers(t *testing.T) {
	connected := true
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(devicesBody(testDeviceJSON("ndevice001CNTRL", "n", "h", "u@example.com", &connected, "", "2027-01-01T00:00:00Z", false, true))))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"ndevice001CNTRL", "92960230385"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if result.MissingExpected || len(result.Items) != 2 {
		t.Fatalf("a present device is reported absent: %+v", result)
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

func TestSnapshotErrorHidesTheResponseBody(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"owner@example.com cannot read the tailnet"}`))
		})
		_, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"ndevice001CNTRL"}}, 200)
		if err == nil || strings.Contains(err.Error(), "owner@example.com") {
			t.Fatalf("HTTP %d gives the error %v", status, err)
		}
	}
}

// TestSnapshotRejectsMissingOrWrongDeviceList checks that a missing member, a
// null member, and a wrong type are errors and not an empty tailnet.
func TestSnapshotRejectsMissingOrWrongDeviceList(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"devices":null}`,
		`{"devices":{}}`,
		`{"devices":"ndevice001CNTRL"}`,
		`{"devices":42}`,
	} {
		client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		})
		if _, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"ndevice001CNTRL"}}, 200); err == nil {
			t.Fatalf("body %s gives no error", body)
		}
	}
}

// TestSnapshotZonelessTimesAreInvalid checks that a timestamp without a zone is
// not read as a date, and that the invalid flag stays explicit.
func TestSnapshotZonelessTimesAreInvalid(t *testing.T) {
	connected := true
	body := devicesBody(testDeviceJSON("nzoneless1CNTRL", "n", "h", "u@example.com", &connected,
		"2026-12-01T00:00:00", "2027-01-01T00:00:00", false, true))
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	result, err := client.Snapshot(context.Background(), "media", Binding{Tailnet: "-", Devices: []string{"nzoneless1CNTRL"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(result.Items))
	}
	item := result.Items[0]
	if _, ok := item.Attributes["last_seen"]; ok {
		t.Fatalf("a zoneless lastSeen reached the item: %+v", item.Attributes)
	}
	if item.Attributes["last_seen_invalid"] != true || item.Attributes["expires_invalid"] != true {
		t.Fatalf("zoneless times are not flagged invalid: %+v", item.Attributes)
	}
	if _, ok := item.Attributes["expires_at"]; ok {
		t.Fatalf("a zoneless expiry reached the item: %+v", item.Attributes)
	}
	if item.Attributes["key_expiry"] != "unknown" {
		t.Fatalf("key_expiry = %v, want unknown", item.Attributes["key_expiry"])
	}
}
