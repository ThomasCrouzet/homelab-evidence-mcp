package docscheck

// The proxy examples in docs/examples give a source credential less authority
// than the product grants it. Two tests keep them true.
//
// TestProxyExamplesMatchAdapterRequests compares the route list of one example
// with the requests that its adapter sends to a local httptest server. It reads
// no proxy binary, so it runs in make test. It compares in both directions: an
// adapter request that no route permits is a stale example, and a route that
// permits no adapter request is a dead entry.
//
// TestProxyExamplesDenyWritesAndUnlistedPaths runs the Caddy binary on the
// example. It proves that a permitted request passes and that a write method, an
// unlisted path, and an incomplete query string are denied. It skips when the
// caddy binary is absent from PATH.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/adguardhome"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opnsense"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/scrutiny"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/unifi"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

const (
	proxyExampleDir  = "../../docs/examples/"
	proxyAuthPage    = "../../docs/authentication.md"
	proxyFixtureDir  = "../../internal/adapters/upstream/testdata/"
	proxyListenOld   = "http://127.0.0.1:8081"
	proxyTestTimeout = 2 * time.Second
)

// proxyRequest is one request that an adapter sends.
type proxyRequest struct {
	method string
	path   string
	query  url.Values
}

// String gives the request in the form that a failure message prints.
func (r proxyRequest) String() string {
	if len(r.query) == 0 {
		return r.method + " " + r.path
	}
	return r.method + " " + r.path + "?" + r.query.Encode()
}

// proxyParam is one query rule of a route. The value "*" accepts any value.
type proxyParam struct {
	key   string
	value string
}

// proxyRoute is one permitted route of an example.
type proxyRoute struct {
	name    string
	path    string
	pattern *regexp.Regexp
	query   []proxyParam
}

// String gives the route in the form that a failure message prints.
func (r proxyRoute) String() string {
	target := r.path
	if r.pattern != nil {
		target = r.pattern.String()
	}
	if len(r.query) == 0 {
		return r.name + " " + target
	}
	pairs := make([]string, 0, len(r.query))
	for _, param := range r.query {
		pairs = append(pairs, param.key+"="+param.value)
	}
	return r.name + " " + target + " [" + strings.Join(pairs, " ") + "]"
}

// match reports whether a request path and query fit this route.
func (r proxyRoute) match(request proxyRequest) bool {
	if r.pattern != nil {
		if !r.pattern.MatchString(request.path) {
			return false
		}
	} else if request.path != r.path {
		return false
	}
	for _, param := range r.query {
		values, ok := request.query[param.key]
		if !ok {
			return false
		}
		if param.value != "*" && (len(values) == 0 || values[0] != param.value) {
			return false
		}
	}
	return true
}

// proxyExample names one example file and the adapter requests that it must
// permit.
type proxyExample struct {
	name string
	file string
	// upstream is the placeholder token of the product address.
	upstream string
	// basePath is the path prefix that the source base_url adds.
	basePath string
	// collect reads the adapter routes through a local httptest server. It
	// returns the requests, the upstream host:port of the server, and the
	// fixture that the server answers with.
	collect func(t *testing.T) (requests []proxyRequest, upstream string)
}

var proxyExamples = []proxyExample{
	{name: "adguard_home", file: "adguard-home.caddy", upstream: "ADGUARD_UPSTREAM", collect: collectAdGuardHome},
	{name: "unifi", file: "unifi-network.caddy", upstream: "UNIFI_UPSTREAM", basePath: "/proxy/network/integration", collect: collectUnifi},
	{name: "scrutiny", file: "scrutiny.caddy", upstream: "SCRUTINY_UPSTREAM", collect: collectScrutiny},
	{name: "opnsense", file: "opnsense.caddy", upstream: "OPNSENSE_UPSTREAM", collect: collectOpnsense},
}

