package config

import "strings"

// DockerRef connects a service to a docker container name.
type DockerRef struct {
	Source        string
	ContainerName string
}

// Kind gives the source kind of the binding.
func (r DockerRef) Kind() string { return "docker" }

// SourceName gives the configured source of the binding.
func (r DockerRef) SourceName() string { return r.Source }

// fileDockerRef holds the YAML keys of one docker binding.
type fileDockerRef struct {
	Source        string `yaml:"source"`
	ContainerName string `yaml:"container_name"`
}

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "docker",
		Rank:           20,
		NewFileBinding: func() any { return &fileDockerRef{} },
		Validate:       validateDockerBinding,
	})
}

func validateDockerBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileDockerRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid docker binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "docker", sources); err != nil {
		errs = append(errs, *err)
	}
	containerName := strings.TrimSpace(ref.ContainerName)
	if containerName == "" {
		errs = append(errs, ValidationError{path + ".container_name", "required"})
	} else if len([]rune(containerName)) > maxBindingRunes {
		errs = append(errs, ValidationError{path + ".container_name", "must be <= 256 characters"})
	} else if hasControl(containerName) {
		errs = append(errs, ValidationError{path + ".container_name", "must not contain control characters"})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return DockerRef{Source: ref.Source, ContainerName: containerName}, nil
}
