package config

import (
	"regexp"
	"strings"
	"time"
)

// OpensearchRef connects a service to one OpenSearch source. A binding
// without Indices reads cluster health only.
type OpensearchRef struct {
	Source         string
	Indices        []string
	Query          string
	TimeField      string
	MessageField   string
	SeverityField  string
	Product        string
	Fields         []string
	Size           int
	Timeout        time.Duration
	TerminateAfter int
	MaxWindow      time.Duration
}

// Kind gives the source kind of the binding.
func (r OpensearchRef) Kind() string { return "opensearch" }

// SourceName gives the configured source of the binding.
func (r OpensearchRef) SourceName() string { return r.Source }

// fileOpensearchRef holds the YAML keys of one opensearch binding.
type fileOpensearchRef struct {
	Source         string   `yaml:"source"`
	Indices        []string `yaml:"indices"`
	Query          string   `yaml:"query"`
	TimeField      string   `yaml:"time_field"`
	MessageField   string   `yaml:"message_field"`
	SeverityField  string   `yaml:"severity_field"`
	Product        string   `yaml:"product"`
	Fields         []string `yaml:"fields"`
	Size           *int     `yaml:"size"`
	Timeout        string   `yaml:"timeout"`
	TerminateAfter *int     `yaml:"terminate_after"`
	MaxWindow      string   `yaml:"max_window"`
}

const (
	opensearchDefaultSize           = 100
	opensearchMaxSize               = 500
	opensearchDefaultTimeout        = time.Second
	opensearchMinTimeout            = 100 * time.Millisecond
	opensearchMaxTimeout            = 10 * time.Second
	opensearchDefaultTerminateAfter = 10000
	opensearchMaxTerminateAfter     = 100000
	opensearchDefaultMaxWindow      = 24 * time.Hour
	opensearchMinMaxWindow          = time.Minute
	opensearchMaxMaxWindow          = 168 * time.Hour
	opensearchMaxIndices            = 8
	opensearchMaxFields             = 32
	opensearchMaxQueryBytes         = 1024
)

var (
	opensearchIndexRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._*-]{0,127}$`)
	opensearchFieldRe = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9@._-]{0,127}$`)
)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "opensearch",
		Rank:           180,
		NewFileBinding: func() any { return &fileOpensearchRef{} },
		Validate:       validateOpensearchBinding,
	})
}

func validateOpensearchBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileOpensearchRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid opensearch binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "opensearch", sources); err != nil {
		errs = append(errs, *err)
	}
	query := strings.TrimSpace(ref.Query)
	timeField := strings.TrimSpace(ref.TimeField)
	messageField := strings.TrimSpace(ref.MessageField)
	severityField := strings.TrimSpace(ref.SeverityField)
	product := strings.TrimSpace(ref.Product)
	if product == "" {
		product = "opensearch"
	}
	size := opensearchDefaultSize
	if ref.Size != nil {
		size = *ref.Size
		if size < 1 || size > opensearchMaxSize {
			errs = append(errs, ValidationError{path + ".size", "must be between 1 and 500"})
		}
	}
	timeout := opensearchDefaultTimeout
	if strings.TrimSpace(ref.Timeout) != "" {
		if message := parseBoundedDuration(ref.Timeout, &timeout, opensearchMinTimeout, opensearchMaxTimeout); message != "" {
			errs = append(errs, ValidationError{path + ".timeout", message})
		}
	}
	terminate := opensearchDefaultTerminateAfter
	if ref.TerminateAfter != nil {
		terminate = *ref.TerminateAfter
		if terminate < 1 || terminate > opensearchMaxTerminateAfter {
			errs = append(errs, ValidationError{path + ".terminate_after", "must be between 1 and 100000"})
		}
	}
	maxWindow := opensearchDefaultMaxWindow
	if strings.TrimSpace(ref.MaxWindow) != "" {
		if message := parseBoundedDuration(ref.MaxWindow, &maxWindow, opensearchMinMaxWindow, opensearchMaxMaxWindow); message != "" {
			errs = append(errs, ValidationError{path + ".max_window", message})
		}
	}
	if len(ref.Indices) == 0 {
		if query != "" {
			errs = append(errs, ValidationError{path + ".query", "requires an index list"})
		}
		if timeField != "" {
			errs = append(errs, ValidationError{path + ".time_field", "requires an index list"})
		}
		if messageField != "" {
			errs = append(errs, ValidationError{path + ".message_field", "requires an index list"})
		}
		if severityField != "" {
			errs = append(errs, ValidationError{path + ".severity_field", "requires an index list"})
		}
		if len(ref.Fields) > 0 {
			errs = append(errs, ValidationError{path + ".fields", "requires an index list"})
		}
		if ref.Size != nil {
			errs = append(errs, ValidationError{path + ".size", "requires an index list"})
		}
		if strings.TrimSpace(ref.Timeout) != "" {
			errs = append(errs, ValidationError{path + ".timeout", "requires an index list"})
		}
		if ref.TerminateAfter != nil {
			errs = append(errs, ValidationError{path + ".terminate_after", "requires an index list"})
		}
		if strings.TrimSpace(ref.MaxWindow) != "" {
			errs = append(errs, ValidationError{path + ".max_window", "requires an index list"})
		}
		if len(errs) > 0 {
			return nil, errs
		}
		return OpensearchRef{Source: ref.Source, Size: size, Timeout: timeout, TerminateAfter: terminate, MaxWindow: maxWindow}, nil
	}

	indices := make([]string, 0, len(ref.Indices))
	if len(ref.Indices) > opensearchMaxIndices {
		errs = append(errs, ValidationError{path + ".indices", "must list at most 8 indices"})
	}
	seenIndex := make(map[string]bool, len(ref.Indices))
	for _, raw := range ref.Indices {
		index := strings.TrimSpace(raw)
		if !opensearchIndexRe.MatchString(index) {
			errs = append(errs, ValidationError{path + ".indices", "must be index names of 1 to 128 safe characters"})
			continue
		}
		if index == "*" || index == "_all" || strings.HasPrefix(index, "_") {
			errs = append(errs, ValidationError{path + ".indices", "must not name a wildcard or a system index"})
			continue
		}
		if seenIndex[index] {
			errs = append(errs, ValidationError{path + ".indices", "must not repeat an index"})
			continue
		}
		seenIndex[index] = true
		indices = append(indices, index)
	}
	if query == "" {
		errs = append(errs, ValidationError{path + ".query", "is required with an index list"})
	} else if len(query) > opensearchMaxQueryBytes || hasControl(query) {
		errs = append(errs, ValidationError{path + ".query", "must be one line of at most 1024 bytes"})
	}
	if timeField == "" {
		errs = append(errs, ValidationError{path + ".time_field", "is required with an index list"})
	} else if !opensearchFieldRe.MatchString(timeField) {
		errs = append(errs, ValidationError{path + ".time_field", "must be a safe field name"})
	}
	if messageField == "" {
		errs = append(errs, ValidationError{path + ".message_field", "is required with an index list"})
	} else if !opensearchFieldRe.MatchString(messageField) {
		errs = append(errs, ValidationError{path + ".message_field", "must be a safe field name"})
	}
	fields := make([]string, 0, len(ref.Fields))
	if len(ref.Fields) == 0 {
		errs = append(errs, ValidationError{path + ".fields", "must list at least one field"})
	} else if len(ref.Fields) > opensearchMaxFields {
		errs = append(errs, ValidationError{path + ".fields", "must list at most 32 fields"})
	}
	seenField := make(map[string]bool, len(ref.Fields))
	for _, raw := range ref.Fields {
		field := strings.TrimSpace(raw)
		if !opensearchFieldRe.MatchString(field) {
			errs = append(errs, ValidationError{path + ".fields", "must be safe field names"})
			continue
		}
		if seenField[field] {
			errs = append(errs, ValidationError{path + ".fields", "must not repeat a field"})
			continue
		}
		seenField[field] = true
		fields = append(fields, field)
	}
	if timeField != "" && opensearchFieldRe.MatchString(timeField) && !seenField[timeField] {
		errs = append(errs, ValidationError{path + ".time_field", "must name one allowlisted field"})
	}
	if product != "opensearch" && product != "elasticsearch" {
		errs = append(errs, ValidationError{path + ".product", "must be opensearch or elasticsearch"})
	}
	if messageField != "" && opensearchFieldRe.MatchString(messageField) && !seenField[messageField] {
		errs = append(errs, ValidationError{path + ".message_field", "must name one allowlisted field"})
	}
	if severityField != "" {
		switch {
		case !opensearchFieldRe.MatchString(severityField):
			errs = append(errs, ValidationError{path + ".severity_field", "must be a safe field name"})
		case severityField == messageField:
			errs = append(errs, ValidationError{path + ".severity_field", "must not name the message field"})
		case !seenField[severityField]:
			errs = append(errs, ValidationError{path + ".severity_field", "must name one allowlisted field"})
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return OpensearchRef{
		Source:         ref.Source,
		Indices:        indices,
		Query:          query,
		TimeField:      timeField,
		MessageField:   messageField,
		SeverityField:  severityField,
		Product:        product,
		Fields:         fields,
		Size:           size,
		Timeout:        timeout,
		TerminateAfter: terminate,
		MaxWindow:      maxWindow,
	}, nil
}
