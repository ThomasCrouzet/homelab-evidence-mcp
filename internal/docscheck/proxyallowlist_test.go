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
// unlisted path, and an incomplete query string are denied. It fails when
// HEM_CADDY_REQUIRED is set and the binary is absent. Otherwise it skips when
// the caddy binary is absent from PATH.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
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
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/gatus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opnsense"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/scrutiny"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/unifi"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

const (
	proxyExampleDir    = "../../docs/examples/"
	proxyAuthPage      = "../../docs/authentication.md"
	proxyFixtureDir    = "../../internal/adapters/upstream/testdata/"
	proxyExampleListen = "http://127.0.0.1:8081"
	proxyTestTimeout   = 2 * time.Second
	// The mTLS example serves HTTPS on a loopback name and names its
	// certificate files with these placeholder tokens. It uses a DNS name,
	// not an IP literal, because Caddy matches the client authentication
	// policy on the TLS server name and clients send none for an IP literal.
	proxyMTLSListen        = "https://localhost:8443"
	proxyMTLSCertToken     = "PROXY_CERT_FILE"
	proxyMTLSKeyToken      = "PROXY_KEY_FILE"
	proxyMTLSClientCAToken = "CLIENT_CA_FILE"
	proxyMTLSClientToken   = "CLIENT_CERT_FILE"
)

// proxyRequest is one request that an adapter sends.
type proxyRequest struct {
	method  string
	path    string
	query   url.Values
	headers http.Header
	host    string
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
	getOnly bool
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
	// tls reports that the product serves HTTPS only.
	tls bool
	// caToken is the placeholder of the certificate file of the product.
	caToken string
	// needsHost reports that the example sends the Host header of the
	// upstream, which a name-based virtual host needs.
	needsHost bool
	// envName is the proxy variable that holds the upstream credential.
	envName string
	// authHeader and authPrefix give the header that the proxy injects.
	authHeader string
	authPrefix string
	// mtls reports that the site serves HTTPS and requires one pinned client
	// certificate. The example names its files with the proxyMTLS* tokens.
	mtls bool
	// collect reads the adapter routes against a local upstream.
	collect func(t *testing.T) ([]proxyRequest, string)
}

// proxyRouteQuery gives the query parameters that the adapter always sends to
// one route. Test 1 compares this table with the example, so the example cannot
// drop a rule that the adapter needs.
var proxyRouteQuery = map[string]map[string][]string{
	"adguard_home": {"@route_3": {"limit", "older_than"}},
	"unifi": {
		"@route_2": {"limit", "offset"},
		"@route_3": {"limit", "offset"},
		"@route_5": {"limit", "offset"},
	},
	"scrutiny":   {},
	"opnsense":   {},
	"gatus_mtls": {},
}

var proxyExamples = []proxyExample{
	{
		name: "adguard_home", file: "adguard-home.caddy", upstream: "ADGUARD_UPSTREAM",
		envName: "ADGUARD_HOME_BASIC_AUTH", authHeader: "Authorization", authPrefix: "Basic ",
		collect: collectAdGuardHome,
	},
	{
		name: "unifi", file: "unifi-network.caddy", upstream: "UNIFI_UPSTREAM",
		basePath: "/proxy/network/integration", tls: true, caToken: "UNIFI_CA_FILE",
		needsHost: true, envName: "UNIFI_API_KEY",
		authHeader: "X-API-KEY", collect: collectUnifi,
	},
	{
		name: "scrutiny", file: "scrutiny.caddy", upstream: "SCRUTINY_UPSTREAM",
		collect: collectScrutiny,
	},
	{
		name: "opnsense", file: "opnsense.caddy", upstream: "OPNSENSE_UPSTREAM",
		tls: true, caToken: "OPNSENSE_CA_FILE", needsHost: true,
		envName: "OPNSENSE_BASIC_AUTH", authHeader: "Authorization", authPrefix: "Basic ",
		collect: collectOpnsense,
	},
	{
		name: "gatus_mtls", file: "gatus-mtls.caddy", upstream: "GATUS_UPSTREAM",
		mtls: true, collect: collectGatus,
	},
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

// received gives a copy of the recorded requests.
func (r *proxyRecorder) received() []proxyRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]proxyRequest(nil), r.requests...)
}

