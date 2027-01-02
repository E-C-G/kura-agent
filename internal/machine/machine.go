// Package machine relève ce que le bilan dit de la machine : système et version,
// architecture, démarrage, version de la CLI AWS, fuseau horaire.
//
// Une valeur introuvable reste vide, jamais devinée, et ne fait jamais échouer
// l'exécution. Rien d'identifiant n'est lu : ni adresse IP ou MAC, ni compte, ni
// numéro de série, ni clé de produit, ni liste des logiciels.
package machine

import (
	"bufio"
	"bytes"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
)

// Collect relève la machine. awsVersion : première ligne de `aws --version`
// (« aws-cli/2.27.3 Python/… »), vide si elle n'a pas pu être lue.
func Collect(awsVersion string) *state.Machine {
	m := &state.Machine{OS: runtime.GOOS, Arch: runtime.GOARCH, AWSCLIVersion: ParseAWSVersion(awsVersion)}
	collect(m) // propre à chaque système
	if m.TimeZone == "" {
		m.TimeZone = tzFromEnv(os.Getenv("TZ"))
	}
	return m
}

// ParseAWSVersion : « aws-cli/2.27.3 Python/3.13.4 … » → « 2.27.3 ».
func ParseAWSVersion(line string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	v, ok := strings.CutPrefix(first, "aws-cli/")
	if !ok || v == "" || strings.ContainsAny(v, "/\\") {
		return ""
	}
	return v
}

func tzFromEnv(tz string) string {
	tz = strings.TrimPrefix(tz, ":")
	if tz == "" || strings.HasPrefix(tz, "/") {
		return tzFromZoneinfoPath(tz)
	}
	return tz
}

// tzFromZoneinfoPath : « /usr/share/zoneinfo/Europe/Paris » → « Europe/Paris ».
func tzFromZoneinfoPath(p string) string {
	if i := strings.Index(p, "zoneinfo/"); i >= 0 {
		if z := p[i+len("zoneinfo/"):]; z != "" && !strings.Contains(z, "..") {
			return z
		}
	}
	return ""
}

// OSRelease : champs de /etc/os-release (ID, VERSION_ID…), sinon /usr/lib/os-release ;
// vide si aucun n'est lisible.
func OSRelease() map[string]string {
	for _, p := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		if data, err := os.ReadFile(p); err == nil {
			return ParseOSRelease(data)
		}
	}
	return nil
}

// ParseOSRelease lit /etc/os-release (format clé=valeur, valeurs éventuellement entre guillemets).
func ParseOSRelease(data []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		if uq, err := strconv.Unquote(v); err == nil {
			v = uq
		} else {
			v = strings.Trim(v, `'"`)
		}
		out[k] = v
	}
	return out
}

// linuxName : « Debian 12 », « Ubuntu 24.04 » ; os_build : VERSION complète.
func linuxName(rel map[string]string) (name, build string) {
	n := strings.TrimSuffix(rel["NAME"], " GNU/Linux")
	switch {
	case n != "" && rel["VERSION_ID"] != "":
		name = n + " " + rel["VERSION_ID"]
	case rel["PRETTY_NAME"] != "":
		name = rel["PRETTY_NAME"]
	default:
		name = n
	}
	return name, rel["VERSION"]
}

// bootFromProcStat lit « btime <secondes> » de /proc/stat.
func bootFromProcStat(data []byte) *time.Time {
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "btime "); ok {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
				t := time.Unix(n, 0)
				return &t
			}
		}
	}
	return nil
}

// windowsName : nom lisible depuis le registre CurrentVersion. ProductName dit encore
// « Windows 10 » sur Windows 11 (build 22000 et plus) ; DisplayVersion (24H2) ne
// s'ajoute qu'aux éditions de bureau.
func windowsName(product, display string, build int) string {
	name := strings.TrimSpace(product)
	if name == "" {
		return ""
	}
	server := strings.Contains(name, "Server")
	if !server && build >= 22000 {
		name = strings.Replace(name, "Windows 10", "Windows 11", 1)
	}
	if !server && display != "" {
		name += " " + display
	}
	return name
}

// windowsZones : fuseaux Windows les plus courants chez nos clients, en nom IANA. Les
// autres restent sous leur nom Windows (vrai, quoique moins lisible).
var windowsZones = map[string]string{
	"Romance Standard Time":        "Europe/Paris",
	"W. Europe Standard Time":      "Europe/Berlin",
	"GMT Standard Time":            "Europe/London",
	"UTC":                          "UTC",
	"Mauritius Standard Time":      "Indian/Reunion",
	"SA Western Standard Time":     "America/Guadeloupe",
	"SA Eastern Standard Time":     "America/Cayenne",
	"Morocco Standard Time":        "Africa/Casablanca",
	"Central Europe Standard Time": "Europe/Budapest",
	"Eastern Standard Time":        "America/New_York",
}

func windowsZone(key string) string {
	if z, ok := windowsZones[key]; ok {
		return z
	}
	return key
}
