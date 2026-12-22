package config

import (
	"net/url"
	"regexp"
	"strings"
)

// UnifiRef connects a service to one site on one local UniFi Network console.
type UnifiRef struct {
	Source string
	// Site is the site name or internal reference. The adapter resolves it to
	// a site id on each read.
	Site string
	// Devices are configured device names or ids.
	Devices []string
	// ClientCount enables the connected client total count. It is off by
	// default and never emits a client record.
	ClientCount bool
}

// Kind gives the source kind of the binding.
func (r UnifiRef) Kind() string { return "unifi" }

// SourceName gives the configured source of the binding.
func (r UnifiRef) SourceName() string { return r.Source }

// fileUnifiRef holds the YAML keys of one unifi binding.
type fileUnifiRef struct {
	Source      string   `yaml:"source"`
	Site        string   `yaml:"site"`
	Devices     []string `yaml:"devices"`
	ClientCount bool     `yaml:"client_count"`
}

const (
	unifiMaxDevices = 64
	unifiMaxSiteLen = 128
	unifiMaxNameLen = 64
)

var (
	unifiSiteRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,127}$`)
	unifiDeviceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._ -]{0,63}$`)
)

func init() {
	registerBindingCodec(BindingCodec{
		Kind:           "unifi",
		Rank:           170,
		NewFileBinding: func() any { return &fileUnifiRef{} },
		Validate:       validateUnifiBinding,
	})
}

func validateUnifiBinding(file any, path string, sources map[string]Source) (Binding, ValidationErrors) {
	ref, ok := file.(*fileUnifiRef)
	if !ok {
		return nil, ValidationErrors{{Path: path, Message: "invalid unifi binding"}}
	}
	var errs ValidationErrors
	if err := checkSourceRef(path, ref.Source, "unifi", sources); err != nil {
		errs = append(errs, *err)
	} else if source, exists := sources[ref.Source]; exists {
		if cloudConnectorHost(source.BaseURL) {
			errs = append(errs, ValidationError{path + ".source", "must name a local console; the cloud connector host is refused"})
		}
	}

	site := strings.TrimSpace(ref.Site)
	if len([]rune(site)) > unifiMaxSiteLen || !unifiSiteRe.MatchString(site) {
		errs = append(errs, ValidationError{path + ".site", "must be a site name or internal reference of 1 to 128 safe characters"})
	}

	devices := make([]string, 0, len(ref.Devices))
	seen := make(map[string]bool, len(ref.Devices))
	if len(ref.Devices) == 0 {
		errs = append(errs, ValidationError{path + ".devices", "required"})
	}
	if len(ref.Devices) > unifiMaxDevices {
		errs = append(errs, ValidationError{path + ".devices", "must contain between 1 and 64 devices"})
	}
	for _, raw := range ref.Devices {
		device := strings.TrimSpace(raw)
		if len([]rune(device)) > unifiMaxNameLen || !unifiDeviceRe.MatchString(device) {
			errs = append(errs, ValidationError{path + ".devices", "must contain device names or ids of 1 to 64 safe characters"})
			continue
		}
		if seen[device] {
			errs = append(errs, ValidationError{path + ".devices", "must not repeat a device"})
			continue
		}
		seen[device] = true
		devices = append(devices, device)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return UnifiRef{Source: ref.Source, Site: site, Devices: devices, ClientCount: ref.ClientCount}, nil
}

// cloudConnectorHost reports a cloud connector base URL. The adapter reads a
// local console only.
func cloudConnectorHost(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "api.ui.com" || strings.HasSuffix(host, ".api.ui.com") || strings.Contains(parsed.Path, "/v1/connector/consoles/")
}