// startUpstream starts a recording upstream with one handler.
func startUpstream(t *testing.T, handler http.HandlerFunc) (*proxyRecorder, *httptest.Server) {
	t.Helper()
	recorder := &proxyRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.mu.Lock()
		recorder.requests = append(recorder.requests, proxyRequest{
			method:  r.Method,
			path:    r.URL.Path,
			query:   r.URL.Query(),
			headers: r.Header.Clone(),
			host:    r.Host,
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

// collectGatus reads the Gatus status route.
func collectGatus(t *testing.T) ([]proxyRequest, string) {
	t.Helper()
	statuses := proxyFixture(t, "gatus", "statuses-v5.38.0.json")
	recorder, server := startUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/endpoints/statuses" {
			_, _ = w.Write(statuses)
			return
		}
		http.NotFound(w, r)
	})
	client := &gatus.Client{
		HTTP:     proxyLockedClient(t, "gatus", server.URL),
		DestName: "gatus",
		Redact:   proxyRedaction(t),
		Now:      proxyClock,
	}
	if _, err := client.Status(context.Background(), "media", "prod_api"); err != nil {
		t.Fatalf("gatus status: %v", err)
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
	// tlsCert and tlsKey are the file tokens of the site tls directive.
	tlsCert string
	tlsKey  string
	// clientAuthMode is the client_auth mode of the site tls directive.
	clientAuthMode string
	// trustPool is the CA file token of the client_auth trust_pool.
	trustPool string
	// verifierName and verifierFile are the leaf verifier and its file token.
	verifierName string
	verifierFile string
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
	var tlsDepth int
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
		if (strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://")) && strings.HasSuffix(trimmed, "{") {
			parsed.listen = strings.TrimSuffix(trimmed, " {")
			continue
		}
		switch {
		case tlsDepth > 0:
			fields := strings.Fields(trimmed)
			switch {
			case trimmed == "}":
				tlsDepth--
			case fields[0] == "client_auth" && len(fields) == 2 && fields[1] == "{":
				tlsDepth++
			case fields[0] == "verifier" && len(fields) == 3 && fields[2] == "{":
				parsed.verifierName = fields[1]
				tlsDepth++
			case fields[0] == "mode" && len(fields) == 2:
				parsed.clientAuthMode = fields[1]
			case fields[0] == "trust_pool" && len(fields) == 3 && fields[1] == "file":
				parsed.trustPool = fields[2]
			case fields[0] == "file" && len(fields) == 2:
				parsed.verifierFile = fields[1]
			default:
				t.Fatalf("%s: unknown tls directive %q", where, trimmed)
			}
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
				block.getOnly = true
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
		case strings.HasPrefix(trimmed, "tls "):
			fields := strings.Fields(trimmed)
			if len(fields) != 4 || fields[3] != "{" {
				t.Fatalf("%s: the tls directive gives two files and opens a block", where)
			}
			parsed.tlsCert, parsed.tlsKey = fields[1], fields[2]
			tlsDepth = 1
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
	if block != nil || handleName != "" || denySeen || tlsDepth > 0 {
		t.Fatalf("%s: a block is not closed", example.file)
	}
	if len(parsed.routes) == 0 {
		t.Fatalf("%s: no route block", example.file)
	}
	wantListen := proxyExampleListen
	if example.mtls {
		wantListen = proxyMTLSListen
	}
	if parsed.listen != wantListen {
		t.Fatalf("%s: the site address is %q, want %q", example.file, parsed.listen, wantListen)
	}
	if example.mtls {
		if parsed.tlsCert != proxyMTLSCertToken || parsed.tlsKey != proxyMTLSKeyToken {
			t.Fatalf("%s: the tls directive must name %s and %s", example.file, proxyMTLSCertToken, proxyMTLSKeyToken)
		}
		if parsed.clientAuthMode != "require_and_verify" {
			t.Fatalf("%s: the client_auth mode is %q, want require_and_verify", example.file, parsed.clientAuthMode)
		}
		if parsed.trustPool != proxyMTLSClientCAToken {
			t.Fatalf("%s: the trust_pool must name %s", example.file, proxyMTLSClientCAToken)
		}
		if parsed.verifierName != "leaf" || parsed.verifierFile != proxyMTLSClientToken {
			t.Fatalf("%s: the verifier must pin one leaf certificate from %s", example.file, proxyMTLSClientToken)
		}
	} else if parsed.tlsCert != "" || parsed.clientAuthMode != "" || parsed.trustPool != "" || parsed.verifierName != "" {
		t.Fatalf("%s: a tls block needs an mTLS example entry", example.file)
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
		wantTarget := example.upstream
		if example.tls {
			wantTarget = "https://" + example.upstream
		}
		if target != wantTarget {
			t.Fatalf("%s: route %s proxies to %q, the example uses the placeholder %q", example.file, route.name, target, wantTarget)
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
			checkProxyExampleText(t, example)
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
				checkRouteQuery(t, example, route)
				if !route.getOnly {
					t.Fatalf("%s: route %s has no method rule, so it permits a write", example.file, route)
				}
				if route.pattern != nil && (!strings.HasPrefix(route.pattern.String(), "^/") || !strings.HasSuffix(route.pattern.String(), "$")) {
					t.Fatalf("%s: route %s must match the complete path, from ^/ to $", example.file, route)
				}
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

// deprecatedOption gives the first deprecation warning of caddy adapt. Other
// warnings are allowed, because a warning about the environment is not a claim
// about the example.
func deprecatedOption(t *testing.T, output string) string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if !strings.Contains(line, `"level":"warn"`) {
			continue
		}
		if strings.Contains(strings.ToLower(line), "deprecat") {
			return line
		}
	}
	return ""
}

// checkProxyExampleText proves the transport, the certificate, the host header,
// and the credential statement of one example.
func checkProxyExampleText(t *testing.T, example proxyExample) {
	t.Helper()
	text := proxyExampleText(t, example)
	if strings.Contains(text, "insecure_skip_verify") {
		t.Fatalf("%s: the example skips certificate verification", example.file)
	}
	if strings.Contains(text, "tls_trusted_ca_certs") {
		t.Fatalf("%s: the example uses the deprecated option tls_trusted_ca_certs, use tls_trust_pool file", example.file)
	}
	want := example.upstream
	if example.tls {
		want = "https://" + example.upstream
		routes := len(parseProxyExample(t, example).routes)
		if got := strings.Count(text, "tls_trust_pool file "+example.caToken); got != routes {
			t.Fatalf("%s: %d of %d routes trust the product certificate from %s", example.file, got, routes, example.caToken)
		}
	}
	if !strings.Contains(text, "reverse_proxy "+want) {
		t.Fatalf("%s: the upstream of the proxy must be %q, because the product refuses plain HTTP", example.file, want)
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "header_up Host ") {
			continue
		}
		if trimmed != "header_up Host {upstream_hostport}" {
			t.Fatalf("%s: %q fixes the host name, so a user must replace one more value. Use {upstream_hostport}", example.file, trimmed)
		}
	}
	if example.needsHost {
		parsed := parseProxyExample(t, example)
		if got := strings.Count(text, "header_up Host {upstream_hostport}"); got != len(parsed.routes) {
			t.Fatalf("%s: %d of %d routes send header_up Host {upstream_hostport}", example.file, got, len(parsed.routes))
		}
	}
	if example.envName != "" {
		parsed := parseProxyExample(t, example)
		if got := strings.Count(text, "{env."+example.envName+"}"); got != len(parsed.routes) {
			t.Fatalf("%s: %d of %d routes read the credential from %s", example.file, got, len(parsed.routes), example.envName)
		}
	}
	if !strings.Contains(text, "reaches this port") {
		t.Fatalf("%s: the example must state that the proxy serves every client that reaches its port", example.file)
	}
}

// proxyEveryRouteHandler answers every request, so the proxy upstream of the
// live test needs no fixture.
func proxyEveryRouteHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("{}"))
}

