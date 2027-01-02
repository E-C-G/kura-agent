// Package config définit le format de configuration de kura-agent
// (config.yaml), son chargement, l'expansion des variables et sa validation.
//
// Le paquet est public (pkg/) car kura-ctl l'importe pour générer les paquets
// d'installation : une seule définition du format fait foi des deux côtés.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// CurrentVersion est la seule version du format acceptée par cette build.
const CurrentVersion = 1

// Config est le contenu de config.yaml.
type Config struct {
	Version    int        `yaml:"version"`
	Profile    Profile    `yaml:"profile"`
	Schedule   Schedule   `yaml:"schedule"`
	PreTasks   []PreTask  `yaml:"pre_tasks"`
	PostTasks  []PostTask `yaml:"post_tasks"`
	Tools      Tools      `yaml:"tools"`
	Encryption Encryption `yaml:"encryption"`
	Prepare    []Prepare  `yaml:"prepare"`
	Jobs       []Job      `yaml:"jobs"`
	Tray       Tray       `yaml:"tray"`
	Notify     Notify     `yaml:"notify"`
	Logging    Logging    `yaml:"logging"`
	Update     Update     `yaml:"update"`
	// Verify : test de restauration (kura-agent verify) ; nil : section absente.
	Verify *Verify `yaml:"verify"`
	// VSS : clichés VSS sous Windows (EVO-06) ; nil : section absente, lecture directe.
	VSS *VSS `yaml:"vss"`
}

// VSS règle les clichés VSS (Windows) : les sources des jobs sont lues dans un cliché
// pris juste avant la synchronisation, et non sur le disque vivant.
type VSS struct {
	// Enabled : faux par défaut ; le modèle Windows de kura-ctl l'active.
	Enabled bool `yaml:"enabled"`
	// Timeout : délai de création d'un jeu de clichés ; défaut 2 min.
	Timeout Duration `yaml:"timeout"`
	// OnFailure : cliché impossible (service arrêté, délai, espace) ; read_live (défaut) :
	// lecture directe et job en avertissement ; error : job en erreur.
	OnFailure string `yaml:"on_failure"`
}

// Comportements d'un cliché impossible (vss.on_failure).
const (
	VSSReadLive = "read_live"
	VSSError    = "error"
)

// DefaultVSSTimeout : délai de création d'un jeu de clichés quand vss.timeout est vide.
const DefaultVSSTimeout = 2 * time.Minute

// SnapshotJob dit si le job lit sa source dans un cliché : section vss activée, job
// sans vss: false, et source qui n'est pas le résultat d'une préparation.
func (c *Config) SnapshotJob(j Job) bool {
	if c.VSS == nil || !c.VSS.Enabled || j.Prepare != "" {
		return false
	}
	return j.VSS == nil || *j.VSS
}

// SnapshotPrepare dit si la préparation lit sa source dans un cliché : section vss
// activée, et préparation qui lit un dossier du poste (zip, ou gpg et age avec source).
func (c *Config) SnapshotPrepare(p Prepare) bool {
	if c.VSS == nil || !c.VSS.Enabled || p.Source == "" {
		return false
	}
	switch p.Type {
	case PrepareZip, PrepareGPG, PrepareAge:
		return true
	}
	return false
}

// VSSFailure renvoie vss.on_failure, read_live par défaut.
func (c *Config) VSSFailure() string {
	if c.VSS == nil || c.VSS.OnFailure == "" {
		return VSSReadLive
	}
	return c.VSS.OnFailure
}

// VSSTimeout renvoie vss.timeout, 2 min par défaut.
func (c *Config) VSSTimeout() time.Duration {
	if c.VSS == nil || c.VSS.Timeout.Duration <= 0 {
		return DefaultVSSTimeout
	}
	return c.VSS.Timeout.Duration
}

// Update règle la recherche des nouvelles versions de l'agent (kura-agent self-update).
type Update struct {
	// Proxy : proxy HTTP(S) vers GitHub, ex. http://proxy.example.com:3128. La tâche
	// planifiée tourne sous SYSTEM, sans le proxy de l'utilisateur. Vide : variables
	// HTTPS_PROXY / NO_PROXY de l'environnement, sinon connexion directe.
	Proxy string `yaml:"proxy"`
	// Channel : canal de mise à jour, ChannelStable (vide : idem), ChannelBeta ou
	// ChannelPreRelease. À lire par ReleaseChannel.
	Channel string `yaml:"channel"`
}

