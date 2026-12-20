//go:build !linux && !windows

package prepare

import "testing"

func TestACLMarked(t *testing.T) {
	for line, want := range map[string]bool{
		"-rwxr-xr-x  1 root  wheel  12 Dec 20 10:00 /usr/local/bin/pg_dump": false,
		"-rwxr-xr-x+ 1 root  wheel  12 Dec 20 10:00 /usr/local/bin/pg_dump": true,
		"-rwxr-xr-x@ 1 root  wheel  12 Dec 20 10:00 /usr/local/bin/pg_dump": false,
		"": true,
	} {
		if got := aclMarked(line); got != want {
			t.Errorf("%q : %v", line, got)
		}
	}
}
