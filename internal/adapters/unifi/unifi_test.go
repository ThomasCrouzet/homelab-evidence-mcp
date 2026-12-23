package unifi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

const (
	testSiteID = "11111111-1111-4111-8111-111111111111"
	testDev1   = "22222222-2222-4222-8222-222222222221"
	testDev2   = "22222222-2222-4222-8222-222222222222"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "unifi", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func newTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	httpClient := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := httpClient.RegisterDestination("unifi", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 10, 1, 0, 0, time.UTC)
	return &Client{
		HTTP:     httpClient,
		DestName: "unifi",
		Redact:   engine,
		Now:      func() time.Time { return now },
		MaxItems: 200,
		MaxPages: 10,
	}, &requests, &mu
}

func writeFixtureRoutes(w http.ResponseWriter, r *http.Request, t *testing.T) bool {
	switch {
	case r.URL.Path == InfoPath:
		_, _ = w.Write([]byte(fixture(t, "info-11.1.61.json")))
	case r.URL.Path == SitesPath:
		_, _ = w.Write([]byte(fixture(t, "sites-11.1.61.json")))
	case r.URL.Path == DevicesPath(testSiteID):
		if r.URL.Query().Get("offset") == "1" {
			_, _ = w.Write([]byte(fixture(t, "devices-page2-11.1.61.json")))
		} else {
			_, _ = w.Write([]byte(fixture(t, "devices-page1-11.1.61.json")))
		}
	case strings.HasSuffix(r.URL.Path, "/statistics/latest"):
		_, _ = w.Write([]byte(fixture(t, "stats-11.1.61.json")))
	case r.URL.Path == ClientsPath(testSiteID):
		_, _ = w.Write([]byte(fixture(t, "clients-11.1.61.json")))
	default:
		return false
	}
	return true
}

func TestUnifiSnapshotUsesHeartbeatAndDropsIdentifiers(t *testing.T) {
	client, requests, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !writeFixtureRoutes(w, r, t) {
			http.NotFound(w, r)
		}
	})
	result, err := client.Snapshot(context.Background(), "edge", Binding{
		Site: "example.internal", Devices: []string{"ap.example.invalid"},
	}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 {
		t.Fatalf("items %+v", result.Items)
	}
	item := result.Items[0]
	if item.SourceID == "" || strings.Contains(item.SourceID, testDev2) {
		t.Fatalf("source id %q", item.SourceID)
	}
	if item.Attributes["state"] != "online" || item.Severity != "info" {
		t.Fatalf("attributes %+v severity %q", item.Attributes, item.Severity)
	}
	if item.Attributes["heartbeat_age_seconds"] != int64(60) || item.Attributes["heartbeat_status"] != "fresh" {
		t.Fatalf("heartbeat attributes %+v", item.Attributes)
	}
	if !item.ObservedAt.Equal(client.Now()) || item.Attributes["source_time_known"] != false ||
		item.Attributes["last_heartbeat"] != "2026-12-20T10:00:00Z" {
		t.Fatalf("observed_at %v attrs %+v", item.ObservedAt, item.Attributes)
	}
	if item.Attributes["firmware_version"] != "version-2-last" || item.Attributes["application_version"] != "11.1.61" {
		t.Fatalf("versions %+v", item.Attributes)
	}
	encoded, _ := json.Marshal(result.Items)
	for _, forbidden := range []string{"ap.example.invalid", testDev2, "02:00:00:00:00:02", "192.0.2.12", "U6-LR"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("evidence shows %q: %s", forbidden, encoded)
		}
	}
	if len(*requests) != 5 {
		t.Fatalf("requests %v", *requests)
	}
	for _, request := range *requests {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("non-GET request %s", request)
		}
	}
}