// proxyExampleText reads one example file.
func proxyExampleText(t *testing.T, example proxyExample) string {
	t.Helper()
	raw, err := os.ReadFile(proxyExampleDir + example.file)
	if err != nil {
		t.Fatalf("%s: %v", example.file, err)
	}
	return string(raw)
}

// proxyFixture reads one upstream fixture body.
func proxyFixture(t *testing.T, dir, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(proxyFixtureDir, dir, name))
	if err != nil {
		t.Fatalf("fixture %s/%s: %v", dir, name, err)
	}
	return raw
}

// proxyRecorder is an upstream server that records each request.
type proxyRecorder struct {
	mu       sync.Mutex
	requests []proxyRequest
}

// startUpstream starts a recording upstream with one handler.
func startUpstream(t *testing.T, handler http.HandlerFunc) (*proxyRecorder, *httptest.Server) {
	t.Helper()
	recorder := &proxyRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.mu.Lock()
		recorder.requests = append(recorder.requests, proxyRequest{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.Query(),
		})
		recorder.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return recorder, server
}

// proxyLockedClient gives a client for the local upstream.
func proxyLockedClient(t *testing.T, name, command string) *httpx.LockedClient {
	t.Helper()
	client := httpx.NewLockedClient(httpx.Options{Timeout: proxyTestTimeout, Now: proxyClock})
	if err := client.RegisterDestination(name, command); err != nil {
		t.Fatalf("register destination: %v", err)
	}
	return client
}

// proxyClock is the fixed read time of these tests.
func proxyClock() time.Time {
	return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
}

// proxyRedaction gives an engine with no configured secret.
func proxyRedaction(t *testing.T) *redaction.Engine {
	t.Helper()
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatalf("redaction engine: %v", err)
	}
	return engine
}

// collectAdGuardHome reads the AdGuard Home routes with the query log enabled.
func collectAdGuardHome(t *testing.T) ([]proxyRequest, string) {
	t.Helper()
	status := proxyFixture(t, "adguard-home", "status-v1.0.3.json")
	stats := proxyFixture(t, "adguard-home", "stats-v1.0.3.json")
	queryLog := proxyFixture(t, "adguard-home", "querylog-page1-v1.0.3.json")
	recorder, server := startUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/control/status":
			_, _ = w.Write(status)
		case "/control/stats":
			_, _ = w.Write(stats)
		case "/control/querylog":
			_, _ = w.Write(queryLog)
		default:
			http.NotFound(w, r)
		}
	})
	client := &adguardhome.Client{
		HTTP:     proxyLockedClient(t, "agh", server.URL),
		DestName: "agh",
		Redact:   proxyRedaction(t),
		Now:      proxyClock,
		MaxItems: 200,
	}
	ctx := context.Background()
	if _, err := client.Snapshot(ctx, "dns", adguardhome.Options{}); err != nil {
		t.Fatalf("adguard home snapshot: %v", err)
	}
	window := adguardhome.Options{QueryLog: true, QueryLogLimit: 100}
	if _, err := client.Window(ctx, "dns", proxyClock().Add(-time.Hour), proxyClock(), 200, window); err != nil {
		t.Fatalf("adguard home query log: %v", err)
	}
	return recorder.requests, server.Listener.Addr().String()
}

