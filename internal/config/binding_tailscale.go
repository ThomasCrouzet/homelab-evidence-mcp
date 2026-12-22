package config

import (
	"regexp"
	"strings"
)

// TailscaleRef connects a service to one tailnet and the devices that the
// service reads from the control API.
type TailscaleRef struct {
	Source string
	// Tailnet is the tailnet name or "-" for the default tailnet of the
	// credential.
	Tailnet string
	// Devices are the configured device identifiers of the binding.
	Devices []string
}

// Kind gives the source kind of the binding.
func (r TailscaleRef) Kind() string { return "tailscale" }

// SourceName gives the configured source of the binding.
func (r TailscaleRef) SourceName() string { return r.Source }

// fileTailscaleRef holds the YAML keys of one tailscale binding.
type fileTailscaleRef struct {
	Source  string   `yaml:"source"`
	Tailnet string   `yaml:"tailnet"`
	Devices []string `yaml:"devices"`
}

const (
	tailscaleMaxDevices    = 64
	tailscaleMaxIDRunes    = 64
	tailscaleMaxTailnetLen = 128
)

var (
	tailscaleDeviceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	tailscaleNetRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "tailscale",
		Rank:           160,
		NewFileBinding: func() any { return &fileTailscaleRef{} },
		Validate:       validateTailscaleBinding,
	})
}

func validateTailscaleBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileTailscaleRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid tailscale binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "tailscale", sources); err != nil {
		errs = append(errs, *err)
	}

	tailnet := strings.TrimSpace(ref.Tailnet)
	if tailnet == "" {
		tailnet = "-"
	}
	if len([]rune(tailnet)) > tailscaleMaxTailnetLen || (tailnet != "-" && !tailscaleNetRe.MatchString(tailnet)) {
		errs = append(errs, ValidationError{path + ".tailnet", "must be - or a tailnet name of 1 to 128 safe characters"})
	}

	devices := make([]string, 0, len(ref.Devices))
	seen := make(map[string]bool, len(ref.Devices))
	if len(ref.Devices) == 0 {
		errs = append(errs, ValidationError{path + ".devices", "required"})
	}
	if len(ref.Devices) > tailscaleMaxDevices {
		errs = append(errs, ValidationError{path + ".devices", "must contain between 1 and 64 devices"})
	}
	for _, raw := range ref.Devices {
		device := strings.TrimSpace(raw)
		if len([]rune(device)) > tailscaleMaxIDRunes || !tailscaleDeviceRe.MatchString(device) {
			errs = append(errs, ValidationError{path + ".devices", "must contain device ids of 1 to 64 safe characters"})
			continue
		}
		if seen[device] {
			errs = append(errs, ValidationError{path + ".devices", "must not repeat a device id"})
			continue
		}
		seen[device] = true
		devices = append(devices, device)
	}

	if len(errs) > 0 {
		return nil, errs
	}
	return TailscaleRef{
		Source:  ref.Source,
		Tailnet: tailnet,
		Devices: devices,
	}, nil
}
