//go:build windows

package utils

import "golang.org/x/sys/windows"

func IsAdmin() bool {
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	member, err := windows.Token(0).IsMember(adminSID)
	if err != nil {
		return false
	}
	return member
}