// collectUnifi reads the UniFi routes with the client count enabled.
func collectUnifi(t *testing.T) ([]proxyRequest, string) {
	t.Helper()
	info := proxyFixture(t, "unifi", "info-11.1.61.json")
	sites := proxyFixture(t, "unifi", "sites-11.1.61.json")
	devices := proxyFixture(t, "unifi", "devices-page1-11.1.61.json")
	devicesPage2 := proxyFixture(t, "unifi", "devices-page2-11.1.61.json")
	stats := proxyFixture(t, "unifi", "stats-11.1.61.json")
	clients := proxyFixture(t, "unifi", "clients-11.1.61.json")
	prefix := "/proxy/network/integration"
	recorder, server := startUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, prefix)
		switch {
		case path == unifi.InfoPath:
			_, _ = w.Write(info)
		case path == unifi.SitesPath:
			_, _ = w.Write(sites)
		case strings.HasSuffix(path, "/devices"):
			if r.URL.Query().Get("offset") == "1" {
				_, _ = w.Write(devicesPage2)
				return
			}
			_, _ = w.Write(devices)
		case strings.HasSuffix(path, "/statistics/latest"):
			_, _ = w.Write(stats)
		case strings.HasSuffix(path, "/clients"):
			_, _ = w.Write(clients)
		default:
			http.NotFound(w, r)
		}
	})
	client := &unifi.Client{
		HTTP:     proxyLockedClient(t, "unifi", server.URL+prefix),
		DestName: "unifi",
		Redact:   proxyRedaction(t),
		Now:      proxyClock,
		MaxItems: 200,
	}
	binding := unifi.Binding{Site: "example.internal", Devices: []string{"ap.example.invalid"}, ClientCount: true}
	if _, err := client.Snapshot(context.Background(), "edge", binding, 200); err != nil {
		t.Fatalf("unifi snapshot: %v", err)
	}
	return recorder.requests, server.Listener.Addr().String()
}

// collectScrutiny reads the Scrutiny routes.
func collectScrutiny(t *testing.T) ([]proxyRequest, string) {
	t.Helper()
	summary := proxyFixture(t, "scrutiny", "summary-v0.11.0.json")
	health := proxyFixture(t, "scrutiny", "health-ok-v0.11.0.json")
	recorder, server := startUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case scrutiny.SummaryPath:
			_, _ = w.Write(summary)
		case scrutiny.HealthPath:
			_, _ = w.Write(health)
		default:
			http.NotFound(w, r)
		}
	})
	client := &scrutiny.Client{
		HTTP:     proxyLockedClient(t, "scrutiny", server.URL),
		DestName: "scrutiny",
		Redact:   proxyRedaction(t),
		Now:      proxyClock,
		MaxItems: 200,
	}
	opts := scrutiny.Options{Disks: []scrutiny.Disk{{
		ScrutinyUUID: "00000000-0000-4000-8000-000000000001",
		Label:        "disk-a",
	}}}
	if _, err := client.Read(context.Background(), "nas", opts); err != nil {
		t.Fatalf("scrutiny read: %v", err)
	}
	return recorder.requests, server.Listener.Addr().String()
}

// collectOpnsense reads the OPNsense routes with one named object per route.
func collectOpnsense(t *testing.T) ([]proxyRequest, string) {
	t.Helper()
	bodies := map[string][]byte{
		opnsense.FirmwarePath:   proxyFixture(t, "opnsense", "firmware-status-26.7.11.json"),
		opnsense.GatewayPath:    proxyFixture(t, "opnsense", "gateway-status-26.7.11.json"),
		opnsense.InterfacesPath: proxyFixture(t, "opnsense", "interfaces-info-26.7.11.json"),
		opnsense.ServicesPath:   proxyFixture(t, "opnsense", "service-search-26.7.11.json"),
	}
	recorder, server := startUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	})
	client := &opnsense.Client{
		HTTP:     proxyLockedClient(t, "firewall", server.URL),
		DestName: "firewall",
		Redact:   proxyRedaction(t),
		Now:      proxyClock,
	}
	opts := opnsense.Options{
		Gateways:   []string{"WAN_GW"},
		Interfaces: []string{"wan"},
		Services:   []string{"openssh"},
	}
	if _, err := client.Read(context.Background(), "edge-firewall", opts); err != nil {
		t.Fatalf("opnsense read: %v", err)
	}
	return recorder.requests, server.Listener.Addr().String()
}

// parsedProxy is the route list of one example file.
type parsedProxy struct {
	routes []proxyRoute
	// deny is the status code of the catch-all handler.
	deny int
	// listen is the site address of the example.
	listen string
}

