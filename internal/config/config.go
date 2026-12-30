// Package config loads and validates YAML configuration at startup.
package config

import (
	"bytes"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"gopkg.in/yaml.v3"
)

const (
	schemaVersion       = 1
	maxConfigBytes      = 1 << 20 // 1 MiB
	maxDisplayNameRunes = 256
	maxBindingRunes     = 256
	maxHealthcheckTags  = 32
	maxTagRunes         = 128
	maxRedactRuleRunes  = 4096
	maxSources          = 64
	maxServices         = 1000
	maxHeadersPerSource = 64
	maxRedactRules      = 128
	// defaultSourceInFlight bounds the concurrent upstream requests of one
	// source when limits.max_concurrent_source_requests is absent. It equals
	// the collection workers of one tool call, so a call does not queue behind
	// its own reads.
	defaultSourceInFlight = 8
	maxSourceInFlight     = 64
	// DefaultMaxConcurrentSources bounds the collection goroutines of one tool
	// call or doctor run when limits.max_concurrent_sources is absent. It
	// keeps the historical fixed value of 8.
	DefaultMaxConcurrentSources = 8
	// MaxMaxConcurrentSources is the largest accepted value of
	// limits.max_concurrent_sources.
	MaxMaxConcurrentSources = 64
	// The retry defaults apply to an enabled source retry block.
	defaultRetryBaseDelay    = 200 * time.Millisecond
	defaultRetryMaxDelay     = 1500 * time.Millisecond
	defaultRetryTotalTimeout = 2 * time.Second
	maxRetryAttempts         = 5
)

// Config contains the runtime configuration after validation.
type Config struct {
	Version int
	Limits  Limits
	Audit   Audit
	TLS     TLS
	Sources map[string]Source
	// Services holds the configured services in configuration order.
	Services []Service
	// Hosts and Groups are optional scopes for incident_context.
	Hosts  []Host
	Groups []DependencyGroup
	Redact []RedactRule
}

// Limits contains the global budgets set at startup.
type Limits struct {
	DefaultWindow         time.Duration
	MaxIncidentWindow     time.Duration
	MaxCronWindow         time.Duration
	MaxLogLines           int
	MaxEvidenceItems      int
	MaxIncidentBytes      int
	PerSourceTimeout      time.Duration
	TotalTimeout          time.Duration
	MaxLogLineBytes       int
	MaxBodyBytes          int64
	EvidenceCacheTTL      time.Duration
	EvidenceCacheMax      int
	EvidenceCacheMaxBytes int64
	// JournalMaxEntries bounds the retained entries of the optional
	// in-memory transition journal. Zero disables the journal.
	JournalMaxEntries int
	// JournalMaxBytes bounds the serialized entries of the journal. Zero
	// while the journal is disabled.
	JournalMaxBytes int64
	SourceCacheTTL  time.Duration
	// FreshnessProfile is the global freshness profile name. A source can
	// override it with its own freshness_profile.
	FreshnessProfile string
	// FreshnessThresholds are the effective global freshness thresholds.
	FreshnessThresholds evidence.FreshnessThresholds
	// SourceCacheMaxBytes bounds cached source response body bytes for the
	// whole server process. Every source client shares it.
	SourceCacheMaxBytes   int64
	MaxToolCallsPerMinute int
	MaxConcurrentTools    int
	// MaxSourceRequestsPerMinute bounds one source instance in a sliding
	// minute. Every adapter uses it. A source can set its own value.
	MaxSourceRequestsPerMinute int
	// MaxConcurrentSourceRequests bounds the in-flight upstream requests of one
	// source instance. A source can set its own value.
	MaxConcurrentSourceRequests int
	// MaxConcurrentSources bounds the collection goroutines of one tool call or
	// doctor run. It is not a source limit: each source enforces its own rate
	// and in-flight ceiling in httpx.
	MaxConcurrentSources int
	// MaxScopeMembers bounds the member services that one scope call reads.
	MaxScopeMembers   int
	WarnEmptyBindings bool
}

// RetryPolicy bounds opt-in retries of transient GET failures for one source.
// Retries are off when MaxAttempts is smaller than 2.
type RetryPolicy struct {
	MaxAttempts  int
	BaseDelay    time.Duration
	MaxDelay     time.Duration
	TotalTimeout time.Duration
}

// Enabled reports whether the policy allows more than one attempt.
func (p RetryPolicy) Enabled() bool { return p.MaxAttempts > 1 }

// HTTPLimits converts the effective source limits into the HTTP client form.
func (s Source) HTTPLimits() httpx.SourceLimits {
	return httpx.SourceLimits{
		MaxRequestsPerMinute: s.MaxRequestsPerMinute,
		MaxInFlight:          s.MaxConcurrentRequests,
		Retry: httpx.RetryPolicy{
			MaxAttempts:  s.Retry.MaxAttempts,
			BaseDelay:    s.Retry.BaseDelay,
			MaxDelay:     s.Retry.MaxDelay,
			TotalTimeout: s.Retry.TotalTimeout,
		},
	}
}

// Audit contains settings for the optional audit log. The application always sends events to stderr.
type Audit struct {
	File     string
	MaxBytes int64
	MaxFiles int
}

// TLS holds optional extra trust material. TLS verification remains active.
type TLS struct {
	CAFile string
}

// Source is a configured adapter. Per-source limits override the global
// defaults from limits.
type Source struct {
	Kind       string // one of BindingKinds(); the adapter reads it
	BaseURL    string
	APIVersion string // optional Docker Engine API prefix, for example v1.56
	// MaxRequestsPerMinute bounds this source in a sliding minute. The value is
	// always the effective one.
	MaxRequestsPerMinute int
	// MaxConcurrentRequests bounds the in-flight upstream requests of this
	// source. The value is always the effective one.
	MaxConcurrentRequests int
	// FreshnessProfile is the effective freshness profile name of this source.
	// It inherits the global profile when the source sets none.
	FreshnessProfile string
	// FreshnessThresholds are the effective freshness thresholds of this
	// source. RunSource applies them to time-based freshness categories.
	FreshnessThresholds evidence.FreshnessThresholds
	// CacheTTL is the effective source response cache TTL of this source. It
	// inherits limits.source_cache_ttl when the source sets no cache_ttl. A
	// value of zero disables the source response cache for this source.
	CacheTTL time.Duration
	// CacheTTLSet reports that the configuration set cache_ttl explicitly.
	// A manually built Source leaves it false, and the runtime then inherits
	// the global TTL instead of reading the zero value as an explicit disable.
	CacheTTLSet bool
	// Retry is the opt-in retry policy of this source. MaxAttempts smaller than
	// 2 deactivates retries.
	Retry RetryPolicy
	// CAFile adds trust only for this source. It replaces the global pool.
	CAFile string
	// ClientCertFile and ClientKeyFile hold the optional mTLS client
	// certificate pair of this source. Both are set or neither is. The pair
	// applies to a dedicated client of this source only.
	ClientCertFile string
	ClientKeyFile  string
	// AllowedCIDRs limits dial-time resolved addresses for this source.
	AllowedCIDRs []*net.IPNet
	TokenEnv     string
	TokenFile    string
	TokenHeader  string // optional. Use X-Api-Key for Healthchecks and Authorization for other sources.
	// Auth holds the optional declarative authentication block. It replaces
	// the token fields.
	Auth *AuthConfig
	// Headers contains only static headers without secrets.
	Headers map[string]string
	// VersionRoute is the opt-in fixed GET route that reports the upstream
	// version in the doctor output. Empty deactivates the version request.
	// The route stays relative to the registered destination, so it cannot
	// change the destination, the method, or the credential scope.
	VersionRoute string
}

// Service contains one registry entry.
type Service struct {
	ID          string
	DisplayName string
	Sources     ServiceSources
}

// ServiceSources connects optional identities to source kinds. Each kind
// declares and registers its own binding in its own file.
type ServiceSources struct {
	byKind map[string]Binding
}

