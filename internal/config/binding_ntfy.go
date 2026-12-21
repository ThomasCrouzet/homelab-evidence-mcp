package config

import "strings"

// NtfyRef connects a service to an ntfy topic in the configuration.
type NtfyRef struct {
	Source string
	Topic  string
}

// Kind gives the source kind of the binding.
func (r NtfyRef) Kind() string { return "ntfy" }

// SourceName gives the configured source of the binding.
func (r NtfyRef) SourceName() string { return r.Source }

// fileNtfyRef holds the YAML keys of one ntfy binding.
type fileNtfyRef struct {
	Source string `yaml:"source"`
	Topic  string `yaml:"topic"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "ntfy",
		Rank:           60,
		NewFileBinding: func() any { return &fileNtfyRef{} },
		Validate:       validateNtfyBinding,
	})
}

func validateNtfyBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileNtfyRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid ntfy binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "ntfy", sources); err != nil {
		errs = append(errs, *err)
	}
	topic := strings.TrimSpace(ref.Topic)
	if !topicRe.MatchString(topic) {
		errs = append(errs, ValidationError{path + ".topic", "must match " + topicRe.String()})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return NtfyRef{Source: ref.Source, Topic: topic}, nil
}
