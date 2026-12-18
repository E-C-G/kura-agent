package systemd

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// systemd-analyze verify relit les unités générées comme le ferait systemd :
// directives inconnues, valeurs invalides, timer sans service. Les unités sont
// celles que install écrirait avec le systemd de la machine : ImportCredential à
// partir de 254, unité complémentaire des secrets avant (CI Debian 12, systemd 252).
func TestUnitsVerifiedBySystemd(t *testing.T) {
	needSystemdAnalyze(t)
	if _, err := os.Stat("/usr/bin/true"); err != nil {
		t.Skip("/usr/bin/true absent")
	}
	out, err := exec.Command("systemd-analyze", "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	version, err := ParseVersion(string(out))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("systemd %d", version)
	if version < MinVersion {
		t.Skipf("systemd %d : non pris en charge", version)
	}
	s := sched("hourly", "22:30", "mon", "sun")
	s.RunIfMissed = true
	s.MaxDuration.Duration = 3 * time.Hour
	for _, withDocker := range []bool{false, true} {
		u, err := Generate(s, Params{Command: "/usr/bin/true", User: "kura-agent", Docker: withDocker,
			Systemd: version, Credentials: []string{"wasabi", "vw-db"}})
		if err != nil {
			t.Fatal(err)
		}
		if LoadsCredentials(version) != (u.Credentials != "") {
			t.Fatalf("systemd %d : unité complémentaire %q", version, u.Credentials)
		}
		dir := t.TempDir()
		svc, tim := filepath.Join(dir, ServiceName), filepath.Join(dir, TimerName)
		os.WriteFile(svc, []byte(u.Service), 0o644)
		os.WriteFile(tim, []byte(u.Timer), 0o644)
		if u.Credentials != "" {
			// À côté du service, comme dans /etc/systemd/system : verify la lit.
			os.MkdirAll(filepath.Join(dir, DropInDir), 0o755)
			os.WriteFile(filepath.Join(dir, DropInDir, DropInName), []byte(u.Credentials), 0o644)
		}
		out, err := exec.Command("systemd-analyze", "verify", "--man=no", svc, tim).CombinedOutput()
		if msgs := ownMessages(string(out), dir); err != nil || len(msgs) > 0 {
			t.Fatalf("systemd-analyze verify (systemd %d, docker %v) : %v\n%s", version, withDocker, err, strings.Join(msgs, "\n"))
		}
	}
}

// Une directive inconnue de l'unité complémentaire est bien signalée par verify :
// sans cela, le test précédent ne prouverait rien pour systemd 252.
func TestVerifyReadsCredentialsDropIn(t *testing.T) {
	needSystemdAnalyze(t)
	if _, err := os.Stat("/usr/bin/true"); err != nil {
		t.Skip("/usr/bin/true absent")
	}
	u, err := Generate(sched("daily", "22:30"), Params{Command: "/usr/bin/true", User: "kura-agent", Systemd: 252, Credentials: []string{"wasabi"}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	svc := filepath.Join(dir, ServiceName)
	os.WriteFile(svc, []byte(u.Service), 0o644)
	os.MkdirAll(filepath.Join(dir, DropInDir), 0o755)
	os.WriteFile(filepath.Join(dir, DropInDir, DropInName), []byte(u.Credentials+"DirectiveInconnue=1\n"), 0o644)
	out, _ := exec.Command("systemd-analyze", "verify", "--man=no", svc).CombinedOutput()
	if !strings.Contains(string(out), "DirectiveInconnue") {
		t.Fatalf("unité complémentaire non lue par systemd-analyze verify :\n%s", out)
	}
}

// ownMessages : messages de systemd-analyze, sans ceux qui portent sur les unités
// du système (/usr/lib/systemd/…), lues aussi pour résoudre les dépendances et
// signalées selon la version de systemd de la machine.
func ownMessages(out, dir string) []string {
	var msgs []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || (strings.HasPrefix(l, "/") && !strings.HasPrefix(l, dir+"/")) {
			continue
		}
		msgs = append(msgs, l)
	}
	return msgs
}

// needSystemdAnalyze : sans systemd-analyze, les tests de comparaison sont sautés,
// sauf en CI sous Linux où ils doivent tourner.
func needSystemdAnalyze(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("systemd-analyze"); err != nil {
		if os.Getenv("CI") != "" && runtime.GOOS == "linux" {
			t.Fatal("systemd-analyze absent de la CI Linux : comparaison impossible")
		}
		t.Skip("systemd-analyze absent")
	}
}
