package config

import (
	"strings"
	"time"
)

// AdGuardHomeRef connects a service to one AdGuard Home source.
type AdGuardHomeRef struct {
	Source string
	// QueryLog enables the bounded query-log read. It is off by default.
	QueryLog bool
	// QueryLogLimit caps the records of one query-log page.
	QueryLogLimit int
	// QueryLogWindow caps the time span of one query-log read.
	QueryLogWindow time.Duration
	// QueryLogRetention is the operator-confirmed log retention. The adapter
	// reports every query-log read as retention_limited regardless.
	QueryLogRetention time.Duration
	// QueryLogReason is the fixed filtering reason that the request sends. A
	// tool argument never changes it.
	QueryLogReason string
}

// Kind gives the source kind of the binding.
func (r AdGuardHomeRef) Kind() string { return "adguard_home" }

// SourceName gives the configured source of the binding.
func (r AdGuardHomeRef) SourceName() string { return r.Source }

// fileAdGuardHomeRef holds the YAML keys of one adguard_home binding.
type fileAdGuardHomeRef struct {
	Source            string `yaml:"source"`
	QueryLog          bool   `yaml:"query_log"`
	QueryLogLimit     *int   `yaml:"query_log_limit"`
	QueryLogWindow    string `yaml:"query_log_window"`
	QueryLogRetention string `yaml:"query_log_retention"`
	QueryLogReason    string `yaml:"query_log_reason"`
}

const (
	adGuardHomeDefaultQueryLogLimit = 100
	adGuardHomeMaxQueryLogLimit     = 500
	adGuardHomeDefaultQueryLogSpan  = 24 * time.Hour
	adGuardHomeMinQueryLogSpan      = time.Minute
	adGuardHomeMaxQueryLogSpan      = 168 * time.Hour
	adGuardHomeDefaultRetention     = 2160 * time.Hour
	adGuardHomeMinRetention         = time.Hour
	adGuardHomeMaxRetention         = 2160 * time.Hour
)

var adGuardHomeReasons = map[string]bool{
	"NotFilteredNotFound":    true,
	"NotFilteredWhiteList":   true,
	"NotFilteredError":       true,
	"FilteredBlackList":      true,
	"FilteredSafeBrowsing":   true,
	"FilteredParental":       true,
	"FilteredInvalid":        true,
	"FilteredSafeSearch":     true,
	"FilteredBlockedService": true,
	"Rewrite":                true,
	"RewriteEtcHosts":        true,
	"RewriteRule":            true,
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "adguard_home",
		Rank:           140,
		NewFileBinding: func() any { return &fileAdGuardHomeRef{} },
		Validate:       validateAdGuardHomeBinding,
	})
}

func validateAdGuardHomeBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileAdGuardHomeRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid adguard_home binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "adguard_home", sources); err != nil {
		errs = append(errs, *err)
	}

	limit := adGuardHomeDefaultQueryLogLimit
	if ref.QueryLogLimit != nil {
		limit = *ref.QueryLogLimit
		if limit < 1 || limit > adGuardHomeMaxQueryLogLimit {
			errs = append(errs, ValidationError{path + ".query_log_limit", "must be between 1 and 500"})
		}
	}

	window := adGuardHomeDefaultQueryLogSpan
	if strings.TrimSpace(ref.QueryLogWindow) != "" {
		if message := parseBoundedDuration(ref.QueryLogWindow, &window, adGuardHomeMinQueryLogSpan, adGuardHomeMaxQueryLogSpan); message != "" {
			errs = append(errs, ValidationError{path + ".query_log_window", message})
		}
	}

	retention := adGuardHomeDefaultRetention
	if strings.TrimSpace(ref.QueryLogRetention) != "" {
		if message := parseBoundedDuration(ref.QueryLogRetention, &retention, adGuardHomeMinRetention, adGuardHomeMaxRetention); message != "" {
			errs = append(errs, ValidationError{path + ".query_log_retention", message})
		}
	}

	reason := strings.TrimSpace(ref.QueryLogReason)
	if reason != "" && !adGuardHomeReasons[reason] {
		errs = append(errs, ValidationError{path + ".query_log_reason", "must name one upstream filtering reason"})
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return AdGuardHomeRef{
		Source:            ref.Source,
		QueryLog:          ref.QueryLog,
		QueryLogLimit:     limit,
		QueryLogWindow:    window,
		QueryLogRetention: retention,
		QueryLogReason:    reason,
	}, nil
}
