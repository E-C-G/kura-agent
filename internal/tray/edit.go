package tray

import (
	"errors"
	"io"
	"strings"
	"time"
	u16 "unicode/utf16"

	"github.com/E-C-G/kura-agent/pkg/config"
)

// EditTitle : titre de la fenêtre de l'éditeur de configuration.
const EditTitle = "Kura – configuration"

// EditOptions règle l'éditeur de configuration (kura-agentw.exe config edit), lancé
// élevé depuis l'icône. Il ne lit et n'écrit que la configuration et ses copies ;
// tout le reste passe par les fonctions fournies par la commande.
type EditOptions struct {
	ConfigFile string
	Host       string
	// SessionUser : compte de la session (celui de l'icône), pour la trace.
	SessionUser string
	// Check vérifie un texte sans rien écrire : lecture, champs, secrets en clair.
	Check func(text []byte) []config.Problem
	// Plan : ce que l'application refera en plus de la copie (« tâche planifiée
	// réenregistrée »…), d'après l'ancienne et la nouvelle configuration.
	Plan func(current, next []byte) []string
	// Apply installe le texte (voir EditRequest) et rend une ligne de bilan.
	// Erreurs reconnues : ErrApplyBusy, ErrApplyValidate, ConflictError, InvalidError.
	Apply func(EditRequest) (string, error)
	// Notify prévient l'icône de la session (notification), sans bloquer.
	Notify func(summary string)
	// Lock : un seul éditeur ouvert ; ErrEditorOpen si un autre l'est déjà.
	Lock func() (release func(), err error)

	// Aides (nil : bouton absent).
	// Jobs : identifiants des jobs du texte, pour choisir celui à simuler.
	Jobs func(text []byte) []string
	// Simulate simule un job avec le texte en cours (rien n'est écrit) ; rapport
	// dans out, ligne de bilan rendue.
	Simulate func(text []byte, jobID string, out io.Writer) (string, error)
	// Failed : fichiers en échec à la dernière sauvegarde, et l'heure de celle-ci.
	Failed func(text []byte) ([]FailedFile, time.Time)
}

// FailedFile : fichier en échec à la dernière sauvegarde, et le motif d'exclusion
// qui l'écarterait (Problem si aucun motif n'est possible).
type FailedFile struct {
	Job, Path, Pattern, Problem string
}

// EditRequest : demande d'application faite par l'éditeur.
type EditRequest struct {
	Text        []byte
	ExpectedSHA string // empreinte de config.yaml à l'ouverture
	Offline     bool
	Wait        bool
	Log         io.Writer // lignes de validate
	AskSecret   func(prompt string) (string, error)
	AskAWSKeys  func(name string) (string, error)
	WaitStatus  func() // appelé si l'application attend la fin d'une sauvegarde
}

// Erreurs de l'application reconnues par l'éditeur.
var (
	ErrApplyBusy     = errors.New("une sauvegarde est en cours")
	ErrApplyValidate = errors.New("validate a échoué : configuration installée inchangée")
	ErrEditorOpen    = errors.New("un éditeur de configuration est déjà ouvert")
)

// ConflictError : la configuration installée a changé depuis l'ouverture de l'éditeur.
type ConflictError struct{ Current []byte }

func (e *ConflictError) Error() string {
	return "la configuration installée a changé depuis l'ouverture de l'éditeur (install, import ou autre édition) : rien n'a été écrasé"
}

// InvalidError : configuration refusée avant toute écriture, erreurs placées.
type InvalidError struct {
	Msg      string
	Problems []config.Problem
}

func (e *InvalidError) Error() string { return e.Msg }

// --- rapport de validate --------------------------------------------------------

// onlyReachabilityFailures : toutes les lignes ÉCHEC de validate portent sur l'accès
// au bucket ou l'envoi au bilan (réseau), aucune sur la configuration elle-même. Dans
// ce cas seulement, l'éditeur propose d'appliquer sans tester le bucket.
func onlyReachabilityFailures(report string) bool {
	failures := 0
	for _, l := range strings.Split(report, "\n") {
		if !strings.HasPrefix(l, "ÉCHEC") {
			continue
		}
		failures++
		label := strings.TrimSpace(strings.TrimPrefix(l, "ÉCHEC"))
		if !strings.HasPrefix(label, "accès au bucket") && !strings.HasPrefix(label, "bilan") {
			return false
		}
	}
	return failures > 0
}

