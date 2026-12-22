package config

import (
	"regexp"
	"strings"
	"time"
)

// ScrutinyRef connects a service to one Scrutiny server and the disks that
// the service reads.
type ScrutinyRef struct {
	Source string
	// Disks are the configured disks of the binding. Each disk names the
	// stable upstream key and an optional operator label.
	Disks []ScrutinyDisk
	// StaleAfter is the collector-date threshold. The default is 24h.
	StaleAfter time.Duration
}

// ScrutinyDisk names one configured disk.
type ScrutinyDisk struct {
	ScrutinyUUID string
	Label        string
}

// Kind gives the source kind of the binding.
func (r ScrutinyRef) Kind() string { return "scrutiny" }

// SourceName gives the configured source of the binding.
func (r ScrutinyRef) SourceName() string { return r.Source }

// fileScrutinyRef holds the YAML keys of one scrutiny binding.
type fileScrutinyRef struct {
	Source     string             `yaml:"source"`
	Disks      []fileScrutinyDisk `yaml:"disks"`
	StaleAfter string             `yaml:"stale_after"`
}

type fileScrutinyDisk struct {
	ScrutinyUUID string `yaml:"scrutiny_uuid"`
	Label        string `yaml:"label"`
}

const (
	scrutinyMaxDisks          = 64
	scrutinyDefaultStaleAfter = 24 * time.Hour
	scrutinyMinStaleAfter     = time.Minute
	scrutinyMaxStaleAfter     = 720 * time.Hour
)

var (
	scrutinyUUIDRe  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	scrutinyLabelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "scrutiny",
		Rank:           200,
		NewFileBinding: func() any { return &fileScrutinyRef{} },
		Validate:       validateScrutinyBinding,
	})
}

func validateScrutinyBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileScrutinyRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid scrutiny binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "scrutiny", sources); err != nil {
		errs = append(errs, *err)
	}

	staleAfter := scrutinyDefaultStaleAfter
	if message := parseBoundedDuration(ref.StaleAfter, &staleAfter, scrutinyMinStaleAfter, scrutinyMaxStaleAfter); message != "" {
		errs = append(errs, ValidationError{path + ".stale_after", message})
	}

	if len(ref.Disks) == 0 {
		errs = append(errs, ValidationError{path + ".disks", "required"})
	}
	if len(ref.Disks) > scrutinyMaxDisks {
		errs = append(errs, ValidationError{path + ".disks", "must contain between 1 and 64 disks"})
	}
	disks := make([]ScrutinyDisk, 0, len(ref.Disks))
	seenIDs := make(map[string]bool, len(ref.Disks))
	seenLabels := make(map[string]bool, len(ref.Disks))
	for _, raw := range ref.Disks {
		id := strings.ToLower(strings.TrimSpace(raw.ScrutinyUUID))
		if !scrutinyUUIDRe.MatchString(id) {
			errs = append(errs, ValidationError{path + ".disks", "must contain scrutiny_uuid values in UUID form"})
			continue
		}
		label := strings.TrimSpace(raw.Label)
		if label != "" && !scrutinyLabelRe.MatchString(label) {
			errs = append(errs, ValidationError{path + ".disks", "must contain labels of 1 to 64 safe characters"})
			continue
		}
		if seenIDs[id] {
			errs = append(errs, ValidationError{path + ".disks", "must not repeat a scrutiny_uuid"})
			continue
		}
		seenIDs[id] = true
		if label != "" {
			if seenLabels[label] {
				errs = append(errs, ValidationError{path + ".disks", "must not repeat a label"})
				continue
			}
			seenLabels[label] = true
		}
		disks = append(disks, ScrutinyDisk{ScrutinyUUID: id, Label: label})
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return ScrutinyRef{Source: ref.Source, Disks: disks, StaleAfter: staleAfter}, nil
}
