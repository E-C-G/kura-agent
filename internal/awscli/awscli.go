// Package awscli construit les commandes `aws s3 sync` et interprète leur sortie.
package awscli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/E-C-G/kura-agent/pkg/config"
)

// SyncArgs renvoie les arguments de `aws s3 sync` pour un job.
// dryRun ajoute --dryrun (simulation, utilisée par le garde-fou et par --dry-run).
func SyncArgs(p config.Profile, j config.Job, dryRun bool) []string {
	args := []string{
		"s3", "sync",
		j.Source,
		"s3://" + p.Bucket + "/" + j.Destination,
		"--endpoint-url", p.Endpoint,
		"--no-progress",
		// Liens symboliques (et, selon la CLI, jonctions) non suivis : un utilisateur qui
		// écrit dans une source ne doit pas pouvoir y faire entrer un fichier qu'il ne
		// sait pas lire (secrets de l'agent, profil d'un autre utilisateur, /etc/shadow).
		// Le garde-fou compte de même, sans suivre les liens.
		"--no-follow-symlinks",
	}
	if p.Region != "" {
		args = append(args, "--region", p.Region)
	}
	// profile.checksum_algorithm n'est plus transmis : avec --checksum-algorithm, la CLI
	// v2 envoie la somme de contrôle en fin de requête (trailer), que Wasabi ne lit pas ;
	// les envois en plusieurs parties (fichiers de plus de 8 Mo) échouaient en
	// « Checksum Type mismatch … expected crc32, actual null ».
	// La CLI applique ses filtres dans l'ordre, le dernier qui correspond l'emporte, et
	// prend tout par défaut. Avec include : tout écarter, reprendre les motifs voulus,
	// puis les exclusions du job ; les liens relevés par le runner sont à la fin de
	// j.Exclude, donc toujours en dernier : aucun --include ne réintroduit un lien.
	if len(j.Include) > 0 {
		args = append(args, "--exclude", "*")
		for _, in := range j.Include {
			args = append(args, "--include", in)
		}
	}
	for _, e := range j.Exclude {
		args = append(args, "--exclude", e)
	}
	if j.Delete {
		args = append(args, "--delete")
	}
	if dryRun {
		args = append(args, "--dryrun")
	}
	return args
}

// Env renvoie les variables d'environnement à passer à aws.exe.
func Env(p config.Profile) []string {
	env := []string{
		"AWS_PAGER=", // jamais de pager : aws.exe n'a pas de console
		// Sortie en UTF-8 : sinon, redirigée vers un tube, la CLI (Python) écrit dans la page
		// de code ANSI et peut perdre les lignes des fichiers aux noms non latins, ce qui
		// fausserait le nombre de suppressions vu par le garde-fou.
		"PYTHONUTF8=1",
		"PYTHONIOENCODING=utf-8",
		// Depuis la CLI 2.23 (janvier 2025), sommes de contrôle CRC par défaut, envoyées en
		// fin de requête : Wasabi ne les prend pas en charge. Seulement quand l'opération
		// l'exige, comme avant ; l'intégrité du transfert reste assurée par TLS.
		"AWS_REQUEST_CHECKSUM_CALCULATION=WHEN_REQUIRED",
		"AWS_RESPONSE_CHECKSUM_VALIDATION=WHEN_REQUIRED",
		// Coupure réseau de quelques dizaines de secondes au milieu d'un long listage :
		// avec les 3 essais par défaut, aws abandonne (« Could not connect to the
		// endpoint URL ») et la passe entière, parfois longue de 20 minutes, est à
		// refaire. 10 essais, pause croissante plafonnée à 20 s : environ 2 minutes.
		"AWS_RETRY_MODE=standard",
		"AWS_MAX_ATTEMPTS=10",
	}
	if p.AWSProfile != "" {
		env = append(env, "AWS_PROFILE="+p.AWSProfile)
	}
	return env
}

// Outcome classe un code de sortie de la CLI AWS.
type Outcome int

