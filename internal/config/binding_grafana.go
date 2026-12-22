package config

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

// GrafanaRef connects a service to one Grafana annotations source.
type GrafanaRef struct {
	Source string
	// Tags scopes the read to annotations with every named tag.
	Tags []string
	// DashboardUID scopes the read to one dashboard.
	DashboardUID string
	// Type is the optional annotation type filter: alert or annotation.
	Type string
	// IncludeText lets bounded, redacted annotation text reach the evidence.
	IncludeText bool
	// Limit caps the records of one read.
	Limit int
	// MaxWindow caps the time span of one read.
	MaxWindow time.Duration
}

// Kind gives the source kind of the binding.
func (r GrafanaRef) Kind() string { return "grafana" }

// SourceName gives the configured source of the binding.
func (r GrafanaRef) SourceName() string { return r.Source }

// fileGrafanaRef holds the YAML keys of one grafana binding.
type fileGrafanaRef struct {
	Source       string   `yaml:"source"`
	Tags         []string `yaml:"tags"`
	DashboardUID string   `yaml:"dashboard_uid"`
	Type         string   `yaml:"type"`
	IncludeText  bool     `yaml:"include_text"`
	Limit        *int     `yaml:"limit"`
	MaxWindow    string   `yaml:"max_window"`
}

const (
	grafanaMaxTags         = 16
	grafanaMaxTagRunes     = 64
	grafanaMaxDashboardUID = 64
	grafanaMaxLimit        = 200
	grafanaDefaultLimit    = 100
	grafanaDefaultWindow   = 168 * time.Hour
	grafanaMinWindow       = time.Minute
	grafanaMaxWindow       = 720 * time.Hour
)

var grafanaDashboardUIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "grafana",
		Rank:           210,
		NewFileBinding: func() any { return &fileGrafanaRef{} },
		Validate:       validateGrafanaBinding,
	})
}

func validateGrafanaBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileGrafanaRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid grafana binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "grafana", sources); err != nil {
		errs = append(errs, *err)
	}

	tags := make([]string, 0, len(ref.Tags))
	seenTags := make(map[string]bool, len(ref.Tags))
	switch {
	case len(ref.Tags) > grafanaMaxTags:
		errs = append(errs, ValidationError{path + ".tags", "must list at most 16 tags"})
	default:
		for index, raw := range ref.Tags {
			tag := strings.TrimSpace(raw)
			itemPath := path + ".tags[" + itoa(index) + "]"
			switch {
			case tag == "":
				errs = append(errs, ValidationError{itemPath, "must be a tag of 1 to 64 printable characters"})
			case len([]rune(tag)) > grafanaMaxTagRunes || grafanaHasControl(tag):
				errs = append(errs, ValidationError{itemPath, "must be a tag of 1 to 64 printable characters"})
			case seenTags[tag]:
				errs = append(errs, ValidationError{itemPath, "must not repeat a tag"})
			default:
				seenTags[tag] = true
				tags = append(tags, tag)
			}
		}
	}

	dashboardUID := strings.TrimSpace(ref.DashboardUID)
	if dashboardUID != "" && (len([]rune(dashboardUID)) > grafanaMaxDashboardUID || !grafanaDashboardUIDRe.MatchString(dashboardUID)) {
		errs = append(errs, ValidationError{path + ".dashboard_uid", "must be a dashboard UID of 1 to 64 safe characters"})
	}
	if len(tags) == 0 && dashboardUID == "" {
		errs = append(errs, ValidationError{path + ".tags", "must list at least one tag or set dashboard_uid"})
	}

	kind := strings.TrimSpace(ref.Type)
	if kind != "" && kind != "alert" && kind != "annotation" {
		errs = append(errs, ValidationError{path + ".type", "must be alert or annotation"})
	}

	limit := grafanaDefaultLimit
	if ref.Limit != nil {
		limit = *ref.Limit
		if limit < 1 || limit > grafanaMaxLimit {
			errs = append(errs, ValidationError{path + ".limit", "must be between 1 and 200"})
		}
	}
	maxWindow := grafanaDefaultWindow
	if strings.TrimSpace(ref.MaxWindow) != "" {
		if message := parseBoundedDuration(ref.MaxWindow, &maxWindow, grafanaMinWindow, grafanaMaxWindow); message != "" {
			errs = append(errs, ValidationError{path + ".max_window", message})
		}
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return GrafanaRef{
		Source:       ref.Source,
		Tags:         tags,
		DashboardUID: dashboardUID,
		Type:         kind,
		IncludeText:  ref.IncludeText,
		Limit:        limit,
		MaxWindow:    maxWindow,
	}, nil
}

// hasControl reports a control character in a configured tag.
func grafanaHasControl(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
