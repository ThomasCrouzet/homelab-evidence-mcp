package config

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// PrometheusQuery names one PromQL expression that the operator allows.
type PrometheusQuery struct {
	// Name is the operator name of the query. It becomes the source id.
	Name string
	// Expression is the fixed PromQL expression. No tool argument changes it.
	Expression string
	// WarningBelow marks a value below the threshold as a warning.
	WarningBelow *float64
}

// GoString prints the threshold value and not its address. The server compares
// bindings by their Go text, so two equal bindings need equal text.
func (q PrometheusQuery) GoString() string {
	threshold := "none"
	if q.WarningBelow != nil {
		threshold = strconv.FormatFloat(*q.WarningBelow, 'g', -1, 64)
	}
	return fmt.Sprintf("{%q %q %s}", q.Name, q.Expression, threshold)
}

// PrometheusRef connects a service to named PromQL queries of a Prometheus
// source.
type PrometheusRef struct {
	Source string
	// Queries is the allowlist of named expressions.
	Queries []PrometheusQuery
	// Metrics is the allowlist of metric names that may reach the evidence.
	Metrics []string
	// Labels is the allowlist of label names that may reach the evidence.
	Labels []string
	// Rules names the alerting and recording rules of the service. The adapter
	// reads no rule and no alert when the list is empty.
	Rules []string
	// Step is the fixed sample step of a range read.
	Step time.Duration
	// SeriesLimit caps the series of one query.
	SeriesLimit int
	// SampleLimit caps the samples of one series in a range read.
	SampleLimit int
	// Retention is the configured retention of the Prometheus server.
	Retention time.Duration
}

// Kind gives the source kind of the binding.
func (r PrometheusRef) Kind() string { return "prometheus" }

// SourceName gives the configured source of the binding.
func (r PrometheusRef) SourceName() string { return r.Source }

// filePrometheusRef holds the YAML keys of one prometheus binding.
type filePrometheusRef struct {
	Source      string                `yaml:"source"`
	Queries     []filePrometheusQuery `yaml:"queries"`
	Metrics     []string              `yaml:"metrics"`
	Labels      []string              `yaml:"labels"`
	Rules       []string              `yaml:"rules"`
	Step        string                `yaml:"step"`
	Retention   string                `yaml:"retention"`
	SeriesLimit *int                  `yaml:"series_limit"`
	SampleLimit *int                  `yaml:"sample_limit"`
}

// filePrometheusQuery holds the YAML keys of one named query.
type filePrometheusQuery struct {
	Name         string   `yaml:"name"`
	Query        string   `yaml:"query"`
	WarningBelow *float64 `yaml:"warning_below"`
}

const (
	prometheusDefaultSeriesLimit = 100
	prometheusDefaultSampleLimit = 100
	prometheusMaxQueries         = 16
	prometheusMaxMetrics         = 64
	prometheusMaxLabels          = 32
	prometheusMaxRules           = 64
	prometheusMaxRuleRunes       = 128
	prometheusMaxNameRunes       = 64
	prometheusMaxExpressionRunes = 1024
	prometheusMaxMetricRunes     = 256
	prometheusMaxLabelRunes      = 128
	prometheusMinStep            = time.Second
	prometheusMaxStep            = 24 * time.Hour
	prometheusMinRetention       = time.Hour
	prometheusMaxRetention       = 10 * 365 * 24 * time.Hour
	prometheusMaxSeries          = 1000
	prometheusMaxSamples         = 1000
)

var (
	prometheusQueryNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)
	prometheusMetricRe    = regexp.MustCompile(`^[A-Za-z_:][A-Za-z0-9_:]*$`)
	prometheusLabelRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "prometheus",
		Rank:           70,
		NewFileBinding: func() any { return &filePrometheusRef{} },
		Validate:       validatePrometheusBinding,
	})
}

func validatePrometheusBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*filePrometheusRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid prometheus binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "prometheus", sources); err != nil {
		errs = append(errs, *err)
	}

	queries := make([]PrometheusQuery, 0, len(ref.Queries))
	seen := map[string]bool{}
	switch {
	case len(ref.Queries) == 0:
		errs = append(errs, ValidationError{path + ".queries", "required"})
	case len(ref.Queries) > prometheusMaxQueries:
		errs = append(errs, ValidationError{path + ".queries", "must have <= 16 entries"})
	}
	for i, entry := range ref.Queries {
		entryPath := path + ".queries[" + strconv.Itoa(i) + "]"
		name := strings.TrimSpace(entry.Name)
		switch {
		case name == "":
			errs = append(errs, ValidationError{entryPath + ".name", "required"})
		case !prometheusQueryNameRe.MatchString(name):
			errs = append(errs, ValidationError{entryPath + ".name", "must match " + prometheusQueryNameRe.String()})
		case seen[name]:
			errs = append(errs, ValidationError{entryPath + ".name", "must be unique"})
		}
		seen[name] = true
		expression := strings.TrimSpace(entry.Query)
		switch {
		case expression == "":
			errs = append(errs, ValidationError{entryPath + ".query", "required"})
		case len([]rune(expression)) > prometheusMaxExpressionRunes:
			errs = append(errs, ValidationError{entryPath + ".query", "must be <= 1024 characters"})
		case hasControl(expression):
			errs = append(errs, ValidationError{entryPath + ".query", "must not contain control characters"})
		}
		if entry.WarningBelow != nil && (math.IsNaN(*entry.WarningBelow) || math.IsInf(*entry.WarningBelow, 0)) {
			errs = append(errs, ValidationError{entryPath + ".warning_below", "must be a finite number"})
		}
		queries = append(queries, PrometheusQuery{Name: name, Expression: expression, WarningBelow: entry.WarningBelow})
	}

	metrics := make([]string, 0, len(ref.Metrics))
	switch {
	case len(ref.Metrics) == 0:
		errs = append(errs, ValidationError{path + ".metrics", "required"})
	case len(ref.Metrics) > prometheusMaxMetrics:
		errs = append(errs, ValidationError{path + ".metrics", "must have <= 64 entries"})
	}
	seenMetric := map[string]bool{}
	for i, name := range ref.Metrics {
		switch {
		case !prometheusMetricRe.MatchString(name) || len(name) > prometheusMaxMetricRunes:
			errs = append(errs, ValidationError{path + ".metrics[" + strconv.Itoa(i) + "]", "must be a metric name"})
		case seenMetric[name]:
			errs = append(errs, ValidationError{path + ".metrics[" + strconv.Itoa(i) + "]", "must be unique"})
		}
		seenMetric[name] = true
		metrics = append(metrics, name)
	}

	labels := make([]string, 0, len(ref.Labels))
	switch {
	case len(ref.Labels) == 0:
		errs = append(errs, ValidationError{path + ".labels", "required"})
	case len(ref.Labels) > prometheusMaxLabels:
		errs = append(errs, ValidationError{path + ".labels", "must have <= 32 entries"})
	}
	seenLabel := map[string]bool{}
	for i, name := range ref.Labels {
		switch {
		case name == "__name__":
			errs = append(errs, ValidationError{path + ".labels[" + strconv.Itoa(i) + "]", "must not name the metric label"})
		case !prometheusLabelRe.MatchString(name) || len(name) > prometheusMaxLabelRunes:
			errs = append(errs, ValidationError{path + ".labels[" + strconv.Itoa(i) + "]", "must be a label name"})
		case seenLabel[name]:
			errs = append(errs, ValidationError{path + ".labels[" + strconv.Itoa(i) + "]", "must be unique"})
		}
		seenLabel[name] = true
		labels = append(labels, name)
	}

	rules := make([]string, 0, len(ref.Rules))
	if len(ref.Rules) > prometheusMaxRules {
		errs = append(errs, ValidationError{path + ".rules", "must have <= 64 entries"})
	}
	for i, name := range ref.Rules {
		entryPath := path + ".rules[" + strconv.Itoa(i) + "]"
		switch {
		case name == "" || name != strings.TrimSpace(name) || hasControl(name) || len([]rune(name)) > prometheusMaxRuleRunes:
			errs = append(errs, ValidationError{entryPath, "must be a rule name of 1 to 128 characters"})
		case slices.Contains(rules, name):
			errs = append(errs, ValidationError{entryPath, "must be unique"})
		}
		rules = append(rules, name)
	}

	var step time.Duration
	if strings.TrimSpace(ref.Step) == "" {
		errs = append(errs, ValidationError{path + ".step", "required"})
	} else if message := parseBoundedDuration(ref.Step, &step, prometheusMinStep, prometheusMaxStep); message != "" {
		errs = append(errs, ValidationError{path + ".step", message})
	}
	var retention time.Duration
	if strings.TrimSpace(ref.Retention) == "" {
		errs = append(errs, ValidationError{path + ".retention", "required"})
	} else if message := parseBoundedDuration(ref.Retention, &retention, prometheusMinRetention, prometheusMaxRetention); message != "" {
		errs = append(errs, ValidationError{path + ".retention", message})
	}

	seriesLimit := prometheusDefaultSeriesLimit
	if ref.SeriesLimit != nil {
		seriesLimit = *ref.SeriesLimit
		if seriesLimit < 1 || seriesLimit > prometheusMaxSeries {
			errs = append(errs, ValidationError{path + ".series_limit", "must be between 1 and 1000"})
		}
	}
	sampleLimit := prometheusDefaultSampleLimit
	if ref.SampleLimit != nil {
		sampleLimit = *ref.SampleLimit
		if sampleLimit < 1 || sampleLimit > prometheusMaxSamples {
			errs = append(errs, ValidationError{path + ".sample_limit", "must be between 1 and 1000"})
		}
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return PrometheusRef{
		Source:      ref.Source,
		Queries:     queries,
		Metrics:     metrics,
		Labels:      labels,
		Rules:       rules,
		Step:        step,
		SeriesLimit: seriesLimit,
		SampleLimit: sampleLimit,
		Retention:   retention,
	}, nil
}
