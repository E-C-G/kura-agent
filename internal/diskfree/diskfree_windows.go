//go:build windows

package diskfree

import "golang.org/x/sys/windows"

// Free : octets disponibles sur le volume de dir.
func Free(dir string) (uint64, error) {
	free, _, err := Usage(dir)
	return free, err
}

// Usage : octets disponibles et taille totale du volume de dir.
func Usage(dir string) (free, total uint64, err error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	var totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, 0, err
	}
	return free, total, nil
}

// Volume : racine du volume de dir (C:\, D:\ ou point de montage d'un dossier).
func Volume(dir string) (string, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(p, &buf[0], uint32(len(buf))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}
