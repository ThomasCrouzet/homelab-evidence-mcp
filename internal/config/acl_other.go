//go:build !windows

package config

// checkCredentialFileACL reports nothing on Unix because the owner-only mode
// check covers the file permissions. The what parameter names the file kind in
// the Windows error message.
func checkCredentialFileACL(string, string) error { return nil }