// Binding gives the binding of one kind, or nil when the service has no
// binding of that kind.
func (s ServiceSources) Binding(kind string) Binding {
	if s.byKind == nil {
		return nil
	}
	return s.byKind[kind]
}

// KindNames gives the bound kinds in name order.
func (s ServiceSources) KindNames() []string {
	kinds := make([]string, 0, len(s.byKind))
	for kind := range s.byKind {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds
}

// Len gives the number of bindings.
func (s ServiceSources) Len() int { return len(s.byKind) }

// set stores one validated binding.
func (s *ServiceSources) set(binding Binding) {
	if s.byKind == nil {
		s.byKind = make(map[string]Binding, 1)
	}
	s.byKind[binding.Kind()] = binding
}

// RedactRule contains a redaction rule.
type RedactRule struct {
	Exact string
	Regex string
}

// These structures hold raw file data before validation.
type fileConfig struct {
	Version  int                   `yaml:"version"`
	Limits   fileLimits            `yaml:"limits"`
	Audit    fileAudit             `yaml:"audit"`
	TLS      fileTLS               `yaml:"tls"`
	Sources  map[string]fileSource `yaml:"sources"`
	Services []fileService         `yaml:"services"`
	Hosts    []fileHost            `yaml:"hosts"`
	Groups   []fileDependencyGroup `yaml:"dependency_groups"`
	Redact   []fileRedact          `yaml:"redact"`
}

type fileLimits struct {
	DefaultWindow              string    `yaml:"default_window"`
	MaxIncidentWindow          string    `yaml:"max_incident_window"`
	MaxCronWindow              string    `yaml:"max_cron_window"`
	MaxLogLines                int       `yaml:"max_log_lines"`
	MaxEvidenceItems           int       `yaml:"max_evidence_items"`
	MaxIncidentBytes           *int      `yaml:"max_incident_response_bytes"`
	PerSourceTimeout           string    `yaml:"per_source_timeout"`
	TotalTimeout               string    `yaml:"total_timeout"`
	MaxLogLineBytes            int       `yaml:"max_log_line_bytes"`
	MaxBodyBytes               int       `yaml:"max_body_bytes"`
	EvidenceCacheTTL           string    `yaml:"evidence_cache_ttl"`
	EvidenceCacheMax           *int      `yaml:"evidence_cache_max"`
	EvidenceCacheMaxBytes      *int64    `yaml:"evidence_cache_max_bytes"`
	JournalMaxEntries          *int      `yaml:"journal_max_entries"`
	JournalMaxBytes            *int64    `yaml:"journal_max_bytes"`
	SourceCacheTTL             string    `yaml:"source_cache_ttl"`
	FreshnessProfile           yaml.Node `yaml:"freshness_profile"`
	SourceCacheMaxBytes        *int64    `yaml:"source_cache_max_bytes"`
	MaxToolCallsPerMinute      int       `yaml:"max_tool_calls_per_minute"`
	MaxSourceRequestsPerMinute int       `yaml:"max_source_requests_per_minute"`
	MaxConcurrentSourceReqs    int       `yaml:"max_concurrent_source_requests"`
	MaxConcurrentTools         int       `yaml:"max_concurrent_tools"`
	MaxConcurrentSources       int       `yaml:"max_concurrent_sources"`
	MaxScopeMembers            int       `yaml:"max_scope_members"`
	WarnEmptyBindings          *bool     `yaml:"warn_empty_bindings"`
}

// fileRetry holds the opt-in retry policy of one source.
type fileRetry struct {
	MaxAttempts  int    `yaml:"max_attempts"`
	BaseDelay    string `yaml:"base_delay"`
	MaxDelay     string `yaml:"max_delay"`
	TotalTimeout string `yaml:"total_timeout"`
}

type fileAudit struct {
	File     string `yaml:"file"`
	MaxBytes int    `yaml:"max_bytes"`
	MaxFiles int    `yaml:"max_files"`
}

type fileTLS struct {
	CAFile string `yaml:"ca_file"`
}

type fileSource struct {
	Kind                  string            `yaml:"kind"`
	BaseURL               string            `yaml:"base_url"`
	APIVersion            string            `yaml:"api_version"`
	VersionRoute          string            `yaml:"version_route"`
	CAFile                string            `yaml:"ca_file"`
	ClientCertFile        string            `yaml:"client_cert_file"`
	ClientKeyFile         string            `yaml:"client_key_file"`
	AllowedCIDRs          []string          `yaml:"allowed_cidrs"`
	TokenEnv              string            `yaml:"token_env"`
	TokenFile             string            `yaml:"token_file"`
	TokenHeader           string            `yaml:"token_header"`
	Headers               map[string]string `yaml:"headers"`
	MaxRequestsPerMinute  int               `yaml:"max_requests_per_minute"`
	MaxConcurrentRequests int               `yaml:"max_concurrent_requests"`
	FreshnessProfile      yaml.Node         `yaml:"freshness_profile"`
	CacheTTL              yaml.Node         `yaml:"cache_ttl"`
	Retry                 *fileRetry        `yaml:"retry"`
	Auth                  yaml.Node         `yaml:"auth"`
}

type fileService struct {
	ID          string             `yaml:"id"`
	DisplayName string             `yaml:"display_name"`
	Sources     fileServiceSources `yaml:"sources"`
}

type fileRedact struct {
	Exact string `yaml:"exact"`
	Regex string `yaml:"regex"`
}

// ValidationError identifies a configuration problem.
type ValidationError struct {
	Path    string
	Message string
}

func (e ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Path, e.Message)
}

// ValidationErrors collects multiple problems.
type ValidationErrors []ValidationError

func (e ValidationErrors) Error() string {
	if len(e) == 0 {
		return "validation failed"
	}
	parts := make([]string, len(e))
	for i, v := range e {
		parts[i] = v.Error()
	}
	return strings.Join(parts, "; ")
}

var (
	serviceIDRe  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	sourceNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	topicRe      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	envNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	headerNameRe = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,128}$")
	// A Healthchecks unique key becomes a URL path segment in later reads.
	healthcheckKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	dockerVersionRe  = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	dockerPathRe     = regexp.MustCompile(`(^|/)v[0-9]+\.[0-9]+$`)
)

// LoadFile reads and validates a YAML file.
// LoadFile does not accept files that a group or all users can access.
func LoadFile(path string) (*Config, error) {
	raw, err := readConfigFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// readConfigFile reads one configuration file with the rules of LoadFile: a
// regular file, not a symbolic link, at most maxConfigBytes, with owner-only
// permissions.
func readConfigFile(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("config path is required")
	}
	f, st, err := openRegularUnlinkedFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	defer func() { _ = f.Close() }()
	if st.Size() > maxConfigBytes {
		return nil, fmt.Errorf("config: file exceeds %d bytes", maxConfigBytes)
	}
	if insecureUnixPermissions(st.Mode()) {
		return nil, errors.New("config: file is group or world accessible (use mode 0600 or tighter)")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("config read: %w", err)
	}
	return raw, nil
}