// --- texte ----------------------------------------------------------------------

// splitText découpe un texte en lignes (fins de ligne \r\n, \n ou \r) et dit si le
// fichier utilisait \r\n, pour l'écrire de la même façon.
func splitText(s string) (lines []string, crlf bool) {
	crlf = strings.Contains(s, "\r\n")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Split(s, "\n"), crlf
}

// joinText : inverse de splitText.
func joinText(lines []string, crlf bool) string {
	sep := "\n"
	if crlf {
		sep = "\r\n"
	}
	return strings.Join(lines, sep)
}

// indentOf : blancs de début de ligne, repris à la ligne suivante (Entrée). Après
// « clé: » seule ou « - », un niveau de plus.
func indentOf(line string) string {
	n := 0
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	indent := line[:n]
	t := strings.TrimSpace(line)
	if strings.HasSuffix(t, ":") && !strings.HasPrefix(t, "#") {
		indent += "  "
	} else if t == "-" {
		indent += "  "
	}
	return indent
}

// --- coloration -------------------------------------------------------------------

// tokenKind : catégorie colorée d'un morceau de ligne.
type tokenKind int

const (
	tokKey     tokenKind = iota + 1 // clé (avant « : »)
	tokComment                      // # commentaire
	tokString                       // "chaîne" ou 'chaîne'
	tokAnchor                       // &ancre, *alias
	tokMarker                       // « - » d'élément, « --- »
)

// span : morceau coloré, en unités UTF-16 depuis le début de la ligne (positions des
// contrôles Windows).
type span struct {
	Start, End int
	Kind       tokenKind
}

// yamlSpans découpe une ligne YAML en morceaux colorés. Approximatif (une ligne à la
// fois, sans blocs littéraux) : la coloration aide la lecture, la vérification fait foi.
func yamlSpans(line string) []span {
	r := []rune(line)
	u := make([]int, len(r)+1) // u[i] : position UTF-16 du rune i
	for i, c := range r {
		u[i+1] = u[i] + len(u16.Encode([]rune{c}))
	}
	var out []span
	add := func(a, b int, k tokenKind) {
		if b > a {
			out = append(out, span{u[a], u[b], k})
		}
	}
	i := 0
	for i < len(r) && (r[i] == ' ' || r[i] == '\t') {
		i++
	}
	if strings.HasPrefix(string(r[i:]), "---") {
		add(i, i+3, tokMarker)
		i += 3
	}
	for i < len(r) && r[i] == '-' && (i+1 == len(r) || r[i+1] == ' ') {
		add(i, i+1, tokMarker)
		i++
		for i < len(r) && r[i] == ' ' {
			i++
		}
	}
	// Clé : texte sans blanc ni guillemet ouvrant, suivi de « : » puis blanc ou fin.
	if i < len(r) && r[i] != '#' && r[i] != '"' && r[i] != '\'' && r[i] != '{' && r[i] != '[' {
		for j := i; j < len(r); j++ {
			if r[j] == '#' && j > 0 && r[j-1] == ' ' {
				break
			}
			if r[j] == ':' && (j+1 == len(r) || r[j+1] == ' ') {
				add(i, j, tokKey)
				i = j + 1
				break
			}
		}
	}
	// Reste : chaînes, ancres et alias, commentaire final.
	for i < len(r) {
		c := r[i]
		switch {
		case c == '#' && (i == 0 || r[i-1] == ' ' || r[i-1] == '\t'):
			add(i, len(r), tokComment)
			return out
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(r) && r[j] != c {
				if c == '"' && r[j] == '\\' {
					j++
				}
				j++
			}
			if j < len(r) {
				j++
			}
			if j > len(r) {
				j = len(r)
			}
			add(i, j, tokString)
			i = j
		case (c == '&' || c == '*') && (i == 0 || r[i-1] == ' ' || r[i-1] == '[' || r[i-1] == ','):
			j := i + 1
			for j < len(r) && r[j] != ' ' && r[j] != ',' && r[j] != ']' && r[j] != '}' {
				j++
			}
			add(i, j, tokAnchor)
			i = j
		default:
			i++
		}
	}
	return out
}

// utf16Len : longueur d'une chaîne en unités UTF-16.
func utf16Len(s string) int { return len(u16.Encode([]rune(s))) }
