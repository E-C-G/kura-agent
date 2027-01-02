//go:build linux

package prepare

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// FileXattrs lit les attributs étendus gardés par l'archive sur un fichier ouvert.
func FileXattrs(f *os.File) (map[string]string, error) { return fileXattrs(f) }

// fileXattrs lit sur le descripteur les attributs étendus gardés par l'archive du système.
func fileXattrs(f *os.File) (map[string]string, error) {
	fd := int(f.Fd())
	list, err := xattrValue(func(b []byte) (int, error) { return unix.Flistxattr(fd, b) })
	if errors.Is(err, unix.ENOTSUP) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, name := range strings.Split(string(list), "\x00") {
		if name == "" || !keptXattr(name) {
			continue
		}
		v, err := xattrValue(func(b []byte) (int, error) { return unix.Fgetxattr(fd, name, b) })
		if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
			continue // retiré depuis la liste
		}
		if err != nil {
			return nil, err
		}
		out[name] = string(v)
	}
	return out, nil
}

// xattrValue demande la taille, puis la valeur ; recommence si elle a grandi entre-temps.
func xattrValue(get func([]byte) (int, error)) ([]byte, error) {
	for range 5 {
		n, err := get(nil)
		if err != nil || n == 0 {
			return nil, err
		}
		b := make([]byte, n)
		n, err = get(b)
		if errors.Is(err, unix.ERANGE) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return b[:n], nil
	}
	return nil, unix.ERANGE
}