const (
	OK        Outcome = iota
	Warning           // code 2 : des fichiers ont été ignorés, le reste est transféré
	Retryable         // erreur susceptible de passer à la tentative suivante
	Failed            // erreur définitive
)

// Classify interprète le code de sortie de `aws s3 sync`.
//
//	0          tout est transféré
//	1          au moins un transfert a échoué (souvent réseau)  -> nouvel essai
//	2          des fichiers ont été ignorés (verrouillés…)        -> avertissement
//	252, 253   syntaxe ou configuration                           -> échec définitif
//	254, 255   erreur du service ou erreur générale               -> nouvel essai
func Classify(code int) Outcome {
	switch code {
	case 0:
		return OK
	case 2:
		return Warning
	case 1, 254, 255:
		return Retryable
	default:
		return Failed
	}
}

// Counts résume une sortie de `aws s3 sync`.
type Counts struct {
	Uploaded int
	Deleted  int
	Skipped  int // lignes "warning: Skipping file …" (hors fichiers exclus)
	// SkippedExcluded : fichiers signalés par la CLI alors qu'une exclusion du job les
	// écarte de toute façon. La CLI vérifie l'existence de chaque fichier avant
	// d'appliquer --exclude : un lien symbolique cassé dans un dossier exclu (.venv
	// créé sous WSL…) sort en « File does not exist » et en code 2 à chaque passage.
	SkippedExcluded int
	// Linked : liens ou jonctions (chemins relatifs à la source) par lesquels sont passés
	// des fichiers envoyés, d'après Counter.Linked.
	Linked []string
	// Locked : fichiers que la CLI n'a pas pu ouvrir sur la machine (verrouillés par un
	// logiciel, illisibles), hors fichiers exclus : « warning: Skipping file … not
	// readable » et « upload failed: … » sur une erreur locale d'ouverture.
	Locked []LockedFile
	// FailedOther : transferts en échec pour une autre raison (refus du bucket, réseau…).
	FailedOther int
	// Problems : chemins locaux en échec (« upload failed ») ou ignorés hors exclusions
	// (« warning: Skipping file », fichier verrouillé ou illisible), sans doublon, au
	// plus MaxProblems ; ProblemsTotal les compte tous.
	Problems      []string
	ProblemsTotal int
}

// LockedFile est un fichier que la CLI n'a pas pu ouvrir.
type LockedFile struct {
	Path string // chemin local, tel qu'écrit par la CLI
	// Skipped : signalé par « warning: Skipping file » (compté dans Counts.Skipped) ;
	// sinon par « upload failed: ».
	Skipped bool
}

// localOpenErrors : erreurs d'ouverture du fichier sur la machine, jamais une réponse du
// bucket. AWS_ERROR_NO_PERMISSION vient de la bibliothèque CRT de la CLI (fichier ouvert
// en exclusif par un autre programme, droits NTFS) ; un refus du bucket s'écrit
// « An error occurred (AccessDenied) ». Les autres sont celles du transfert classique
// (Python).
var localOpenErrors = []string{
	"AWS_ERROR_NO_PERMISSION",
	"[Errno 13]",    // Permission denied
	"[WinError 5]",  // Accès refusé
	"[WinError 32]", // fichier utilisé par un autre processus
	"[WinError 33]", // partie du fichier verrouillée
}

// IsLocalOpenError dit si le message d'un « upload failed » est une erreur d'ouverture
// locale du fichier.
func IsLocalOpenError(msg string) bool {
	if strings.Contains(msg, "An error occurred (") {
		return false // réponse du service
	}
	for _, e := range localOpenErrors {
		if strings.Contains(msg, e) {
			return true
		}
	}
	return false
}

// MaxProblems : chemins en échec gardés par job (status.json, éditeur de configuration).
const MaxProblems = 50

