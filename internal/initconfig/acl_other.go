//go:build !windows

package initconfig

import (
	"errors"
	"syscall"
)

// restrictFileAccess reports nothing on Unix. The creation mode 0600 gives
// the owner only access, and the later Chmod restores the owner bits after
// any umask.
func restrictFileAccess(string) error { return nil }

// hardLinkUnsupported reports if the file system cannot make a hard link. The
// write then uses the exclusive create instead.
func hardLinkUnsupported(err error) bool {
	return errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EXDEV) ||
		errors.Is(err, syscall.EMLINK) ||
		errors.Is(err, syscall.ENOSYS)
}