// Parse validates YAML content and makes Config.
func Parse(raw []byte) (*Config, error) {
	if len(raw) == 0 {
		return nil, ValidationErrors{{Path: "version", Message: "empty configuration"}}
	}
	if len(raw) > maxConfigBytes {
		return nil, ValidationErrors{{Path: ".", Message: fmt.Sprintf("configuration exceeds %d bytes", maxConfigBytes)}}
	}
	// yaml.v3 does not evaluate tags, templates, environment substitutions, or
	// includes. KnownFields rejects unknown keys, and unsupported tags fail
	// during decode. Inert comments and quoted literals are not scanned.

	var fc fileConfig
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&fc); err != nil {
		return nil, ValidationErrors{{Path: ".", Message: "yaml parse error: " + yamlErrorText(err, raw)}}
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, ValidationErrors{{Path: ".", Message: "multiple YAML documents are not allowed"}}
		}
		return nil, ValidationErrors{{Path: ".", Message: "yaml parse error: " + yamlErrorText(err, raw)}}
	}

	// Only an error needs the key positions.
	keys := sync.OnceValue(func() yamlKeys { return readYAMLKeys(raw) })
	var errs ValidationErrors
	if fc.Version != schemaVersion {
		errs = append(errs, ValidationError{"version", fmt.Sprintf("must be %d", schemaVersion)})
	}

	limits, lerr := parseLimits(fc.Limits)
	errs = append(errs, lerr...)

	auditCfg, aerr := parseAudit(fc.Audit)
	errs = append(errs, aerr...)

	tlsCfg, terr := parseTLS(fc.TLS)
	errs = append(errs, terr...)

	sources := make(map[string]Source)
	if len(fc.Sources) == 0 {
		errs = append(errs, ValidationError{"sources", "at least one source is required"})
	}
	sourceNames := make([]string, 0, len(fc.Sources))
	for name := range fc.Sources {
		sourceNames = append(sourceNames, name)
	}
	sort.Strings(sourceNames)
	if len(sourceNames) > maxSources {
		errs = append(errs, ValidationError{"sources", "must contain at most 64 sources"})
		sourceNames = sourceNames[:maxSources]
	}
	for _, name := range sourceNames {
		fs := fc.Sources[name]
		if !sourceNameRe.MatchString(name) {
			errs = append(errs, ValidationError{"sources", keys().line("sources", name) + "invalid source name: must match " + sourceNameRe.String()})
			continue
		}
		src, serr := parseSource(name, fs, keys)
		if len(serr) > 0 {
			errs = append(errs, serr...)
			continue
		}
		// A source without its own limit inherits the global default. The
		// effective value reaches every consumer.
		if src.MaxRequestsPerMinute == 0 {
			src.MaxRequestsPerMinute = limits.MaxSourceRequestsPerMinute
		}
		if src.MaxConcurrentRequests == 0 {
			src.MaxConcurrentRequests = limits.MaxConcurrentSourceRequests
		}
		// Resolve the effective freshness profile and cache TTL of the source.
		// An absent per-source value inherits the global one.
		if src.FreshnessProfile == "" {
			src.FreshnessProfile = limits.FreshnessProfile
		}
		thresholds, _ := evidence.ProfileThresholds(src.FreshnessProfile)
		src.FreshnessThresholds = thresholds
		if !src.CacheTTLSet {
			src.CacheTTL = limits.SourceCacheTTL
		}
		sources[name] = src
	}

	seenIDs := map[string]struct{}{}
	var services []Service
	serviceFiles := fc.Services
	if len(serviceFiles) > maxServices {
		errs = append(errs, ValidationError{"services", "must contain at most 1000 services"})
		serviceFiles = serviceFiles[:maxServices]
	}
	for i, fsv := range serviceFiles {
		p := fmt.Sprintf("services[%d]", i)
		svc, serr := parseService(p, fsv, sources)
		if len(serr) > 0 {
			errs = append(errs, serr...)
			continue
		}
		if _, ok := seenIDs[svc.ID]; ok {
			errs = append(errs, ValidationError{p + ".id", "duplicate service id"})
			continue
		}
		seenIDs[svc.ID] = struct{}{}
		services = append(services, svc)
	}

	hosts, groups, scopeErrs := parseScopes(fc.Hosts, fc.Groups, services)
	errs = append(errs, scopeErrs...)

	var redact []RedactRule
	redactFiles := fc.Redact
	if len(redactFiles) > maxRedactRules {
		errs = append(errs, ValidationError{"redact", "must contain at most 128 rules"})
		redactFiles = redactFiles[:maxRedactRules]
	}
	for i, fr := range redactFiles {
		p := fmt.Sprintf("redact[%d]", i)
		if fr.Exact == "" && fr.Regex == "" {
			errs = append(errs, ValidationError{p, "exact or regex required"})
			continue
		}
		if len([]rune(fr.Exact)) > maxRedactRuleRunes {
			errs = append(errs, ValidationError{p + ".exact", "must be <= 4096 characters"})
			continue
		}
		if len([]rune(fr.Regex)) > maxRedactRuleRunes {
			errs = append(errs, ValidationError{p + ".regex", "must be <= 4096 characters"})
			continue
		}
		if fr.Regex != "" {
			if _, err := regexp.Compile(fr.Regex); err != nil {
				errs = append(errs, ValidationError{p + ".regex", "invalid regex"})
				continue
			}
		}
		redact = append(redact, RedactRule(fr))
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return &Config{
		Version:  fc.Version,
		Limits:   limits,
		Audit:    auditCfg,
		TLS:      tlsCfg,
		Sources:  sources,
		Services: services,
		Hosts:    hosts,
		Groups:   groups,
		Redact:   redact,
	}, nil
}

// optionalStringNode reads an optional string value from a YAML node. It
// reports whether the key is present, the raw string value, and a problem.
// An absent key is not a problem. A null, non-string, or blank value is a
// problem, because config.schema.json rejects it. The value is not trimmed,
// so a padded value fails the same check that the schema pattern applies.
func optionalStringNode(node yaml.Node) (present bool, value string, problem string) {
	if node.IsZero() {
		return false, "", ""
	}
	if node.Tag == "!!null" {
		return true, "", "must not be null"
	}
	if node.Tag != "!!str" {
		return true, "", "must be a string"
	}
	if strings.TrimSpace(node.Value) == "" {
		return true, "", "must not be blank"
	}
	return true, node.Value, ""
}

