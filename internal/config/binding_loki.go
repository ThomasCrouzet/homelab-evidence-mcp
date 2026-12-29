package config

import (
	"strings"
	"time"
)

// LokiRef connects a service to a LogQL selector from the configuration.
type LokiRef struct {
	Source   string
	Selector string
	// Retention is the operator-stated retention span of the Loki server.
	// Zero means that the operator did not state a retention, so a windowed
	// read reports unknown history coverage.
	Retention time.Duration
}

// Kind gives the source kind of the binding.
func (r LokiRef) Kind() string { return "loki" }

// SourceName gives the configured source of the binding.
func (r LokiRef) SourceName() string { return r.Source }

// fileLokiRef holds the YAML keys of one loki binding.
type fileLokiRef struct {
	Source    string `yaml:"source"`
	Selector  string `yaml:"selector"`
	Retention string `yaml:"retention"`
}

const (
	lokiMinRetention = time.Hour
	lokiMaxRetention = 8760 * time.Hour
)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "loki",
		Rank:           30,
		NewFileBinding: func() any { return &fileLokiRef{} },
		Validate:       validateLokiBinding,
	})
}

func validateLokiBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileLokiRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid loki binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "loki", sources); err != nil {
		errs = append(errs, *err)
	}
	sel := strings.TrimSpace(ref.Selector)
	if sel == "" {
		errs = append(errs, ValidationError{path + ".selector", "required"})
	} else if !validLokiSelector(sel) {
		errs = append(errs, ValidationError{path + ".selector", "must be a simple label selector {k=\"v\"} with optional |= filters"})
	} else if repeatsLokiEqualityLabel(sel) {
		errs = append(errs, ValidationError{path + ".selector", "must not repeat an equality label key"})
	}
	var retention time.Duration
	if message := parseBoundedDuration(strings.TrimSpace(ref.Retention), &retention, lokiMinRetention, lokiMaxRetention); message != "" {
		errs = append(errs, ValidationError{path + ".retention", message})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return LokiRef{Source: ref.Source, Selector: sel, Retention: retention}, nil
}
