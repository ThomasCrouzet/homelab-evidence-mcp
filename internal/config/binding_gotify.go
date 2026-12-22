package config

import (
	"strings"
	"time"
)

// GotifyRef connects a service to one Gotify application.
type GotifyRef struct {
	Source string
	// ApplicationID is the configured application id. The adapter reads the
	// message history of this application only.
	ApplicationID int
	// IncludeTitle puts the title text into the evidence. It is off by
	// default.
	IncludeTitle bool
	// IncludeMessage puts the message body into the evidence. It is off by
	// default.
	IncludeMessage bool
	// Retention is the configured retention span of the server. Zero means
	// that the operator did not state a retention.
	Retention time.Duration
}

// Kind gives the source kind of the binding.
func (r GotifyRef) Kind() string { return "gotify" }

// SourceName gives the configured source of the binding.
func (r GotifyRef) SourceName() string { return r.Source }

// fileGotifyRef holds the YAML keys of one gotify binding.
type fileGotifyRef struct {
	Source         string `yaml:"source"`
	ApplicationID  *int   `yaml:"application_id"`
	IncludeTitle   bool   `yaml:"include_title"`
	IncludeMessage bool   `yaml:"include_message"`
	Retention      string `yaml:"retention"`
}

const (
	gotifyMinRetention = time.Hour
	gotifyMaxRetention = 8760 * time.Hour
	// gotifyMaxApplicationID is the largest value of the uint field that the
	// server returns as appid.
	gotifyMaxApplicationID = 4294967295
)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "gotify",
		Rank:           220,
		NewFileBinding: func() any { return &fileGotifyRef{} },
		Validate:       validateGotifyBinding,
	})
}

func validateGotifyBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileGotifyRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid gotify binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "gotify", sources); err != nil {
		errs = append(errs, *err)
	}
	applicationID := 0
	if ref.ApplicationID == nil {
		errs = append(errs, ValidationError{path + ".application_id", "required"})
	} else {
		applicationID = *ref.ApplicationID
		if applicationID < 1 || applicationID > gotifyMaxApplicationID {
			errs = append(errs, ValidationError{path + ".application_id", "must be between 1 and 4294967295"})
		}
	}
	var retention time.Duration
	if message := parseBoundedDuration(strings.TrimSpace(ref.Retention), &retention, gotifyMinRetention, gotifyMaxRetention); message != "" {
		errs = append(errs, ValidationError{path + ".retention", message})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return GotifyRef{
		Source:         ref.Source,
		ApplicationID:  applicationID,
		IncludeTitle:   ref.IncludeTitle,
		IncludeMessage: ref.IncludeMessage,
		Retention:      retention,
	}, nil
}
