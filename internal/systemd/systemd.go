// Package systemd décrit la planification de kura-agent sous Linux : un service
// kura-sync.service (une exécution de « kura-agent run », déroulé aussi dans le
// journal) déclenché par un timer
// kura-sync.timer, générés depuis la section schedule de la configuration, puis
// les installe ou les retire (systemctl).
//
// Même règle que la tâche Windows \Kura\Sync (schedtask.Next) :
//
//	daily    à l'heure dite, tous les jours ou les jours de schedule.days
//	weekly   à l'heure dite, les jours de schedule.days
//	hourly   toutes les heures à la minute dite, par séries de 24 h qui démarrent à
//	         l'heure dite les jours choisis (une série du lundi 22:30 court jusqu'au
//	         mardi 21:30)
//
// run_if_missed devient Persistent=true (rattrapage au démarrage suivant) ;
// max_duration + 15 min devient la limite de systemd, l'agent s'arrêtant lui-même à
// max_duration. La génération ne dépend pas de Linux : elle se teste partout.
//
// Secrets : avec systemd 254 ou plus récent, ImportCredential=kura.* donne au service
// tous les secrets de Kura du coffre. De systemd 250 à 253 (Debian 12), cette
// directive n'existe pas : une unité complémentaire (CredentialsDropIn) déclare une
// ligne LoadCredentialEncrypted= par secret du coffre, réécrite à chaque changement
// du coffre (SyncCredentials). Les secrets arrivent au même endroit
// ($CREDENTIALS_DIRECTORY/kura.<nom>) dans les deux cas.
package systemd

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/pkg/config"
)

// Noms des unités.
const (
	ServiceName = "kura-sync.service"
	TimerName   = "kura-sync.timer"
	// UnitDir : unités installées par l'administrateur.
	UnitDir = "/etc/systemd/system"
	// Margin s'ajoute à schedule.max_duration (comme sous Windows).
	Margin = 15 * time.Minute

	// MinVersion : plus ancien systemd pris en charge (LoadCredentialEncrypted,
	// systemd-creds --name).
	MinVersion = 250
	// ImportCredentialVersion : premier systemd qui connaît ImportCredential=.
	ImportCredentialVersion = 254
	// DropInDir et DropInName : unité complémentaire des secrets (systemd 250 à 253),
	// dans UnitDir.
	DropInDir  = ServiceName + ".d"
	DropInName = "kura-credentials.conf"
	// CredstoreDir et CredentialPrefix : emplacement et préfixe des secrets chiffrés,
	// les mêmes que ceux du coffre Linux (internal/creds).
	CredstoreDir     = "/etc/credstore.encrypted"
	CredentialPrefix = "kura."
)

// Params complète la planification de la configuration.
type Params struct {
	Command string // chemin de kura-agent, ex. /usr/bin/kura-agent
	User    string // compte d'exécution, ex. kura-agent
	// Docker : le service rejoint le groupe docker (socket de l'API), pour geler les
	// conteneurs d'une préparation docker_volume. Le compte, lui, n'y est jamais ajouté.
	Docker bool
	// Systemd : version de systemd de la machine (0 : récente, ImportCredential).
	// Avant ImportCredentialVersion, les secrets passent par Units.Credentials.
	Systemd int
	// Credentials : noms des secrets du coffre (sans le préfixe kura.), utilisés
	// seulement avant ImportCredentialVersion.
	Credentials []string
}

// Units : contenu des fichiers d'unité. Credentials : unité complémentaire des
// secrets (DropInDir/DropInName) pour systemd 250 à 253 ; vide avec un systemd plus
// récent, et alors retirée si elle existe.
type Units struct {
	Service, Timer string
	Credentials    string
}

// LoadsCredentials indique si cette version de systemd reçoit les secrets par
// l'unité complémentaire (LoadCredentialEncrypted) plutôt que par ImportCredential.
func LoadsCredentials(version int) bool {
	return version != 0 && version < ImportCredentialVersion
}

var versionLine = regexp.MustCompile(`^systemd ([0-9]+)\b`)

// ParseVersion lit le numéro de version dans la sortie de « systemctl --version »
// (première ligne « systemd 252 (252.39-1~deb12u1) »).
func ParseVersion(out string) (int, error) {
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	m := versionLine.FindStringSubmatch(strings.TrimSpace(first))
	if m == nil {
		return 0, fmt.Errorf("version de systemd illisible : %q", first)
	}
	return strconv.Atoi(m[1])
}