func parseLimits(f fileLimits) (Limits, ValidationErrors) {
	var errs ValidationErrors
	scopeMembers, merr := parseMaxScopeMembers(f.MaxScopeMembers)
	errs = append(errs, merr...)
	l := Limits{
		MaxScopeMembers:             scopeMembers,
		MaxLogLines:                 f.MaxLogLines,
		MaxEvidenceItems:            f.MaxEvidenceItems,
		MaxLogLineBytes:             f.MaxLogLineBytes,
		MaxBodyBytes:                int64(f.MaxBodyBytes),
		MaxToolCallsPerMinute:       f.MaxToolCallsPerMinute,
		MaxConcurrentTools:          f.MaxConcurrentTools,
		MaxConcurrentSources:        f.MaxConcurrentSources,
		MaxSourceRequestsPerMinute:  f.MaxSourceRequestsPerMinute,
		MaxConcurrentSourceRequests: f.MaxConcurrentSourceReqs,
		WarnEmptyBindings:           true,
	}
	if f.WarnEmptyBindings != nil {
		l.WarnEmptyBindings = *f.WarnEmptyBindings
	}
	setDur := func(field, raw string, dest *time.Duration, def time.Duration, min, max time.Duration) {
		if raw == "" {
			*dest = def
			return
		}
		d, e := time.ParseDuration(raw)
		if e != nil {
			errs = append(errs, ValidationError{"limits." + field, "invalid duration"})
			return
		}
		if d < min || d > max {
			errs = append(errs, ValidationError{"limits." + field, fmt.Sprintf("must be between %s and %s", min, max)})
			return
		}
		*dest = d
	}
	setDur("default_window", f.DefaultWindow, &l.DefaultWindow, time.Hour, time.Minute, 168*time.Hour)
	setDur("max_incident_window", f.MaxIncidentWindow, &l.MaxIncidentWindow, 24*time.Hour, time.Minute, 168*time.Hour)
	setDur("max_cron_window", f.MaxCronWindow, &l.MaxCronWindow, 168*time.Hour, time.Hour, 720*time.Hour)
	setDur("per_source_timeout", f.PerSourceTimeout, &l.PerSourceTimeout, 3*time.Second, 200*time.Millisecond, 30*time.Second)
	setDur("total_timeout", f.TotalTimeout, &l.TotalTimeout, 10*time.Second, time.Second, 60*time.Second)
	setDur("evidence_cache_ttl", f.EvidenceCacheTTL, &l.EvidenceCacheTTL, 5*time.Minute, 30*time.Second, time.Hour)
	setDur("source_cache_ttl", f.SourceCacheTTL, &l.SourceCacheTTL, 15*time.Second, 0, 5*time.Minute)
	// The freshness profile selects the global age thresholds. An absent
	// value keeps the normal profile, which matches the original thresholds.
	// A present value that is null, not a string, or blank is rejected, because
	// config.schema.json rejects it.
	profilePresent, profile, profileProblem := optionalStringNode(f.FreshnessProfile)
	if profileProblem != "" {
		errs = append(errs, ValidationError{"limits.freshness_profile", profileProblem})
	} else if profilePresent {
		thresholds, perr := evidence.ProfileThresholds(profile)
		if perr != nil {
			errs = append(errs, ValidationError{"limits.freshness_profile", "must be " + orList(evidence.ProfileNames())})
		} else {
			l.FreshnessProfile = profile
			l.FreshnessThresholds = thresholds
		}
	} else {
		thresholds, _ := evidence.ProfileThresholds(evidence.ProfileNormal)
		l.FreshnessProfile = evidence.ProfileNormal
		l.FreshnessThresholds = thresholds
	}
	switch {
	case f.SourceCacheMaxBytes == nil || *f.SourceCacheMaxBytes == 0:
		l.SourceCacheMaxBytes = httpx.DefaultSourceCacheMaxBytes
	case *f.SourceCacheMaxBytes < httpx.MinSourceCacheMaxBytes:
		errs = append(errs, ValidationError{
			"limits.source_cache_max_bytes",
			fmt.Sprintf("must be 0 or >= %d", httpx.MinSourceCacheMaxBytes),
		})
	case *f.SourceCacheMaxBytes > httpx.MaxSourceCacheMaxBytes:
		errs = append(errs, ValidationError{
			"limits.source_cache_max_bytes",
			fmt.Sprintf("must be <= %d", httpx.MaxSourceCacheMaxBytes),
		})
	default:
		l.SourceCacheMaxBytes = *f.SourceCacheMaxBytes
	}

	if l.MaxLogLines <= 0 {
		if l.MaxLogLines < 0 {
			errs = append(errs, ValidationError{"limits.max_log_lines", "must be positive"})
		}
		l.MaxLogLines = 100
	}
	if l.MaxLogLines > 500 {
		errs = append(errs, ValidationError{"limits.max_log_lines", "must be <= 500"})
	}
	if l.MaxEvidenceItems <= 0 {
		if l.MaxEvidenceItems < 0 {
			errs = append(errs, ValidationError{"limits.max_evidence_items", "must be positive"})
		}
		l.MaxEvidenceItems = 200
	}
	if l.MaxEvidenceItems > 1000 {
		errs = append(errs, ValidationError{"limits.max_evidence_items", "must be <= 1000"})
	}
	if f.MaxIncidentBytes == nil {
		l.MaxIncidentBytes = 256 << 10
	} else if *f.MaxIncidentBytes < 8<<10 {
		errs = append(errs, ValidationError{"limits.max_incident_response_bytes", "must be >= 8192"})
	} else if *f.MaxIncidentBytes > 4<<20 {
		errs = append(errs, ValidationError{"limits.max_incident_response_bytes", "must be <= 4194304"})
	} else {
		l.MaxIncidentBytes = *f.MaxIncidentBytes
	}
	if l.MaxLogLineBytes <= 0 {
		if l.MaxLogLineBytes < 0 {
			errs = append(errs, ValidationError{"limits.max_log_line_bytes", "must be positive"})
		}
		l.MaxLogLineBytes = 2048
	}
	if l.MaxLogLineBytes > 16<<10 {
		errs = append(errs, ValidationError{"limits.max_log_line_bytes", "must be <= 16KiB"})
	}
	if l.MaxBodyBytes <= 0 {
		if l.MaxBodyBytes < 0 {
			errs = append(errs, ValidationError{"limits.max_body_bytes", "must be positive"})
		}
		l.MaxBodyBytes = 2 << 20
	}
	if l.MaxBodyBytes > 8<<20 {
		errs = append(errs, ValidationError{"limits.max_body_bytes", "must be <= 8MiB"})
	}
	if f.EvidenceCacheMax == nil {
		l.EvidenceCacheMax = 256
	} else if *f.EvidenceCacheMax < 0 {
		errs = append(errs, ValidationError{"limits.evidence_cache_max", "must be >= 0"})
	} else if *f.EvidenceCacheMax > 1000 {
		errs = append(errs, ValidationError{"limits.evidence_cache_max", "must be <= 1000"})
	} else {
		l.EvidenceCacheMax = *f.EvidenceCacheMax
	}
	if f.EvidenceCacheMaxBytes == nil {
		l.EvidenceCacheMaxBytes = evidence.DefaultCacheMaxBytes
	} else if *f.EvidenceCacheMaxBytes < evidence.MinCacheBytes {
		errs = append(errs, ValidationError{
			"limits.evidence_cache_max_bytes",
			fmt.Sprintf("must be >= %d", evidence.MinCacheBytes),
		})
	} else if *f.EvidenceCacheMaxBytes > evidence.MaxCacheBytes {
		errs = append(errs, ValidationError{
			"limits.evidence_cache_max_bytes",
			fmt.Sprintf("must be <= %d", evidence.MaxCacheBytes),
		})
	} else {
		l.EvidenceCacheMaxBytes = *f.EvidenceCacheMaxBytes
	}
	// The journal byte budget is validated on its own, like the evidence
	// cache budget. The effective value stays zero while the journal is
	// disabled.
	journalBytes := int64(0)
	if f.JournalMaxBytes != nil {
		switch {
		case *f.JournalMaxBytes < evidence.MinCacheBytes:
			errs = append(errs, ValidationError{
				"limits.journal_max_bytes",
				fmt.Sprintf("must be >= %d", evidence.MinCacheBytes),
			})
		case *f.JournalMaxBytes > evidence.MaxCacheBytes:
			errs = append(errs, ValidationError{
				"limits.journal_max_bytes",
				fmt.Sprintf("must be <= %d", evidence.MaxCacheBytes),
			})
		default:
			journalBytes = *f.JournalMaxBytes
		}
	}
	switch {
	case f.JournalMaxEntries == nil || *f.JournalMaxEntries == 0:
		// A zero entry bound disables the journal.
	case *f.JournalMaxEntries < 0:
		errs = append(errs, ValidationError{"limits.journal_max_entries", "must be >= 0"})
	case *f.JournalMaxEntries > evidence.MaxJournalEntries:
		errs = append(errs, ValidationError{"limits.journal_max_entries", fmt.Sprintf("must be <= %d", evidence.MaxJournalEntries)})
	default:
		l.JournalMaxEntries = *f.JournalMaxEntries
		if journalBytes == 0 {
			journalBytes = evidence.DefaultJournalMaxBytes
		}
		l.JournalMaxBytes = journalBytes
	}
	if l.MaxToolCallsPerMinute <= 0 {
		if l.MaxToolCallsPerMinute < 0 {
			errs = append(errs, ValidationError{"limits.max_tool_calls_per_minute", "must be positive"})
		}
		l.MaxToolCallsPerMinute = 120
	}
	if l.MaxToolCallsPerMinute > 1000 {
		errs = append(errs, ValidationError{"limits.max_tool_calls_per_minute", "must be <= 1000"})
	}
	if l.MaxSourceRequestsPerMinute <= 0 {
		if l.MaxSourceRequestsPerMinute < 0 {
			errs = append(errs, ValidationError{"limits.max_source_requests_per_minute", "must be positive"})
		}
		l.MaxSourceRequestsPerMinute = 100
	}
	if l.MaxSourceRequestsPerMinute > 1000 {
		errs = append(errs, ValidationError{"limits.max_source_requests_per_minute", "must be <= 1000"})
	}
	if l.MaxConcurrentSourceRequests <= 0 {
		if l.MaxConcurrentSourceRequests < 0 {
			errs = append(errs, ValidationError{"limits.max_concurrent_source_requests", "must be positive"})
		}
		l.MaxConcurrentSourceRequests = defaultSourceInFlight
	}
	if l.MaxConcurrentSourceRequests > maxSourceInFlight {
		errs = append(errs, ValidationError{"limits.max_concurrent_source_requests", fmt.Sprintf("must be <= %d", maxSourceInFlight)})
	}
	if l.MaxConcurrentTools <= 0 {
		if l.MaxConcurrentTools < 0 {
			errs = append(errs, ValidationError{"limits.max_concurrent_tools", "must be positive"})
		}
		l.MaxConcurrentTools = 8
	}
	if l.MaxConcurrentTools > 64 {
		errs = append(errs, ValidationError{"limits.max_concurrent_tools", "must be <= 64"})
	}
	if l.MaxConcurrentSources <= 0 {
		if l.MaxConcurrentSources < 0 {
			errs = append(errs, ValidationError{"limits.max_concurrent_sources", "must be positive"})
		}
		l.MaxConcurrentSources = DefaultMaxConcurrentSources
	}
	if l.MaxConcurrentSources > MaxMaxConcurrentSources {
		errs = append(errs, ValidationError{"limits.max_concurrent_sources", fmt.Sprintf("must be <= %d", MaxMaxConcurrentSources)})
	}
	if l.TotalTimeout < l.PerSourceTimeout {
		errs = append(errs, ValidationError{"limits.total_timeout", "must be >= per_source_timeout"})
	}
	if l.DefaultWindow > l.MaxIncidentWindow {
		errs = append(errs, ValidationError{"limits.default_window", "must be <= max_incident_window"})
	}
	return l, errs
}

