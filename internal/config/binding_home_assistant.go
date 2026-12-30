package config

import (
	"regexp"
	"strings"
	"time"
)

// HomeAssistantRef connects a service to an allowlisted set of Home Assistant
// entities.
type HomeAssistantRef struct {
	Source string
	// Entities is the allowlist of entity ids. It is never empty.
	Entities []string
	// History enables the bounded history read in incident_context.
	History bool
	// Logbook enables the bounded logbook read in incident_context.
	Logbook bool
	// HistoryRetention is the configured history retention span. Zero means
	// that the adapter applies its default.
	HistoryRetention time.Duration
	// MaxWindow is the maximum time span of one history or logbook read. Zero
	// means that the adapter applies its default.
	MaxWindow time.Duration
	// LogbookLimit caps the logbook events of one entity read. Zero means that
	// the adapter applies its default.
	LogbookLimit int
}

// Kind gives the source kind of the binding.
func (r HomeAssistantRef) Kind() string { return "home_assistant" }

// SourceName gives the configured source of the binding.
func (r HomeAssistantRef) SourceName() string { return r.Source }

// fileHomeAssistantRef holds the YAML keys of one home_assistant binding.
type fileHomeAssistantRef struct {
	Source           string   `yaml:"source"`
	Entities         []string `yaml:"entities"`
	History          bool     `yaml:"history"`
	Logbook          bool     `yaml:"logbook"`
	HistoryRetention string   `yaml:"history_retention"`
	MaxWindow        string   `yaml:"max_window"`
	LogbookLimit     *int     `yaml:"logbook_limit"`
}

const (
	homeAssistantMaxEntities    = 64
	homeAssistantMaxEntityRunes = 255
	homeAssistantMinRetention   = time.Hour
	homeAssistantMaxRetention   = 720 * time.Hour
	homeAssistantMinWindow      = time.Minute
	homeAssistantMaxWindow      = 720 * time.Hour
	homeAssistantMaxLogbook     = 200
	// homeAssistantDefaultMaxWindow is the read window that the home_assistant
	// adapter applies when the binding states no max_window. Keep it equal to
	// defaultMaxWindow in internal/adapters/homeassistant.
	homeAssistantDefaultMaxWindow = 24 * time.Hour
)

var homeAssistantEntityRe = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*\.[a-z0-9]+(_[a-z0-9]+)*$`)

var homeAssistantLocationDomains = map[string]bool{
	"person":         true,
	"device_tracker": true,
	"zone":           true,
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "home_assistant",
		Rank:           150,
		NewFileBinding: func() any { return &fileHomeAssistantRef{} },
		Validate:       validateHomeAssistantBinding,
	})
}

func validateHomeAssistantBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileHomeAssistantRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid home_assistant binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "home_assistant", sources); err != nil {
		errs = append(errs, *err)
	}

	entities := make([]string, 0, len(ref.Entities))
	seen := make(map[string]bool, len(ref.Entities))
	switch {
	case len(ref.Entities) == 0:
		errs = append(errs, ValidationError{path + ".entities", "must list at least one entity id"})
	case len(ref.Entities) > homeAssistantMaxEntities:
		errs = append(errs, ValidationError{path + ".entities", "must list at most 64 entity ids"})
	default:
		for index, raw := range ref.Entities {
			entity := strings.TrimSpace(raw)
			itemPath := path + ".entities[" + itoa(index) + "]"
			switch {
			case entity == "":
				errs = append(errs, ValidationError{itemPath, "must be an entity id of the form domain.object_id"})
			case len([]rune(entity)) > homeAssistantMaxEntityRunes || !homeAssistantEntityRe.MatchString(entity):
				errs = append(errs, ValidationError{itemPath, "must be an entity id of the form domain.object_id with lowercase slug parts"})
			case homeAssistantLocationDomains[entity[:strings.IndexByte(entity, '.')]]:
				errs = append(errs, ValidationError{itemPath, "must not select a location domain: person, device_tracker or zone"})
			case seen[entity]:
				errs = append(errs, ValidationError{itemPath, "must not repeat an entity id"})
			default:
				seen[entity] = true
				entities = append(entities, entity)
			}
		}
	}

	var retention time.Duration
	if strings.TrimSpace(ref.HistoryRetention) != "" {
		if message := parseBoundedDuration(ref.HistoryRetention, &retention, homeAssistantMinRetention, homeAssistantMaxRetention); message != "" {
			errs = append(errs, ValidationError{path + ".history_retention", message})
		}
	}
	var maxWindow time.Duration
	if strings.TrimSpace(ref.MaxWindow) != "" {
		if message := parseBoundedDuration(ref.MaxWindow, &maxWindow, homeAssistantMinWindow, homeAssistantMaxWindow); message != "" {
			errs = append(errs, ValidationError{path + ".max_window", message})
		}
	}
	logbookLimit := 0
	if ref.LogbookLimit != nil {
		logbookLimit = *ref.LogbookLimit
		if logbookLimit < 1 || logbookLimit > homeAssistantMaxLogbook {
			errs = append(errs, ValidationError{path + ".logbook_limit", "must be between 1 and 200"})
		}
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return HomeAssistantRef{
		Source:           ref.Source,
		Entities:         entities,
		History:          ref.History,
		Logbook:          ref.Logbook,
		HistoryRetention: retention,
		MaxWindow:        maxWindow,
		LogbookLimit:     logbookLimit,
	}, nil
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[index:])
}