// Canaux de mise à jour, emboîtés : beta reçoit aussi les stables, pre-release reçoit tout.
const (
	ChannelStable     = "stable"
	ChannelBeta       = "beta"
	ChannelPreRelease = "pre-release"
)

// ValidChannel : nom de canal connu (vide non compris).
func ValidChannel(s string) bool {
	return s == ChannelStable || s == ChannelBeta || s == ChannelPreRelease
}

// ReleaseChannel renvoie le canal à suivre : ChannelStable par défaut. known vaut faux
// quand la valeur écrite n'est pas un canal connu ; ChannelStable est alors renvoyé.
func (u Update) ReleaseChannel() (channel string, known bool) {
	switch {
	case u.Channel == "":
		return ChannelStable, true
	case ValidChannel(u.Channel):
		return u.Channel, true
	}
	return ChannelStable, false
}

// Profile décrit la destination Wasabi et l'outil de copie.
type Profile struct {
	Name       string `yaml:"name"`
	AWSCLI     string `yaml:"aws_cli"`     // chemin de aws ; vide = emplacement officiel, puis dossiers fixes (jamais le PATH)
	AWSProfile string `yaml:"aws_profile"` // profil de ~/.aws/credentials ; jamais de clé ici
	// AWSCredentials désigne les clés d'accès rangées dans le coffre de l'agent
	// (credential:<nom>, saisies par `kura-agent credentials set-aws <nom>`). C'est la
	// forme à utiliser : la tâche tourne sous SYSTEM, qui n'a pas de ~/.aws utile. Exclut aws_profile.
	AWSCredentials string `yaml:"aws_credentials"`
	Endpoint       string `yaml:"endpoint"`
	Region         string `yaml:"region"`
	Bucket         string `yaml:"bucket"`
	// ChecksumAlgorithm est accepté mais ignoré : Wasabi ne lit pas les sommes de
	// contrôle que la CLI AWS v2 envoie en fin de requête (voir internal/awscli).
	ChecksumAlgorithm string `yaml:"checksum_algorithm"`
}

// Schedule décrit le déclenchement de la tâche planifiée.
type Schedule struct {
	Type        string   `yaml:"type"` // daily | weekly | hourly
	Time        string   `yaml:"time"` // HH:MM, pour daily et weekly
	Days        []string `yaml:"days"` // mon..sun
	RunIfMissed bool     `yaml:"run_if_missed"`
	MaxDuration Duration `yaml:"max_duration"`
}

// PreTask est une action exécutée avant les jobs (V1 : fermer un processus).
type PreTask struct {
	Type            string    `yaml:"type"` // close_process
	Process         string    `yaml:"process"`
	NoticeSeconds   int       `yaml:"notice_seconds"`
	GracefulTimeout Duration  `yaml:"graceful_timeout"`
	Force           bool      `yaml:"force"`
	AllowPostpone   *Postpone `yaml:"allow_postpone"`
}

// Postpone autorise l'utilisateur à reporter la fermeture.
type Postpone struct {
	Delay Duration `yaml:"delay"`
	Max   int      `yaml:"max"`
}

// PostTask est une action exécutée après les jobs (V1 : relancer un processus).
type PostTask struct {
	Type             string `yaml:"type"` // start_process
	Process          string `yaml:"process"`
	OnlyIfWasRunning bool   `yaml:"only_if_was_running"`
}

// Tools donne le chemin absolu des outils installés sur le poste, que les préparations
// lancent (jamais cherchés dans le PATH). Chacun est vérifié à l'installation et à chaque
// exécution : présent, version reconnue, modifiable par les administrateurs seuls.
type Tools struct {
	PgDump    string `yaml:"pg_dump"`
	MySQLDump string `yaml:"mysqldump"`
	SQLCmd    string `yaml:"sqlcmd"`
	Zip       string `yaml:"zip"` // Info-ZIP zip, ou 7-Zip (7z, 7za, 7zz)
	GPG       string `yaml:"gpg"`
}

// Types de préparation.
const (
	PrepareZip      = "zip"
	PrepareDBExport = "db_export"
	PrepareGPG      = "gpg"
	PrepareAge      = "age"
	PrepareDocker   = "docker_volume"
	PrepareSystem   = "system"
)

// Valeurs par défaut de docker_volume.
const (
	DockerSocket   = "/var/run/docker.sock"
	DockerDataRoot = "/var/lib/docker"
)

// Paused : la préparation docker_volume gèle les conteneurs (pause absent : oui).
func (p Prepare) Paused() bool { return p.Pause == nil || *p.Pause }

// Prepare est une préparation : avant les jobs, elle écrit un résultat (archive, export,
// chiffré) dans la zone de préparation de l'agent, sous un dossier à son id ; un job
// l'envoie au bucket en prenant ${STAGING:<id>} pour source.
type Prepare struct {
	ID               string   `yaml:"id"`
	Type             string   `yaml:"type"`
	Timeout          Duration `yaml:"timeout"`
	DependsOnPreTask string   `yaml:"depends_on_pre_task"`

	// zip
	Source   string   `yaml:"source"`
	Exclude  []string `yaml:"exclude"`
	Level    string   `yaml:"level"`     // deflate (défaut) | store
	OnLocked string   `yaml:"on_locked"` // fail (défaut) | skip

	// db_export
	Engine string `yaml:"engine"` // postgresql | mysql (MySQL, MariaDB) | sqlserver
	// Host, Port : serveur PostgreSQL ou MySQL (défaut localhost et le port du moteur).
	// Socket les remplace pour une connexion locale sous Linux et macOS : dossier du
	// socket pour PostgreSQL (/run/postgresql), fichier pour MySQL (/run/mysqld/mysqld.sock).
	Host   string `yaml:"host"`
	Port   int    `yaml:"port"`
	Socket string `yaml:"socket"`
	// Instance : SQL Server, instance locale (localhost, localhost\SQLEXPRESS).
	Instance string `yaml:"instance"`
	// User : rôle dédié en lecture seule ; vide : authentification du système (socket
	// local, ou compte SYSTEM pour SQL Server).
	User string `yaml:"user"`
	// Password : credential:<nom> seulement, jamais en clair ; vide : sans mot de passe.
	Password string `yaml:"password"`
	// Databases : bases exportées ; vide : toutes, sauf les bases système.
	Databases []string `yaml:"databases"`
	// Verify : SQL Server, RESTORE VERIFYONLY après chaque sauvegarde.
	Verify bool `yaml:"verify"`

	// gpg, age : chiffrent le résultat d'une préparation qui les précède (Input), ou un
	// fichier ou dossier du poste (Source). Recipients remplace, pour cette préparation
	// seulement, les destinataires de la section encryption.
	Input      string      `yaml:"input"`
	Recipients []Recipient `yaml:"recipients"`

	// docker_volume (Linux) : volumes Docker nommés, un <volume>.tar.gz chacun. Pause
	// (défaut vrai) gèle les conteneurs qui les montent le temps de la lecture, au plus
	// MaxPause ; Socket est alors celui de l'API Docker. Sans pause, l'agent lit
	// <DataRoot>/volumes/<nom>/_data sans parler à Docker.
	Volumes  []string `yaml:"volumes"`
	Pause    *bool    `yaml:"pause"`
	MaxPause Duration `yaml:"max_pause"`
	DataRoot string   `yaml:"data_root"`

	// system (Linux) : dossiers du système archivés d'un bloc (EVO-24) ; vide :
	// SystemDefaultPaths (voir SystemPaths). Exclude s'ajoute à SystemExclusions.
	Paths []string `yaml:"paths"`
	// Manifest : dossiers envoyés par un job ordinaire (/home, /srv) dont les droits,
	// perdus par la synchronisation, sont relevés à côté de l'archive.
	Manifest []string `yaml:"manifest"`

	// Unavailable : la source ne se résout pas sur cette machine (compte supprimé) ; la
	// préparation échoue avec ce message, les autres continuent. Rempli par Expand.
	Unavailable string `yaml:"-"`
}

// Moteurs de db_export.
const (
	EnginePostgreSQL = "postgresql"
	EngineMySQL      = "mysql"
	EngineSQLServer  = "sqlserver"
)

// Niveaux de compression et conduite devant un fichier illisible (zip).
const (
	LevelDeflate  = "deflate"
	LevelStore    = "store"
	OnLockedFail  = "fail"
	OnLockedSkip  = "skip"
	stagingPrefix = "${STAGING:"
)