// parseProxyExample reads the route blocks and the catch-all handler of one
// example. The parser accepts only the directives that the examples use.
func parseProxyExample(t *testing.T, example proxyExample) parsedProxy {
	t.Helper()
	text := proxyExampleText(t, example)
	var parsed parsedProxy
	var block *proxyRoute
	var handleName string
	var handleTarget string
	var denySeen bool
	var skipGlobal bool
	var nested int
	handles := map[string]string{}
	handleOrder := make([]string, 0, 8)
	for number, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		where := fmt.Sprintf("%s line %d", example.file, number+1)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if skipGlobal {
			if trimmed == "}" {
				skipGlobal = false
			}
			continue
		}
		if line == "{" {
			skipGlobal = true
			continue
		}
		if strings.HasPrefix(trimmed, "http://") && strings.HasSuffix(trimmed, "{") {
			parsed.listen = strings.TrimSuffix(trimmed, " {")
			continue
		}
		switch {
		case block != nil:
			if trimmed == "}" {
				parsed.routes = append(parsed.routes, *block)
				block = nil
				continue
			}
			fields := strings.Fields(trimmed)
			switch fields[0] {
			case "method":
				if len(fields) != 2 || fields[1] != http.MethodGet {
					t.Fatalf("%s: a route permits one method and only GET", where)
				}
			case "path":
				if len(fields) != 2 || block.path != "" || block.pattern != nil {
					t.Fatalf("%s: a route gives one path", where)
				}
				block.path = fields[1]
			case "path_regexp":
				if len(fields) != 3 || block.path != "" || block.pattern != nil {
					t.Fatalf("%s: a route gives one path or one path_regexp", where)
				}
				pattern, err := regexp.Compile(fields[2])
				if err != nil {
					t.Fatalf("%s: %v", where, err)
				}
				block.pattern = pattern
			case "query":
				for _, pair := range fields[1:] {
					key, value, found := strings.Cut(pair, "=")
					if !found {
						value = "*"
					}
					block.query = append(block.query, proxyParam{key: key, value: value})
				}
			default:
				t.Fatalf("%s: unknown route directive %q", where, trimmed)
			}
		case handleName != "":
			if trimmed == "}" {
				if nested > 0 {
					nested--
					continue
				}
				if handleTarget == "" {
					t.Fatalf("%s: handle %s has no reverse_proxy", where, handleName)
				}
				handles[handleName] = handleTarget
				handleName, handleTarget = "", ""
				continue
			}
			fields := strings.Fields(trimmed)
			switch {
			case strings.HasSuffix(trimmed, "{"):
				if fields[0] == "reverse_proxy" && len(fields) == 3 && handleTarget == "" {
					handleTarget = fields[1]
				}
				nested++
			case fields[0] == "reverse_proxy" && len(fields) == 2 && handleTarget == "":
				handleTarget = fields[1]
			case nested > 0:
				// A nested directive such as header_up.
			default:
				t.Fatalf("%s: handle %s gives one reverse_proxy", where, handleName)
			}
		case denySeen:
			if strings.HasPrefix(trimmed, "respond") {
				fields := strings.Fields(trimmed)
				if len(fields) < 2 || fields[len(fields)-1] != "403" {
					t.Fatalf("%s: the catch-all handler denies with 403", where)
				}
				parsed.deny = http.StatusForbidden
				continue
			}
			if trimmed == "}" {
				denySeen = false
				continue
			}
			t.Fatalf("%s: the catch-all handler holds one respond line", where)
		case strings.HasPrefix(trimmed, "@route_"):
			name, ok := strings.CutSuffix(trimmed, " {")
			if !ok {
				t.Fatalf("%s: a route block opens with %q", where, trimmed)
			}
			block = &proxyRoute{name: name}
		case strings.HasPrefix(trimmed, "handle @"):
			name := strings.TrimSuffix(strings.TrimPrefix(trimmed, "handle "), " {")
			handleName = name
			handleOrder = append(handleOrder, name)
		case trimmed == "handle {":
			denySeen = true
			handleOrder = append(handleOrder, "catch-all")
		case trimmed == "}":
			// The site block closes here.
		default:
			t.Fatalf("%s: unknown line %q", where, trimmed)
		}
	}
	if block != nil || handleName != "" || denySeen {
		t.Fatalf("%s: a block is not closed", example.file)
	}
	if len(parsed.routes) == 0 {
		t.Fatalf("%s: no route block", example.file)
	}
	if parsed.listen != proxyListenOld {
		t.Fatalf("%s: the site address is %q, the examples use a loopback address", example.file, parsed.listen)
	}
	if parsed.deny != http.StatusForbidden {
		t.Fatalf("%s: no catch-all handler denies with 403", example.file)
	}
	if len(handleOrder) == 0 || handleOrder[len(handleOrder)-1] != "catch-all" {
		t.Fatalf("%s: the catch-all handler is not the last handler", example.file)
	}
	for _, route := range parsed.routes {
		if route.path == "" && route.pattern == nil {
			t.Fatalf("%s: route %s gives no path", example.file, route.name)
		}
		target, ok := handles[route.name]
		if !ok {
			t.Fatalf("%s: route %s has no handle block", example.file, route.name)
		}
		if target != example.upstream {
			t.Fatalf("%s: route %s proxies to %q, the example uses the placeholder %q", example.file, route.name, target, example.upstream)
		}
	}
	return parsed
}