func parseTLS(f fileTLS) (TLS, ValidationErrors) {
	var errs ValidationErrors
	path := strings.TrimSpace(f.CAFile)
	if path == "" {
		return TLS{}, nil
	}
	if len([]rune(path)) > 4096 || hasControl(path) {
		errs = append(errs, ValidationError{"tls.ca_file", "must be a valid path of at most 4096 characters"})
	}
	return TLS{CAFile: path}, errs
}

func parseAudit(f fileAudit) (Audit, ValidationErrors) {
	var errs ValidationErrors
	a := Audit{
		File:     strings.TrimSpace(f.File),
		MaxBytes: int64(f.MaxBytes),
		MaxFiles: f.MaxFiles,
	}
	if a.File == "" {
		return a, nil
	}
	if len([]rune(a.File)) > 4096 || hasControl(a.File) {
		errs = append(errs, ValidationError{"audit.file", "must be a valid path of at most 4096 characters"})
	}
	if a.MaxBytes <= 0 {
		if a.MaxBytes < 0 {
			errs = append(errs, ValidationError{"audit.max_bytes", "must be positive"})
		}
		a.MaxBytes = 10 << 20
	}
	if a.MaxBytes > 100<<20 {
		errs = append(errs, ValidationError{"audit.max_bytes", "must be <= 100MiB"})
	}
	if a.MaxFiles <= 0 {
		if a.MaxFiles < 0 {
			errs = append(errs, ValidationError{"audit.max_files", "must be positive"})
		}
		a.MaxFiles = 3
	}
	if a.MaxFiles > 20 {
		errs = append(errs, ValidationError{"audit.max_files", "must be <= 20"})
	}
	return a, errs
}

