package config

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ProxmoxRef connects a service to one Proxmox VE cluster endpoint. The
// allowlists and the bounds stay in the configuration, so a tool argument
// cannot change the read.
type ProxmoxRef struct {
	Source        string
	Nodes         []string
	Guests        []int
	Storages      []string
	MaxGuests     int
	MaxStorages   int
	TaskLimit     int
	TaskRetention time.Duration
}

// Kind gives the source kind of the binding.
func (r ProxmoxRef) Kind() string { return "proxmox" }

// SourceName gives the configured source of the binding.
func (r ProxmoxRef) SourceName() string { return r.Source }

// fileProxmoxRef holds the YAML keys of one proxmox binding.
type fileProxmoxRef struct {
	Source        string   `yaml:"source"`
	Nodes         []string `yaml:"nodes"`
	Guests        []int    `yaml:"guests"`
	Storages      []string `yaml:"storages"`
	MaxGuests     *int     `yaml:"max_guests"`
	MaxStorages   *int     `yaml:"max_storages"`
	TaskLimit     *int     `yaml:"task_limit"`
	TaskRetention string   `yaml:"task_retention"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "proxmox",
		Rank:           110,
		NewFileBinding: func() any { return &fileProxmoxRef{} },
		Validate:       validateProxmoxBinding,
	})
}

// Proxmox binding bounds.
const (
	proxmoxDefaultMaxGuests     = 100
	proxmoxDefaultMaxStorages   = 32
	proxmoxDefaultTaskLimit     = 50
	proxmoxDefaultTaskRetention = 168 * time.Hour

	proxmoxMaxGuests     = 1000
	proxmoxMaxStorages   = 128
	proxmoxMaxTaskLimit  = 200
	proxmoxMinRetention  = time.Hour
	proxmoxMaxRetention  = 8760 * time.Hour
	proxmoxNodesMax      = 64
	proxmoxGuestsMax     = 1000
	proxmoxStoragesMax   = 128
	proxmoxMaxVmidNumber = 999999999
)

var (
	proxmoxNodeRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)
	proxmoxStorageRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
)

func validateProxmoxBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileProxmoxRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid proxmox binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "proxmox", sources); err != nil {
		errs = append(errs, *err)
	}

	nodes, nodeErrs := checkProxmoxNodes(path+".nodes", ref.Nodes)
	errs = append(errs, nodeErrs...)
	guests, guestErrs := checkProxmoxGuests(path+".guests", ref.Guests)
	errs = append(errs, guestErrs...)
	storages, storageErrs := checkProxmoxStorages(path+".storages", ref.Storages)
	errs = append(errs, storageErrs...)

	maxGuests := proxmoxDefaultMaxGuests
	if ref.MaxGuests != nil {
		maxGuests = *ref.MaxGuests
		if maxGuests < 1 || maxGuests > proxmoxMaxGuests {
			errs = append(errs, ValidationError{path + ".max_guests", "must be between 1 and 1000"})
		}
	}
	maxStorages := proxmoxDefaultMaxStorages
	if ref.MaxStorages != nil {
		maxStorages = *ref.MaxStorages
		if maxStorages < 1 || maxStorages > proxmoxMaxStorages {
			errs = append(errs, ValidationError{path + ".max_storages", "must be between 1 and 128"})
		}
	}
	taskLimit := proxmoxDefaultTaskLimit
	if ref.TaskLimit != nil {
		taskLimit = *ref.TaskLimit
		if taskLimit < 1 || taskLimit > proxmoxMaxTaskLimit {
			errs = append(errs, ValidationError{path + ".task_limit", "must be between 1 and 200"})
		}
	}
	retention := proxmoxDefaultTaskRetention
	if strings.TrimSpace(ref.TaskRetention) != "" {
		if message := parseBoundedDuration(ref.TaskRetention, &retention, proxmoxMinRetention, proxmoxMaxRetention); message != "" {
			errs = append(errs, ValidationError{path + ".task_retention", message})
		}
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return ProxmoxRef{
		Source:        ref.Source,
		Nodes:         nodes,
		Guests:        guests,
		Storages:      storages,
		MaxGuests:     maxGuests,
		MaxStorages:   maxStorages,
		TaskLimit:     taskLimit,
		TaskRetention: retention,
	}, nil
}

// checkProxmoxNodes trims and checks the node allowlist.
func checkProxmoxNodes(path string, nodes []string) ([]string, ValidationErrors) {
	var errs ValidationErrors
	if len(nodes) > proxmoxNodesMax {
		errs = append(errs, ValidationError{path, "must hold at most 64 nodes"})
	}
	out := make([]string, 0, len(nodes))
	seen := map[string]bool{}
	for i, raw := range nodes {
		entryPath := path + "[" + strconv.Itoa(i) + "]"
		node := strings.TrimSpace(raw)
		switch {
		case node == "":
			errs = append(errs, ValidationError{entryPath, "must not be empty"})
			continue
		case hasControl(node):
			errs = append(errs, ValidationError{entryPath, "must not contain control characters"})
			continue
		case !proxmoxNodeRe.MatchString(node):
			errs = append(errs, ValidationError{entryPath, "must be a node name"})
			continue
		case seen[node]:
			errs = append(errs, ValidationError{entryPath, "must be unique"})
			continue
		}
		seen[node] = true
		out = append(out, node)
	}
	if len(out) == 0 {
		return nil, errs
	}
	return out, errs
}

// checkProxmoxGuests checks the guest allowlist.
func checkProxmoxGuests(path string, guests []int) ([]int, ValidationErrors) {
	var errs ValidationErrors
	if len(guests) > proxmoxGuestsMax {
		errs = append(errs, ValidationError{path, "must hold at most 1000 guests"})
	}
	out := make([]int, 0, len(guests))
	seen := map[int]bool{}
	for i, vmid := range guests {
		entryPath := path + "[" + strconv.Itoa(i) + "]"
		switch {
		case vmid < 1 || vmid > proxmoxMaxVmidNumber:
			errs = append(errs, ValidationError{entryPath, "must be a vmid"})
			continue
		case seen[vmid]:
			errs = append(errs, ValidationError{entryPath, "must be unique"})
			continue
		}
		seen[vmid] = true
		out = append(out, vmid)
	}
	if len(out) == 0 {
		return nil, errs
	}
	return out, errs
}

// checkProxmoxStorages checks the storage allowlist.
func checkProxmoxStorages(path string, storages []string) ([]string, ValidationErrors) {
	var errs ValidationErrors
	if len(storages) > proxmoxStoragesMax {
		errs = append(errs, ValidationError{path, "must hold at most 128 storages"})
	}
	out := make([]string, 0, len(storages))
	seen := map[string]bool{}
	for i, raw := range storages {
		entryPath := path + "[" + strconv.Itoa(i) + "]"
		storage := strings.TrimSpace(raw)
		switch {
		case hasControl(storage):
			errs = append(errs, ValidationError{entryPath, "must not contain control characters"})
			continue
		case !proxmoxStorageRe.MatchString(storage):
			errs = append(errs, ValidationError{entryPath, "must be a storage name"})
			continue
		case seen[storage]:
			errs = append(errs, ValidationError{entryPath, "must be unique"})
			continue
		}
		seen[storage] = true
		out = append(out, storage)
	}
	if len(out) == 0 {
		return nil, errs
	}
	return out, errs
}
