package config

import (
	"regexp"
	"strings"
	"time"
)

// ProxmoxBackupRef connects a service to one datastore and one task node of a
// Proxmox Backup Server source.
type ProxmoxBackupRef struct {
	Source string
	// Datastore is the only datastore that this binding reads.
	Datastore string
	// Node is the node that the task route addresses. It is localhost by default.
	Node string
	// TaskLimit caps the tasks of one task read.
	TaskLimit int
	// TaskWindow caps the time span of one task read.
	TaskWindow time.Duration
}

// Kind gives the source kind of the binding.
func (r ProxmoxBackupRef) Kind() string { return "proxmox_backup" }

// SourceName gives the configured source of the binding.
func (r ProxmoxBackupRef) SourceName() string { return r.Source }

// fileProxmoxBackupRef holds the YAML keys of one proxmox_backup binding.
type fileProxmoxBackupRef struct {
	Source     string `yaml:"source"`
	Datastore  string `yaml:"datastore"`
	Node       string `yaml:"node"`
	TaskLimit  *int   `yaml:"task_limit"`
	TaskWindow string `yaml:"task_window"`
}

const (
	proxmoxBackupDefaultTaskLimit = 100
	proxmoxBackupMaxTaskLimit     = 200
	proxmoxBackupDefaultTaskSpan  = 168 * time.Hour
	proxmoxBackupMinTaskSpan      = time.Minute
	proxmoxBackupMaxTaskSpan      = 720 * time.Hour
	proxmoxBackupMaxNameRunes     = 128
)

var proxmoxBackupNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "proxmox_backup",
		Rank:           120,
		NewFileBinding: func() any { return &fileProxmoxBackupRef{} },
		Validate:       validateProxmoxBackupBinding,
	})
}

func validateProxmoxBackupBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileProxmoxBackupRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid proxmox_backup binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "proxmox_backup", sources); err != nil {
		errs = append(errs, *err)
	}

	datastore := strings.TrimSpace(ref.Datastore)
	switch {
	case datastore == "":
		errs = append(errs, ValidationError{path + ".datastore", "required"})
	case len([]rune(datastore)) > proxmoxBackupMaxNameRunes || !proxmoxBackupNameRe.MatchString(datastore):
		errs = append(errs, ValidationError{path + ".datastore", "must be a datastore name of 1 to 128 safe characters"})
	}

	node := strings.TrimSpace(ref.Node)
	if node == "" {
		node = "localhost"
	}
	if len([]rune(node)) > proxmoxBackupMaxNameRunes || !proxmoxBackupNameRe.MatchString(node) {
		errs = append(errs, ValidationError{path + ".node", "must be a node name of 1 to 128 safe characters"})
	}

	taskLimit := proxmoxBackupDefaultTaskLimit
	if ref.TaskLimit != nil {
		taskLimit = *ref.TaskLimit
		if taskLimit < 1 || taskLimit > proxmoxBackupMaxTaskLimit {
			errs = append(errs, ValidationError{path + ".task_limit", "must be between 1 and 200"})
		}
	}

	taskWindow := proxmoxBackupDefaultTaskSpan
	if strings.TrimSpace(ref.TaskWindow) != "" {
		if message := parseBoundedDuration(ref.TaskWindow, &taskWindow, proxmoxBackupMinTaskSpan, proxmoxBackupMaxTaskSpan); message != "" {
			errs = append(errs, ValidationError{path + ".task_window", message})
		}
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return ProxmoxBackupRef{
		Source:     ref.Source,
		Datastore:  datastore,
		Node:       node,
		TaskLimit:  taskLimit,
		TaskWindow: taskWindow,
	}, nil
}