func TestUnifiStatesHeartbeatStaleAndUnknown(t *testing.T) {
	states := fixture(t, "devices-states-11.1.61.json")
	onlineStats := fixture(t, "stats-11.1.61.json")
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == InfoPath:
			_, _ = w.Write([]byte(fixture(t, "info-11.1.61.json")))
		case r.URL.Path == SitesPath:
			_, _ = w.Write([]byte(fixture(t, "sites-11.1.61.json")))
		case r.URL.Path == DevicesPath(testSiteID):
			_, _ = w.Write([]byte(states))
		case strings.HasSuffix(r.URL.Path, "/statistics/latest"):
			if strings.Contains(r.URL.Path, "000000000002") {
				_, _ = w.Write([]byte(`{"interfaces":{"radios":[]},"lastHeartbeatAt":"2026-12-20T09:00:00.000Z","nextHeartbeatAt":"2026-12-20T09:05:00.000Z"}`))
				return
			}
			_, _ = w.Write([]byte(onlineStats))
		default:
			http.NotFound(w, r)
		}
	})
	devices := []string{
		"state-online.example.invalid", "state-offline.example.invalid",
		"state-pending.example.invalid", "state-updating.example.invalid",
		"state-ready.example.invalid", "state-adopting.example.invalid",
		"state-deleting.example.invalid", "state-interrupted.example.invalid",
		"state-isolated.example.invalid", "state-topology.example.invalid",
		"state-unknown.example.invalid",
	}
	result, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: devices}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != len(devices) {
		t.Fatalf("items %d", len(result.Items))
	}
	want := []string{
		"online", "offline", "pending_adoption",
		"updating", "getting_ready", "adopting",
		"deleting", "connection_interrupted",
		"isolated", "u5g_incorrect_topology",
		"unknown",
	}
	for index := range devices {
		state, _ := result.Items[index].Attributes["state"].(string)
		if state != want[index] {
			t.Fatalf("%s state %q want %q", devices[index], state, want[index])
		}
	}
	if result.Items[0].Severity != "info" {
		t.Fatalf("fresh online severity %q", result.Items[0].Severity)
	}
	for name, stats := range map[string]string{
		"stale":   `{"interfaces":{},"lastHeartbeatAt":"2026-12-20T09:00:00.000Z","nextHeartbeatAt":"2026-12-20T09:05:00.000Z"}`,
		"unknown": `{"interfaces":{}}`,
	} {
		onlineStats = stats
		online, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: devices[:1]}, 200)
		if err != nil || len(online.Items) != 1 {
			t.Fatalf("online result %+v, error %v", online, err)
		}
		if online.Items[0].Severity != "unknown" || online.Items[0].Attributes["heartbeat_status"] != name {
			t.Fatalf("online device with a %s heartbeat looks healthy: %+v", name, online.Items[0])
		}
	}
	if result.Items[1].Severity != "error" {
		t.Fatalf("offline severity %q", result.Items[1].Severity)
	}
	if result.Items[10].Severity != "unknown" {
		t.Fatalf("unknown severity %q", result.Items[10].Severity)
	}
}

