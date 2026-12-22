package config

import "strings"

// isTemplatePlaceholder reports if a resolved credential value is a template
// placeholder. The rule is limited to a value in angle brackets and to
// REPLACE_ME or REPLACE-ME in any letter case.
func isTemplatePlaceholder(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
		return true
	}
	switch strings.ToUpper(value) {
	case "REPLACE_ME", "REPLACE-ME":
		return true
	default:
		return false
	}
}
