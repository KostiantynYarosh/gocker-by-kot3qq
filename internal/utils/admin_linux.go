//go:build linux

package utils

import "os"

// IsAdmin returns true when the process is running as root (UID 0).
// The Linux agent must run as root to use overlayfs and create network namespaces.
func IsAdmin() bool {
	return os.Getuid() == 0
}
