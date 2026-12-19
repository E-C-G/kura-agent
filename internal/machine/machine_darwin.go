package machine

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/E-C-G/kura-agent/internal/state"
)

// swVers : outil du système, lancé par son chemin absolu.
const swVers = "/usr/bin/sw_vers"

func collect(m *state.Machine) {
	name, ver := swVersField("-productName"), swVersField("-productVersion")
	if name != "" && ver != "" {
		m.OSName = name + " " + ver
	}
	m.OSBuild = swVersField("-buildVersion")
	var u unix.Utsname
	if unix.Uname(&u) == nil {
		m.Kernel = unix.ByteSliceToString(u.Release[:])
	}
	if tv, err := unix.SysctlTimeval("kern.boottime"); err == nil && tv.Sec > 0 {
		t := time.Unix(tv.Sec, 0)
		m.BootTime = &t
	}
	if l, err := os.Readlink("/etc/localtime"); err == nil {
		m.TimeZone = tzFromZoneinfoPath(l)
	}
}

func swVersField(arg string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, swVers, arg).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