func TestUnifiMissingSiteAndDeviceAreExplicit(t *testing.T) {
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == InfoPath {
			_, _ = w.Write([]byte(fixture(t, "info-11.1.61.json")))
			return
		}
		if r.URL.Path == SitesPath {
			_, _ = w.Write([]byte(fixture(t, "sites-11.1.61.json")))
			return
		}
		if r.URL.Path == DevicesPath(testSiteID) {
			_, _ = w.Write([]byte(strings.Replace(fixture(t, "devices-page1-11.1.61.json"), `"totalCount":2`, `"totalCount":1`, 1)))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/statistics/latest") {
			_, _ = w.Write([]byte(fixture(t, "stats-11.1.61.json")))
			return
		}
		http.NotFound(w, r)
	})
	siteResult, err := client.Snapshot(context.Background(), "edge", Binding{Site: "absent.example.invalid", Devices: []string{"ap.example.invalid"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !siteResult.MissingExpected || len(siteResult.Items) != 1 || siteResult.Items[0].Attributes["found"] != false {
		t.Fatalf("missing site result %+v", siteResult)
	}
	if !strings.Contains(siteResult.Items[0].Summary, "site absent") {
		t.Fatalf("missing site summary %q", siteResult.Items[0].Summary)
	}
	deviceResult, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"absent.example.invalid"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !deviceResult.MissingExpected || len(deviceResult.Items) != 1 || deviceResult.Items[0].Attributes["found"] != false {
		t.Fatalf("missing device result %+v", deviceResult)
	}
}

// A bound that cuts the selection keeps an offline device and drops an online one.
func TestUnifiBoundKeepsAnOfflineDevice(t *testing.T) {
	page := `{"offset":0,"limit":2,"count":2,"totalCount":2,"data":[
		{"id":"` + testDev1 + `","name":"ap1","model":"U7","macAddress":"00:11:22:33:44:01","ipAddress":"192.0.2.10",
		 "state":"ONLINE","firmwareVersion":"7.0.1","firmwareUpdatable":false,"supported":true,"features":[],"interfaces":[]},
		{"id":"` + testDev2 + `","name":"ap2","model":"U7","macAddress":"00:11:22:33:44:02","ipAddress":"192.0.2.11",
		 "state":"OFFLINE","firmwareVersion":"7.0.1","firmwareUpdatable":false,"supported":true,"features":[],"interfaces":[]}]}`
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == DevicesPath(testSiteID) {
			_, _ = w.Write([]byte(page))
			return
		}
		if !writeFixtureRoutes(w, r, t) {
			http.NotFound(w, r)
		}
	})
	result, err := client.Snapshot(context.Background(), "edge", Binding{
		Site: "example.internal", Devices: []string{"ap1", "ap2"},
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.Truncated {
		t.Fatalf("items=%d truncated=%t omitted=%d", len(result.Items), result.Truncated, result.Omitted)
	}
	item := result.Items[0]
	if item.Attributes["state"] != "offline" || item.Severity != evidence.SeverityError {
		t.Fatalf("the bound cut the offline device: %+v", item)
	}
}

func TestUnifiBoundPagesDevicesAndRequests(t *testing.T) {
	pages := 0
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case InfoPath:
			_, _ = w.Write([]byte(fixture(t, "info-11.1.61.json")))
		case SitesPath:
			_, _ = w.Write([]byte(fixture(t, "sites-11.1.61.json")))
		case DevicesPath(testSiteID):
			pages++
			offset := r.URL.Query().Get("offset")
			if pages == 1 {
				_, _ = w.Write([]byte(`{"count":1,"data":[` + deviceJSON("dev1", "dev1.example.invalid", "ONLINE") + `],"limit":200,"offset":0,"totalCount":3}`))
				return
			}
			if offset == "1" {
				_, _ = w.Write([]byte(`{"count":1,"data":[` + deviceJSON("dev2", "dev2.example.invalid", "ONLINE") + `],"limit":200,"offset":1,"totalCount":3}`))
				return
			}
			_, _ = w.Write([]byte(`{"count":1,"data":[` + deviceJSON("dev3", "dev3.example.invalid", "ONLINE") + `],"limit":200,"offset":2,"totalCount":3}`))
		default:
			if strings.HasSuffix(r.URL.Path, "/statistics/latest") {
				_, _ = w.Write([]byte(fixture(t, "stats-11.1.61.json")))
				return
			}
			http.NotFound(w, r)
		}
	})
	client.MaxPages = 2
	result, err := client.Snapshot(context.Background(), "edge", Binding{
		Site: "example.internal", Devices: []string{"dev1.example.invalid", "dev2.example.invalid", "dev3.example.invalid"},
	}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || result.MissingExpected || len(result.Items) != 2 {
		t.Fatalf("page bound result truncated=%v missing=%v items=%d", result.Truncated, result.MissingExpected, len(result.Items))
	}
	client.MaxPages = 3
	pages = 0
	result, err = client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"dev3.example.invalid"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if result.Truncated || len(result.Items) != 1 {
		t.Fatalf("one above page bound result %+v", result)
	}

	client.MaxPages = 10
	client.MaxItems = 1
	result, err = client.Snapshot(context.Background(), "edge", Binding{
		Site: "example.internal", Devices: []string{"ap.example.invalid", "switch.example.invalid"},
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || len(result.Items) != 1 || result.Omitted != 1 {
		t.Fatalf("device bound result %+v", result)
	}

	client.MaxItems = 200
	client.MaxRequests = 2
	if _, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"ap.example.invalid"}}, 200); err == nil || ErrorReason(err) != "request_budget_exceeded" {
		t.Fatalf("request bound error %v", err)
	}
}

