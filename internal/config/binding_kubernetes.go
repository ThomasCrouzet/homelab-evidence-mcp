package config

import (
	"regexp"
	"strings"
	"time"
)

// KubernetesRef connects a service to one Kubernetes API source. The namespace
// allowlist and the optional label selector stay in the configuration, so a
// tool argument cannot change the routes or the query.
type KubernetesRef struct {
	Source         string
	Namespaces     []string
	LabelSelector  string
	PageLimit      int
	RestartWarning int
	IncludeMessage bool
	EventRetention time.Duration
	// Workloads names the workload objects of the service as "Kind/name".
	Workloads []string
}

// Kind gives the source kind of the binding.
func (r KubernetesRef) Kind() string { return "kubernetes" }

// SourceName gives the configured source of the binding.
func (r KubernetesRef) SourceName() string { return r.Source }

// fileKubernetesRef holds the YAML keys of one kubernetes binding.
type fileKubernetesRef struct {
	Source         string   `yaml:"source"`
	Namespaces     []string `yaml:"namespaces"`
	LabelSelector  string   `yaml:"label_selector"`
	PageLimit      *int     `yaml:"page_limit"`
	RestartWarning *int     `yaml:"restart_warning"`
	IncludeMessage bool     `yaml:"include_message"`
	EventRetention string   `yaml:"event_retention"`
	Workloads      []string `yaml:"workloads"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "kubernetes",
		Rank:           100,
		NewFileBinding: func() any { return &fileKubernetesRef{} },
		Validate:       validateKubernetesBinding,
	})
}

const (
	kubernetesNamespacesMax = 16
	kubernetesNamespaceMax  = 63
	kubernetesSelectorMax   = 256
	kubernetesPageLimitMin  = 1
	kubernetesPageLimitMax  = 500
	kubernetesRestartMin    = 1
	kubernetesRestartMax    = 1000
	kubernetesRetentionMin  = time.Hour
	kubernetesRetentionMax  = 168 * time.Hour
	// kubernetesWorkloadsMax bounds the named workload objects of one binding.
	kubernetesWorkloadsMax = 16
	// kubernetesNameMax bounds the name of a workload object. A Deployment
	// name is a DNS subdomain.
	kubernetesNameMax = 253
)

var kubernetesNamespaceRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// kubernetesNameRe matches a DNS subdomain, which is the name of a workload
// object. A Deployment name can hold dots and up to 253 characters.
var kubernetesNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?([.][a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

// kubernetesWorkloadKinds are the kinds that can hold a pod of the service.
var kubernetesWorkloadKinds = map[string]string{
	"deployment": "Deployment", "replicaset": "ReplicaSet", "statefulset": "StatefulSet",
	"daemonset": "DaemonSet", "job": "Job", "cronjob": "CronJob",
}

func validateKubernetesBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileKubernetesRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid kubernetes binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "kubernetes", sources); err != nil {
		errs = append(errs, *err)
	}
	namespaces, namespaceErrs := checkKubernetesNamespaces(path+".namespaces", ref.Namespaces)
	errs = append(errs, namespaceErrs...)
	selector := strings.TrimSpace(ref.LabelSelector)
	switch {
	case len(selector) > kubernetesSelectorMax:
		errs = append(errs, ValidationError{path + ".label_selector", "must be <= 256 characters"})
	case hasControl(selector):
		errs = append(errs, ValidationError{path + ".label_selector", "must not contain control characters"})
	}
	pageLimit := 0
	if ref.PageLimit != nil {
		pageLimit = *ref.PageLimit
		if pageLimit < kubernetesPageLimitMin || pageLimit > kubernetesPageLimitMax {
			errs = append(errs, ValidationError{path + ".page_limit", "must be between 1 and 500"})
		}
	}
	restartWarning := 0
	if ref.RestartWarning != nil {
		restartWarning = *ref.RestartWarning
		if restartWarning < kubernetesRestartMin || restartWarning > kubernetesRestartMax {
			errs = append(errs, ValidationError{path + ".restart_warning", "must be between 1 and 1000"})
		}
	}
	var retention time.Duration
	if message := parseBoundedDuration(strings.TrimSpace(ref.EventRetention), &retention, kubernetesRetentionMin, kubernetesRetentionMax); message != "" {
		errs = append(errs, ValidationError{path + ".event_retention", message})
	}
	workloads, workloadErrs := checkKubernetesWorkloads(path+".workloads", ref.Workloads)
	errs = append(errs, workloadErrs...)
	if len(errs) > 0 {
		return nil, errs
	}
	return KubernetesRef{
		Source:         ref.Source,
		Namespaces:     namespaces,
		LabelSelector:  selector,
		PageLimit:      pageLimit,
		RestartWarning: restartWarning,
		IncludeMessage: ref.IncludeMessage,
		EventRetention: retention,
		Workloads:      workloads,
	}, nil
}

// checkKubernetesWorkloads reads the "Kind/name" entries of the workload list.
// The list states the workload objects of the service.
func checkKubernetesWorkloads(path string, entries []string) ([]string, ValidationErrors) {
	var errs ValidationErrors
	if len(entries) > kubernetesWorkloadsMax {
		errs = append(errs, ValidationError{path, "must have <= 16 entries"})
		return nil, errs
	}
	seen := map[string]bool{}
	var out []string
	for _, entry := range entries {
		kind, name, found := strings.Cut(strings.TrimSpace(entry), "/")
		kind, name = strings.TrimSpace(kind), strings.TrimSpace(name)
		canonical, known := kubernetesWorkloadKinds[strings.ToLower(kind)]
		switch {
		case !found || name == "":
			errs = append(errs, ValidationError{path, "must hold a kind and a name as Kind/name"})
			continue
		case !known:
			errs = append(errs, ValidationError{path, "must use a workload kind: Deployment, ReplicaSet, StatefulSet, DaemonSet, Job, or CronJob"})
			continue
		case len(name) > kubernetesNameMax || !kubernetesNameRe.MatchString(name):
			errs = append(errs, ValidationError{path, "must hold a DNS subdomain of 1 to 253 characters"})
			continue
		}
		value := canonical + "/" + name
		if seen[value] {
			errs = append(errs, ValidationError{path, "must be unique"})
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out, errs
}

func checkKubernetesNamespaces(path string, namespaces []string) ([]string, ValidationErrors) {
	var errs ValidationErrors
	if len(namespaces) == 0 {
		errs = append(errs, ValidationError{path, "required"})
		return nil, errs
	}
	if len(namespaces) > kubernetesNamespacesMax {
		errs = append(errs, ValidationError{path, "must have <= 16 entries"})
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(namespaces))
	for _, namespace := range namespaces {
		namespace = strings.TrimSpace(namespace)
		switch {
		case namespace == "":
			errs = append(errs, ValidationError{path, "must not hold an empty namespace"})
			continue
		case len(namespace) > kubernetesNamespaceMax || !kubernetesNamespaceRe.MatchString(namespace):
			errs = append(errs, ValidationError{path, "must be a DNS label of 1 to 63 characters"})
			continue
		case seen[namespace]:
			errs = append(errs, ValidationError{path, "must be unique"})
			continue
		}
		seen[namespace] = true
		out = append(out, namespace)
	}
	return out, errs
}