// TestProxyExamplesMatchAdapterRequests compares each route list with the
// requests of its adapter, in both directions.
func TestProxyExamplesMatchAdapterRequests(t *testing.T) {
	authPage, err := os.ReadFile(proxyAuthPage)
	if err != nil {
		t.Fatal(err)
	}
	for _, example := range proxyExamples {
		t.Run(example.name, func(t *testing.T) {
			parsed := parseProxyExample(t, example)
			if !strings.Contains(string(authPage), "docs/examples/"+example.file) {
				t.Fatalf("docs/authentication.md does not link docs/examples/%s", example.file)
			}
			requests, _ := example.collect(t)
			if len(requests) == 0 {
				t.Fatal("the adapter sent no request")
			}
			for _, request := range requests {
				if request.method != http.MethodGet {
					t.Fatalf("the adapter sent %s, the examples permit GET only", request)
				}
				var matched []string
				for _, route := range parsed.routes {
					if route.match(request) {
						matched = append(matched, route.name)
					}
				}
				if len(matched) == 0 {
					t.Fatalf("no route permits the adapter request %s, so the example is stale", request)
				}
			}
			for _, route := range parsed.routes {
				used := false
				for _, request := range requests {
					if route.match(request) {
						used = true
						break
					}
				}
				if !used {
					sent := make([]string, 0, len(requests))
					for _, request := range requests {
						sent = append(sent, request.String())
					}
					t.Fatalf("route %s permits no request of the adapter, so it is dead. The adapter sent: %s", route, strings.Join(sent, ", "))
				}
			}
		})
	}
}

