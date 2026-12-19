//go:build !windows

package diskfree

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Free : octets disponibles pour l'administrateur sur le volume de dir.
func Free(dir string) (uint64, error) {
	free, _, err := Usage(dir)
	return free, err
}

// Usage : octets disponibles (pour l'administrateur) et taille totale du volume de dir.
func Usage(dir string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), uint64(st.Blocks) * uint64(st.Bsize), nil
}

// Volume : point de montage du volume de dir, le plus haut dossier parent sur le même
// périphérique. Les liens ne sont pas suivis au-delà de dir lui-même.
func Volume(dir string) (string, error) {
	p, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Stat(p, &st); err != nil {
		return "", err
	}
	for p != "/" {
		parent := filepath.Dir(p)
		var ps unix.Stat_t
		if err := unix.Lstat(parent, &ps); err != nil || ps.Dev != st.Dev {
			return p, nil
		}
		p = parent
	}
	return "/", nil
}
