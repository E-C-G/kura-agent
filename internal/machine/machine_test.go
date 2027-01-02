package machine

import (
	"runtime"
	"testing"
	"time"
)

func TestParseAWSVersion(t *testing.T) {
	for in, want := range map[string]string{
		"aws-cli/2.27.3 Python/3.13.4 Windows/10 exe/AMD64": "2.27.3",
		"aws-cli/2.31.0": "2.31.0",
		"":               "",
		"Python 3.12":    "",
		"aws-cli/":       "",
	} {
		if got := ParseAWSVersion(in); got != want {
			t.Errorf("%q : %q, attendu %q", in, got, want)
		}
	}
}

func TestLinuxName(t *testing.T) {
	for _, c := range []struct{ release, name, build string }{
		{"PRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nNAME=\"Debian GNU/Linux\"\nVERSION_ID=\"12\"\nVERSION=\"12 (bookworm)\"\n", "Debian 12", "12 (bookworm)"},
		{"NAME=\"Ubuntu\"\nVERSION=\"24.04.1 LTS (Noble Numbat)\"\nVERSION_ID=\"24.04\"\n# commentaire\n", "Ubuntu 24.04", "24.04.1 LTS (Noble Numbat)"},
		{"PRETTY_NAME='Arch Linux'\nNAME='Arch Linux'\n", "Arch Linux", ""},
		{"", "", ""},
	} {
		n, b := linuxName(ParseOSRelease([]byte(c.release)))
		if n != c.name || b != c.build {
			t.Errorf("%q : %q / %q, attendu %q / %q", c.release, n, b, c.name, c.build)
		}
	}
}

func TestBootFromProcStat(t *testing.T) {
	b := bootFromProcStat([]byte("cpu  1 2 3\nbtime 1765521660\nprocesses 42\n"))
	if b == nil || !b.Equal(time.Unix(1765521660, 0)) {
		t.Errorf("btime : %v", b)
	}
	if bootFromProcStat([]byte("cpu 1\n")) != nil || bootFromProcStat([]byte("btime x\n")) != nil {
		t.Error("btime absent ou illisible : valeur omise")
	}
}

func TestWindowsName(t *testing.T) {
	for _, c := range []struct {
		product, display string
		build            int
		want             string
	}{
		{"Windows 10 Pro", "24H2", 26100, "Windows 11 Pro 24H2"},
		{"Windows 10 Pro", "22H2", 19045, "Windows 10 Pro 22H2"},
		{"Windows Server 2022 Standard", "21H2", 20348, "Windows Server 2022 Standard"},
		{"", "24H2", 26100, ""},
	} {
		if got := windowsName(c.product, c.display, c.build); got != c.want {
			t.Errorf("%+v : %q", c, got)
		}
	}
	if windowsZone("Romance Standard Time") != "Europe/Paris" || windowsZone("Tokyo Standard Time") != "Tokyo Standard Time" {
		t.Error("fuseaux Windows")
	}
}

func TestTimeZone(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/share/zoneinfo/Europe/Paris":          "Europe/Paris",
		"/var/db/timezone/zoneinfo/America/Cayenne": "America/Cayenne",
		"/etc/localtime":                            "",
		"../zoneinfo/..":                            "",
	} {
		if got := tzFromZoneinfoPath(in); got != want {
			t.Errorf("%q : %q, attendu %q", in, got, want)
		}
	}
	if tzFromEnv(":Europe/Paris") != "Europe/Paris" || tzFromEnv("") != "" {
		t.Error("TZ")
	}
}

// Sur la machine de test (Windows, Linux et macOS en CI) : système, architecture et
// démarrage sont lus ; rien ne manque sans raison.
func TestCollectOnThisMachine(t *testing.T) {
	m := Collect("aws-cli/2.27.3 Python/3.13.4")
	if m.OS != runtime.GOOS || m.Arch != runtime.GOARCH || m.AWSCLIVersion != "2.27.3" {
		t.Errorf("%+v", m)
	}
	if m.OSName == "" || m.OSBuild == "" && runtime.GOOS != "linux" {
		t.Errorf("système non lu : %+v", m)
	}
	if m.BootTime == nil || m.BootTime.After(time.Now()) || time.Since(*m.BootTime) > 5*365*24*time.Hour {
		t.Errorf("démarrage : %v", m.BootTime)
	}
	if (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && m.Kernel == "" {
		t.Errorf("noyau non lu : %+v", m)
	}
	t.Logf("%+v", *m)
}