var credentialName = regexp.MustCompile(`^[a-z0-9-]+$`)

// CredentialsDropIn renvoie l'unité complémentaire qui déclare chaque secret du
// coffre (noms sans le préfixe kura.) : une ligne LoadCredentialEncrypted= par
// fichier existant. systemd refuse de démarrer un service dont un secret déclaré
// manque : la liste vient du coffre, pas de la configuration.
func CredentialsDropIn(names []string) (string, error) {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var b strings.Builder
	b.WriteString(`# Géré par kura-agent (install, config apply, credentials, import) : ne pas modifier à la main.
# systemd 250 à 253 n'a pas ImportCredential= : un secret du coffre par ligne,
# déchiffré par systemd dans $CREDENTIALS_DIRECTORY, lisible par ce service seul.
[Service]
`)
	for _, n := range sorted {
		if !credentialName.MatchString(n) {
			return "", fmt.Errorf("nom de secret %q invalide", n)
		}
		id := CredentialPrefix + n
		fmt.Fprintf(&b, "LoadCredentialEncrypted=%s:%s/%s\n", id, CredstoreDir, id)
	}
	return b.String(), nil
}

// credentialsLines : lignes du service qui donnent les secrets.
func credentialsLines(version int) string {
	if LoadsCredentials(version) {
		return "# Secrets : /etc/credstore.encrypted/kura.*, déclarés un par un dans\n" +
			"# " + DropInDir + "/" + DropInName + " (systemd " + strconv.Itoa(version) + ", antérieur à ImportCredential),\n" +
			"# déchiffrés par systemd dans $CREDENTIALS_DIRECTORY, lisibles par ce service seul.\n"
	}
	return "# Secrets : /etc/credstore.encrypted/kura.*, déchiffrés par systemd dans\n" +
		"# $CREDENTIALS_DIRECTORY, lisibles par ce service seul.\n" +
		"ImportCredential=kura.*\n"
}

var calendarDays = map[string]string{"mon": "Mon", "tue": "Tue", "wed": "Wed", "thu": "Thu", "fri": "Fri", "sat": "Sat", "sun": "Sun"}

var dayOrder = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// OnCalendar traduit la planification en expressions OnCalendar de systemd (une ou
// plusieurs : le timer se déclenche à chacune).
func OnCalendar(s config.Schedule) ([]string, error) {
	at := s.Time
	if at == "" && s.Type == "hourly" {
		at = "00:00"
	}
	hm, err := time.Parse("15:04", at)
	if err != nil {
		return nil, fmt.Errorf("schedule.time : heure HH:MM attendue, reçu %q", s.Time)
	}
	h, m := hm.Hour(), hm.Minute()
	var days []string
	for _, d := range dayOrder {
		for _, k := range s.Days {
			if k == d {
				days = append(days, d)
				break
			}
		}
	}
	if len(days) != len(s.Days) {
		return nil, fmt.Errorf("schedule.days : jour inconnu dans %v", s.Days)
	}
	list := func(ds []string) string {
		out := make([]string, len(ds))
		for i, d := range ds {
			out[i] = calendarDays[d]
		}
		return strings.Join(out, ",")
	}
	switch s.Type {
	case "daily", "weekly":
		if s.Type == "weekly" && len(days) == 0 {
			return nil, fmt.Errorf("schedule.days obligatoire pour weekly")
		}
		prefix := ""
		if len(days) > 0 {
			prefix = list(days) + " "
		}
		return []string{fmt.Sprintf("%s*-*-* %02d:%02d:00", prefix, h, m)}, nil
	case "hourly":
		if len(days) == 0 || len(days) == 7 {
			return []string{fmt.Sprintf("*-*-* *:%02d:00", m)}, nil
		}
		if h == 0 {
			return []string{fmt.Sprintf("%s *-*-* *:%02d:00", list(days), m)}, nil
		}
		// Une série démarre le jour choisi à HH:MM et finit le lendemain avant HH:MM.
		next := make([]string, len(days))
		for i, d := range days {
			next[i] = dayOrder[(indexOf(d)+1)%7]
		}
		return []string{
			fmt.Sprintf("%s *-*-* %02d..23:%02d:00", list(days), h, m),
			fmt.Sprintf("%s *-*-* 00..%02d:%02d:00", list(sortDays(next)), h-1, m),
		}, nil
	}
	return nil, fmt.Errorf("schedule.type : valeur %q inconnue", s.Type)
}

