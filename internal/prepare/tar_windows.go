//go:build windows

package prepare

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
)

// tarSystem : le mode système n'existe que sous Linux.
func tarSystem(context.Context, []string, func(string, os.FileInfo) bool, *tar.Writer) (tarStats, systemOwners, error) {
	return tarStats{}, systemOwners{}, errors.New("system : Linux seulement")
}

func systemRights(context.Context, []string, func(string, os.FileInfo) bool, io.Writer, systemOwners) (rightsStats, error) {
	return rightsStats{}, errors.New("system : Linux seulement")
}

// tarTree : docker_volume n'existe que sous Linux.
func tarTree(context.Context, string, func(string, bool) bool, *tar.Writer) (tarStats, error) {
	return tarStats{}, errors.New("docker_volume : Linux seulement")
}