// parseSource validates one source. It uses keys only to place an error.
func parseSource(name string, fs fileSource, keys func() yamlKeys) (Source, ValidationErrors) {
	var errs ValidationErrors
	kind := strings.ToLower(strings.TrimSpace(fs.Kind))
	tokenFile := strings.TrimSpace(fs.TokenFile)
	if BindingCodecFor(kind).Kind == "" {
		errs = append(errs, ValidationError{"sources." + name + ".kind", "must be " + orList(BindingKinds())})
	}
	apiVersion := strings.TrimSpace(fs.APIVersion)
	if apiVersion != "" {
		if kind != "docker" {
			errs = append(errs, ValidationError{"sources." + name + ".api_version", "only a docker source accepts api_version"})
		}
		normalized := strings.TrimPrefix(apiVersion, "v")
		if !dockerVersionRe.MatchString(normalized) {
			errs = append(errs, ValidationError{"sources." + name + ".api_version", "must be a version such as 1.56 or v1.56"})
		} else {
			apiVersion = "v" + normalized
		}
	}
	base := strings.TrimSpace(fs.BaseURL)
	if base == "" {
		errs = append(errs, ValidationError{"sources." + name + ".base_url", "required"})
	} else if len([]rune(base)) > 4096 || hasControl(base) {
		errs = append(errs, ValidationError{"sources." + name + ".base_url", "must be a valid URL of at most 4096 characters"})
	} else {
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, ValidationError{"sources." + name + ".base_url", "must be absolute http(s) URL with host"})
		} else if u.User != nil {
			errs = append(errs, ValidationError{"sources." + name + ".base_url", "userinfo is not allowed. Use token_env, token_file, or an auth block"})
		}
		if u != nil && u.RawQuery != "" {
			errs = append(errs, ValidationError{"sources." + name + ".base_url", "query strings are not allowed. Use headers, token_env/token_file, or an auth block"})
		}
		if u != nil && u.Fragment != "" {
			errs = append(errs, ValidationError{"sources." + name + ".base_url", "fragments are not allowed"})
		}
		if u != nil && invalidLockedPath(u.Path) {
			errs = append(errs, ValidationError{"sources." + name + ".base_url", "path contains a control character, backslash, or dot segment"})
		}
		if u != nil && apiVersion != "" && dockerPathRe.MatchString(strings.TrimRight(u.Path, "/")) {
			errs = append(errs, ValidationError{"sources." + name + ".api_version", "base_url already contains an API version prefix"})
		}
	}
	// The version route is an opt-in fixed GET path of the registered
	// destination. The checks use the raw value, like the mTLS file
	// references, so the schema pattern gives the same verdict. They refuse
	// a value that could retarget the request.
	versionRoute := fs.VersionRoute
	if versionRoute != "" && strings.TrimSpace(versionRoute) == "" {
		errs = append(errs, ValidationError{"sources." + name + ".version_route", "must not be blank"})
	}
	if versionRoute != "" {
		switch {
		case len([]rune(versionRoute)) > 1024:
			errs = append(errs, ValidationError{"sources." + name + ".version_route", "must be a path of at most 1024 characters"})
		case !strings.HasPrefix(versionRoute, "/") || strings.HasPrefix(versionRoute, "//"):
			errs = append(errs, ValidationError{"sources." + name + ".version_route", "must be a relative path that starts with one slash"})
		case strings.ContainsAny(versionRoute, "?#"):
			errs = append(errs, ValidationError{"sources." + name + ".version_route", "must not contain a query string or a fragment"})
		case strings.IndexFunc(versionRoute, unicode.IsSpace) >= 0:
			errs = append(errs, ValidationError{"sources." + name + ".version_route", "must not contain whitespace"})
		case invalidLockedPath(versionRoute):
			errs = append(errs, ValidationError{"sources." + name + ".version_route", "path contains a control character, backslash, or dot segment"})
		}
	}
	if fs.CAFile != "" {
		if len([]rune(fs.CAFile)) > 4096 || hasControl(fs.CAFile) {
			errs = append(errs, ValidationError{"sources." + name + ".ca_file", "must be a valid path of at most 4096 characters"})
		}
	}
	// The mTLS pair uses the raw value for the shape checks, like the auth
	// block file references, so the schema pattern gives the same verdict.
	certFile := strings.TrimSpace(fs.ClientCertFile)
	keyFile := strings.TrimSpace(fs.ClientKeyFile)
	for _, f := range []struct{ key, raw, trimmed string }{
		{"client_cert_file", fs.ClientCertFile, certFile},
		{"client_key_file", fs.ClientKeyFile, keyFile},
	} {
		if f.raw != "" && f.trimmed == "" {
			errs = append(errs, ValidationError{"sources." + name + "." + f.key, "must not be blank"})
		}
		if f.raw != "" && (len([]rune(f.raw)) > 4096 || hasControl(f.raw)) {
			errs = append(errs, ValidationError{"sources." + name + "." + f.key, "must be a valid path of at most 4096 characters"})
		}
	}
	if (certFile == "") != (keyFile == "") {
		errs = append(errs, ValidationError{"sources." + name, "set both client_cert_file and client_key_file or neither"})
	}
	var allowedCIDRs []*net.IPNet
	if len(fs.AllowedCIDRs) > 32 {
		errs = append(errs, ValidationError{"sources." + name + ".allowed_cidrs", "must contain at most 32 networks"})
	}
	for index, raw := range fs.AllowedCIDRs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err != nil {
			errs = append(errs, ValidationError{fmt.Sprintf("sources.%s.allowed_cidrs[%d]", name, index), "must be an IPv4 or IPv6 CIDR"})
			continue
		}
		allowedCIDRs = append(allowedCIDRs, network)
	}
	if fs.TokenEnv != "" && fs.TokenFile != "" {
		errs = append(errs, ValidationError{"sources." + name, "set only one of token_env or token_file"})
	}
	if fs.TokenEnv != "" && !envNameRe.MatchString(fs.TokenEnv) {
		errs = append(errs, ValidationError{"sources." + name + ".token_env", "invalid environment variable name"})
	}
	if fs.TokenFile != "" && tokenFile == "" {
		errs = append(errs, ValidationError{"sources." + name + ".token_file", "must not be blank"})
	}
	if len([]rune(tokenFile)) > 4096 || hasControl(tokenFile) {
		errs = append(errs, ValidationError{"sources." + name + ".token_file", "must be a valid path of at most 4096 characters"})
	}
	if kind == "healthchecks" && fs.TokenEnv == "" && tokenFile == "" && fs.Auth.IsZero() {
		errs = append(errs, ValidationError{"sources." + name, "healthchecks requires token_env, token_file, or an auth block"})
	}
	perMinute := fs.MaxRequestsPerMinute
	switch {
	case perMinute < 0:
		errs = append(errs, ValidationError{"sources." + name + ".max_requests_per_minute", "must be positive"})
		perMinute = 0
	case perMinute > 1000:
		errs = append(errs, ValidationError{"sources." + name + ".max_requests_per_minute", "must be <= 1000"})
		perMinute = 0
	}
	inFlight := fs.MaxConcurrentRequests
	switch {
	case inFlight < 0:
		errs = append(errs, ValidationError{"sources." + name + ".max_concurrent_requests", "must be positive"})
		inFlight = 0
	case inFlight > maxSourceInFlight:
		errs = append(errs, ValidationError{
			"sources." + name + ".max_concurrent_requests",
			fmt.Sprintf("must be <= %d", maxSourceInFlight),
		})
		inFlight = 0
	}
	// The per-source freshness profile overrides the global profile. An
	// absent value inherits the global profile, which Parse resolves after
	// parseLimits. A present value that is null, not a string, or blank is
	// rejected, because config.schema.json rejects it.
	profilePresent, profile, profileProblem := optionalStringNode(fs.FreshnessProfile)
	if profileProblem != "" {
		errs = append(errs, ValidationError{"sources." + name + ".freshness_profile", profileProblem})
	} else if profilePresent {
		if _, perr := evidence.ProfileThresholds(profile); perr != nil {
			errs = append(errs, ValidationError{"sources." + name + ".freshness_profile", "must be " + orList(evidence.ProfileNames())})
		}
	}
	// The per-source cache TTL overrides the global source_cache_ttl within
	// the same hard bounds. An absent value inherits the global TTL. An
	// explicit zero disables the source response cache for this source.
	var cacheTTL time.Duration
	cacheTTLSet := false
	cacheTTLPresent, rawCacheTTL, cacheTTLProblem := optionalStringNode(fs.CacheTTL)
	if cacheTTLProblem != "" {
		errs = append(errs, ValidationError{"sources." + name + ".cache_ttl", cacheTTLProblem})
	} else if cacheTTLPresent {
		d, derr := time.ParseDuration(rawCacheTTL)
		if derr != nil {
			errs = append(errs, ValidationError{"sources." + name + ".cache_ttl", "invalid duration"})
		} else if d < 0 || d > 5*time.Minute {
			errs = append(errs, ValidationError{"sources." + name + ".cache_ttl", "must be between 0s and 5m0s"})
		} else {
			cacheTTL = d
			cacheTTLSet = true
		}
	}
	retry, retryErrs := parseRetry("sources."+name+".retry", fs.Retry)
	errs = append(errs, retryErrs...)
	headerNames := make([]string, 0, len(fs.Headers))
	for headerName := range fs.Headers {
		headerNames = append(headerNames, headerName)
	}
	sort.Strings(headerNames)
	if len(headerNames) > maxHeadersPerSource {
		errs = append(errs, ValidationError{"sources." + name + ".headers", "must contain at most 64 headers"})
		headerNames = headerNames[:maxHeadersPerSource]
	}
	seenHeaders := make(map[string]struct{}, len(headerNames))
	for _, hk := range headerNames {
		hv := fs.Headers[hk]
		canonicalName := strings.ToLower(strings.TrimSpace(hk))
		if _, exists := seenHeaders[canonicalName]; exists {
			errs = append(errs, ValidationError{"sources." + name + ".headers", "duplicate header name (case-insensitive)"})
			continue
		}
		seenHeaders[canonicalName] = struct{}{}
		if !headerNameRe.MatchString(hk) {
			errs = append(errs, ValidationError{"sources." + name + ".headers", "invalid header name"})
			continue
		}
		if isSensitiveHeaderName(hk) {
			errs = append(errs, keys().headerError(name, hk, "authentication headers must use token_env/token_file with token_header"))
		}
		if isReservedHeaderName(hk) {
			errs = append(errs, keys().headerError(name, hk, "reserved header name"))
		}
		if len(hv) > 4096 || hasControl(hv) {
			errs = append(errs, keys().headerError(name, hk, "invalid header value"))
		}
		if looksLikeSecret(hk, hv) {
			errs = append(errs, keys().headerError(name, hk, "value looks like a literal secret"))
		}
	}
	th := strings.TrimSpace(fs.TokenHeader)
	if fs.TokenHeader != "" && th == "" {
		errs = append(errs, ValidationError{"sources." + name + ".token_header", "must not be blank"})
	}
	if th != "" {
		if !headerNameRe.MatchString(th) {
			errs = append(errs, ValidationError{"sources." + name + ".token_header", "invalid header name"})
		}
		if isReservedHeaderName(th) {
			errs = append(errs, ValidationError{"sources." + name + ".token_header", "reserved header name"})
		}
		if fs.TokenEnv == "" && tokenFile == "" {
			errs = append(errs, ValidationError{"sources." + name + ".token_header", "requires token_env or token_file"})
		}
	}
	// The effective authentication header comes from token_header or the
	// adapter default. A static header with the same name, in any letter case,
	// would make the request header nondeterministic.
	if fs.TokenEnv != "" || tokenFile != "" {
		effectiveAuth := th
		if effectiveAuth == "" {
			effectiveAuth = "Authorization"
			if kind == "healthchecks" {
				effectiveAuth = "X-Api-Key"
			}
		}
		collision := ""
		for hk := range fs.Headers {
			if strings.EqualFold(strings.TrimSpace(hk), effectiveAuth) {
				collision = hk
				break
			}
		}
		if collision != "" {
			errs = append(errs, keys().headerError(name, collision,
				"conflicts with the effective authentication header "+effectiveAuth))
		}
	}
	authCfg, authErrs := parseAuthSource(name, fs)
	errs = append(errs, authErrs...)
	if len(errs) > 0 {
		return Source{}, errs
	}
	return Source{
		Kind:                  kind,
		BaseURL:               strings.TrimRight(base, "/"),
		APIVersion:            apiVersion,
		VersionRoute:          versionRoute,
		MaxRequestsPerMinute:  perMinute,
		MaxConcurrentRequests: inFlight,
		FreshnessProfile:      profile,
		CacheTTL:              cacheTTL,
		CacheTTLSet:           cacheTTLSet,
		Retry:                 retry,
		CAFile:                strings.TrimSpace(fs.CAFile),
		ClientCertFile:        certFile,
		ClientKeyFile:         keyFile,
		AllowedCIDRs:          allowedCIDRs,
		TokenEnv:              fs.TokenEnv,
		TokenFile:             tokenFile,
		TokenHeader:           th,
		Headers:               fs.Headers,
		Auth:                  authCfg,
	}, nil
}

