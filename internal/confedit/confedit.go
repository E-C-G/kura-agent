// Package confedit regroupe ce qui sert à modifier la configuration installée,
// depuis l'éditeur de l'icône ou `kura-agent config apply` : différences ligne à ligne,
// refus des secrets en clair, copies config.yaml.<date>.bak, empreinte, champs dont
// dépendent la tâche planifiée et le test du bucket.
package confedit

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/pkg/config"
)

// KeepBackups : nombre de copies config.yaml.<date>.bak gardées.
const KeepBackups = 20

// BackupLayout : horodatage des copies, comme install (config.yaml.20261201-134502.bak).
const BackupLayout = "20060102-150405"

// SHA256 : empreinte hexadécimale d'un contenu.
func SHA256(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// --- différences --------------------------------------------------------------

// Kind d'une ligne de différence.
const (
	Same    = ' '
	Added   = '+'
	Removed = '-'
)

// Line : une ligne de la comparaison. OldNo / NewNo : numéro de la ligne dans l'ancien
// / le nouveau texte (0 si elle n'y est pas).
type Line struct {
	Kind         byte
	Text         string
	OldNo, NewNo int
}

// maxDiffCells borne le calcul (lignes anciennes × nouvelles) : au-delà, la
// différence est donnée en bloc (tout retiré, tout ajouté).
const maxDiffCells = 4_000_000

// Diff compare deux textes ligne à ligne (plus longue sous-suite commune).
func Diff(oldText, newText string) []Line {
	a, b := splitLines(oldText), splitLines(newText)
	// Préfixe et suffixe communs à part : le cas courant (une ligne ajoutée) reste
	// linéaire.
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var out []Line
	for i := 0; i < pre; i++ {
		out = append(out, Line{Kind: Same, Text: a[i], OldNo: i + 1, NewNo: i + 1})
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if len(ma)*len(mb) > maxDiffCells {
		for i, t := range ma {
			out = append(out, Line{Kind: Removed, Text: t, OldNo: pre + i + 1})
		}
		for j, t := range mb {
			out = append(out, Line{Kind: Added, Text: t, NewNo: pre + j + 1})
		}
	} else {
		out = append(out, lcsDiff(ma, mb, pre)...)
	}
	for k := 0; k < suf; k++ {
		i, j := len(a)-suf+k, len(b)-suf+k
		out = append(out, Line{Kind: Same, Text: a[i], OldNo: i + 1, NewNo: j + 1})
	}
	return out
}

func lcsDiff(a, b []string, offset int) []Line {
	n, m := len(a), len(b)
	// l[i][j] : longueur de la plus longue sous-suite commune de a[i:] et b[j:].
	l := make([][]int, n+1)
	for i := range l {
		l[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				l[i][j] = l[i+1][j+1] + 1
			} else {
				l[i][j] = max(l[i+1][j], l[i][j+1])
			}
		}
	}
	var out []Line
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[i] == b[j]:
			out = append(out, Line{Kind: Same, Text: a[i], OldNo: offset + i + 1, NewNo: offset + j + 1})
			i, j = i+1, j+1
		case j < m && (i == n || l[i][j+1] >= l[i+1][j]):
			out = append(out, Line{Kind: Added, Text: b[j], NewNo: offset + j + 1})
			j++
		default:
			out = append(out, Line{Kind: Removed, Text: a[i], OldNo: offset + i + 1})
			i++
		}
	}
	return out
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// Stats compte les lignes ajoutées et retirées.
func Stats(lines []Line) (added, removed int) {
	for _, l := range lines {
		switch l.Kind {
		case Added:
			added++
		case Removed:
			removed++
		}
	}
	return
}

// Changed : seulement les lignes ajoutées ou retirées, dans l'ordre.
func Changed(lines []Line) []Line {
	var out []Line
	for _, l := range lines {
		if l.Kind != Same {
			out = append(out, l)
		}
	}
	return out
}

// --- secrets en clair ---------------------------------------------------------

