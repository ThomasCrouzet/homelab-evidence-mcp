package config

import (
	"fmt"
	"strings"
)

// HealthchecksRef connects a service to Healthchecks filters.
type HealthchecksRef struct {
	Source         string
	CheckName      string
	CheckTags      []string
	CheckUUID      string
	CheckUniqueKey string
	// StatusFilter selects one status. An empty value accepts all statuses.
	StatusFilter string
	// HistoryMode selects snapshot or transitions for windowed reads.
	HistoryMode string
}

// Kind gives the source kind of the binding.
func (r HealthchecksRef) Kind() string { return "healthchecks" }

// SourceName gives the configured source of the binding.
func (r HealthchecksRef) SourceName() string { return r.Source }

// fileHealthchecksRef holds the YAML keys of one healthchecks binding.
type fileHealthchecksRef struct {
	Source         string   `yaml:"source"`
	CheckName      string   `yaml:"check_name"`
	CheckTags      []string `yaml:"check_tags"`
	CheckUUID      string   `yaml:"check_uuid"`
	CheckUniqueKey string   `yaml:"check_unique_key"`
	StatusFilter   string   `yaml:"status_filter"`
	HistoryMode    string   `yaml:"history_mode"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "healthchecks",
		Rank:           40,
		NewFileBinding: func() any { return &fileHealthchecksRef{} },
		Validate:       validateHealthchecksBinding,
	})
}

func validateHealthchecksBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileHealthchecksRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid healthchecks binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "healthchecks", sources); err != nil {
		errs = append(errs, *err)
	}
	checkName := strings.TrimSpace(ref.CheckName)
	checkUUID := strings.TrimSpace(ref.CheckUUID)
	checkUniqueKey := strings.TrimSpace(ref.CheckUniqueKey)
	checkTags := make([]string, 0, len(ref.CheckTags))
	if len(ref.CheckTags) > maxHealthcheckTags {
		errs = append(errs, ValidationError{path + ".check_tags", "must contain at most 32 tags"})
	}
	for i, tag := range ref.CheckTags {
		tag = strings.TrimSpace(tag)
		tagPath := fmt.Sprintf("%s.check_tags[%d]", path, i)
		if tag == "" {
			errs = append(errs, ValidationError{tagPath, "must not be empty"})
			continue
		}
		if len([]rune(tag)) > maxTagRunes {
			errs = append(errs, ValidationError{tagPath, "must be <= 128 characters"})
			continue
		}
		if hasControl(tag) {
			errs = append(errs, ValidationError{tagPath, "must not contain control characters"})
			continue
		}
		checkTags = append(checkTags, tag)
	}
	if checkName == "" && checkUUID == "" && checkUniqueKey == "" && len(checkTags) == 0 {
		errs = append(errs, ValidationError{path, "check_name, check_uuid, check_unique_key, or check_tags required"})
	}
	if checkUUID != "" && checkUniqueKey != "" {
		errs = append(errs, ValidationError{path, "set only one of check_uuid or check_unique_key"})
	}
	if len([]rune(checkName)) > maxBindingRunes {
		errs = append(errs, ValidationError{path + ".check_name", "must be <= 256 characters"})
	} else if hasControl(checkName) {
		errs = append(errs, ValidationError{path + ".check_name", "must not contain control characters"})
	}
	if len([]rune(checkUUID)) > maxBindingRunes {
		errs = append(errs, ValidationError{path + ".check_uuid", "must be <= 256 characters"})
	} else if hasControl(checkUUID) {
		errs = append(errs, ValidationError{path + ".check_uuid", "must not contain control characters"})
	}
	if checkUniqueKey != "" && !healthcheckKeyRe.MatchString(checkUniqueKey) {
		errs = append(errs, ValidationError{path + ".check_unique_key", "must match " + healthcheckKeyRe.String()})
	}
	sf := strings.ToLower(strings.TrimSpace(ref.StatusFilter))
	if sf != "" {
		switch sf {
		case "up", "down", "grace", "paused", "new":
		default:
			errs = append(errs, ValidationError{path + ".status_filter", "must be up, down, grace, paused, or new"})
		}
	}
	hm := strings.ToLower(strings.TrimSpace(ref.HistoryMode))
	if hm == "" {
		hm = "snapshot"
	}
	switch hm {
	case "snapshot", "transitions":
	default:
		errs = append(errs, ValidationError{path + ".history_mode", "must be snapshot or transitions"})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return HealthchecksRef{
		Source:         ref.Source,
		CheckName:      checkName,
		CheckTags:      checkTags,
		CheckUUID:      checkUUID,
		CheckUniqueKey: checkUniqueKey,
		StatusFilter:   sf,
		HistoryMode:    hm,
	}, nil
}