// PrepareByID renvoie la préparation d'identifiant id.
func (c *Config) PrepareByID(id string) (Prepare, bool) {
	for _, p := range c.Prepare {
		if p.ID == id {
			return p, true
		}
	}
	return Prepare{}, false
}

// Job est une synchronisation source locale -> préfixe du bucket.
type Job struct {
	ID               string   `yaml:"id"`
	Name             string   `yaml:"name"`
	Source           string   `yaml:"source"`
	Destination      string   `yaml:"destination"`
	Delete           bool     `yaml:"delete"`
	Exclude          []string `yaml:"exclude"`
	Guard            *Guard   `yaml:"guard"`
	DependsOnPreTask string   `yaml:"depends_on_pre_task"`
	// Include : seuls les fichiers qui correspondent à un de ces motifs sont pris
	// (Exclude s'applique ensuite). Nil = tous les fichiers de la source.
	Include []string `yaml:"include"`
	// Every : intervalle minimal entre deux passages réussis du job (voir JobDue).
	Every Duration `yaml:"every"`
	// Days : jours où le job peut tourner (mon..sun) ; vide = tous.
	Days []string `yaml:"days"`
	// LockedFiles : fichiers que la synchronisation peut trouver verrouillés (base
	// ouverte par un logiciel…) sans mettre le job en échec ; nil : tout fichier
	// verrouillé compte comme aujourd'hui.
	LockedFiles *LockedFiles `yaml:"locked_files"`
	// VSS : false, le job lit sa source en direct même quand vss.enabled est vrai ;
	// nil ou true : il suit vss.enabled (EVO-06).
	VSS *bool `yaml:"vss"`

	// Prepare : id de la préparation dont le job envoie le résultat (source
	// ${STAGING:<id>}) ; vide pour un job ordinaire. Rempli par Expand.
	Prepare string `yaml:"-"`

	// Unavailable : la source ou la destination ne se résout pas sur cette machine
	// (ex. ${PROFILE:bob} d'un compte supprimé). Le job finit en erreur avec ce
	// message ; les autres jobs s'exécutent. Rempli par Expand, jamais lu du YAML.
	Unavailable string `yaml:"-"`
}

// Unavailable renvoie les jobs inutilisables sur cette machine (voir Job.Unavailable).
func (c *Config) Unavailable() []Job {
	var out []Job
	for _, j := range c.Jobs {
		if j.Unavailable != "" {
			out = append(out, j)
		}
	}
	return out
}

// Guard est le garde-fou contre les suppressions massives.
type Guard struct {
	MinSourceFiles int     `yaml:"min_source_files"`
	MaxDeletes     int     `yaml:"max_deletes"`      // 0 = pas de plafond absolu
	MaxDeleteRatio float64 `yaml:"max_delete_ratio"` // 0 = pas de plafond relatif
}

// LockedFiles tolère des fichiers verrouillés : un fichier qui correspond à Tolerate
// et que aws n'a pas pu ouvrir localement ne met pas le job en échec ; il est suivi
// jusqu'à ce qu'il parte, avec un rappel passé RemindAfter et une alerte immédiate
// s'il n'a aucune copie dans le bucket.
type LockedFiles struct {
	// Tolerate : motifs à la manière de --exclude, relatifs à la source (GESTION/*, *.xlsx).
	Tolerate []string `yaml:"tolerate"`
	// RemindAfter : délai au-delà duquel un fichier toujours pas sauvegardé met le job en
	// avertissement ; défaut 7 jours.
	RemindAfter Duration `yaml:"remind_after"`
	// MaxFiles : au-delà, le job est en erreur (verrouillage anormal) ; défaut 500.
	MaxFiles int `yaml:"max_files"`
}

// Valeurs par défaut de LockedFiles.
const (
	DefaultLockedRemindAfter = 7 * 24 * time.Hour
	DefaultLockedMaxFiles    = 500
)

// Tray liste les comptes qui reçoivent l'icône et ceux qui peuvent lancer la tâche.
type Tray struct {
	Users       []string `yaml:"users"`
	AllowRunNow []string `yaml:"allow_run_now"`
	// LateAfter : sans sauvegarde réussie depuis cette durée, l'icône passe en
	// « Retard » et prévient une fois par jour. Défaut 48h.
	LateAfter Duration `yaml:"late_after"`
}

