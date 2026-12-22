package config

import (
	"fmt"
	"regexp"
	"strings"
)

// A metric family name follows the Prometheus text grammar. A label name
// follows the same grammar without a colon.
var (
	metricFamilyPattern = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelNamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Bounds of one metrics binding.
const (
	// maxMetricsFamilies bounds the family allowlist of one binding.
	maxMetricsFamilies = 32
	// maxMetricsLabels bounds the label allowlist of one binding.
	maxMetricsLabels = 16
	// maxMetricNameRunes bounds one family or label name.
	maxMetricNameRunes = 200
)

// MetricsRef connects a service to one metrics source. The family allowlist and
// the label allowlist decide the evidence, so no read argument selects them.
type MetricsRef struct {
	Source   string
	Families []string
	Labels   []string
}

// Kind gives the source kind of the binding.
func (r MetricsRef) Kind() string { return "metrics" }

// SourceName gives the configured source of the binding.
func (r MetricsRef) SourceName() string { return r.Source }

// fileMetricsRef holds the YAML keys of one metrics binding. The labels key
// stays a pointer, because an operator must state the label policy: an absent
// key is a fault, and an empty list drops every label.
type fileMetricsRef struct {
	Source   string    `yaml:"source"`
	Families []string  `yaml:"families"`
	Labels   *[]string `yaml:"labels"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "metrics",
		Rank:           90,
		NewFileBinding: func() any { return &fileMetricsRef{} },
		Validate:       validateMetricsBinding,
	})
}

func validateMetricsBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileMetricsRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid metrics binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "metrics", sources); err != nil {
		errs = append(errs, *err)
	}
	families, familyErrs := validateMetricsFamilies(path, ref.Families)
	errs = append(errs, familyErrs...)
	labels, labelErrs := validateMetricsLabels(path, ref.Labels)
	errs = append(errs, labelErrs...)
	if len(errs) > 0 {
		return nil, errs
	}
	return MetricsRef{Source: ref.Source, Families: families, Labels: labels}, nil
}

// validateMetricsFamilies checks the family allowlist. The list is mandatory,
// because a read that selects every family of a large exporter is not evidence.
func validateMetricsFamilies(path string, families []string) ([]string, ValidationErrors) {
	if families == nil {
		return nil, ValidationErrors{{Path: path + ".families", Message: "required"}}
	}
	if len(families) == 0 {
		return nil, ValidationErrors{{Path: path + ".families", Message: "must name at least one family"}}
	}
	if len(families) > maxMetricsFamilies {
		return nil, ValidationErrors{{Path: path + ".families", Message: fmt.Sprintf("must name at most %d families", maxMetricsFamilies)}}
	}
	var errs ValidationErrors
	kept := make([]string, 0, len(families))
	seen := make(map[string]bool, len(families))
	for _, family := range families {
		name := strings.TrimSpace(family)
		if !metricFamilyPattern.MatchString(name) || len(name) > maxMetricNameRunes {
			errs = append(errs, ValidationError{Path: path + ".families", Message: fmt.Sprintf("%q must be a metric family name, for example node_load1", family)})
			continue
		}
		if seen[name] {
			errs = append(errs, ValidationError{Path: path + ".families", Message: "must not repeat " + name})
			continue
		}
		seen[name] = true
		kept = append(kept, name)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return kept, nil
}

// validateMetricsLabels checks the label allowlist. An empty list is valid and
// drops every label.
func validateMetricsLabels(path string, labels *[]string) ([]string, ValidationErrors) {
	if labels == nil {
		return nil, ValidationErrors{{Path: path + ".labels", Message: "required; use [] to drop every label"}}
	}
	raw := *labels
	if len(raw) > maxMetricsLabels {
		return nil, ValidationErrors{{Path: path + ".labels", Message: fmt.Sprintf("must name at most %d labels", maxMetricsLabels)}}
	}
	var errs ValidationErrors
	kept := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, label := range raw {
		name := strings.TrimSpace(label)
		if !labelNamePattern.MatchString(name) || len(name) > maxMetricNameRunes {
			errs = append(errs, ValidationError{Path: path + ".labels", Message: fmt.Sprintf("%q must be a label name, for example instance", label)})
			continue
		}
		if seen[name] {
			errs = append(errs, ValidationError{Path: path + ".labels", Message: "must not repeat " + name})
			continue
		}
		seen[name] = true
		kept = append(kept, name)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return kept, nil
}