// TestProxyExamplesDenyWritesAndUnlistedPaths runs the Caddy binary on each
// example against a local upstream. It skips when the binary is absent.
func TestProxyExamplesDenyWritesAndUnlistedPaths(t *testing.T) {
	binary, err := exec.LookPath("caddy")
	if err != nil {
		t.Skip("the caddy binary is absent, so the live route check is skipped")
	}
	for _, example := range proxyExamples {
		t.Run(example.name, func(t *testing.T) {
			parsed := parseProxyExample(t, example)
			requests, upstream := example.collect(t)
			port := freePort(t)
			text := proxyExampleText(t, example)
			text = strings.ReplaceAll(text, proxyListenOld, "http://127.0.0.1:"+port)
			text = strings.ReplaceAll(text, example.upstream, upstream)
			config := filepath.Join(t.TempDir(), "Caddyfile")
			if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			runCaddy(t, binary, config, port)
			base := "http://127.0.0.1:" + port
			client := &http.Client{Timeout: proxyTestTimeout}
			// One permitted request passes for each route.
			for _, route := range parsed.routes {
				request := routeRequest(t, requests, route, parsed.routes)
				if code := proxyCall(t, client, http.MethodGet, base+request); code != http.StatusOK {
					t.Fatalf("GET %s answered HTTP %d, the route %s permits it", request, code, route)
				}
			}
			// A write method is denied.
			first := requests[0]
			target := base + first.path
			if len(first.query) > 0 {
				target += "?" + first.query.Encode()
			}
			for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
				if code := proxyCall(t, client, method, target); code != http.StatusForbidden {
					t.Fatalf("%s %s answered HTTP %d, the example denies a write method", method, first.path, code)
				}
			}
			// An unlisted path is denied.
			if code := proxyCall(t, client, http.MethodGet, base+first.path+"/extra"); code != http.StatusForbidden {
				t.Fatalf("GET %s/extra answered HTTP %d, the example denies an unlisted path", first.path, code)
			}
			// A route with query rules denies an incomplete query string.
			for _, route := range parsed.routes {
				if len(route.query) == 0 {
					continue
				}
				if code := proxyCall(t, client, http.MethodGet, base+route.path); code != http.StatusForbidden {
					t.Fatalf("GET %s without its query parameters answered HTTP %d, the route %s requires them", route.path, code, route)
				}
			}
		})
	}
}

// routeRequest gives one permitted request of a route.
func routeRequest(t *testing.T, requests []proxyRequest, route proxyRoute, routes []proxyRoute) string {
	t.Helper()
	for _, request := range requests {
		if !route.match(request) {
			continue
		}
		target := request.path
		if len(request.query) > 0 {
			target += "?" + request.query.Encode()
		}
		return target
	}
	t.Fatalf("route %s has no permitted request", route)
	return ""
}

// proxyCall sends one request and gives the status code.
func proxyCall(t *testing.T, client *http.Client, method, target string) int {
	t.Helper()
	request, err := http.NewRequest(method, target, nil)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode
}

// runCaddy starts the proxy on one configuration and waits for its port.
func runCaddy(t *testing.T, binary, config, port string) {
	t.Helper()
	dir := t.TempDir()
	output, err := os.Create(filepath.Join(dir, "caddy.log"))
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(binary, "run", "--config", config, "--adapter", "caddyfile")
	command.Dir = filepath.Dir(config)
	command.Stdout, command.Stderr = output, output
	// The placeholders of the example stay unset, so the proxy starts without
	// an upstream credential.
	command.Env = []string{"PATH=/usr/bin:/bin"}
	if err := command.Start(); err != nil {
		t.Fatalf("start caddy: %v", err)
	}
	stopped := make(chan struct{})
	waitErr := make(chan error, 1)
	go func() {
		waitErr <- command.Wait()
		close(stopped)
	}()
	t.Cleanup(func() {
		_ = command.Process.Kill()
		<-stopped
		_ = output.Close()
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-stopped:
			raw, _ := os.ReadFile(filepath.Join(dir, "caddy.log"))
			t.Fatalf("caddy stopped before it listened on port %s: %v\n%s", port, <-waitErr, raw)
		default:
		}
		connection, dialErr := net.DialTimeout("tcp", "127.0.0.1:"+port, 200*time.Millisecond)
		if dialErr == nil {
			_ = connection.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "caddy.log"))
	t.Fatalf("caddy did not listen on port %s\n%s", port, raw)
}

// freePort gives a loopback port that is free.
func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("free port: %v", err)
	}
	return fmt.Sprintf("%d", port)
}