// parseRetry reads the opt-in retry block of one source. A missing block
// deactivates retries.
func parseRetry(path string, f *fileRetry) (RetryPolicy, ValidationErrors) {
	if f == nil {
		return RetryPolicy{}, nil
	}
	var errs ValidationErrors
	policy := RetryPolicy{
		MaxAttempts:  f.MaxAttempts,
		BaseDelay:    defaultRetryBaseDelay,
		MaxDelay:     defaultRetryMaxDelay,
		TotalTimeout: defaultRetryTotalTimeout,
	}
	if f.MaxAttempts < 2 || f.MaxAttempts > maxRetryAttempts {
		errs = append(errs, ValidationError{
			path + ".max_attempts",
			fmt.Sprintf("must be between 2 and %d", maxRetryAttempts),
		})
	}
	if message := parseBoundedDuration(f.BaseDelay, &policy.BaseDelay, 10*time.Millisecond, 5*time.Second); message != "" {
		errs = append(errs, ValidationError{path + ".base_delay", message})
	}
	if message := parseBoundedDuration(f.MaxDelay, &policy.MaxDelay, 10*time.Millisecond, 30*time.Second); message != "" {
		errs = append(errs, ValidationError{path + ".max_delay", message})
	}
	if message := parseBoundedDuration(f.TotalTimeout, &policy.TotalTimeout, 100*time.Millisecond, 30*time.Second); message != "" {
		errs = append(errs, ValidationError{path + ".total_timeout", message})
	}
	if policy.MaxDelay < policy.BaseDelay {
		errs = append(errs, ValidationError{path + ".max_delay", "must be >= base_delay"})
	}
	if policy.TotalTimeout < policy.BaseDelay {
		errs = append(errs, ValidationError{path + ".total_timeout", "must be >= base_delay"})
	}
	return policy, errs
}

// parseBoundedDuration reads one optional duration. A blank value keeps the
// default. It returns a message for a rejected value.
func parseBoundedDuration(raw string, dest *time.Duration, min, max time.Duration) string {
	if raw == "" {
		return ""
	}
	value, err := time.ParseDuration(raw)
	if err != nil {
		return "invalid duration"
	}
	if value < min || value > max {
		return fmt.Sprintf("must be between %s and %s", min, max)
	}
	*dest = value
	return ""
}

func parseService(path string, f fileService, sources map[string]Source) (Service, ValidationErrors) {
	var errs ValidationErrors
	id := strings.TrimSpace(f.ID)
	if !serviceIDRe.MatchString(id) {
		errs = append(errs, ValidationError{path + ".id", "must match " + serviceIDRe.String()})
	}
	dn := strings.TrimSpace(f.DisplayName)
	if dn == "" {
		dn = id
	}
	if len([]rune(dn)) > maxDisplayNameRunes {
		errs = append(errs, ValidationError{path + ".display_name", "must be <= 256 characters"})
	} else if hasControl(dn) {
		errs = append(errs, ValidationError{path + ".display_name", "must not contain control characters"})
	}
	ss, bindingErrs := f.Sources.validate(path+".sources", sources)
	errs = append(errs, bindingErrs...)
	if len(errs) > 0 {
		return Service{}, errs
	}
	return Service{ID: id, DisplayName: dn, Sources: ss}, nil
}

func checkSourceRef(path, name, wantKind string, sources map[string]Source) *ValidationError {
	if !sourceNameRe.MatchString(name) {
		return &ValidationError{path + ".source", "invalid source reference"}
	}
	src, ok := sources[name]
	if !ok {
		return &ValidationError{path + ".source", "unknown source " + name}
	}
	if src.Kind != wantKind {
		return &ValidationError{path + ".source", fmt.Sprintf("source %s is kind %s, want %s", name, src.Kind, wantKind)}
	}
	return nil
}

func validLokiSelector(sel string) bool {
	if len(sel) > 512 {
		return false
	}
	if hasControl(sel) || strings.ContainsAny(sel, "`") || strings.Contains(sel, "{{") {
		return false
	}
	_, ok := parseLokiSelector(sel)
	return ok
}

// repeatsLokiEqualityLabel reports a repeated equality key in the label set.
// A repeated key is ambiguous, so the configuration is rejected instead of
// choosing first-wins or last-wins. The check does not echo the key or value.
func repeatsLokiEqualityLabel(sel string) bool {
	matchers, ok := parseLokiSelector(sel)
	if !ok {
		return true
	}
	seen := make(map[string]struct{}, len(matchers))
	for _, matcher := range matchers {
		if _, dup := seen[matcher.key]; dup {
			return true
		}
		seen[matcher.key] = struct{}{}
	}
	return false
}

// lokiMatcher is one equality label matcher from a Loki selector.
type lokiMatcher struct {
	key   string
	value string
}

// parseLokiSelector parses the narrow equality-label grammar. It scans each
// quoted value, so a brace or a comma inside a value is data and does not end
// the label set. It accepts only equality matchers and optional |= or |~
// filters. ok is false on a grammar violation and on content that the parser
// does not consume.
func parseLokiSelector(sel string) ([]lokiMatcher, bool) {
	pos := 0
	if pos >= len(sel) || sel[pos] != '{' {
		return nil, false
	}
	pos++
	matchers := make([]lokiMatcher, 0, 4)
	for {
		start := pos
		if pos >= len(sel) || !lokiLabelStart(sel[pos]) {
			return nil, false
		}
		pos++
		for pos < len(sel) && lokiLabelChar(sel[pos]) {
			pos++
		}
		key := sel[start:pos]
		if pos >= len(sel) || sel[pos] != '=' {
			return nil, false
		}
		pos++
		if pos >= len(sel) || sel[pos] != '"' {
			return nil, false
		}
		value, next, ok := lokiQuoted(sel, pos)
		if !ok {
			return nil, false
		}
		pos = next
		matchers = append(matchers, lokiMatcher{key: key, value: value})
		// A comma may follow optional whitespace. A closing brace must follow
		// the value directly.
		afterSpace := pos
		for afterSpace < len(sel) && lokiSpace(sel[afterSpace]) {
			afterSpace++
		}
		if afterSpace < len(sel) && sel[afterSpace] == ',' {
			pos = afterSpace + 1
			for pos < len(sel) && lokiSpace(sel[pos]) {
				pos++
			}
			continue
		}
		if pos < len(sel) && sel[pos] == '}' {
			pos++
			break
		}
		return nil, false
	}
	for pos < len(sel) {
		// A filter may start after optional whitespace. Any other trailing
		// content makes the selector invalid.
		afterSpace := pos
		for afterSpace < len(sel) && lokiSpace(sel[afterSpace]) {
			afterSpace++
		}
		if afterSpace >= len(sel) || sel[afterSpace] != '|' {
			return nil, false
		}
		pos = afterSpace + 1
		for pos < len(sel) && lokiSpace(sel[pos]) {
			pos++
		}
		if pos >= len(sel) || (sel[pos] != '=' && sel[pos] != '~') {
			return nil, false
		}
		pos++
		for pos < len(sel) && lokiSpace(sel[pos]) {
			pos++
		}
		if pos >= len(sel) || sel[pos] != '"' {
			return nil, false
		}
		_, next, ok := lokiQuoted(sel, pos)
		if !ok {
			return nil, false
		}
		pos = next
	}
	return matchers, true
}