// startUpstreamTLS starts a recording upstream that serves HTTPS with its own
// certificate authority. Two products serve HTTPS only.
func startUpstreamTLS(t *testing.T, handler http.HandlerFunc) (*proxyRecorder, *httptest.Server) {
	t.Helper()
	recorder := &proxyRecorder{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.mu.Lock()
		recorder.requests = append(recorder.requests, proxyRequest{
			method:  r.Method,
			path:    r.URL.Path,
			query:   r.URL.Query(),
			headers: r.Header.Clone(),
			host:    r.Host,
		})
		recorder.mu.Unlock()
		handler(w, r)
	}))
	server.StartTLS()
	t.Cleanup(server.Close)
	return recorder, server
}

// certificateFile writes the certificate of a TLS upstream to a file. The proxy
// trusts that file, so the example needs no skipped verification.
func certificateFile(t *testing.T, server *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "upstream-ca.pem")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("certificate file: %v", err)
	}
	if err := pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}); err != nil {
		t.Fatalf("certificate file: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("certificate file: %v", err)
	}
	return path
}

// proxyMTLSMaterials holds the certificate material of the mTLS example.
type proxyMTLSMaterials struct {
	serverCertPath string
	serverKeyPath  string
	clientCAPath   string
	clientCertPath string
	pool           *x509.CertPool
	pair           tls.Certificate
	// otherPair is a second client certificate from the same authority. The
	// leaf verifier must refuse it, because it pins one exact certificate.
	otherPair tls.Certificate
}

