package machine

import (
	"strconv"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/E-C-G/kura-agent/internal/state"
)

func collect(m *state.Machine) {
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE); err == nil {
		product, _, _ := k.GetStringValue("ProductName")
		display, _, _ := k.GetStringValue("DisplayVersion")
		if display == "" {
			display, _, _ = k.GetStringValue("ReleaseId")
		}
		buildStr, _, _ := k.GetStringValue("CurrentBuildNumber")
		build, _ := strconv.Atoi(buildStr)
		m.OSName = windowsName(product, display, build)
		if buildStr != "" {
			m.OSBuild = buildStr
			if ubr, _, err := k.GetIntegerValue("UBR"); err == nil {
				m.OSBuild += "." + strconv.FormatUint(ubr, 10)
			}
		}
		k.Close()
	}
	if ms := windows.DurationSinceBoot(); ms > 0 {
		t := time.Now().Add(-ms).Truncate(time.Second)
		m.BootTime = &t
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\TimeZoneInformation`, registry.QUERY_VALUE); err == nil {
		if key, _, err := k.GetStringValue("TimeZoneKeyName"); err == nil && key != "" {
			m.TimeZone = windowsZone(key)
		}
		k.Close()
	}
}
