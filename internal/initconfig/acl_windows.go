//go:build windows

package initconfig

import (
	"errors"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

// restrictFileAccess sets a protected access control list for the current
// user only. It uses the trust rule of internal/config: the owner,
// LocalSystem, and Administrators are trusted. The file inherits no entry
// from its directory, so a shared directory cannot give another account
// access to the new file.
func restrictFileAccess(path string) error {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return errors.New("cannot read the current user")
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		return errors.New("cannot read the current user")
	}
	sid := user.User.Sid
	var pinner runtime.Pinner
	pinner.Pin(sid)
	defer pinner.Unpin()
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return errors.New("cannot build the file access control list")
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil); err != nil {
		return errors.New("cannot set the file access control list")
	}
	return nil
}

// hardLinkUnsupported reports if the file system cannot make a hard link. A
// FAT volume or a network share gives ERROR_NOT_SUPPORTED or
// ERROR_INVALID_FUNCTION. The write then uses the exclusive create instead.
func hardLinkUnsupported(err error) bool {
	return errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.EXDEV) ||
		errors.Is(err, syscall.ENOSYS) ||
		errors.Is(err, syscall.Errno(50)) || // ERROR_NOT_SUPPORTED
		errors.Is(err, syscall.Errno(1)) // ERROR_INVALID_FUNCTION
}