// proxyMTLSSetup makes a CA, a server certificate for the name localhost, and
// two client certificates, and writes the files that the mTLS example names.
func proxyMTLSSetup(t *testing.T) proxyMTLSMaterials {
	t.Helper()
	dir := t.TempDir()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	caKey := newKey()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "proxy-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(serial int64, commonName string, usage []x509.ExtKeyUsage, dnsNames []string) (certPEM, keyPEM []byte) {
		key := newKey()
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: commonName},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  usage,
			DNSNames:     dnsNames,
		}
		der, err := x509.CreateCertificate(rand.Reader, template, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	}
	write := func(name string, raw []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// The server certificate carries the site name in its DNS subject
	// alternative names, because the test client verifies the host of the
	// base_url against the certificate.
	serverCertPEM, serverKeyPEM := issue(2, "proxy", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, []string{"localhost"})
	clientCertPEM, clientKeyPEM := issue(3, "adapter", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil)
	otherCertPEM, otherKeyPEM := issue(4, "other-adapter", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil)
	pair, err := tls.X509KeyPair(clientCertPEM, clientKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	otherPair, err := tls.X509KeyPair(otherCertPEM, otherKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return proxyMTLSMaterials{
		serverCertPath: write("proxy-cert.pem", serverCertPEM),
		serverKeyPath:  write("proxy-key.pem", serverKeyPEM),
		clientCAPath:   write("client-ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		clientCertPath: write("client-cert.pem", clientCertPEM),
		pool:           pool,
		pair:           pair,
		otherPair:      otherPair,
	}
}

// TestProxyExamplesDenyWritesAndUnlistedPaths runs the Caddy binary on the
// example. It proves that a permitted request passes and that a write method, an
// unlisted path, and an incomplete query string are denied. It fails when
// HEM_CADDY_REQUIRED is set and the binary is absent. Otherwise it skips when
// the caddy binary is absent from PATH.
func TestProxyExamplesDenyWritesAndUnlistedPaths(t *testing.T) {
	binary, err := exec.LookPath("caddy")
	if err != nil {
		if os.Getenv("HEM_CADDY_REQUIRED") == "1" {
			t.Fatalf("HEM_CADDY_REQUIRED is set, but the caddy binary is not in PATH")
		}
		t.Skip("the caddy binary is absent, so the live route check is skipped")
	}
	for _, example := range proxyExamples {
		t.Run(example.name, func(t *testing.T) {
			parsed := parseProxyExample(t, example)
			requests, _ := example.collect(t)
			var recorder *proxyRecorder
			var upstream *httptest.Server
			if example.tls {
				recorder, upstream = startUpstreamTLS(t, proxyEveryRouteHandler)
			} else {
				recorder, upstream = startUpstream(t, proxyEveryRouteHandler)
			}
			credential := ""
			if example.envName != "" {
				credential = proxyCredentialValue(t)
			}
			port := freePort(t)
			text := proxyExampleText(t, example)
			listen := proxyExampleListen
			siteHost := "127.0.0.1"
			scheme := "http"
			if example.mtls {
				listen = proxyMTLSListen
				siteHost = "localhost"
				scheme = "https"
			}
			text = strings.ReplaceAll(text, listen, scheme+"://"+siteHost+":"+port)
			text = strings.ReplaceAll(text, example.upstream, upstream.Listener.Addr().String())
			if example.caToken != "" {
				text = strings.ReplaceAll(text, example.caToken, certificateFile(t, upstream))
			}
			client := &http.Client{Timeout: proxyTestTimeout}
			var mtls *proxyMTLSMaterials
			if example.mtls {
				m := proxyMTLSSetup(t)
				mtls = &m
				text = strings.ReplaceAll(text, proxyMTLSCertToken, m.serverCertPath)
				text = strings.ReplaceAll(text, proxyMTLSKeyToken, m.serverKeyPath)
				text = strings.ReplaceAll(text, proxyMTLSClientCAToken, m.clientCAPath)
				text = strings.ReplaceAll(text, proxyMTLSClientToken, m.clientCertPath)
				client = &http.Client{
					Timeout: proxyTestTimeout,
					Transport: &http.Transport{TLSClientConfig: &tls.Config{
						RootCAs:      m.pool,
						Certificates: []tls.Certificate{m.pair},
						MinVersion:   tls.VersionTLS12,
					}},
				}
			}
			config := filepath.Join(t.TempDir(), "Caddyfile")
			if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			runCaddy(t, binary, config, port, example.envName, credential)
			base := scheme + "://" + siteHost + ":" + port

			// caddy adapt must accept the example without a deprecated option.
			if warning := deprecatedOption(t, adaptConfig(t, binary, config)); warning != "" {
				t.Fatalf("%s: caddy adapt reports a deprecated option: %s", example.file, warning)
			}
			host := ""
			if example.needsHost {
				host = upstream.Listener.Addr().String()
			}
			credentialHeader := ""
			if example.envName != "" {
				credentialHeader = example.authPrefix + credential
			}
			for _, route := range parsed.routes {
				permitted := routeRequest(t, requests, route, parsed.routes)
				path, query := splitRequestURI(t, permitted)
				// The permitted request works, and the upstream receives the
				// credential and the host name of this example.
				before := len(recorder.received())
				if code := proxyCall(t, client, http.MethodGet, base+permitted); code != http.StatusOK {
					t.Fatalf("GET %s answered HTTP %d, the route %s permits it", permitted, code, route)
				}
				received := recorder.received()
				if len(received) != before+1 {
					t.Fatalf("GET %s reached the upstream %d times, the route %s permits one", permitted, len(received)-before, route)
				}
				sent := received[len(received)-1]
				if example.authHeader != "" && sent.headers.Get(example.authHeader) != credentialHeader {
					t.Fatalf("GET %s reached the upstream with %s %q, the route %s must carry %q", permitted, example.authHeader, sent.headers.Get(example.authHeader), route, credentialHeader)
				}
				if example.needsHost && sent.host != host {
					t.Fatalf("GET %s reached the upstream with Host %q, the route %s must carry %q", permitted, sent.host, route, host)
				}
				for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead} {
					expectDenied(t, recorder, client, method, base+permitted, route)
				}
				// Each unlisted path keeps the complete query of the route, so
				// the path rule alone must deny it.
				for _, variant := range unlistedPaths(path) {
					if query != "" {
						variant += "?" + query
					}
					expectDenied(t, recorder, client, http.MethodGet, base+variant, route)
				}
				// Each required parameter alone must be necessary.
				for _, key := range proxyRouteQuery[example.name][route.name] {
					expectDenied(t, recorder, client, http.MethodGet, base+withoutQueryKey(t, permitted, key), route)
				}
				if len(route.query) > 0 {
					expectDenied(t, recorder, client, http.MethodGet, base+path, route)
				}
				// Caddy matches the cleaned path and forwards the raw one, so
				// the request must reach the upstream once, as sent.
				doubleSlash := "//" + strings.TrimPrefix(path, "/")
				if query != "" {
					doubleSlash += "?" + query
				}
				before = len(recorder.received())
				if code := proxyCall(t, client, http.MethodGet, base+doubleSlash); code != http.StatusOK {
					t.Fatalf("GET %s answered HTTP %d, the route %s permits the cleaned path", doubleSlash, code, route)
				}
				received = recorder.received()
				if len(received) != before+1 {
					t.Fatalf("GET %s reached the upstream %d times, the route %s permits one", doubleSlash, len(received)-before, route)
				}
				if got := received[len(received)-1].path; got != "//"+strings.TrimPrefix(path, "/") {
					t.Fatalf("GET %s reached the upstream as %s, want the raw path of the request", doubleSlash, got)
				}
			}
			if mtls != nil {
				// A client without a certificate must not complete the
				// handshake, and a different certificate from the same
				// authority must not pass the leaf pin.
				permitted := routeRequest(t, requests, parsed.routes[0], parsed.routes)
				noCert := &http.Client{
					Timeout: proxyTestTimeout,
					Transport: &http.Transport{TLSClientConfig: &tls.Config{
						RootCAs:    mtls.pool,
						MinVersion: tls.VersionTLS12,
					}},
				}
				proxyRefused(t, noCert, recorder, base+permitted, "a client without a certificate")
				otherLeaf := &http.Client{
					Timeout: proxyTestTimeout,
					Transport: &http.Transport{TLSClientConfig: &tls.Config{
						RootCAs:      mtls.pool,
						Certificates: []tls.Certificate{mtls.otherPair},
						MinVersion:   tls.VersionTLS12,
					}},
				}
				proxyRefused(t, otherLeaf, recorder, base+permitted, "a client with a different certificate of the same authority")
			}
		})
	}
}

// proxyRefused proves that one request fails at the TLS layer and does not
// reach the upstream.
func proxyRefused(t *testing.T, client *http.Client, recorder *proxyRecorder, target, what string) {
	t.Helper()
	before := len(recorder.received())
	request, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err == nil {
		_ = response.Body.Close()
		t.Fatalf("%s read %s, want a refused handshake", what, target)
	}
	if got := len(recorder.received()); got != before {
		t.Fatalf("%s reached the upstream, want a refused handshake", what)
	}
}

// adaptConfig adapts one example with the caddy binary and gives its output.
func adaptConfig(t *testing.T, binary, config string) string {
	t.Helper()
	command := exec.Command(binary, "adapt", "--config", config, "--adapter", "caddyfile")
	command.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir()}
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("caddy adapt: %v: %s", err, output)
	}
	return string(output)
}

