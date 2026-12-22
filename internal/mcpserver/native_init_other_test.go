//go:build !windows

package mcpserver

import "testing"

// runNativeInitChecks reports nothing on a host other than Windows. The
// native smoke job has no Windows leg on another host.
func runNativeInitChecks(*testing.T, string) {}