// Counter compte les opérations au fil de la sortie et la recopie dans un io.Writer.
// Il est sûr pour un usage concurrent (stdout et stderr écrits en parallèle).
type Counter struct {
	mu     sync.Mutex
	out    io.Writer
	buf    bytes.Buffer
	counts Counts
	// Excluded dit si un chemin local est écarté par les exclusions du job (nil : aucun).
	Excluded func(path string) bool
	// Linked, appelé pour chaque fichier envoyé, dit s'il est passé par un lien ou une
	// jonction de la source, et lequel (nil : pas de contrôle).
	Linked   func(local string) (string, bool)
	linked   map[string]bool
	problems map[string]bool
}

// NewCounter recopie tout ce qu'il reçoit dans out (le journal du job).
func NewCounter(out io.Writer) *Counter { return &Counter{out: out} }

func (c *Counter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.out != nil {
		if _, err := c.out.Write(p); err != nil {
			return 0, err
		}
	}
	c.buf.Write(p)
	for {
		i := bytes.IndexByte(c.buf.Bytes(), '\n')
		if i < 0 {
			break
		}
		line := string(c.buf.Next(i + 1))
		c.countLine(line)
	}
	return len(p), nil
}

// Counts renvoie les totaux, ligne incomplète finale comprise.
func (c *Counter) Counts() Counts {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.buf.Len() > 0 {
		c.countLine(c.buf.String())
		c.buf.Reset()
	}
	return c.counts
}

func (c *Counter) countLine(line string) {
	l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "(dryrun)"))
	switch {
	case strings.HasPrefix(l, "upload:"):
		c.counts.Uploaded++
		if c.Linked != nil {
			if rel, ok := c.Linked(uploadedPath(l)); ok {
				if c.linked == nil {
					c.linked = map[string]bool{}
				}
				if !c.linked[rel] {
					c.linked[rel] = true
					c.counts.Linked = append(c.counts.Linked, rel)
				}
			}
		}
	case strings.HasPrefix(l, "delete:"):
		c.counts.Deleted++
	case strings.HasPrefix(strings.ToLower(l), "warning: skipping file"):
		path := skippedPath(l)
		if c.Excluded != nil && c.Excluded(path) {
			c.counts.SkippedExcluded++
		} else {
			c.counts.Skipped++
			if strings.HasSuffix(strings.ToLower(strings.TrimRight(l, ". ")), "not readable") {
				c.counts.Locked = append(c.counts.Locked, LockedFile{Path: path, Skipped: true})
			}
			c.problem(path)
		}
	case strings.HasPrefix(l, "upload failed:"):
		path, msg := failedUpload(l)
		if strings.Contains(l, " to s3://") {
			c.problem(path)
		}
		if IsLocalOpenError(msg) {
			c.counts.Locked = append(c.counts.Locked, LockedFile{Path: path})
		} else {
			c.counts.FailedOther++
		}
	case failedLine(l), strings.HasPrefix(strings.ToLower(l), "fatal error:"):
		c.counts.FailedOther++
	}
}

// failedLine reconnaît les autres échecs de la CLI (« delete failed: », « copy failed: »…).
func failedLine(l string) bool {
	i := strings.Index(l, ":")
	return i > 0 && !strings.Contains(l[:i], " s3://") && strings.HasSuffix(l[:i], " failed")
}

// failedUpload découpe « upload failed: <chemin> to s3://<bucket>/<clé> <message> ».
func failedUpload(l string) (path, msg string) {
	rest := strings.TrimSpace(l[len("upload failed:"):])
	i := strings.LastIndex(rest, " to s3://")
	if i < 0 {
		return rest, ""
	}
	path = rest[:i]
	after := rest[i+len(" to s3://"):]
	// Le message suit la clé ; une clé peut contenir des espaces : on cherche le début
	// d'un message connu, sinon le premier espace.
	msg = after
	best := -1
	for _, m := range []string{" AWS_ERROR_", " An error occurred (", " [Errno ", " [WinError "} {
		if k := strings.Index(after, m); k >= 0 && (best < 0 || k < best) {
			best = k
		}
	}
	if best >= 0 {
		msg = after[best+1:]
	} else if j := strings.IndexByte(after, ' '); j >= 0 {
		msg = after[j+1:]
	}
	return path, msg
}