// checkRouteQuery compares the query rule of one route with the table of the
// parameters that the adapter sends.
func checkRouteQuery(t *testing.T, example proxyExample, route proxyRoute) {
	t.Helper()
	want := proxyRouteQuery[example.name][route.name]
	for _, key := range want {
		if !route.requires(key) {
			t.Fatalf("%s: route %s omits the query parameter %s, so the example is stale", example.file, route, key)
		}
	}
	for _, param := range route.query {
		found := false
		for _, allowed := range want {
			if param.key == allowed {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: route %s requires the query parameter %s, which the adapter never sends", example.file, route, param.key)
		}
	}
}

// requires reports whether the route requires one query parameter.
func (r proxyRoute) requires(key string) bool {
	for _, param := range r.query {
		if param.key == key {
			return true
		}
	}
	return false
}

// withoutQueryKey removes one parameter from a request URI.
func withoutQueryKey(t *testing.T, uri, key string) string {
	t.Helper()
	parsed, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("%s: %v", uri, err)
	}
	query := parsed.Query()
	query.Del(key)
	target := parsed.Path
	if encoded := query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	return target
}

// proxyCredentialValue builds a fixture credential from parts.
func proxyCredentialValue(t *testing.T) string {
	t.Helper()
	raw := strings.Join([]string{"example-reader", strings.Repeat("q", 12)}, ":")
	return base64.StdEncoding.EncodeToString([]byte(raw))
}

