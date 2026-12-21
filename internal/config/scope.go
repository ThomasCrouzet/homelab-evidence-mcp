package config

import (
	"fmt"
	"strings"
)

// maxScopeRecords bounds one optional scope list.
const maxScopeRecords = 64

// maxMembersPerScope bounds one configured member list. The runtime limit
// MaxScopeMembers can be smaller.
const maxMembersPerScope = 64

// Host is one configured host with a fixed member list.
type Host struct {
	ID          string
	DisplayName string
	Members     []string
}

// DependencyGroup is one configured dependency group. Dependency names a
// configured service or a plain label. Members are service ids.
type DependencyGroup struct {
	ID          string
	DisplayName string
	Dependency  string
	Members     []string
}

// fileHost is the YAML shape of one host record.
type fileHost struct {
	ID          string   `yaml:"id"`
	DisplayName string   `yaml:"display_name"`
	Members     []string `yaml:"members"`
}

// fileDependencyGroup is the YAML shape of one dependency-group record.
type fileDependencyGroup struct {
	ID          string   `yaml:"id"`
	DisplayName string   `yaml:"display_name"`
	Dependency  string   `yaml:"dependency"`
	Members     []string `yaml:"members"`
}

// parseScopes validates the optional hosts and dependency groups. It checks the
// ids against the services and against each other. A member must name a
// configured service.
func parseScopes(hostFiles []fileHost, groupFiles []fileDependencyGroup, services []Service) ([]Host, []DependencyGroup, ValidationErrors) {
	var errs ValidationErrors
	serviceIDs := make(map[string]struct{}, len(services))
	for _, svc := range services {
		serviceIDs[svc.ID] = struct{}{}
	}
	seen := make(map[string]string, len(serviceIDs)+len(hostFiles)+len(groupFiles))
	for id := range serviceIDs {
		seen[id] = "service"
	}

	if len(hostFiles) > maxScopeRecords {
		errs = append(errs, ValidationError{"hosts", fmt.Sprintf("must contain at most %d hosts", maxScopeRecords)})
		hostFiles = hostFiles[:maxScopeRecords]
	}
	if len(groupFiles) > maxScopeRecords {
		errs = append(errs, ValidationError{"dependency_groups", fmt.Sprintf("must contain at most %d dependency groups", maxScopeRecords)})
		groupFiles = groupFiles[:maxScopeRecords]
	}

	hosts := make([]Host, 0, len(hostFiles))
	for i, fh := range hostFiles {
		path := fmt.Sprintf("hosts[%d]", i)
		id, ok := parseScopeID(path, fh.ID, seen, "host", &errs)
		if !ok {
			continue
		}
		display, ok := parseScopeDisplayName(path, fh.DisplayName, id, &errs)
		if !ok {
			continue
		}
		members, ok := parseScopeMembers(path, fh.Members, serviceIDs, &errs)
		if !ok {
			continue
		}
		seen[id] = "host"
		hosts = append(hosts, Host{ID: id, DisplayName: display, Members: members})
	}

	groups := make([]DependencyGroup, 0, len(groupFiles))
	for i, fg := range groupFiles {
		path := fmt.Sprintf("dependency_groups[%d]", i)
		id, ok := parseScopeID(path, fg.ID, seen, "dependency group", &errs)
		if !ok {
			continue
		}
		display, ok := parseScopeDisplayName(path, fg.DisplayName, id, &errs)
		if !ok {
			continue
		}
		dependency := strings.TrimSpace(fg.Dependency)
		if dependency == "" {
			errs = append(errs, ValidationError{path + ".dependency", "required"})
			ok = false
		} else if len([]rune(dependency)) > maxDisplayNameRunes {
			errs = append(errs, ValidationError{path + ".dependency", fmt.Sprintf("must be <= %d characters", maxDisplayNameRunes)})
			ok = false
		} else if hasControl(dependency) {
			errs = append(errs, ValidationError{path + ".dependency", "must not contain control characters"})
			ok = false
		}
		members, membersOK := parseScopeMembers(path, fg.Members, serviceIDs, &errs)
		if !ok || !membersOK {
			continue
		}
		seen[id] = "group"
		groups = append(groups, DependencyGroup{
			ID: id, DisplayName: display, Dependency: dependency, Members: members,
		})
	}
	return hosts, groups, errs
}