func indexOf(d string) int {
	for i, k := range dayOrder {
		if k == d {
			return i
		}
	}
	return -1
}

func sortDays(ds []string) []string {
	var out []string
	for _, d := range dayOrder {
		for _, k := range ds {
			if k == d {
				out = append(out, d)
				break
			}
		}
	}
	return out
}

// dockerGroup : ligne du groupe docker, pour le seul service, quand il en a besoin.
func dockerGroup(on bool) string {
	if !on {
		return ""
	}
	return "# Socket de l'API Docker : gel des conteneurs (docker_volume, pause). Équivaut aux\n" +
		"# droits root sur la machine ; retiré quand la configuration n'en a plus besoin.\n" +
		"SupplementaryGroups=docker\n"
}

// Generate renvoie le service et le timer.
func Generate(s config.Schedule, p Params) (Units, error) {
	if p.Command == "" || !strings.HasPrefix(p.Command, "/") || strings.ContainsAny(p.Command, " \t\n\"'\\$%") {
		return Units{}, fmt.Errorf("chemin de kura-agent invalide : %q", p.Command)
	}
	if p.User == "" || strings.ContainsAny(p.User, " \t\n\"'\\$%:/") {
		return Units{}, fmt.Errorf("compte d'exécution invalide : %q", p.User)
	}
	if p.Systemd != 0 && p.Systemd < MinVersion {
		return Units{}, fmt.Errorf("systemd %d trop ancien : %d ou plus récent requis", p.Systemd, MinVersion)
	}
	cals, err := OnCalendar(s)
	if err != nil {
		return Units{}, err
	}
	var dropIn string
	if LoadsCredentials(p.Systemd) {
		if dropIn, err = CredentialsDropIn(p.Credentials); err != nil {
			return Units{}, err
		}
	}
	limit := s.MaxDuration.Duration
	if limit <= 0 {
		limit = 6 * time.Hour
	}
	var svc strings.Builder
	fmt.Fprintf(&svc, `# Géré par kura-agent install / uninstall : ne pas modifier à la main.
[Unit]
Description=Kura : sauvegarde vers Wasabi
Documentation=https://github.com/E-C-G/kura-agent
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
# Sans --quiet : le déroulé va aussi dans le journal (journalctl -u kura-sync).
ExecStart=%s run --scheduled
# Code 1 : avertissement (fichiers ignorés), pas un échec du service.
SuccessExitStatus=1
TimeoutStartSec=%d
User=%s
Group=%s
%sEnvironment=HOME=/var/lib/kura
%s# Lecture de tout le disque, sans écriture : capacité transmise à aws.
AmbientCapabilities=CAP_DAC_READ_SEARCH
CapabilityBoundingSet=CAP_DAC_READ_SEARCH
NoNewPrivileges=yes
# Écriture limitée à /var/lib/kura et /var/log/kura ; /etc/kura en lecture. État et
# journaux lisibles par tous (icône, kura-agent status), comme sous Windows : aucun
# secret n'y est rangé.
StateDirectory=kura
StateDirectoryMode=0755
LogsDirectory=kura
LogsDirectoryMode=0755
ConfigurationDirectory=kura
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=yes
Nice=10
IOSchedulingClass=idle
`, p.Command, int((limit + Margin).Seconds()), p.User, p.User, dockerGroup(p.Docker), credentialsLines(p.Systemd))

	var tim strings.Builder
	tim.WriteString(`# Géré par kura-agent install / uninstall : ne pas modifier à la main.
[Unit]
Description=Kura : planification de la sauvegarde

[Timer]
Unit=` + ServiceName + "\n")
	for _, c := range cals {
		tim.WriteString("OnCalendar=" + c + "\n")
	}
	fmt.Fprintf(&tim, "Persistent=%s\nAccuracySec=1min\n\n[Install]\nWantedBy=timers.target\n", yesNo(s.RunIfMissed))
	return Units{Service: svc.String(), Timer: tim.String(), Credentials: dropIn}, nil
}

func yesNo(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