// splitRequestURI splits one request URI into a path and a query string.
func splitRequestURI(t *testing.T, uri string) (string, string) {
	t.Helper()
	parsed, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("%s: %v", uri, err)
	}
	return parsed.Path, parsed.RawQuery
}

// unlistedPaths gives paths near one permitted path that no route permits.
func unlistedPaths(path string) []string {
	last := path
	if index := strings.LastIndex(path, "/"); index > 0 {
		last = path[index+1:]
	}
	return []string{
		path + "/extra",
		path + "%2fextra",
		strings.TrimSuffix(path, "/"+last) + "/../../escape",
	}
}

// expectDenied proves that one request is denied and does not reach the
// upstream.
func expectDenied(t *testing.T, recorder *proxyRecorder, client *http.Client, method, target string, route proxyRoute) {
	t.Helper()
	before := len(recorder.received())
	if code := proxyCall(t, client, method, target); code != http.StatusForbidden {
		t.Fatalf("%s %s answered HTTP %d, the example denies the route %s", method, target, code, route)
	}
	if got := len(recorder.received()); got != before {
		t.Fatalf("%s %s reached the upstream, the example denies the route %s", method, target, route)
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
func runCaddy(t *testing.T, binary, config, port, envName, envValue string) {
	t.Helper()
	dir := t.TempDir()
	output, err := os.Create(filepath.Join(dir, "caddy.log"))
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(binary, "run", "--config", config, "--adapter", "caddyfile")
	command.Dir = filepath.Dir(config)
	command.Stdout, command.Stderr = output, output
	// Only the credential variable of the example is set. A product refuses a
	// request without it, so the live test needs it.
	command.Env = []string{"PATH=/usr/bin:/bin"}
	if envName != "" {
		command.Env = append(command.Env, envName+"="+envValue)
	}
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
