package machine

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/E-C-G/kura-agent/internal/state"
)

func collect(m *state.Machine) {
	if data, err := os.ReadFile("/etc/os-release"); err == nil {
		m.OSName, m.OSBuild = linuxName(osRelease(data))
	} else if data, err := os.ReadFile("/usr/lib/os-release"); err == nil {
		m.OSName, m.OSBuild = linuxName(osRelease(data))
	}
	var u unix.Utsname
	if unix.Uname(&u) == nil {
		m.Kernel = unix.ByteSliceToString(u.Release[:])
	}
	if data, err := os.ReadFile("/proc/stat"); err == nil {
		m.BootTime = bootFromProcStat(data)
	}
	if l, err := os.Readlink("/etc/localtime"); err == nil {
		m.TimeZone = tzFromZoneinfoPath(l)
	}
	if m.TimeZone == "" {
		if data, err := os.ReadFile("/etc/timezone"); err == nil {
			if z := strings.TrimSpace(string(data)); z != "" && !strings.ContainsAny(z, " \\") {
				m.TimeZone = z
			}
		}
	}
}
