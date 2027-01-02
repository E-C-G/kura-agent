//go:build !linux && !windows

package prepare

import "os"

// fileXattrs : mode système, Linux seulement.
func fileXattrs(*os.File) (map[string]string, error) { return nil, nil }
