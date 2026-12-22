package config

import (
	"regexp"
	"strings"
)

const (
	uptimeKumaMaxMonitors     = 64
	uptimeKumaMaxMonitorRunes = 256
)

var uptimeKumaSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// UptimeKumaRef connects a service to one Uptime Kuma status page and the
// monitors that the service reads from it. A monitor is a numeric monitor id
// or a published monitor name.
type UptimeKumaRef struct {
	Source   string
	Slug     string
	Monitors []string
}

// Kind gives the source kind of the binding.
func (r UptimeKumaRef) Kind() string { return "uptime_kuma" }

// SourceName gives the configured source of the binding.
func (r UptimeKumaRef) SourceName() string { return r.Source }

// fileUptimeKumaRef holds the YAML keys of one uptime_kuma binding.
type fileUptimeKumaRef struct {
	Source   string   `yaml:"source"`
	Slug     string   `yaml:"slug"`
	Monitors []string `yaml:"monitors"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "uptime_kuma",
		Rank:           190,
		NewFileBinding: func() any { return &fileUptimeKumaRef{} },
		Validate:       validateUptimeKumaBinding,
	})
}

func validateUptimeKumaBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileUptimeKumaRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid uptime_kuma binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "uptime_kuma", sources); err != nil {
		errs = append(errs, *err)
	}

	slug := strings.TrimSpace(ref.Slug)
	if slug == "" {
		errs = append(errs, ValidationError{path + ".slug", "required"})
	} else if !uptimeKumaSlugRe.MatchString(slug) {
		errs = append(errs, ValidationError{path + ".slug", "must be 1 to 64 lowercase letters, digits, dots, underscores, or hyphens"})
	}

	monitors := make([]string, 0, len(ref.Monitors))
	seen := make(map[string]bool, len(ref.Monitors))
	if len(ref.Monitors) == 0 {
		errs = append(errs, ValidationError{path + ".monitors", "must contain between 1 and 64 monitors"})
	}
	if len(ref.Monitors) > uptimeKumaMaxMonitors {
		errs = append(errs, ValidationError{path + ".monitors", "must contain at most 64 monitors"})
	}
	for _, raw := range ref.Monitors {
		monitor := strings.TrimSpace(raw)
		if monitor == "" {
			errs = append(errs, ValidationError{path + ".monitors", "must contain a non-empty monitor id or name"})
			continue
		}
		if len([]rune(monitor)) > uptimeKumaMaxMonitorRunes {
			errs = append(errs, ValidationError{path + ".monitors", "must be <= 256 characters"})
			continue
		}
		if hasControl(monitor) {
			errs = append(errs, ValidationError{path + ".monitors", "must not contain control characters"})
			continue
		}
		if seen[monitor] {
			errs = append(errs, ValidationError{path + ".monitors", "must not repeat a monitor"})
			continue
		}
		seen[monitor] = true
		monitors = append(monitors, monitor)
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return UptimeKumaRef{
		Source:   ref.Source,
		Slug:     slug,
		Monitors: monitors,
	}, nil
}
