package opnsense

import (
	"context"
	"encoding/base64"
	"fmt"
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

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "opnsense", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type testServer struct {
	mu       sync.Mutex
	bodies   map[string]string
	status   map[string]int
	methods  []string
	paths    []string
	auth     string
	lastAuth string
}

func (s *testServer) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.methods = append(s.methods, r.Method)
	s.paths = append(s.paths, r.URL.RequestURI())
	s.lastAuth = r.Header.Get("Authorization")
	s.mu.Unlock()
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.auth != "" && r.Header.Get("Authorization") != s.auth {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if code := s.status[r.URL.Path]; code != 0 {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"error":"upstream failure"}`))
		return
	}
	body, ok := s.bodies[r.URL.Path]
	if !ok || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

func newTestClient(t *testing.T, server *testServer) *Client {
	t.Helper()
	if server.bodies == nil {
		server.bodies = map[string]string{}
	}
	if server.status == nil {
		server.status = map[string]int{}
	}
	ts := httptest.NewServer(http.HandlerFunc(server.handler))
	t.Cleanup(ts.Close)
	httpClient := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := httpClient.RegisterDestination("firewall", ts.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	readTime := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	return &Client{
		HTTP:     httpClient,
		DestName: "firewall",
		Redact:   engine,
		Now:      func() time.Time { return readTime },
	}
}

func fixtureServer(t *testing.T) *testServer {
	t.Helper()
	return &testServer{bodies: map[string]string{
		FirmwarePath:   fixture(t, "firmware-status-26.7.11.json"),
		GatewayPath:    fixture(t, "gateway-status-26.7.11.json"),
		InterfacesPath: fixture(t, "interfaces-info-26.7.11.json"),
		ServicesPath:   fixture(t, "service-search-26.7.11.json"),
	}}
}

func TestReplayOpnsense26711(t *testing.T) {
	server := fixtureServer(t)
	client := newTestClient(t, server)
	apiKey := "opn" + "key" + "1234"
	secret := "opn" + "secret" + "5678"
	client.Headers = map[string]string{
		"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(apiKey+":"+secret)),
	}
	server.auth = client.Headers["Authorization"]

	result, err := client.Read(context.Background(), "svc", Options{
		Gateways:   []string{"WAN_GW"},
		Interfaces: []string{"wan"},
		Services:   []string{"openssh", "unbound"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Partial || result.Truncated || result.MissingExpected || len(result.Items) != 5 {
		t.Fatalf("items=%d partial=%t truncated=%t missing=%t", len(result.Items), result.Partial, result.Truncated, result.MissingExpected)
	}
	byObject := map[string]evidence.Item{}
	for index, item := range result.Items {
		if item.Order != index+1 || item.Kind != evidence.KindResourceState || item.Source != Kind {
			t.Fatalf("item order=%d kind=%s source=%s", item.Order, item.Kind, item.Source)
		}
		for _, raw := range []string{"WAN_GW", "wan", "openssh", "unbound", "203.0.113", "00:11:22", "WAN uplink", "Secure Shell"} {
			if strings.Contains(item.SourceID, raw) || strings.Contains(item.Summary, raw) && raw != "WAN_GW" && raw != "wan" && raw != "openssh" && raw != "unbound" {
				t.Fatalf("item shows %q: id=%q summary=%q", raw, item.SourceID, item.Summary)
			}
		}
		if strings.Contains(item.SourceID, "WAN_GW") || strings.Contains(item.SourceID, "wan") || strings.Contains(item.SourceID, "openssh") {
			t.Fatalf("source id is a raw name: %q", item.SourceID)
		}
		object, _ := item.Attributes["object"].(string)
		byObject[object] = item
	}
	firmware := byObject["firmware"]
	if firmware.Attributes["state"] != "none" || firmware.Severity != evidence.SeverityInfo ||
		firmware.Attributes["check_run"] != true || firmware.Attributes["version"] != "26.7.11" {
		t.Fatalf("firmware %+v", firmware.Attributes)
	}
	gateway := byObject["WAN_GW"]
	if gateway.Attributes["state"] != "none" || gateway.Severity != evidence.SeverityInfo ||
		gateway.Attributes["delay_ms"] != 12.3 || gateway.Attributes["loss_percent"] != 0.0 {
		t.Fatalf("gateway %+v", gateway.Attributes)
	}
	for _, dropped := range []string{"address", "monitor", "status_translated"} {
		if _, ok := gateway.Attributes[dropped]; ok {
			t.Fatalf("gateway item holds %s", dropped)
		}
	}
	wan := byObject["wan"]
	if wan.Attributes["state"] != "up" || wan.Severity != evidence.SeverityInfo || wan.Attributes["enabled"] != true {
		t.Fatalf("interface %+v", wan.Attributes)
	}
	for _, dropped := range []string{"description", "macaddr", "dev", "device", "routes", "ipv4"} {
		if _, ok := wan.Attributes[dropped]; ok {
			t.Fatalf("interface item holds %s", dropped)
		}
	}
	openssh := byObject["openssh"]
	if openssh.Attributes["state"] != "running" || openssh.Severity != evidence.SeverityInfo || openssh.Attributes["reported_running"] != true {
		t.Fatalf("service %+v", openssh.Attributes)
	}
	unbound := byObject["unbound"]
	if unbound.Attributes["state"] != "not_reported_running" || unbound.Severity != evidence.SeverityUnknown ||
		unbound.Attributes["reported_running"] != false {
		t.Fatalf("not running service %+v", unbound)
	}
	if _, ok := unbound.Attributes["description"]; ok {
		t.Fatal("service item holds the description")
	}
	if server.lastAuth != server.auth {
		t.Fatalf("authorization header %q", server.lastAuth)
	}
	if len(server.paths) != 4 {
		t.Fatalf("read sends %d requests", len(server.paths))
	}
	for index, method := range server.methods {
		if method != http.MethodGet {
			t.Fatalf("request %d uses %s", index, method)
		}
	}
	allowed := map[string]bool{FirmwarePath: true, GatewayPath: true, InterfacesPath: true, ServicesPath: true}
	for _, path := range server.paths {
		if !allowed[path] {
			t.Fatalf("request uses a route outside the allowlist: %s", path)
		}
	}
}

// A bound that cuts a snapshot keeps the failed gateway and drops a healthy item.
func TestItemBoundKeepsAFailedGateway(t *testing.T) {
	server := fixtureServer(t)
	client := newTestClient(t, server)
	client.MaxItems = 2
	result, err := client.Read(context.Background(), "gateway-check", Options{Gateways: []string{"WAN_GW", "OTHER_GW"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("items=%d truncated=%t", len(result.Items), result.Truncated)
	}
	found := false
	for _, item := range result.Items {
		if item.Attributes["object"] == "OTHER_GW" {
			found = true
			if item.Severity != evidence.SeverityError {
				t.Fatalf("the failed gateway has severity %s", item.Severity)
			}
		}
	}
	if !found {
		t.Fatalf("the bound cut the failed gateway: %+v", result.Items)
	}
}

func TestFirmwareNoneMeanings(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantState  string
		wantSev    evidence.Severity
		wantCheck  any
		wantVer    string
		wantReboot any
	}{
		{"no check", fixture(t, "firmware-status-no-check-26.7.11.json"), "no_check", evidence.SeverityUnknown, false, "26.7.11", nil},
		{"no updates", fixture(t, "firmware-status-26.7.11.json"), "none", evidence.SeverityInfo, true, "26.7.11", false},
		{"update", fixture(t, "firmware-status-update-26.7.11.json"), "update", evidence.SeverityWarning, true, "26.7.10", true},
		{"mirror error", `{"status":"error","status_msg":"text"}`, "error", evidence.SeverityWarning, nil, "", nil},
		{"unknown word", `{"status":"other","product":{"product_version":"26.7.11","product_check":{"connection":"ok"}}}`, "unknown", evidence.SeverityUnknown, true, "26.7.11", nil},
		{"empty check", `{"status":"none","product":{"product_version":"26.7.11","product_check":[]}}`, "no_check", evidence.SeverityUnknown, false, "26.7.11", nil},
		{"empty object check", `{"status":"none","product":{"product_version":"26.7.11","product_check":{}}}`, "no_check", evidence.SeverityUnknown, false, "26.7.11", nil},
		{"long version", `{"status":"none","product":{"product_version":"` + strings.Repeat("v", 80) + `","product_check":{"connection":"ok"}}}`, "none", evidence.SeverityInfo, true, "", nil},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := &testServer{bodies: map[string]string{FirmwarePath: test.body}}
			client := newTestClient(t, server)
			result, err := client.Read(context.Background(), "svc", Options{})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != 1 {
				t.Fatalf("items=%d", len(result.Items))
			}
			item := result.Items[0]
			if item.Attributes["state"] != test.wantState || item.Severity != test.wantSev {
				t.Fatalf("state=%v severity=%s", item.Attributes["state"], item.Severity)
			}
			if test.wantCheck == nil {
				if value, ok := item.Attributes["check_run"]; ok {
					t.Fatalf("check_run=%v states whether a check ran without a product", value)
				}
			} else if item.Attributes["check_run"] != test.wantCheck {
				t.Fatalf("check_run=%v, want %v", item.Attributes["check_run"], test.wantCheck)
			}
			if test.wantVer == "" {
				if _, ok := item.Attributes["version"]; ok {
					t.Fatalf("version=%v, want omitted", item.Attributes["version"])
				}
			} else if item.Attributes["version"] != test.wantVer {
				t.Fatalf("version=%v, want %s", item.Attributes["version"], test.wantVer)
			}
			if test.wantReboot == nil {
				if _, ok := item.Attributes["reboot_required"]; ok {
					t.Fatal("reboot_required is present without a reboot flag")
				}
			} else if item.Attributes["reboot_required"] != test.wantReboot {
				t.Fatalf("reboot_required=%v", item.Attributes["reboot_required"])
			}
			if len(server.paths) != 1 || server.paths[0] != FirmwarePath {
				t.Fatalf("firmware read sends %v", server.paths)
			}
		})
	}
}

func TestGatewayStatesAndUnits(t *testing.T) {
	body := `{"status":"ok","items":[` +
		`{"name":"GW_A","status":"force_down","delay":"~","loss":"~","stddev":"~"},` +
		`{"name":"GW_B","status":"delay","delay":"250.0 ms","loss":"0.5 %","stddev":"3.0 ms"},` +
		`{"name":"GW_C","status":"loss","delay":"1.0 ms","loss":"10.0 %","stddev":"0.0 ms"},` +
		`{"name":"GW_D","status":"delay+loss","delay":"50.0 ms","loss":"25.0 %","stddev":"1.0 ms"},` +
		`{"name":"GW_F","status":"none","delay":"~","loss":"~","stddev":"~","monitor":"~"},` +
		`{"name":"GW_E","status":"strange","delay":"bad","loss":"bad","stddev":"bad"}]}`
	server := &testServer{bodies: map[string]string{GatewayPath: body}}
	client := newTestClient(t, server)
	names := []string{"GW_A", "GW_B", "GW_C", "GW_D", "GW_E", "GW_F"}
	result, err := client.Read(context.Background(), "svc", Options{Gateways: names})
	if err != nil {
		t.Fatal(err)
	}
	byObject := map[string]evidence.Item{}
	for _, item := range result.Items {
		if item.Attributes["object"] != "firmware" {
			byObject[item.Attributes["object"].(string)] = item
		}
	}
	if byObject["GW_A"].Severity != evidence.SeverityError || byObject["GW_A"].Attributes["delay_known"] != false {
		t.Fatalf("GW_A %+v", byObject["GW_A"].Attributes)
	}
	if byObject["GW_B"].Severity != evidence.SeverityWarning || byObject["GW_B"].Attributes["delay_ms"] != 250.0 ||
		byObject["GW_B"].Attributes["loss_percent"] != 0.5 {
		t.Fatalf("GW_B %+v", byObject["GW_B"].Attributes)
	}
	if byObject["GW_C"].Severity != evidence.SeverityWarning || byObject["GW_D"].Severity != evidence.SeverityWarning {
		t.Fatal("delay, loss, and delay+loss must be warning")
	}
	// The source sends none for a gateway that it does not monitor.
	if byObject["GW_F"].Severity != evidence.SeverityUnknown || byObject["GW_F"].Attributes["state"] != "none" {
		t.Fatalf("GW_F %s %+v", byObject["GW_F"].Severity, byObject["GW_F"].Attributes)
	}
	if byObject["GW_E"].Severity != evidence.SeverityUnknown || byObject["GW_E"].Attributes["state"] != "unknown" {
		t.Fatalf("GW_E %+v", byObject["GW_E"].Attributes)
	}
}

func TestRouteFailureKeepsOtherItems(t *testing.T) {
	server := fixtureServer(t)
	server.bodies[GatewayPath] = `{"status":"failed","items":[]}`
	client := newTestClient(t, server)
	result, err := client.Read(context.Background(), "svc", Options{
		Gateways:   []string{"WAN_GW"},
		Interfaces: []string{"wan"},
		Services:   []string{"openssh"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || len(result.Items) != 3 {
		t.Fatalf("partial=%t items=%d", result.Partial, len(result.Items))
	}
	for _, item := range result.Items {
		if item.Attributes["object"] == "WAN_GW" {
			t.Fatal("a failed route gives a gateway item")
		}
	}
}

func TestAllRoutesFailGivesError(t *testing.T) {
	server := fixtureServer(t)
	server.status = map[string]int{FirmwarePath: 500, GatewayPath: 500, InterfacesPath: 500, ServicesPath: 500}
	client := newTestClient(t, server)
	result, err := client.Read(context.Background(), "svc", Options{
		Gateways:   []string{"WAN_GW"},
		Interfaces: []string{"wan"},
		Services:   []string{"openssh"},
	})
	if err == nil || len(result.Items) != 0 {
		t.Fatalf("err=%v items=%d", err, len(result.Items))
	}
	if strings.Contains(err.Error(), "upstream failure") {
		t.Fatalf("error repeats the response body: %v", err)
	}
}

func TestAuthStatusIsFatalAndHidesCredential(t *testing.T) {
	apiKey := "opn" + "key" + "1234"
	secret := "opn" + "secret" + "5678"
	server := fixtureServer(t)
	server.auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(apiKey+":"+secret))
	client := newTestClient(t, server)
	client.Headers = map[string]string{"Authorization": "Basic wrong"}
	result, err := client.Read(context.Background(), "svc", Options{Interfaces: []string{"wan"}})
	if err == nil || len(result.Items) != 0 {
		t.Fatalf("err=%v items=%d", err, len(result.Items))
	}
	if !strings.Contains(err.Error(), " 401") {
		t.Fatalf("error %q does not name HTTP 401", err)
	}
	if len(server.paths) != 1 {
		t.Fatalf("401 read sends %d requests, want 1", len(server.paths))
	}
	for _, forbidden := range []string{apiKey, secret} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("error shows %q", forbidden)
		}
	}
}

func TestMissingNamedObjectIsExplicit(t *testing.T) {
	server := fixtureServer(t)
	client := newTestClient(t, server)
	result, err := client.Read(context.Background(), "svc", Options{Interfaces: []string{"opt9"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.MissingExpected || result.Partial || len(result.Items) != 2 {
		t.Fatalf("missing=%t partial=%t items=%d", result.MissingExpected, result.Partial, len(result.Items))
	}
	missing := result.Items[1]
	if missing.Freshness != evidence.FreshnessMissing || missing.Attributes["found"] != false ||
		missing.Attributes["state"] != "missing" || !strings.Contains(missing.Summary, "absent") {
		t.Fatalf("missing item %+v", missing)
	}
}

func TestItemBoundAndOneAbove(t *testing.T) {
	for _, test := range []struct {
		limit     int
		wantItems int
		truncated bool
	}{
		{4, 4, true},
		{5, 5, false},
	} {
		server := fixtureServer(t)
		client := newTestClient(t, server)
		client.MaxItems = test.limit
		result, err := client.Read(context.Background(), "svc", Options{
			Gateways:   []string{"WAN_GW"},
			Interfaces: []string{"wan"},
			Services:   []string{"openssh", "unbound"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != test.wantItems || result.Truncated != test.truncated {
			t.Fatalf("limit=%d items=%d truncated=%t", test.limit, len(result.Items), result.Truncated)
		}
	}
}

// The body is already read, so the bound applies to the items and not to the
// rows that the adapter compares with the binding.
func TestNamedObjectAfterTheRowBoundIsFound(t *testing.T) {
	var rows, gateways []string
	for index := 0; index < 250; index++ {
		rows = append(rows, fmt.Sprintf(`{"id":"svc%d","identifier":"opt%d","running":1,"locked":0,"status":"up","enabled":true}`, index, index))
		gateways = append(gateways, fmt.Sprintf(`{"name":"GW%d","status":"none","delay":"1.0 ms","loss":"0.0 %%","stddev":"0.1 ms"}`, index))
	}
	set := `{"total":250,"rowCount":250,"current":1,"rows":[` + strings.Join(rows, ",") + `]}`
	server := fixtureServer(t)
	server.bodies[ServicesPath], server.bodies[InterfacesPath] = set, set
	server.bodies[GatewayPath] = `{"status":"ok","items":[` + strings.Join(gateways, ",") + `]}`
	result, err := newTestClient(t, server).Read(context.Background(), "svc", Options{
		Gateways: []string{"GW249"}, Interfaces: []string{"opt249"}, Services: []string{"svc249"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.MissingExpected || result.Truncated || len(result.Items) != 4 {
		t.Fatalf("missing=%t truncated=%t items=%d", result.MissingExpected, result.Truncated, len(result.Items))
	}
}

// A list that is not complete cannot prove that an object is absent.
func TestIncompleteListDoesNotProveAbsence(t *testing.T) {
	for name, test := range map[string]struct {
		body      string
		truncated bool
	}{
		"fewer rows than total": {`{"total":9,"rowCount":1,"current":1,"rows":[{"id":"cron","running":1,"locked":0}]}`, true},
		"unreadable row":        {`{"total":1,"rowCount":1,"current":1,"rows":[{"id":"openssh","running":"many","locked":0}]}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			server := fixtureServer(t)
			server.bodies[ServicesPath] = test.body
			result, err := newTestClient(t, server).Read(context.Background(), "svc", Options{Services: []string{"openssh"}})
			if err != nil {
				t.Fatal(err)
			}
			if result.MissingExpected || result.UpstreamTruncated != test.truncated || (result.Discarded > 0) == test.truncated {
				t.Fatalf("missing=%t truncated=%t discarded=%d", result.MissingExpected, result.UpstreamTruncated, result.Discarded)
			}
		})
	}
}