// RelPath renvoie le chemin d'un fichier local relatif à la source, en barres « / »,
// tel qu'il apparaît dans le bucket sous la destination du job ; false s'il n'est pas
// sous la source. Sous Windows, sans tenir compte de la casse ni du sens des barres, et
// en tolérant la double barre que la CLI écrit après une racine de lecteur (« E:\\x »).
func RelPath(source, local string) (string, bool) {
	return relPath(source, local, runtime.GOOS == "windows")
}

func relPath(source, local string, windows bool) (string, bool) {
	clean := func(s string) string {
		if windows {
			s = strings.ReplaceAll(s, `\`, "/")
		}
		for strings.Contains(s, "//") {
			s = strings.ReplaceAll(s, "//", "/")
		}
		return s
	}
	src, loc := strings.TrimRight(clean(source), "/"), clean(local)
	var rest string
	var ok bool
	if windows {
		if len(loc) > len(src) && strings.EqualFold(loc[:len(src)], src) {
			rest, ok = loc[len(src):], true
		}
	} else {
		rest, ok = strings.CutPrefix(loc, src)
	}
	if !ok || !strings.HasPrefix(rest, "/") {
		return "", false
	}
	rest = strings.TrimPrefix(rest, "/")
	return rest, rest != ""
}

// problem retient un chemin en échec (une fois, MaxProblems au plus).
func (c *Counter) problem(path string) {
	if path == "" {
		return
	}
	if c.problems == nil {
		c.problems = map[string]bool{}
	}
	if c.problems[path] {
		return
	}
	c.problems[path] = true
	c.counts.ProblemsTotal++
	if len(c.counts.Problems) < MaxProblems {
		c.counts.Problems = append(c.counts.Problems, path)
	}
}

// uploadedPath extrait le chemin local de « upload: <chemin> to s3://… ».
func uploadedPath(l string) string {
	rest := strings.TrimSpace(l[len("upload:"):])
	if i := strings.LastIndex(rest, " to s3://"); i >= 0 {
		return rest[:i]
	}
	return rest
}

// skippedPath extrait le chemin de « warning: Skipping file <chemin>. <raison>. ».
func skippedPath(l string) string {
	rest := strings.TrimSpace(l[len("warning: skipping file"):])
	if i := strings.LastIndex(rest, ". "); i >= 0 {
		return rest[:i]
	}
	return rest
}

// ExcludeMatcher reproduit le filtrage --exclude de la CLI AWS pour une source locale :
// chaque motif est joint au dossier source, puis comparé au chemin complet du fichier
// à la manière de fnmatch (« * » traverse les dossiers, « ? » un caractère, [...]
// une classe). Sous Windows, sans tenir compte de la casse ni du sens des barres ;
// ailleurs, chemins Unix tels quels.
func ExcludeMatcher(source string, patterns []string) func(string) bool {
	return excludeMatcher(source, patterns, runtime.GOOS == "windows")
}

// FilterMatcher dit si un chemin local est écarté par les filtres d'un job : hors des
// motifs include (quand il y en a), ou pris par un motif exclude.
func FilterMatcher(source string, include, exclude []string) func(string) bool {
	return filterMatcher(source, include, exclude, runtime.GOOS == "windows")
}

func filterMatcher(source string, include, exclude []string, windows bool) func(string) bool {
	excluded := excludeMatcher(source, exclude, windows)
	if len(include) == 0 {
		return excluded
	}
	included := excludeMatcher(source, include, windows)
	return func(path string) bool { return !included(path) || excluded(path) }
}

// ExcludeMatcherFor : comme ExcludeMatcher, pour les chemins d'un système donné
// (Windows : casse et sens des barres ignorés), quel que soit celui qui exécute.
func ExcludeMatcherFor(source string, patterns []string, windows bool) func(string) bool {
	return excludeMatcher(source, patterns, windows)
}

func excludeMatcher(source string, patterns []string, windows bool) func(string) bool {
	sep, norm := "/", func(s string) string { return s }
	if windows {
		sep = `\`
		norm = func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "/", `\`)) }
	}
	// La CLI écrit les avertissements avec une barre doublée après la racine d'un
	// lecteur (« E:\\CACHE\x ») : sans la réduire, un motif ancré comme
	// « CACHE/eyJ* » ne reconnaissait pas le fichier exclu (seuls les motifs qui
	// commencent par « * » passaient).
	base := norm
	norm = func(s string) string {
		s = base(s)
		for strings.Contains(s, sep+sep) {
			s = strings.ReplaceAll(s, sep+sep, sep)
		}
		return s
	}
	root := strings.TrimRight(norm(source), sep)
	var res []*regexp.Regexp
	for _, p := range patterns {
		if re, err := regexp.Compile("^" + fnmatchToRegexp(root+sep+norm(p)) + "$"); err == nil {
			res = append(res, re)
		}
	}
	return func(path string) bool {
		p := norm(path)
		for _, re := range res {
			if re.MatchString(p) {
				return true
			}
		}
		return false
	}
}

// RelMatcher compare un chemin relatif à la source (barres « / », voir RelPath) aux
// motifs de locked_files.tolerate, à la manière de fnmatch (« * » traverse les dossiers).
// Sous Windows, sans tenir compte de la casse ; « \ » vaut « / » dans les motifs.
func RelMatcher(patterns []string) func(rel string) bool {
	return relMatcher(patterns, runtime.GOOS == "windows")
}

func relMatcher(patterns []string, windows bool) func(string) bool {
	norm := func(s string) string { return s }
	if windows {
		norm = func(s string) string { return strings.ToLower(strings.ReplaceAll(s, `\`, "/")) }
	}
	var res []*regexp.Regexp
	for _, p := range patterns {
		p = strings.TrimLeft(norm(p), "/")
		if re, err := regexp.Compile("^" + fnmatchToRegexp(p) + "$"); err == nil {
			res = append(res, re)
		}
	}
	return func(rel string) bool {
		r := norm(rel)
		for _, re := range res {
			if re.MatchString(r) {
				return true
			}
		}
		return false
	}
}

// ListKeysArgs renvoie les arguments de `aws s3api list-objects-v2` qui listent les clés
// directement sous prefix (prefix finissant par « / », sans descendre plus bas), en JSON.
func ListKeysArgs(p config.Profile, prefix string) []string {
	args := []string{
		"s3api", "list-objects-v2",
		"--bucket", p.Bucket,
		"--prefix", prefix,
		"--delimiter", "/",
		"--query", "Contents[].Key",
		"--output", "json",
		"--endpoint-url", p.Endpoint,
	}
	if p.Region != "" {
		args = append(args, "--region", p.Region)
	}
	return args
}

// ParseKeys lit la sortie JSON de ListKeysArgs (liste de clés, ou null si aucune).
func ParseKeys(out []byte) ([]string, error) {
	var keys []string
	if err := json.Unmarshal(bytes.TrimSpace(out), &keys); err != nil {
		return nil, fmt.Errorf("réponse de list-objects-v2 illisible : %w", err)
	}
	return keys, nil
}

// fnmatchToRegexp traduit un motif fnmatch (Python) en expression régulière.
func fnmatchToRegexp(pat string) string {
	var b strings.Builder
	for i := 0; i < len(pat); i++ {
		switch c := pat[i]; c {
		case '*':
			b.WriteString("(?s:.*)")
		case '?':
			b.WriteString("(?s:.)")
		case '[':
			j := i + 1
			if j < len(pat) && pat[j] == '!' {
				j++
			}
			if j < len(pat) && pat[j] == ']' {
				j++
			}
			for j < len(pat) && pat[j] != ']' {
				j++
			}
			if j >= len(pat) {
				b.WriteString(`\[`)
				continue
			}
			class := pat[i+1 : j]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i = j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}

// CountLines compte les opérations d'une sortie complète (tests, relecture de journal).
func CountLines(r io.Reader) Counts {
	c := NewCounter(nil)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		c.countLine(sc.Text())
	}
	return c.counts
}
