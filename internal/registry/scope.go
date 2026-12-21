package registry

import (
	"fmt"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// Dependency kinds of a dependency group.
const (
	// DependencyService means the name is a configured service id.
	DependencyService = "service"
	// DependencyLabel means the name is a plain operator label.
	DependencyLabel = "label"
)

// DependencyView states the shared dependency of a group as configuration.
type DependencyView struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	ServiceID string `json:"service_id,omitempty"`
}

// HostView is the public view of one configured host.
type HostView struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"display_name"`
	Members     []string `json:"members"`
}

// GroupView is the public view of one configured dependency group.
type GroupView struct {
	ID          string         `json:"id"`
	DisplayName string         `json:"display_name"`
	Dependency  DependencyView `json:"dependency"`
	Members     []string       `json:"members"`
}

// newScopes builds the host and group tables. A dependency that names a
// configured service becomes a service dependency. Any other name stays a
// plain label.
func (r *Registry) newScopes(cfg *config.Config) {
	r.hosts = make([]HostView, 0, len(cfg.Hosts))
	r.hostByID = make(map[string]HostView, len(cfg.Hosts))
	for _, host := range cfg.Hosts {
		view := HostView{
			ID:          host.ID,
			DisplayName: host.DisplayName,
			Members:     append([]string{}, host.Members...),
		}
		r.hosts = append(r.hosts, view)
		r.hostByID[view.ID] = view
	}
	r.groups = make([]GroupView, 0, len(cfg.Groups))
	r.groupByID = make(map[string]GroupView, len(cfg.Groups))
	for _, group := range cfg.Groups {
		dependency := DependencyView{Name: group.Dependency, Kind: DependencyLabel}
		if _, ok := r.byID[group.Dependency]; ok {
			dependency.Kind = DependencyService
			dependency.ServiceID = group.Dependency
		}
		view := GroupView{
			ID:          group.ID,
			DisplayName: group.DisplayName,
			Dependency:  dependency,
			Members:     append([]string{}, group.Members...),
		}
		r.groups = append(r.groups, view)
		r.groupByID[view.ID] = view
	}
}

// Hosts gives every configured host in configuration order.
func (r *Registry) Hosts() []HostView {
	if len(r.hosts) == 0 {
		return nil
	}
	out := make([]HostView, len(r.hosts))
	copy(out, r.hosts)
	return out
}

// Groups gives every configured dependency group in configuration order.
func (r *Registry) Groups() []GroupView {
	if len(r.groups) == 0 {
		return nil
	}
	out := make([]GroupView, len(r.groups))
	copy(out, r.groups)
	return out
}

// Host gives one configured host.
func (r *Registry) Host(id string) (HostView, bool) {
	host, ok := r.hostByID[id]
	return host, ok
}

// Group gives one configured dependency group.
func (r *Registry) Group(id string) (GroupView, bool) {
	group, ok := r.groupByID[id]
	return group, ok
}

// RequireHost gives the host or an error with the same style as Require.
func (r *Registry) RequireHost(id string) (HostView, error) {
	host, ok := r.Host(id)
	if !ok {
		return HostView{}, fmt.Errorf("unknown host_id; use list_services to find a configured host")
	}
	return host, nil
}

// RequireGroup gives the group or an error with the same style as Require.
func (r *Registry) RequireGroup(id string) (GroupView, error) {
	group, ok := r.Group(id)
	if !ok {
		return GroupView{}, fmt.Errorf("unknown group_id; use list_services to find a configured dependency group")
	}
	return group, nil
}

// HasScopes reports whether the configuration declares a host or a group.
func (r *Registry) HasScopes() bool {
	return len(r.hosts) > 0 || len(r.groups) > 0
}
