package config

import "strings"

// AlertmanagerRef connects a service to one Alertmanager source. The filters
// stay in the configuration, so a tool argument cannot change the query.
type AlertmanagerRef struct {
	Source         string
	AlertFilters   []string
	SilenceFilters []string
}

// Kind gives the source kind of the binding.
func (r AlertmanagerRef) Kind() string { return "alertmanager" }

// SourceName gives the configured source of the binding.
func (r AlertmanagerRef) SourceName() string { return r.Source }

// fileAlertmanagerRef holds the YAML keys of one alertmanager binding.
type fileAlertmanagerRef struct {
	Source        string   `yaml:"source"`
	AlertFilter   []string `yaml:"alert_filter"`
	SilenceFilter []string `yaml:"silence_filter"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "alertmanager",
		Rank:           80,
		NewFileBinding: func() any { return &fileAlertmanagerRef{} },
		Validate:       validateAlertmanagerBinding,
	})
}

// Alertmanager filter bounds. One filter is one matcher expression that the
// route receives as a query value.
const (
	alertmanagerFiltersMax = 8
	alertmanagerFilterMax  = 256
)

func validateAlertmanagerBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileAlertmanagerRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid alertmanager binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "alertmanager", sources); err != nil {
		errs = append(errs, *err)
	}
	alerts, alertErrs := checkAlertmanagerFilters(path+".alert_filter", ref.AlertFilter)
	errs = append(errs, alertErrs...)
	silences, silenceErrs := checkAlertmanagerFilters(path+".silence_filter", ref.SilenceFilter)
	errs = append(errs, silenceErrs...)
	if len(errs) > 0 {
		return nil, errs
	}
	return AlertmanagerRef{Source: ref.Source, AlertFilters: alerts, SilenceFilters: silences}, nil
}

// checkAlertmanagerFilters trims and checks one filter list. A filter is a
// matcher expression, so an empty value, a control character, and a value over
// the byte bound are refused instead of repaired.
func checkAlertmanagerFilters(path string, filters []string) ([]string, ValidationErrors) {
	var errs ValidationErrors
	if len(filters) > alertmanagerFiltersMax {
		errs = append(errs, ValidationError{path, "must hold at most 8 filters"})
	}
	out := make([]string, 0, len(filters))
	for _, filter := range filters {
		filter = strings.TrimSpace(filter)
		switch {
		case filter == "":
			errs = append(errs, ValidationError{path, "must not hold an empty filter"})
			continue
		case len(filter) > alertmanagerFilterMax:
			errs = append(errs, ValidationError{path, "must be <= 256 characters"})
			continue
		case hasControl(filter):
			errs = append(errs, ValidationError{path, "must not contain control characters"})
			continue
		}
		out = append(out, filter)
	}
	if len(out) == 0 {
		return nil, errs
	}
	return out, errs
}
