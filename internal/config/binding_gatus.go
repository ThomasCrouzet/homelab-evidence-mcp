package config

import "strings"

// GatusRef connects a service to a gatus endpoint key.
type GatusRef struct {
	Source      string
	EndpointKey string
}

// Kind gives the source kind of the binding.
func (r GatusRef) Kind() string { return "gatus" }

// SourceName gives the configured source of the binding.
func (r GatusRef) SourceName() string { return r.Source }

// fileGatusRef holds the YAML keys of one gatus binding.
type fileGatusRef struct {
	Source      string `yaml:"source"`
	EndpointKey string `yaml:"endpoint_key"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "gatus",
		Rank:           10,
		NewFileBinding: func() any { return &fileGatusRef{} },
		Validate:       validateGatusBinding,
	})
}

func validateGatusBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileGatusRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid gatus binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "gatus", sources); err != nil {
		errs = append(errs, *err)
	}
	endpointKey := strings.TrimSpace(ref.EndpointKey)
	if endpointKey == "" {
		errs = append(errs, ValidationError{path + ".endpoint_key", "required"})
	} else if len([]rune(endpointKey)) > maxBindingRunes {
		errs = append(errs, ValidationError{path + ".endpoint_key", "must be <= 256 characters"})
	} else if hasControl(endpointKey) {
		errs = append(errs, ValidationError{path + ".endpoint_key", "must not contain control characters"})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return GatusRef{Source: ref.Source, EndpointKey: endpointKey}, nil
}