func TestDisabledInterfaceIsNotAWarning(t *testing.T) {
	result, err := newTestClient(t, fixtureServer(t)).Read(context.Background(), "svc", Options{Interfaces: []string{"opt1"}})
	if err != nil {
		t.Fatal(err)
	}
	item := result.Items[1]
	if item.Severity != evidence.SeverityInfo || item.Attributes["state"] != "not_up" || item.Attributes["enabled"] != false {
		t.Fatalf("severity=%s attributes=%+v", item.Severity, item.Attributes)
	}
}

// OPNsense grants a privilege for each page, so HTTP 403 is the answer of one
// route and not of the credential.
func TestForbiddenRouteKeepsOtherItems(t *testing.T) {
	server := fixtureServer(t)
	server.status = map[string]int{FirmwarePath: http.StatusForbidden}
	result, err := newTestClient(t, server).Read(context.Background(), "svc", Options{Services: []string{"openssh"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || len(result.Items) != 1 || result.Items[0].Attributes["object"] != "openssh" {
		t.Fatalf("partial=%t items=%+v", result.Partial, result.Items)
	}
}

// The request budget can end between two routes.
func TestRequestBudgetKeepsEarlierItems(t *testing.T) {
	server := fixtureServer(t)
	client := newTestClient(t, server)
	if err := client.HTTP.SetSourceLimits("firewall", httpx.SourceLimits{MaxRequestsPerMinute: 2}); err != nil {
		t.Fatal(err)
	}
	result, err := client.Read(context.Background(), "svc", Options{Gateways: []string{"WAN_GW"}, Interfaces: []string{"wan"}, Services: []string{"openssh"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || result.MissingExpected || len(result.Items) != 2 || len(server.paths) != 2 {
		t.Fatalf("partial=%t missing=%t items=%d requests=%d", result.Partial, result.MissingExpected, len(result.Items), len(server.paths))
	}
}

// A null firmware body is not a firmware status: the route failed. When no
// route answers, the read fails instead of naming a state that comes from
// nothing.
func TestFirmwareNullBodyIsAFailedRoute(t *testing.T) {
	t.Run("all routes answer null", func(t *testing.T) {
		server := &testServer{bodies: map[string]string{
			FirmwarePath: "null", GatewayPath: "null", InterfacesPath: "null", ServicesPath: "null",
		}}
		client := newTestClient(t, server)
		_, err := client.Read(context.Background(), "svc", Options{
			Gateways: []string{"WAN_GW"}, Interfaces: []string{"wan"}, Services: []string{"openssh"},
		})
		if err == nil {
			t.Fatal("four null answers must fail the read, not give a firmware item")
		}
	})
	t.Run("firmware answers null next to valid routes", func(t *testing.T) {
		server := fixtureServer(t)
		server.bodies[FirmwarePath] = "null"
		client := newTestClient(t, server)
		result, err := client.Read(context.Background(), "svc", Options{
			Gateways: []string{"WAN_GW"}, Interfaces: []string{"wan"}, Services: []string{"openssh"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !result.Partial {
			t.Fatal("a failed firmware route must make the read partial")
		}
		for _, item := range result.Items {
			if item.Attributes["object"] == "firmware" {
				t.Fatalf("a null firmware body must not give a firmware item: %+v", item)
			}
		}
	})
}