func deviceJSON(id, name, state string) string {
	body := map[string]any{
		"id": id, "name": name, "model": "U6-LR", "macAddress": "02:00:00:00:00:03",
		"ipAddress": "192.0.2.40", "state": state, "firmwareVersion": "9.1.0",
		"firmwareUpdatable": false, "supported": true,
		"features": []string{"accessPoint"}, "interfaces": []string{"radios"},
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

func TestUnifiPartialPointersAndClientsCountOnly(t *testing.T) {
	client, requests, mu := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == InfoPath:
			_, _ = w.Write([]byte(fixture(t, "info-11.1.61.json")))
		case r.URL.Path == SitesPath:
			_, _ = w.Write([]byte(fixture(t, "sites-11.1.61.json")))
		case r.URL.Path == DevicesPath(testSiteID):
			_, _ = w.Write([]byte(`{"count":1,"data":[` + deviceJSON(testDev2, "ap.example.invalid", "ONLINE") + `],"limit":200,"offset":0,"totalCount":1}`))
		case r.URL.Path == ClientsPath(testSiteID):
			if r.URL.Query().Get("limit") != "0" {
				t.Errorf("client limit query %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"count":0,"data":[],"limit":0,"offset":0,"totalCount":7}`))
		case strings.HasSuffix(r.URL.Path, "/statistics/latest"):
			_, _ = w.Write([]byte(fixture(t, "stats-11.1.61.json")))
		default:
			http.NotFound(w, r)
		}
	})
	result, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"ap.example.invalid"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	for _, request := range *requests {
		if strings.Contains(request, "/clients") {
			mu.Unlock()
			t.Fatalf("client count opt-out still read clients: %v", *requests)
		}
	}
	mu.Unlock()
	if len(result.Items) != 1 {
		t.Fatalf("opt-out items %d", len(result.Items))
	}
	result, err = client.Snapshot(context.Background(), "edge", Binding{
		Site: "example.internal", Devices: []string{"ap.example.invalid"}, ClientCount: true,
	}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("client count items %d", len(result.Items))
	}
	count := result.Items[1]
	if count.Attributes["client_count"] != int64(7) || count.Attributes["state"] != "count" {
		t.Fatalf("client count attributes %+v", count.Attributes)
	}
	encoded, _ := json.Marshal(result.Items)
	if strings.Contains(string(encoded), "client_name") || strings.Contains(string(encoded), "aa:bb:") {
		t.Fatalf("client evidence %s", encoded)
	}
}

func TestUnifiStatsFailureKeepsDevicePartial(t *testing.T) {
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == InfoPath:
			_, _ = w.Write([]byte(fixture(t, "info-11.1.61.json")))
		case r.URL.Path == SitesPath:
			_, _ = w.Write([]byte(fixture(t, "sites-11.1.61.json")))
		case r.URL.Path == DevicesPath(testSiteID):
			_, _ = w.Write([]byte(fixture(t, "devices-page2-11.1.61.json")))
		case strings.HasSuffix(r.URL.Path, "/statistics/latest"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"token ` + strings.Repeat("x", 8) + `"}`))
		default:
			http.NotFound(w, r)
		}
	})
	result, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"ap.example.invalid"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || len(result.Items) != 1 {
		t.Fatalf("partial result %+v", result)
	}
	item := result.Items[0]
	if item.Severity != "unknown" || item.Attributes["heartbeat_status"] != "unknown" {
		t.Fatalf("device item %+v", item)
	}
}

func TestUnifiForbiddenRouteKeepsTheOtherEvidence(t *testing.T) {
	forbidden := ""
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == forbidden:
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == DevicesPath(testSiteID):
			_, _ = w.Write([]byte(`{"count":2,"data":[` + deviceJSON(testDev1, "one.example.invalid", "OFFLINE") + `,` +
				deviceJSON(testDev2, "two.example.invalid", "OFFLINE") + `],"limit":200,"offset":0,"totalCount":2}`))
		case !writeFixtureRoutes(w, r, t):
			http.NotFound(w, r)
		}
	})
	binding := Binding{Site: "example.internal", Devices: []string{"one.example.invalid", "two.example.invalid"}, ClientCount: true}
	for _, route := range []string{InfoPath, StatisticsPath(testSiteID, testDev1), ClientsPath(testSiteID)} {
		forbidden = route
		result, err := client.Snapshot(context.Background(), "edge", binding, 200)
		if err != nil {
			t.Errorf("%s: error %v", route, err)
			continue
		}
		offline := 0
		for _, item := range result.Items {
			if item.Attributes["state"] == "offline" {
				offline++
			}
		}
		if !result.Partial || offline != 2 {
			t.Errorf("%s: partial=%v, offline devices=%d, want true and 2", route, result.Partial, offline)
		}
	}
}

// A device that an incomplete or partly invalid list does not hold is unknown,
// not missing.
func TestUnifiIncompleteListGivesNoMissingItem(t *testing.T) {
	for name, page := range map[string]string{
		"invalid record":     `{"count":2,"data":[` + deviceJSON(testDev1, "one.example.invalid", "ONLINE") + `,{"id":"x"}],"limit":200,"offset":0,"totalCount":2}`,
		"inconsistent count": `{"count":5,"data":[` + deviceJSON(testDev1, "one.example.invalid", "ONLINE") + `],"limit":200,"offset":0,"totalCount":1}`,
	} {
		client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == DevicesPath(testSiteID) {
				_, _ = w.Write([]byte(page))
				return
			}
			if !writeFixtureRoutes(w, r, t) {
				http.NotFound(w, r)
			}
		})
		result, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"absent.example.invalid"}}, 200)
		if err != nil {
			t.Fatal(err)
		}
		if result.MissingExpected || len(result.Items) != 0 || !result.Partial {
			t.Errorf("%s: result %+v", name, result)
		}
	}
}

// A name of two objects identifies none of them. The adapter must not report the
// state of the first one.
func TestUnifiSharedNameIsAmbiguous(t *testing.T) {
	const otherSite = "99999999-9999-4999-8999-999999999999"
	site := func(id, name, reference string) string {
		return `{"id":"` + id + `","name":"` + name + `","internalReference":"` + reference + `"}`
	}
	sites := ""
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == SitesPath:
			_, _ = w.Write([]byte(`{"count":2,"data":[` + sites + `],"limit":200,"offset":0,"totalCount":2}`))
		case r.URL.Path == DevicesPath(testSiteID):
			_, _ = w.Write([]byte(`{"count":2,"data":[` + deviceJSON(testDev1, "ap", "ONLINE") + `,` +
				deviceJSON(testDev2, "ap", "OFFLINE") + `],"limit":200,"offset":0,"totalCount":2}`))
		case !writeFixtureRoutes(w, r, t):
			http.NotFound(w, r)
		}
	})
	read := func(device string) Result {
		t.Helper()
		result, err := client.Snapshot(context.Background(), "edge", Binding{Site: "home", Devices: []string{device}}, 200)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 {
			t.Fatalf("items %+v", result.Items)
		}
		return result
	}

	sites = site(otherSite, "home", "a") + "," + site(testSiteID, "home", "b")
	if got := read(testDev2); got.Items[0].Attributes["state"] != "ambiguous" || !got.Partial || got.MissingExpected {
		t.Errorf("two sites with one name: %+v", got)
	}
	// The internal reference is unique, so it wins over the name of another site.
	sites = site(otherSite, "home", "a") + "," + site(testSiteID, "other", "home")
	if got := read(testDev2); got.Items[0].Attributes["state"] != "offline" || got.Partial {
		t.Errorf("internal reference: %+v", got)
	}
	if got := read("ap"); got.Items[0].Attributes["state"] != "ambiguous" || got.Items[0].Severity != "unknown" || !got.Partial || got.MissingExpected {
		t.Errorf("two devices with one name: %+v", got)
	}
}

// Another site can have the same name on the part of the list that the read did
// not get. A device that this site does not hold is then unknown, not missing.
func TestUnifiUnprovenSiteGivesNoMissingItem(t *testing.T) {
	const site = `{"id":"` + testSiteID + `","name":"home","internalReference":"ref"}`
	first := `{"count":1,"data":[` + site + `],"limit":200,"offset":0,"totalCount":2}`
	for name, tc := range map[string]struct {
		page     string
		selector string
		pages    int
		missing  bool
	}{
		"page bound":         {first, "home", 1, false},
		"failed later page":  {first, "home", 10, false},
		"invalid record":     {`{"count":2,"data":[` + site + `,{"id":"x"}],"limit":200,"offset":0,"totalCount":2}`, "home", 10, false},
		"inconsistent count": {`{"count":5,"data":[` + site + `],"limit":200,"offset":0,"totalCount":1}`, "home", 10, false},
		"internal reference": {first, "ref", 1, true},
	} {
		client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == SitesPath && r.URL.Query().Get("offset") != "0":
				w.WriteHeader(http.StatusInternalServerError)
			case r.URL.Path == SitesPath:
				_, _ = w.Write([]byte(tc.page))
			case r.URL.Path == DevicesPath(testSiteID):
				_, _ = w.Write([]byte(`{"count":1,"data":[` + deviceJSON(testDev1, "ap", "OFFLINE") + `],"limit":200,"offset":0,"totalCount":1}`))
			case !writeFixtureRoutes(w, r, t):
				http.NotFound(w, r)
			}
		})
		client.MaxPages = tc.pages
		result, err := client.Snapshot(context.Background(), "edge", Binding{Site: tc.selector, Devices: []string{"ap", "absent"}}, 200)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) == 0 || result.Items[0].Attributes["state"] != "offline" || (!result.Partial && !result.Truncated) {
			t.Errorf("%s: the found device is lost or the read looks complete: %+v", name, result)
		}
		if result.MissingExpected != tc.missing {
			t.Errorf("%s: missing=%v, want %v", name, result.MissingExpected, tc.missing)
		}
	}
}

// A device that joins during the walk moves the last record of a page to the next
// page. One device in two pages is not two devices.
func TestUnifiRepeatedRecordIsOneDevice(t *testing.T) {
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == DevicesPath(testSiteID) && r.URL.Query().Get("offset") == "0":
			_, _ = w.Write([]byte(`{"count":1,"data":[` + deviceJSON(testDev1, "ap", "OFFLINE") + `],"limit":200,"offset":0,"totalCount":3}`))
		case r.URL.Path == DevicesPath(testSiteID):
			_, _ = w.Write([]byte(`{"count":2,"data":[` + deviceJSON(testDev1, "ap", "OFFLINE") + `,` + deviceJSON(testDev2, "other", "ONLINE") + `],"limit":200,"offset":1,"totalCount":3}`))
		case !writeFixtureRoutes(w, r, t):
			http.NotFound(w, r)
		}
	})
	result, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"ap"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Attributes["state"] != "offline" || !result.Partial {
		t.Fatalf("result %+v", result)
	}
}

// One name match on an incomplete device list keeps the state of the device, and
// the read is not complete.
func TestUnifiOneMatchOnAnIncompleteDeviceList(t *testing.T) {
	client, _, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == DevicesPath(testSiteID) && r.URL.Query().Get("offset") == "0":
			_, _ = w.Write([]byte(`{"count":1,"data":[` + deviceJSON(testDev1, "ap", "OFFLINE") + `],"limit":200,"offset":0,"totalCount":2}`))
		case r.URL.Path == DevicesPath(testSiteID):
			w.WriteHeader(http.StatusInternalServerError)
		case !writeFixtureRoutes(w, r, t):
			http.NotFound(w, r)
		}
	})
	result, err := client.Snapshot(context.Background(), "edge", Binding{Site: "example.internal", Devices: []string{"ap", "absent"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Attributes["state"] != "offline" || !result.Partial || result.MissingExpected {
		t.Fatalf("result %+v", result)
	}
}

// TestUnifiRequiredFieldsAndZonelessTimes covers the required page and device
// members and the time parser default branches.
func TestUnifiRequiredFieldsAndZonelessTimes(t *testing.T) {
	validPage := `{"count":0,"data":[],"limit":200,"offset":0,"totalCount":0}`
	if rows, meta, err := decodePage([]byte(validPage)); err != nil || len(rows) != 0 || !meta.consistent {
		t.Fatalf("valid page rows=%d meta=%+v err=%v", len(rows), meta, err)
	}
	for _, body := range []string{
		`{}`,
		`{"count":0,"data":[],"limit":200,"offset":0}`,
		`{"count":0,"data":[],"limit":200,"totalCount":0}`,
		`{"data":[],"limit":200,"offset":0,"totalCount":0}`,
		`{"count":0,"data":[],"offset":0,"totalCount":0}`,
		`{"count":0,"limit":200,"offset":0,"totalCount":0}`,
		`{"count":null,"data":[],"limit":200,"offset":0,"totalCount":0}`,
		`{"count":0,"data":null,"limit":200,"offset":0,"totalCount":0}`,
		`{"count":0,"data":{},"limit":200,"offset":0,"totalCount":0}`,
		`{"count":0,"data":[],"limit":-1,"offset":0,"totalCount":0}`,
	} {
		if _, _, err := decodePage([]byte(body)); err == nil {
			t.Fatalf("page %s gives no error", body)
		}
	}
	base := map[string]any{
		"id": "d1", "name": "ap", "model": "U6-LR", "macAddress": "02:00:00:00:00:03",
		"ipAddress": "192.0.2.40", "state": "ONLINE", "firmwareUpdatable": false,
		"supported": true, "features": []string{"accessPoint"}, "interfaces": []string{"radios"},
	}
	for _, field := range []string{"id", "name", "model", "macAddress", "ipAddress", "state", "firmwareUpdatable", "supported", "features", "interfaces"} {
		body := make(map[string]any, len(base))
		for key, value := range base {
			body[key] = value
		}
		delete(body, field)
		raw, _ := json.Marshal(body)
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		if _, ok := parseDevice(raw, now, now); ok {
			t.Fatalf("a device without %s parsed", field)
		}
	}
	if _, ok := parseStats([]byte(`{}`)); ok {
		t.Fatal("statistics without interfaces parsed")
	}
	if _, ok := parseStats([]byte(`{"interfaces":null}`)); ok {
		t.Fatal("statistics with null interfaces parsed")
	}
	if _, ok := parseStats([]byte(`{"interfaces":"x"}`)); ok {
		t.Fatal("statistics with a text interfaces parsed")
	}
	if _, ok := parseTime("2026-12-22T12:00:00"); ok {
		t.Fatal("a zoneless time parsed as a date")
	}
	if _, ok := parseTime("1970-01-01T00:00:00Z"); ok {
		t.Fatal("the Unix epoch parsed as a read time")
	}
	if _, ok := parseTime("2026-12-22T12:00:00Z"); !ok {
		t.Fatal("a valid time was rejected")
	}
}