// lokiQuoted reads one double-quoted LogQL string that starts at pos. It
// returns the decoded value and the position after the closing quote. A
// backslash escapes the next byte, so an escaped quote does not close the
// string.
func lokiQuoted(sel string, pos int) (string, int, bool) {
	for i := pos + 1; i < len(sel); i++ {
		switch sel[i] {
		case '\\':
			i++
		case '"':
			value, err := strconv.Unquote(sel[pos : i+1])
			if err != nil {
				return "", 0, false
			}
			return value, i + 1, true
		}
	}
	return "", 0, false
}

func lokiLabelStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func lokiLabelChar(b byte) bool {
	return lokiLabelStart(b) || (b >= '0' && b <= '9')
}

func lokiSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// secretShapeRe matches the character set of an encoded credential.
var secretShapeRe = regexp.MustCompile(`^[A-Za-z0-9_\-+/=]{20,}$`)

var (
	lowerSegmentRe = regexp.MustCompile(`^[a-z]+$`)
	shortDigitsRe  = regexp.MustCompile(`^[0-9]{1,4}$`)
)

// looksLikeSecret reports a value that can be a credential. Only the
// X-Scope-OrgID header accepts a long value with word segments, such as a
// tenant identifier.
func looksLikeSecret(header, v string) bool {
	if len(v) >= 20 && secretShapeRe.MatchString(v) {
		if strings.EqualFold(strings.TrimSpace(header), "X-Scope-OrgID") && tenantName(v) {
			return false
		}
		return true
	}
	lv := strings.ToLower(v)
	return strings.HasPrefix(lv, "bearer ") || strings.HasPrefix(lv, "basic ")
}

// tenantName reports a long lowercase name with a separator. Every part is a
// lowercase word or at most four digits. Encoded data does not have that form.
func tenantName(v string) bool {
	if !strings.ContainsAny(v, "-_") {
		return false
	}
	segments := strings.FieldsFunc(v, func(r rune) bool { return r == '-' || r == '_' })
	// An empty part is not a name.
	if len(segments) < 2 || strings.Count(v, "-")+strings.Count(v, "_")+1 != len(segments) {
		return false
	}
	for _, segment := range segments {
		if !lowerSegmentRe.MatchString(segment) && !shortDigitsRe.MatchString(segment) {
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func invalidLockedPath(path string) bool {
	if strings.Contains(path, `\`) || hasControl(path) {
		return true
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

func isSensitiveHeaderName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "proxy-authorization", "x-api-key", "api-key", "cookie", "set-cookie":
		return true
	}
	for _, marker := range []string{"token", "secret", "password", "passwd", "credential", "apikey"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isReservedHeaderName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "host", "content-length", "user-agent", "accept", "connection",
		"transfer-encoding", "trailer", "upgrade", "proxy-connection",
		"keep-alive", "te", "x-loki-response-encoding-flags",
		"content-type", "content-encoding",
		// Method and target overrides can change the effective GET or path
		// when a downstream proxy honors them.
		"x-http-method", "x-http-method-override", "x-method-override",
		"x-original-url", "x-rewrite-url", "x-forwarded-method",
		"x-forwarded-uri", "x-original-uri", "destination", "overwrite",
		// Representation and conditional headers change the body or status
		// rather than the locked destination.
		"accept-encoding", "range", "if-range", "if-match", "if-none-match",
		"if-modified-since", "if-unmodified-since":
		return true
	default:
		return false
	}
}

// ResolveToken gives a source's token, or an empty string.
func ResolveToken(src Source) (string, error) {
	if src.TokenEnv != "" {
		v := strings.TrimSpace(os.Getenv(src.TokenEnv))
		if v == "" {
			return "", fmt.Errorf("environment variable %s is empty", src.TokenEnv)
		}
		if isTemplatePlaceholder(v) {
			return "", fmt.Errorf("token_env: value is a template placeholder")
		}
		if err := checkLegacyToken(v, "token_env"); err != nil {
			return "", err
		}
		return v, nil
	}
	if src.TokenFile != "" {
		v, err := readSecretFile(src.TokenFile)
		if err != nil {
			return "", err
		}
		if isTemplatePlaceholder(v) {
			return "", fmt.Errorf("token_file: value is a template placeholder")
		}
		if err := checkLegacyToken(v, "token_file"); err != nil {
			return "", err
		}
		return v, nil
	}
	return "", nil
}

// checkLegacyToken refuses a legacy token that cannot go into a request
// header. A horizontal tab stays valid, as in v0.3.0. The message does not
// repeat the value.
func checkLegacyToken(value, field string) error {
	for _, r := range value {
		if unicode.IsControl(r) && r != '	' {
			return fmt.Errorf("%s: value must not contain control characters", field)
		}
	}
	return nil
}

// AuthHeaders makes static headers and optional authentication.
// The environment or a file supplies authentication values.
// Header names use canonical spelling so each logical header has one value.
func AuthHeaders(src Source, token string) map[string]string {
	out := map[string]string{}
	for k, v := range src.Headers {
		out[textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(k))] = v
	}
	if token == "" {
		return out
	}
	name := strings.TrimSpace(src.TokenHeader)
	if name == "" {
		if src.Kind == "healthchecks" {
			name = "X-Api-Key"
		} else {
			name = "Authorization"
		}
	}
	name = textproto.CanonicalMIMEHeaderKey(name)
	val := token
	if strings.EqualFold(name, "Authorization") {
		lower := strings.ToLower(token)
		if !strings.HasPrefix(lower, "bearer ") && !strings.HasPrefix(lower, "basic ") {
			val = "Bearer " + token
		}
	}
	out[name] = val
	return out
}

// HasAnyBinding shows if a service has at least one source.
func HasAnyBinding(s Service) bool {
	return s.Sources.Len() > 0
}

func readSecretFile(path string) (string, error) {
	if strings.HasPrefix(path, "file://") {
		u, err := url.Parse(path)
		if err != nil {
			return "", err
		}
		if u.Host != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", errors.New("token file URL must not contain host, userinfo, query, or fragment")
		}
		path = u.Path
		if path == "" {
			path = u.Opaque
		}
	}
	f, st, err := openRegularUnlinkedFile(path)
	if err != nil {
		if strings.Contains(err.Error(), "symlink") {
			return "", errors.New("token file must not be a symlink")
		}
		if strings.Contains(err.Error(), "regular") {
			return "", errors.New("token file is not a regular file")
		}
		return "", err
	}
	defer func() { _ = f.Close() }()
	if st.Size() > 4<<10 {
		return "", errors.New("token file exceeds 4KiB")
	}
	if insecureUnixPermissions(st.Mode()) {
		return "", errors.New("token file is group or world accessible")
	}
	if err := checkCredentialFileACL(path, "token file"); err != nil {
		return "", err
	}
	b, err := io.ReadAll(io.LimitReader(f, (4<<10)+1))
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(b))
	if value == "" {
		return "", errors.New("token file is empty")
	}
	return value, nil
}

func insecureUnixPermissions(mode os.FileMode) bool {
	return runtime.GOOS != "windows" && mode.Perm()&0o077 != 0
}

func openRegularUnlinkedFile(path string) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errors.New("path must not be a symlink")
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("path is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !os.SameFile(info, st) {
		_ = f.Close()
		return nil, nil, errors.New("file changed during the open operation")
	}
	return f, st, nil
}

// LoadExtraCertPool adds PEM certificates from path to the system pool.
// An empty path keeps the TLS defaults. TLS verification stays active.
func LoadExtraCertPool(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, nil
	}
	f, st, err := openRegularUnlinkedFile(path)
	if err != nil {
		return nil, fmt.Errorf("tls.ca_file: %w", err)
	}
	defer func() { _ = f.Close() }()
	if st.Size() > 1<<20 {
		return nil, errors.New("tls.ca_file exceeds 1MiB")
	}
	pem, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return nil, fmt.Errorf("tls.ca_file: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("tls.ca_file: no certificates found")
	}
	return pool, nil
}