var secretPatterns = []struct {
	re  *regexp.Regexp
	msg string
}{
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`),
		"clé d'accès AWS en clair : l'enregistrer dans le coffre (kura-agent credentials set-aws <nom>) et écrire credential:<nom>"},
	{regexp.MustCompile(`(?i)\b(?:aws_)?secret_access_key\b|\baws_access_key_id\b`),
		"clé d'accès en clair : l'enregistrer dans le coffre (kura-agent credentials set-aws <nom>) et écrire credential:<nom>"},
	{regexp.MustCompile(`(?i)https?://[^\s"']*hc-ping\.com/[^\s"']+`),
		"URL de ping healthchecks en clair : l'enregistrer dans le coffre (kura-agent credentials set <nom>) et écrire url: credential:<nom>"},
}

// PlainSecrets repère les secrets écrits en clair dans le texte, commentaires
// compris (le fichier est lisible par tous les comptes du poste). cfg, s'il est lu,
// ajoute l'URL de bilan healthchecks qui n'est pas une référence credential:.
func PlainSecrets(text []byte, cfg *config.Config) []config.Problem {
	var out []config.Problem
	for i, line := range strings.Split(strings.ReplaceAll(string(text), "\r\n", "\n"), "\n") {
		for _, p := range secretPatterns {
			if loc := p.re.FindStringIndex(line); loc != nil {
				out = append(out, config.Problem{Line: i + 1, Column: len([]rune(line[:loc[0]])) + 1, Message: p.msg})
				break
			}
		}
	}
	if cfg != nil && cfg.Notify.Report != nil && cfg.Notify.Report.Type == config.ReportHealthchecks &&
		!strings.HasPrefix(cfg.Notify.Report.URL, config.CredentialPrefix) && len(out) == 0 {
		p := config.Problem{Line: 1, Column: 1, Field: "notify.report.url",
			Message: "URL de ping en clair : l'enregistrer dans le coffre (kura-agent credentials set <nom>) et écrire url: credential:<nom>"}
		p.Line, p.Column = config.FieldPosition(text, "notify.report.url")
		out = append(out, p)
	}
	return out
}

// --- copies -----------------------------------------------------------------

// Backup : une copie config.yaml.<date>.bak.
type Backup struct {
	Path string
	Time time.Time // lue dans le nom (heure locale)
}

// Backups liste les copies de configFile, la plus récente d'abord.
func Backups(configFile string) ([]Backup, error) {
	matches, err := filepath.Glob(configFile + ".*.bak")
	if err != nil {
		return nil, err
	}
	prefix := filepath.Base(configFile) + "."
	var out []Backup
	for _, m := range matches {
		stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(m), prefix), ".bak")
		t, err := time.ParseInLocation(BackupLayout, stamp, time.Local)
		if err != nil {
			continue // autre fichier : jamais touché
		}
		out = append(out, Backup{Path: m, Time: t})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// Prune garde les keep copies les plus récentes et supprime les autres.
func Prune(configFile string, keep int) error {
	bs, err := Backups(configFile)
	if err != nil {
		return err
	}
	var first error
	for i := keep; i < len(bs); i++ {
		if err := os.Remove(bs[i].Path); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// --- champs changés ----------------------------------------------------------

// Changes : ce qu'une nouvelle configuration oblige à refaire, en plus de la copie.
type Changes struct {
	// Task : planification ou comptes de l'icône (tâches \Kura\Sync et \Kura\Restore,
	// timer systemd, démons launchd) à réenregistrer.
	Task bool
	// Profile : bucket, point d'accès ou clés changent ; le test du bucket ne peut pas
	// être sauté.
	Profile bool
}

// Compare dit ce qui change entre l'ancienne configuration (nil : absente ou
// illisible, tout est à refaire) et la nouvelle.
func Compare(old, cur *config.Config) Changes {
	if old == nil {
		return Changes{Task: true, Profile: true}
	}
	return Changes{
		Task: !reflect.DeepEqual(old.Schedule, cur.Schedule) ||
			!sameNames(old.Tray.AllowRunNow, cur.Tray.AllowRunNow) || !sameNames(old.Tray.Users, cur.Tray.Users) ||
			needsDocker(old) != needsDocker(cur),
		Profile: !reflect.DeepEqual(old.Profile, cur.Profile),
	}
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// needsDocker : une préparation docker_volume avec pause (accès au socket Docker
// donné au service systemd, dans ses unités ; même règle que install).
func needsDocker(c *config.Config) bool {
	for _, p := range c.Prepare {
		if p.Type == config.PrepareDocker && p.Paused() {
			return true
		}
	}
	return false
}
