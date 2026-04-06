//go:build linux

package utils

import "os"

func IsAdmin() bool {
	return os.Getuid() == 0
}