// parseScopeID validates one host or group id and its uniqueness.
func parseScopeID(path, id string, seen map[string]string, kind string, errs *ValidationErrors) (string, bool) {
	if !serviceIDRe.MatchString(id) {
		*errs = append(*errs, ValidationError{path + ".id", "must match " + serviceIDRe.String()})
		return "", false
	}
	if owner, ok := seen[id]; ok {
		if owner == kind {
			*errs = append(*errs, ValidationError{path + ".id", "duplicate " + kind + " id"})
		} else {
			*errs = append(*errs, ValidationError{path + ".id", "id is already used by a " + owner})
		}
		return "", false
	}
	return id, true
}

// parseScopeDisplayName validates the optional display name and applies the id
// as the default.
func parseScopeDisplayName(path, raw, id string, errs *ValidationErrors) (string, bool) {
	display := strings.TrimSpace(raw)
	if display == "" {
		display = id
	}
	if len([]rune(display)) > maxDisplayNameRunes {
		*errs = append(*errs, ValidationError{path + ".display_name", fmt.Sprintf("must be <= %d characters", maxDisplayNameRunes)})
		return "", false
	}
	if hasControl(display) {
		*errs = append(*errs, ValidationError{path + ".display_name", "must not contain control characters"})
		return "", false
	}
	return display, true
}

// parseScopeMembers validates the member list of one scope. A repeated member
// is an error, because a silent removal would hide an operator mistake and
// would change the configured count.
func parseScopeMembers(path string, raw []string, serviceIDs map[string]struct{}, errs *ValidationErrors) ([]string, bool) {
	if len(raw) > maxMembersPerScope {
		*errs = append(*errs, ValidationError{path + ".members", fmt.Sprintf("must contain at most %d members", maxMembersPerScope)})
		return nil, false
	}
	members := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for j, member := range raw {
		memberPath := fmt.Sprintf("%s.members[%d]", path, j)
		if !serviceIDRe.MatchString(member) {
			*errs = append(*errs, ValidationError{memberPath, "invalid member service id"})
			return nil, false
		}
		if _, ok := serviceIDs[member]; !ok {
			*errs = append(*errs, ValidationError{memberPath, "unknown member service id " + member})
			return nil, false
		}
		if _, ok := seen[member]; ok {
			*errs = append(*errs, ValidationError{memberPath, "duplicate member service id " + member})
			return nil, false
		}
		seen[member] = struct{}{}
		members = append(members, member)
	}
	return members, true
}

// DefaultMaxScopeMembers is the member limit of a scope call.
const DefaultMaxScopeMembers = 16

// MinMaxScopeMembers is the smallest accepted member limit.
const MinMaxScopeMembers = 1

// MaxMaxScopeMembers is the largest accepted member limit.
const MaxMaxScopeMembers = 64

// parseMaxScopeMembers validates the optional member limit.
func parseMaxScopeMembers(raw int) (int, ValidationErrors) {
	switch {
	case raw == 0:
		return DefaultMaxScopeMembers, nil
	case raw < MinMaxScopeMembers:
		return DefaultMaxScopeMembers, ValidationErrors{{
			Path: "limits.max_scope_members", Message: "must be positive",
		}}
	case raw > MaxMaxScopeMembers:
		return DefaultMaxScopeMembers, ValidationErrors{{
			Path: "limits.max_scope_members", Message: fmt.Sprintf("must be at most %d", MaxMaxScopeMembers),
		}}
	}
	return raw, nil
}
