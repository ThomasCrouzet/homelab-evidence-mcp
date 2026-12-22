package config

import "strings"

// templatePlaceholders lists the credential placeholders of the embedded
// configuration templates. A template names each credential by an
// environment variable. The literal name and the same name in angle brackets
// are placeholders. A test reads the names from the templates and fails when
// the check does not refuse one, so a new template cannot add a placeholder
// that this list misses.
//
// The match is case sensitive. A value in another letter case, and any other
// value in angle brackets, is a real credential.
var templatePlaceholders = []string{
	"ALERTMANAGER_PASSWORD",
	"LOKI_TOKEN",
	"PBS_TOKEN_SECRET",
	"PROMETHEUS_PASSWORD",
	"PROXMOX_TOKEN_SECRET",
}

// authSchemePrefixes are the prefixes that a legacy token value can carry. The
// placeholder check looks behind one of them.
var authSchemePrefixes = []string{"bearer", "basic"}

// isTemplatePlaceholder reports if a resolved credential value is a template
// placeholder. A value behind an authentication scheme prefix is checked
// without the prefix.
func isTemplatePlaceholder(value string) bool {
	value = strings.TrimSpace(stripAuthSchemePrefix(value))
	switch strings.ToUpper(value) {
	case "REPLACE_ME", "REPLACE-ME":
		return true
	}
	inner, wrapped := "", false
	if len(value) >= 2 && strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
		inner, wrapped = value[1:len(value)-1], true
	}
	for _, name := range templatePlaceholders {
		if value == name || (wrapped && inner == name) {
			return true
		}
	}
	return false
}

// stripAuthSchemePrefix removes one leading Bearer or Basic scheme and the
// space or tab after it.
func stripAuthSchemePrefix(value string) string {
	for _, prefix := range authSchemePrefixes {
		if len(value) > len(prefix) && strings.EqualFold(value[:len(prefix)], prefix) && (value[len(prefix)] == ' ' || value[len(prefix)] == '\t') {
			return strings.TrimSpace(value[len(prefix)+1:])
		}
	}
	return value
}
