package config

import (
	"regexp"
	"strings"
)

// OpnsenseRef connects a service to the named objects of one OPNsense source.
// The gateway, interface, and service lists are allowlists. An empty list reads
// no object of that kind.
type OpnsenseRef struct {
	Source string
	// Gateways names the gateways that the binding reads.
	Gateways []string
	// Interfaces names the interfaces that the binding reads.
	Interfaces []string
	// Services names the services that the binding reads.
	Services []string
}

// Kind gives the source kind of the binding.
func (r OpnsenseRef) Kind() string { return "opnsense" }

// SourceName gives the configured source of the binding.
func (r OpnsenseRef) SourceName() string { return r.Source }

// fileOpnsenseRef holds the YAML keys of one opnsense binding.
type fileOpnsenseRef struct {
	Source     string   `yaml:"source"`
	Gateways   []string `yaml:"gateways"`
	Interfaces []string `yaml:"interfaces"`
	Services   []string `yaml:"services"`
}

const (
	opnsenseMaxNameRunes = 64
	opnsenseMaxNames     = 64
)

var opnsenseNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "opnsense",
		Rank:           130,
		NewFileBinding: func() any { return &fileOpnsenseRef{} },
		Validate:       validateOpnsenseBinding,
	})
}

func validateOpnsenseBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileOpnsenseRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid opnsense binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "opnsense", sources); err != nil {
		errs = append(errs, *err)
	}

	checkNames := func(field, label string, values []string) []string {
		trimmed := make([]string, 0, len(values))
		seen := map[string]bool{}
		if len(values) > opnsenseMaxNames {
			errs = append(errs, ValidationError{path + "." + field, "must list at most 64 names"})
			return trimmed
		}
		for _, value := range values {
			name := strings.TrimSpace(value)
			if name == "" || len([]rune(name)) > opnsenseMaxNameRunes || !opnsenseNameRe.MatchString(name) {
				errs = append(errs, ValidationError{
					path + "." + field,
					"must be " + label + " names of 1 to 64 safe characters",
				})
				continue
			}
			if seen[name] {
				errs = append(errs, ValidationError{path + "." + field, "must not repeat a name"})
				continue
			}
			seen[name] = true
			trimmed = append(trimmed, name)
		}
		return trimmed
	}

	gateways := checkNames("gateways", "gateway", ref.Gateways)
	interfaces := checkNames("interfaces", "interface", ref.Interfaces)
	services := checkNames("services", "service", ref.Services)

	if len(errs) > 0 {
		return nil, errs
	}
	return OpnsenseRef{
		Source:     ref.Source,
		Gateways:   gateways,
		Interfaces: interfaces,
		Services:   services,
	}, nil
}
