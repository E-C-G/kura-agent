//go:build !windows

package platform

import "os"

// elevated : processus root.
func elevated() bool { return os.Geteuid() == 0 }
