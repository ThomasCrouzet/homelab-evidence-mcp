package config

import "strings"

// BeszelRef connects a service to a Beszel system.
type BeszelRef struct {
	Source     string
	SystemName string
}

// Kind gives the source kind of the binding.
func (r BeszelRef) Kind() string { return "beszel" }

// SourceName gives the configured source of the binding.
func (r BeszelRef) SourceName() string { return r.Source }

// fileBeszelRef holds the YAML keys of one beszel binding.
type fileBeszelRef struct {
	Source     string `yaml:"source"`
	SystemName string `yaml:"system_name"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "beszel",
		Rank:           50,
		NewFileBinding: func() any { return &fileBeszelRef{} },
		Validate:       validateBeszelBinding,
	})
}

func validateBeszelBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileBeszelRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid beszel binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "beszel", sources); err != nil {
		errs = append(errs, *err)
	}
	systemName := strings.TrimSpace(ref.SystemName)
	if systemName == "" {
		errs = append(errs, ValidationError{path + ".system_name", "required"})
	} else if len([]rune(systemName)) > maxBindingRunes {
		errs = append(errs, ValidationError{path + ".system_name", "must be <= 256 characters"})
	} else if hasControl(systemName) {
		errs = append(errs, ValidationError{path + ".system_name", "must not contain control characters"})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return BeszelRef{Source: ref.Source, SystemName: systemName}, nil
}
