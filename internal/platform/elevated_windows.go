package platform

import "golang.org/x/sys/windows"

// elevated : processus administrateur élevé ou SYSTEM.
func elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }
