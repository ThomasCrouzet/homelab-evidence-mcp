package config

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Binding is one decoded and validated service binding. Each source kind
// declares its own type in its own file.
type Binding interface {
	// Kind gives the source kind of the binding.
	Kind() string
	// SourceName gives the configured source that the binding reads.
	SourceName() string
}

// Sources builds a checked set of bindings. Tests and callers use it when a
// configuration comes from code instead of YAML.
func Sources(bindings ...Binding) ServiceSources {
	ss := ServiceSources{}
	for _, binding := range bindings {
		ss.set(binding)
	}
	return ss
}

// BindingCodec decodes and validates the YAML binding of one source kind.
// A kind registers one codec in its own file, so the strict parser and the
// validation of a binding stay in one place.
type BindingCodec struct {
	// Kind is the YAML key of the binding.
	Kind string
	// Rank orders the kind in coverage, capabilities, summaries, and
	// configuration errors. Lower values come first. Equal ranks use the name.
	Rank int
	// NewFileBinding gives a pointer to the struct that holds the YAML keys
	// of one binding. The decoder fills it and rejects an unknown key.
	NewFileBinding func() any
	// Validate turns a decoded binding into a checked Binding.
	Validate func(file any, path string, sources map[string]Source) (Binding, ValidationErrors)
}

// bindingCodecs changes only while the package initializes.
var bindingCodecs = map[string]BindingCodec{}

// registerBindingCodec adds the codec of one source kind. Call it from an init
// function only. A duplicate kind or an incomplete codec is a programming
// error, so the call fails fast.
func registerBindingCodec(codec BindingCodec) {
	if strings.TrimSpace(codec.Kind) == "" {
		panic("config: binding codec without a kind")
	}
	if codec.NewFileBinding == nil || codec.Validate == nil {
		panic("config: incomplete binding codec for kind " + codec.Kind)
	}
	if _, exists := bindingCodecs[codec.Kind]; exists {
		panic("config: duplicate binding codec for kind " + codec.Kind)
	}
	bindingCodecs[codec.Kind] = codec
}

// BindingKinds gives the registered binding kinds in rank order.
func BindingKinds() []string {
	kinds := make([]string, 0, len(bindingCodecs))
	for kind := range bindingCodecs {
		kinds = append(kinds, kind)
	}
	sort.Slice(kinds, func(i, j int) bool {
		left, right := bindingCodecs[kinds[i]], bindingCodecs[kinds[j]]
		if left.Rank != right.Rank {
			return left.Rank < right.Rank
		}
		return left.Kind < right.Kind
	})
	return kinds
}

// BindingCodecFor gives the registered codec of one kind. An unregistered kind
// gives the zero codec, and the source kind catalog refuses that descriptor.
func BindingCodecFor(kind string) BindingCodec { return bindingCodecs[kind] }

// orList joins the values for an error message.
func orList(values []string) string {
	if len(values) < 2 {
		return strings.Join(values, "")
	}
	last := len(values) - 1
	return strings.Join(values[:last], ", ") + ", or " + values[last]
}

// fileServiceSources holds the decoded YAML bindings of one service by kind.
type fileServiceSources struct {
	byKind map[string]any
}

// UnmarshalYAML decodes the bindings into a struct with one field for each
// registered kind. It uses the function form of the interface, because that
// form keeps the strict decoder, the anchors, and the line numbers of the
// document. The node form starts a decoder that accepts unknown keys.
func (f *fileServiceSources) UnmarshalYAML(unmarshal func(any) error) error {
	kinds := BindingKinds()
	fields := make([]reflect.StructField, 0, len(kinds))
	for index, kind := range kinds {
		fields = append(fields, reflect.StructField{
			Name: fmt.Sprintf("Kind%d", index),
			Type: reflect.TypeOf(bindingCodecs[kind].NewFileBinding()),
			Tag:  reflect.StructTag(fmt.Sprintf("yaml:%q", kind)),
		})
	}
	target := reflect.New(reflect.StructOf(fields))
	if err := unmarshal(target.Interface()); err != nil {
		var typeErr *yaml.TypeError
		if errors.As(err, &typeErr) {
			// The generated type has no name that helps an operator.
			for index, text := range typeErr.Errors {
				typeErr.Errors[index] = strings.ReplaceAll(text, target.Elem().Type().String(), "config.fileServiceSources")
			}
		}
		return err
	}
	f.byKind = make(map[string]any, len(kinds))
	for index, kind := range kinds {
		if field := target.Elem().Field(index); !field.IsNil() {
			f.byKind[kind] = field.Interface()
		}
	}
	return nil
}

// validate checks every binding of one service in rank order.
func (f fileServiceSources) validate(path string, sources map[string]Source) (ServiceSources, ValidationErrors) {
	ss := ServiceSources{}
	var errs ValidationErrors
	for _, kind := range BindingKinds() {
		file, bound := f.byKind[kind]
		if !bound {
			continue
		}
		binding, bindingErrs := bindingCodecs[kind].Validate(file, path+"."+kind, sources)
		if len(bindingErrs) > 0 {
			errs = append(errs, bindingErrs...)
			continue
		}
		ss.set(binding)
	}
	return ss, errs
}