// MatchAccount indique si le compte de configuration name (« alice » ou
// « DOMAINE\alice ») désigne l'utilisateur user (« MACHINE\alice », « alice »).
func MatchAccount(name, user string) bool {
	if strings.Contains(name, `\`) {
		return strings.EqualFold(name, user)
	}
	if i := strings.LastIndex(user, `\`); i >= 0 {
		user = user[i+1:]
	}
	return strings.EqualFold(name, user)
}

// Listed indique si user figure dans la liste de comptes names.
func Listed(names []string, user string) bool {
	for _, n := range names {
		if MatchAccount(n, user) {
			return true
		}
	}
	return false
}

// Notify règle les notifications locales et l'envoi du bilan de chaque exécution.
type Notify struct {
	ToastOn []string `yaml:"toast_on"`
	Report  *Report  `yaml:"report"`
	// DiskFreeWarning : seuil d'espace libre sous lequel le bilan avertit (sans changer
	// le résultat). Absent : 10 % ou 5 GB, le plus petit des deux.
	DiskFreeWarning *DiskFreeWarning `yaml:"disk_free_warning"`
	// Webhook est l'ancienne forme (v0.1.0) de report, toujours lue :
	// une URL non vide équivaut à report: {type: webhook, …}.
	Webhook *Webhook `yaml:"webhook"`
}

// Types de destination du bilan.
const (
	ReportHealthchecks = "healthchecks" // healthchecks.io ou instance auto-hébergée
	ReportWebhook      = "webhook"      // broker générique (Make, n8n…) : POST JSON
)

// Report est la destination du bilan de chaque exécution.
//
// healthchecks : url = URL de ping du check (ex. https://hc-ping.com/<uuid>) ;
// l'agent appelle <url>/start au début, <url> en cas de succès, <url>/fail sinon.
//
// webhook : url reçoit en POST le bilan JSON ; token (facultatif) part dans
// l'en-tête X-Kura-Token, et signe le corps (X-Kura-Signature) si hmac est vrai.
//
// url et token acceptent une référence "credential:<nom>" vers le coffre de l'agent
// (kura-agent credentials set <nom>), pour ne pas laisser d'URL secrète dans ce fichier.
type Report struct {
	Type  string `yaml:"type"`
	URL   string `yaml:"url"`
	Token string `yaml:"token"`
	HMAC  bool   `yaml:"hmac"`
	// IncludeMachine : le bilan porte les rubriques machine (système, architecture,
	// démarrage, CLI AWS) et disks (espace libre). Absent : oui. false les retire, pour un
	// client qui ne veut pas les voir sortir.
	IncludeMachine *bool `yaml:"include_machine"`
	// AllowPrivate : le bilan peut partir vers une adresse interne (bouclage, réseau
	// privé, lien local), refusée sinon après résolution du nom. Pour un webhook ou un
	// healthchecks auto-hébergé sur le réseau local, voulu.
	AllowPrivate bool `yaml:"allow_private"`
}

// MachineIncluded indique si le bilan porte les rubriques machine et disks.
func (r *Report) MachineIncluded() bool {
	return r == nil || r.IncludeMachine == nil || *r.IncludeMachine
}

// DiskFreeWarning : seuils d'espace libre. 0 désactive un seuil ; percent absent vaut 10,
// min absent vaut 5GB. Avec les deux seuils, l'avertissement part quand l'espace libre
// passe sous le plus petit des deux.
type DiskFreeWarning struct {
	Percent *float64 `yaml:"percent"`
	Min     *Size    `yaml:"min"`
}

// Seuils par défaut de DiskFreeWarning.
const (
	DefaultDiskFreePercent = 10
	DefaultDiskFreeMin     = 5 * GB
)

// Thresholds renvoie le pourcentage et le volume minimal (octets) ; 0 : seuil désactivé.
func (w *DiskFreeWarning) Thresholds() (percent float64, min int64) {
	percent, min = DefaultDiskFreePercent, int64(DefaultDiskFreeMin)
	if w == nil {
		return
	}
	if w.Percent != nil {
		percent = *w.Percent
	}
	if w.Min != nil {
		min = w.Min.Bytes
	}
	return
}

// Low indique si free octets libres sur total passent sous le seuil.
func (w *DiskFreeWarning) Low(free, total uint64) bool {
	percent, min := w.Thresholds()
	var limit float64
	switch {
	case percent > 0 && min > 0:
		limit = mathMin(percent/100*float64(total), float64(min))
	case percent > 0:
		limit = percent / 100 * float64(total)
	case min > 0:
		limit = float64(min)
	default:
		return false
	}
	return float64(free) < limit
}

func mathMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// Unités de Size (puissances de 1024, comme l'Explorateur Windows).
const (
	MB int64 = 1 << 20
	GB int64 = 1 << 30
	TB int64 = 1 << 40
)

// Size est un volume écrit avec son unité : 500MB, 5GB, 1TB ; 0 seul se passe d'unité.
type Size struct {
	Bytes int64
	Raw   string
}

// ParseSize lit une Size ; une valeur sans unité (autre que 0) est refusée.
func ParseSize(s string) (Size, error) {
	t := strings.TrimSpace(s)
	if t == "0" {
		return Size{Raw: s}, nil
	}
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"TB", TB}, {"GB", GB}, {"MB", MB}} {
		if n, ok := strings.CutSuffix(strings.ToUpper(t), u.suffix); ok {
			v, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
			if err != nil || v < 0 || v > 1e6 {
				break
			}
			return Size{Bytes: int64(v * float64(u.mult)), Raw: s}, nil
		}
	}
	return Size{}, fmt.Errorf("volume %q invalide : unité MB, GB ou TB attendue (ex. 5GB), ou 0", s)
}

// UnmarshalYAML implémente yaml.Unmarshaler.
func (z *Size) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return fmt.Errorf("ligne %d : volume attendu (ex. 5GB)", n.Line)
	}
	v, err := ParseSize(s)
	if err != nil {
		return fmt.Errorf("ligne %d : %v", n.Line, err)
	}
	*z = v
	return nil
}

// MarshalYAML implémente yaml.Marshaler (utile à kura-ctl).
func (z Size) MarshalYAML() (any, error) {
	if z.Raw != "" {
		return z.Raw, nil
	}
	if z.Bytes == 0 {
		return "0", nil
	}
	return strconv.FormatInt(z.Bytes/MB, 10) + "MB", nil
}

// Webhook est l'ancienne forme de la destination du bilan.
type Webhook struct {
	URL   string `yaml:"url"`
	Token string `yaml:"token"`
	HMAC  bool   `yaml:"hmac"`
}

// CredentialPrefix préfixe une référence au coffre de secrets de l'agent.
const CredentialPrefix = "credential:"

// CredentialRef est une référence credential:<nom> trouvée dans la configuration.
type CredentialRef struct {
	Name  string // nom dans le coffre
	Field string // champ qui la porte, ex. notify.report.token
	AWS   bool   // paire de clés d'accès (credentials set-aws) plutôt qu'une simple valeur
}

// CredentialRefs liste les secrets dont la configuration a besoin, sans doublon.
func (c *Config) CredentialRefs() []CredentialRef {
	var refs []CredentialRef
	seen := map[string]bool{}
	add := func(field, value string, aws bool) {
		name, ok := strings.CutPrefix(value, CredentialPrefix)
		if !ok || name == "" || seen[name] {
			return
		}
		seen[name] = true
		refs = append(refs, CredentialRef{Name: name, Field: field, AWS: aws})
	}
	add("profile.aws_credentials", c.Profile.AWSCredentials, true)
	if r := c.Notify.Report; r != nil {
		add("notify.report.url", r.URL, false)
		add("notify.report.token", r.Token, false)
	}
	if v := c.Verify; v != nil && v.Report != nil {
		add("verify.report.url", v.Report.URL, false)
		add("verify.report.token", v.Report.Token, false)
	}
	for i, p := range c.Prepare {
		add(fmt.Sprintf("prepare[%d].password", i), p.Password, false)
	}
	return refs
}

// Logging règle la journalisation.
type Logging struct {
	Level         string `yaml:"level"`
	RetentionDays int    `yaml:"retention_days"`
	// HistoryDays : durée de conservation des lignes de history.jsonl (365 jours par
	// défaut, au moins RetentionDays : un journal détaillé a toujours sa ligne).
	HistoryDays int `yaml:"history_days"`
}

// DefaultHistoryDays : conservation de history.jsonl quand logging.history_days est absent.
const DefaultHistoryDays = 365

// Duration accepte "90s", "6h", "1h30m" dans le YAML, et un nombre entier de jours ("7d").
type Duration struct{ time.Duration }

// UnmarshalYAML implémente yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return fmt.Errorf("ligne %d : durée attendue (ex. 90s, 6h, 7d)", n.Line)
	}
	v, err := ParseDuration(s)
	if err != nil {
		return fmt.Errorf("ligne %d : durée invalide %q (ex. 90s, 6h, 7d)", n.Line, s)
	}
	d.Duration = v
	return nil
}

// ParseDuration lit une durée Go (90s, 6h) ou un nombre entier de jours (7d, 30d),
// que time.ParseDuration ne connaît pas.
func ParseDuration(s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 || n > 3650 {
			return 0, fmt.Errorf("nombre de jours invalide %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

// MarshalYAML implémente yaml.Marshaler (utile à kura-ctl).
func (d Duration) MarshalYAML() (any, error) { return d.String(), nil }

// LoadOptions règle les vérifications faites au chargement.
type LoadOptions struct {
	// Env résout ${PROFILE:compte} et ${VAR}. Nil = environnement du système.
	Env Env
	// CheckSystem vérifie l'existence des sources et des comptes sur la machine.
	// kura-ctl le désactive : il génère des configs pour d'autres machines.
	CheckSystem bool
	// StagingDir : zone de préparation de l'agent sur cette machine. Non vide, la source
	// ${STAGING:<id>} d'un job devient <StagingDir>/<id> ; vide (kura-ctl), elle reste telle quelle.
	StagingDir string
}

// Load lit, complète, développe et valide un fichier de configuration.
func Load(path string, opt LoadOptions) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("lecture de la configuration : %w", err)
	}
	return Parse(data, opt)
}

// Parse fait comme Load à partir d'un contenu déjà lu.
func Parse(data []byte, opt LoadOptions) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true) // un champ inconnu est une faute de frappe, pas une option
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, errEOF) {
			return nil, &parseError{errors.New("configuration vide"),
				[]Problem{{Line: 1, Column: 1, Message: "configuration vide"}}}
		}
		return nil, &parseError{fmt.Errorf("configuration illisible : %w", err), readProblems(data, err)}
	}
	// Un second document (après « --- ») ne serait ni lu ni vérifié : refusé.
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, errEOF) && (err != nil || !emptyDocument(&extra)) {
		const msg = "un seul document YAML attendu (rien après « --- »)"
		return nil, &parseError{errors.New("configuration illisible : " + msg),
			[]Problem{{Line: documentLine(data, 2), Column: 1, Message: msg}}}
	}
	c.ApplyDefaults()
	env := opt.Env
	if env == nil {
		env = SystemEnv()
	}
	if err := c.Expand(env); err != nil {
		return nil, locate(data, err)
	}
	if opt.StagingDir != "" {
		c.ResolveStaging(opt.StagingDir)
	}
	if err := c.Validate(ValidateOptions{CheckSystem: opt.CheckSystem, Env: env}); err != nil {
		return nil, locate(data, err)
	}
	return &c, nil
}

// emptyDocument : document YAML sans contenu (« --- » final, commentaires seuls).
func emptyDocument(n *yaml.Node) bool {
	for _, c := range n.Content {
		if c.Kind != yaml.ScalarNode || c.Tag != "!!null" || c.Value != "" {
			return false
		}
	}
	return true
}

// ApplyDefaults complète les valeurs absentes.
func (c *Config) ApplyDefaults() {
	if c.Schedule.MaxDuration.Duration == 0 {
		c.Schedule.MaxDuration.Duration = 6 * time.Hour
	}
	for i := range c.PreTasks {
		p := &c.PreTasks[i]
		if p.GracefulTimeout.Duration == 0 {
			p.GracefulTimeout.Duration = 60 * time.Second
		}
	}
	for i := range c.Prepare {
		p := &c.Prepare[i]
		if p.Timeout.Duration == 0 {
			p.Timeout.Duration = time.Hour
		}
		if p.Type == PrepareDBExport && p.Socket == "" {
			switch p.Engine {
			case EnginePostgreSQL, EngineMySQL:
				if p.Host == "" {
					p.Host = "localhost"
				}
				if p.Port == 0 && p.Engine == EnginePostgreSQL {
					p.Port = 5432
				}
				if p.Port == 0 && p.Engine == EngineMySQL {
					p.Port = 3306
				}
			case EngineSQLServer:
				if p.Instance == "" {
					p.Instance = "localhost"
				}
			}
		}
		if p.Type == PrepareDocker {
			if p.MaxPause.Duration == 0 {
				p.MaxPause.Duration = 15 * time.Minute
			}
			if p.Paused() && p.Socket == "" {
				p.Socket = DockerSocket
			}
			if !p.Paused() && p.DataRoot == "" {
				p.DataRoot = DockerDataRoot
			}
		}
		if p.Type == PrepareZip {
			if p.Level == "" {
				p.Level = LevelDeflate
			}
			if p.OnLocked == "" {
				p.OnLocked = OnLockedFail
			}
		}
	}
	for i := range c.Jobs {
		j := &c.Jobs[i]
		if j.Name == "" {
			j.Name = j.ID
		}
		if j.Delete && j.Guard == nil {
			// Une source vide ou démontée ne doit jamais vider le bucket, même si
			// personne n'a pensé à configurer le garde-fou. Pas de seuil en
			// pourcentage par défaut : sur un petit dossier (Outlook, quelques
			// fichiers), une seule suppression légitime le dépasserait.
			j.Guard = &Guard{MinSourceFiles: 1}
		}
		if j.Delete && j.Guard.MinSourceFiles < 1 {
			// Même avec une section guard partielle (ex. seulement max_deletes),
			// une source vide ne doit jamais passer.
			j.Guard.MinSourceFiles = 1
		}
		if l := j.LockedFiles; l != nil {
			if l.RemindAfter.Duration == 0 {
				l.RemindAfter.Duration = DefaultLockedRemindAfter
			}
			if l.MaxFiles == 0 {
				l.MaxFiles = DefaultLockedMaxFiles
			}
		}
	}
	if w := c.Notify.Webhook; w != nil && w.URL != "" && c.Notify.Report == nil {
		c.Notify.Report = &Report{Type: ReportWebhook, URL: w.URL, Token: w.Token, HMAC: w.HMAC}
	}
	if c.Tray.LateAfter.Duration == 0 {
		c.Tray.LateAfter.Duration = 48 * time.Hour
	}
	if len(c.Notify.ToastOn) == 0 {
		c.Notify.ToastOn = []string{"failure", "warning"}
	}
	if c.Logging.Level == "" {
		c.Logging.Level = "info"
	}
	if c.Logging.RetentionDays == 0 {
		c.Logging.RetentionDays = 90
	}
	if c.Logging.HistoryDays == 0 {
		c.Logging.HistoryDays = max(DefaultHistoryDays, c.Logging.RetentionDays)
	}
}

// Job renvoie le job d'identifiant id.
func (c *Config) Job(id string) (Job, bool) {
	for _, j := range c.Jobs {
		if j.ID == id {
			return j, true
		}
	}
	return Job{}, false
}

// PreTaskFor renvoie la pré-tâche qui ferme le processus donné.
func (c *Config) PreTaskFor(process string) (PreTask, bool) {
	for _, p := range c.PreTasks {
		if equalFold(p.Process, process) {
			return p, true
		}
	}
	return PreTask{}, false
}

// ReadTray lit la seule section tray, même si le reste du fichier ne passe pas la
// validation : l'icône doit savoir à qui s'afficher pour signaler l'erreur.
func ReadTray(path string) (Tray, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Tray{}, err
	}
	var doc struct {
		Tray Tray `yaml:"tray"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Tray{}, err
	}
	return doc.Tray, nil
}

// ReadUpdate lit la seule section update, même si le reste du fichier ne passe pas
// la validation : la recherche d'une nouvelle version (qui peut corriger l'erreur) ne
// doit pas en dépendre. Le canal n'est pas contrôlé ici : ReleaseChannel ramène une
// valeur inconnue à stable et le dit.
func ReadUpdate(path string) (Update, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Update{}, err
	}
	var doc struct {
		Update Update `yaml:"update"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Update{}, err
	}
	return doc.Update, nil
}
