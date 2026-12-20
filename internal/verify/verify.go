// Package verify fait le test de restauration de kura-agent (kura-agent verify,
// EVO-04) : il relit depuis le bucket un échantillon des dernières versions, dans un
// dossier temporaire réservé à l'agent, contrôle chaque fichier (taille, empreinte,
// comparaison à la source) et chaque résultat de préparation (archive, export de base,
// chiffré), mesure la durée et le débit, puis garde et envoie le résultat.
//
// Le test ne fait que des lectures dans le bucket (ListObjectVersions, GetObject avec
// versionId, comme restore) et ne touche ni aux sources ni à la zone de préparation.
// L'agent ne détient aucune clé privée de déchiffrement : un chiffré gpg ou age n'est
// contrôlé que dans sa structure.
package verify

import (
	"github.com/E-C-G/kura-agent/internal/safefile"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/restore"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Codes de sortie de kura-agent verify (table du README).
const (
	ExitOK        = 0 // test réussi
	ExitPartial   = 1 // contrôle impossible, plafond atteint, résultat ancien
	ExitFailed    = 2 // fichier illisible, empreinte différente, contrôle de préparation en échec
	ExitConfig    = 3 // configuration invalide, outil introuvable, clé absente, quarantaine illisible
	ExitRefused   = 4 // sauvegarde ou restauration en cours, droits, espace disque
	ExitBucket    = 5 // bucket injoignable ou clé refusée
	ExitCancelled = 6 // annulé
	// ExitCertificate : test réussi ou partiel, certificat de PRA demandé mais refusé
	// (clé de signature absente ou illisible, écriture impossible) ; EVO-22.
	ExitCertificate = 7
)

// Résultats d'un test, d'un job ou d'une préparation.
const (
	ResultOK        = "ok"
	ResultPartial   = "partial"
	ResultFailed    = "failed"
	ResultCancelled = "cancelled"
)

// Résultats d'un contrôle.
const (
	CheckOK            = "ok"
	CheckStructureOnly = "structure_only" // chiffré : structure contrôlée, contenu non relu
	CheckFailed        = "failed"
	CheckNotTested     = "not_tested" // outil absent, plafond atteint
)

// HistoryLines : lignes gardées dans verifications.jsonl.
const HistoryLines = 200

// freshnessMargin : un résultat de préparation doit être plus récent que la dernière
// exécution réussie qui l'a envoyé, à cette marge près.
const freshnessMargin = 24 * time.Hour

// Result est le résultat d'un test : verify.json, une ligne de verifications.jsonl,
// et le corps du message verify_finished. Ni chemin ni nom de fichier : des
// identifiants de jobs et de préparations, et des nombres. Champs ajoutés, jamais
// renommés (relu par la version suivante et par EVO-22).
type Result struct {
	RunID    string `json:"run_id"`
	Result   string `json:"result"` // ok | partial | failed | cancelled
	ExitCode int    `json:"exit_code"`
	// Scheduled : lancé par run après une sauvegarde planifiée ; Partial : --job.
	Scheduled bool      `json:"scheduled,omitempty"`
	Partial   bool      `json:"partial,omitempty"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	DurationS float64   `json:"duration_s"`
	Phases    Phases    `json:"phases"`
	// Bytes, Files : relus depuis le bucket ; ThroughputBps : débit du téléchargement.
	Bytes           int64      `json:"bytes"`
	Files           int        `json:"files"`
	ThroughputBps   int64      `json:"throughput_bps"`
	MaxBytes        int64      `json:"max_bytes"`
	LastSuccess     *time.Time `json:"last_success,omitempty"`
	LastSuccessAgeS float64    `json:"last_success_age_s,omitempty"`
	// FreeBytes : espace libre du disque du dossier de test au départ.
	FreeBytes    uint64            `json:"free_bytes,omitempty"`
	Jobs         []JobResult       `json:"jobs"`
	Prepares     []PrepareResult   `json:"prepares,omitempty"`
	Tools        map[string]string `json:"tools,omitempty"`
	ConfigSHA256 string            `json:"config_sha256,omitempty"`
	Message      string            `json:"message,omitempty"`
	Warnings     []string          `json:"warnings,omitempty"`
	// Certificate : certificat de PRA produit par ce test (EVO-22) ; CertificateError :
	// certificat demandé mais refusé (code ExitCertificate).
	Certificate      *CertificateRef `json:"certificate,omitempty"`
	CertificateError string          `json:"certificate_error,omitempty"`
}

// CertificateRef : certificat de PRA d'un test. Signed (le fichier entier) ne part que
// dans le message verify_finished du webhook, jamais dans verify.json.
type CertificateRef struct {
	Number string          `json:"number"`
	Digest string          `json:"sha256"` // empreinte du certificat (pra.Digest)
	Key    string          `json:"key"`    // empreinte de la clé du poste
	File   string          `json:"file"`   // nom du fichier dans <données>/certificates
	Signed json.RawMessage `json:"signed,omitempty"`
}

// Phases : durée de chaque étape, en secondes.
type Phases struct {
	ListS     float64 `json:"list_s"`
	DownloadS float64 `json:"download_s"`
	ChecksS   float64 `json:"checks_s"`
}

// JobResult : un job testé.
type JobResult struct {
	ID     string `json:"id"`
	Result string `json:"result"`
	Files  int    `json:"files"` // relus et contrôlés
	Bytes  int64  `json:"bytes"`
	// Sampled : retenus dans l'échantillon ; TotalFiles, TotalBytes : état du job dans
	// le bucket (dernière version de chaque fichier).
	Sampled      int   `json:"sampled"`
	SampledBytes int64 `json:"sampled_bytes"` // volume retenu sous le plafond
	TotalFiles   int   `json:"total_files"`
	TotalBytes   int64 `json:"total_bytes"`
	ETagOK       int   `json:"etag_ok"`
	// ETagUnchecked : ETag d'une autre forme (autre taille de partie) : taille seule.
	ETagUnchecked int `json:"etag_unchecked,omitempty"`
	SourceOK      int `json:"source_ok"`
	// SourceChanged : modifiés sur le poste depuis l'envoi, non comparés ;
	// SourceDifferent : même taille et même date, contenu différent (avertissement).
	SourceChanged   int `json:"source_changed,omitempty"`
	SourceDifferent int `json:"source_different,omitempty"`
	Different       int `json:"different,omitempty"`
	Unreadable      int `json:"unreadable,omitempty"`
	NotTested       int `json:"not_tested,omitempty"`
	// Quarantined : fichiers sous un préfixe en quarantaine, laissés de côté.
	Quarantined int     `json:"quarantined,omitempty"`
	Prepare     string  `json:"prepare,omitempty"`
	Checks      []Check `json:"checks,omitempty"`
	// ContentUnchecked : fichiers relus, mais aucun contrôlé dans son contenu (chiffrés en
	// structure seule, ou ETag d'une autre forme comparé en taille seule).
	ContentUnchecked bool `json:"content_unchecked,omitempty"`
	// NewestVersion : version la plus récente relue (fraîcheur d'un résultat de préparation).
	NewestVersion *time.Time `json:"newest_version,omitempty"`
	Message       string     `json:"message,omitempty"`

	stale bool // résultat de préparation ancien
}

// Check : un type de contrôle sur les fichiers d'un job.
type Check struct {
	Type    string `json:"type"` // zip, pg_dump, mysql_dump, sqlserver_bak, docker_tar, gpg, age
	Result  string `json:"result"`
	Files   int    `json:"files"`
	Entries int    `json:"entries,omitempty"` // entrées relues (zip, tar)
	Message string `json:"message,omitempty"`
}

// PrepareResult : une préparation dont le résultat a été relu.
type PrepareResult struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Engine  string `json:"engine,omitempty"`
	Input   string `json:"input,omitempty"` // chiffré : préparation chiffrée
	Result  string `json:"result"`
	Check   string `json:"check"` // contrôle principal (crc, pg_restore_list, restore_verifyonly…)
	Files   int    `json:"files"`
	Message string `json:"message,omitempty"`
}

// Bucket : lectures seules (lister, lire une version).
type Bucket interface {
	restore.Lister
	restore.Getter
}

// Reporter reçoit le début et la fin d'un test (bilan healthchecks ou webhook).
type Reporter interface {
	Start(ctx context.Context) error
	Finish(ctx context.Context, r Result) error
}

// Options : choix de la commande.
type Options struct {
	JobIDs    []string // vide : verify.jobs, ou tous les jobs
	Plan      bool     // inventaire et échantillon, sans rien télécharger
	Scheduled bool     // lancé par run (test dû)
	// Certificate : certificat de PRA demandé (verify --certificate, verify.certificate
	// pour un test planifié) ; produit par Deps.Certify si le test est réussi ou partiel.
	Certificate bool
}

// Deps : ce que le test demande au système, remplaçable en test.
type Deps struct {
	Bucket      func() (Bucket, error)
	WorkDir     string // <données>/verify
	LogsDir     string // <journaux>/verify
	ResultFile  string // verify.json ; vide : non écrit
	HistoryFile string // verifications.jsonl ; vide : non écrit
	// Status : dernier état de la sauvegarde (dernière réussite, par job) ; nil : inconnu.
	// StatusErr : status.json présent mais illisible ; la fraîcheur des résultats de
	// préparation ne se vérifie pas, leurs jobs finissent partiels.
	Status    *state.Status
	StatusErr error
	// Quarantine : préfixes en quarantaine. QuarantineErr : quarantaine illisible ; le
	// test est refusé avant toute lecture du bucket, comme restore.
	Quarantine    []state.QuarantineEntry
	QuarantineErr error
	FreeSpace     func(dir string) (uint64, error)
	EnsureDir     func(dir string) error // dossier réservé à l'agent (défaut prepare.EnsurePrivateDir)
	Exec          prepare.Runner         // outils de contrôle (pg_restore, 7z, sqlcmd, gpg)
	Secret        func(ref string) (string, error)
	Reporter      Reporter
	Now           func() time.Time
	Rand          *rand.Rand
	Workers       int
	Out           io.Writer // console ; nil : rien
	FoldCase      bool
	Windows       bool
	Tools         map[string]string
	ConfigSHA     string
	// Certify signe et garde le certificat de PRA d'un test réussi ou partiel (EVO-22) ;
	// nil : certificat refusé (clé de signature indisponible).
	Certify func(r Result) (*CertificateRef, error)
}

func (d *Deps) defaults() {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Rand == nil {
		d.Rand = rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0x6b757261))
	}
	if d.Workers < 1 {
		d.Workers = 8
	}
	if d.EnsureDir == nil {
		d.EnsureDir = prepare.EnsurePrivateDir
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
}

// ConfigError : demande refusée avant le test (job inconnu…), code 3.
type ConfigError struct{ error }

// item : un fichier de l'échantillon.
type item struct {
	job    int // indice dans res.Jobs
	file   restore.File
	out    string // chemin sous le dossier du test : <job>/<rel>
	cap    bool   // laissé de côté : plafond atteint
	got    bool   // téléchargé, taille et empreinte du bucket contrôlées
	status string // fileOK, fileDifferent…
	detail string
}

// Statuts d'un fichier dans verify.log.
const (
	fileOK        = "OK"
	fileDifferent = "DIFFÉRENT"
	fileBroken    = "ILLISIBLE"
	fileNotTested = "NON TESTÉ"
)

// selectJobs : jobs demandés, ceux de verify.jobs, ou tous.
func selectJobs(cfg *config.Config, ids []string) ([]config.Job, error) {
	if len(ids) == 0 {
		ids = cfg.VerifySettings().Jobs
	}
	if len(ids) == 0 {
		return cfg.Jobs, nil
	}
	var out []config.Job
	for _, id := range ids {
		j, ok := cfg.Job(id)
		if !ok {
			return nil, ConfigError{fmt.Errorf("job %q inconnu de la configuration", id)}
		}
		out = append(out, j)
	}
	return out, nil
}

// NewRunID : identifiant d'un test, distinct de celui des sauvegardes.
func NewRunID(t time.Time) string { return "verify-" + t.Format("2006-01-02_1504") }

// Clean efface les copies laissées par un test interrompu (arrêt brutal) : tout ce qui
// se trouve dans le dossier des tests. Appelé au début de chaque test et de chaque run.
func Clean(workDir string) error {
	entries, err := os.ReadDir(workDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		// RemoveAll ne suit pas les liens : un lien posé ici est retiré, pas sa cible.
		if err := os.RemoveAll(filepath.Join(workDir, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Run fait un test. Le verrou de la sauvegarde (run.lock) doit être pris par
// l'appelant. err n'est renseigné que pour une demande refusée avant tout test
// (ConfigError) ; sinon le résultat porte son code de sortie.
func Run(ctx context.Context, cfg *config.Config, opt Options, d Deps) (Result, error) {
	d.defaults()
	set := cfg.VerifySettings()
	jobs, err := selectJobs(cfg, opt.JobIDs)
	if err != nil {
		return Result{}, err
	}
	start := d.Now()
	res := Result{RunID: NewRunID(start), StartedAt: start, Scheduled: opt.Scheduled, MaxBytes: set.MaxBytes,
		Partial: len(opt.JobIDs) > 0, Tools: d.Tools, ConfigSHA256: d.ConfigSHA}
	if st := d.Status; st != nil && st.LastSuccess != nil {
		t := *st.LastSuccess
		res.LastSuccess = &t
		res.LastSuccessAgeS = start.Sub(t).Seconds()
	}
	for _, j := range jobs {
		res.Jobs = append(res.Jobs, JobResult{ID: j.ID, Result: ResultOK, Prepare: j.Prepare})
	}

	t := &test{cfg: cfg, set: set, opt: opt, d: d, jobs: jobs, res: &res}
	if !opt.Plan {
		if err := t.openLog(); err != nil {
			return Result{}, ConfigError{fmt.Errorf("journal du test : %w", err)}
		}
		defer t.closeLog()
		if d.Reporter != nil && !res.Partial {
			if err := d.Reporter.Start(ctx); err != nil {
				t.logf("bilan : début non signalé : %v", err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, set.Timeout)
	defer cancel()
	t.run(ctx)
	if opt.Plan {
		return res, nil
	}
	t.finish(ctx)
	return res, nil
}

// test : un test en cours.
type test struct {
	cfg    *config.Config
	set    config.VerifySettings
	opt    Options
	d      Deps
	jobs   []config.Job
	res    *Result
	items  []*item
	states [][]restore.File // état de chaque job dans le bucket
	log    *os.File
	dir    string // dossier du test (copies)
}

func (t *test) openLog() error {
	dir := filepath.Join(t.d.LogsDir, t.res.RunID)
	for i := 2; ; i++ {
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			break
		}
		t.res.RunID = fmt.Sprintf("%s-%d", NewRunID(t.res.StartedAt), i)
		dir = filepath.Join(t.d.LogsDir, t.res.RunID)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := safefile.OpenAppend(filepath.Join(dir, "verify.log"), 0o644)
	if err != nil {
		return err
	}
	t.log = f
	return nil
}

func (t *test) closeLog() {
	if t.log != nil {
		t.log.Close()
	}
}

// logf écrit une ligne au journal du test (verify.log) et à la console.
func (t *test) logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	if t.log != nil {
		fmt.Fprintf(t.log, "%s %s\n", t.d.Now().Format("2006-01-02 15:04:05"), line)
	}
	fmt.Fprintln(t.d.Out, line)
}

// toolLog : sortie des outils de contrôle, au journal seulement.
func (t *test) toolLog() io.Writer {
	if t.log == nil {
		return io.Discard
	}
	return t.log
}

// fail termine le test en échec avant les contrôles.
func (t *test) fail(code int, msg string) {
	t.res.Result, t.res.ExitCode, t.res.Message = ResultFailed, code, msg
	for i := range t.res.Jobs {
		if t.res.Jobs[i].Result == ResultOK {
			t.res.Jobs[i].Result = ResultFailed
		}
	}
	t.logf("ÉCHEC : %s", msg)
}

func (t *test) run(ctx context.Context) {
	d := t.d
	if !t.opt.Plan {
		if err := Clean(d.WorkDir); err != nil {
			t.logf("copies d'un test précédent non effacées : %v", err)
		}
	}
	if d.QuarantineErr != nil {
		t.logf("quarantaine illisible : %v", d.QuarantineErr)
		t.fail(ExitConfig, "quarantaine illisible : la corriger avant le test (détail dans verify.log)")
		return
	}
	b, err := d.Bucket()
	if err != nil {
		t.fail(ExitConfig, "clé du poste illisible : "+err.Error())
		return
	}

	// Inventaire.
	listStart := d.Now()
	if !t.inventory(ctx, b) {
		return
	}
	t.res.Phases.ListS = d.Now().Sub(listStart).Seconds()
	t.sample()
	if t.opt.Plan {
		t.res.Result, t.res.ExitCode = ResultOK, ExitOK
		return
	}

	// Espace : la réserve de la zone de préparation reste toujours libre.
	var need int64
	for _, it := range t.items {
		if !it.cap {
			need += it.file.Version.Size
		}
	}
	if err := d.EnsureDir(d.WorkDir); err != nil {
		t.fail(ExitRefused, "dossier des tests : "+err.Error())
		return
	}
	if d.FreeSpace != nil {
		free, err := d.FreeSpace(d.WorkDir)
		if err != nil {
			t.fail(ExitRefused, "espace libre illisible : "+err.Error())
			return
		}
		t.res.FreeBytes = free
		if free < uint64(need)+prepare.MinFree {
			t.fail(ExitRefused, fmt.Sprintf("espace disque insuffisant : %s libres, %s à relire et %s à garder libres",
				sizeLabel(int64(free)), sizeLabel(need), sizeLabel(int64(prepare.MinFree))))
			return
		}
	}

	// Téléchargement.
	t.dir = filepath.Join(d.WorkDir, t.res.RunID)
	if err := os.Mkdir(t.dir, 0o700); err != nil {
		t.fail(ExitRefused, "dossier du test : "+err.Error())
		return
	}
	defer func() {
		if err := os.RemoveAll(t.dir); err != nil {
			t.logf("copies du test non effacées : %v", err)
		}
	}()
	dest, err := restore.OpenDest(t.dir, restore.Owner{})
	if err != nil {
		t.fail(ExitRefused, "dossier du test : "+err.Error())
		return
	}
	defer dest.Close()
	dest.Private = true
	downStart := d.Now()
	t.download(ctx, b, dest)
	t.res.Phases.DownloadS = d.Now().Sub(downStart).Seconds()

	// Contrôles.
	checkStart := d.Now()
	t.checkFiles(ctx, dest)
	t.checkPrepares(ctx)
	t.freshness()
	t.res.Phases.ChecksS = d.Now().Sub(checkStart).Seconds()
}

// quarantined : la clé est sous un préfixe en quarantaine.
func (t *test) quarantined(key string) bool {
	for _, q := range t.d.Quarantine {
		p := strings.TrimSuffix(q.Prefix, "/")
		if key == p || strings.HasPrefix(key, p+"/") {
			return true
		}
	}
	return false
}

// inventory lit l'état le plus récent de chaque job dans le bucket.
func (t *test) inventory(ctx context.Context, b Bucket) bool {
	t.states = make([][]restore.File, len(t.jobs))
	for i, j := range t.jobs {
		dest := strings.Trim(j.Destination, "/")
		versions, err := b.ListVersions(ctx, dest)
		if err != nil {
			if ctx.Err() != nil {
				t.cancelled(ctx)
				return false
			}
			t.logf("liste des versions du job %s : %v", j.ID, err)
			t.fail(ExitBucket, "bucket injoignable ou clé refusée (détail dans verify.log)")
			return false
		}
		files := restore.StateAt(versions, restore.Target{Job: j, Key: dest, Root: true}, time.Time{}, t.d.FoldCase)
		jr := &t.res.Jobs[i]
		var kept []restore.File
		for _, f := range files {
			if t.quarantined(f.Key) {
				jr.Quarantined++
				continue
			}
			jr.TotalFiles++
			jr.TotalBytes += f.Version.Size
			kept = append(kept, f)
		}
		if jr.Quarantined > 0 {
			t.logf("job %s : %d fichier(s) sous un préfixe en quarantaine, laissé(s) de côté", j.ID, jr.Quarantined)
		}
		t.states[i] = kept
		t.logf("job %s : %d fichier(s), %s dans le bucket", j.ID, jr.TotalFiles, sizeLabel(jr.TotalBytes))
	}
	return true
}

// sample tire l'échantillon : pour un job de fichiers, sample_files au hasard plus le
// plus récent ; pour un job qui envoie un résultat de préparation, tout le résultat.
// Les résultats de préparation passent d'abord sous le plafond max_bytes.
func (t *test) sample() {
	order := make([]int, 0, len(t.jobs))
	for i, j := range t.jobs {
		if j.Prepare != "" {
			order = append(order, i)
		}
	}
	for i, j := range t.jobs {
		if j.Prepare == "" {
			order = append(order, i)
		}
	}
	var used int64
	for _, i := range order {
		j, files := t.jobs[i], t.states[i]
		var picked []restore.File
		switch {
		case j.Prepare != "":
			picked = files
		case t.set.SampleFiles == 0 || len(files) == 0:
		case len(files) <= t.set.SampleFiles+1:
			picked = files
		default:
			newest := 0
			for k, f := range files {
				if f.Version.LastModified.After(files[newest].Version.LastModified) {
					newest = k
				}
			}
			chosen := map[int]bool{newest: true}
			for _, k := range t.d.Rand.Perm(len(files)) {
				if len(chosen) > t.set.SampleFiles {
					break
				}
				chosen[k] = true
			}
			for k := range files {
				if chosen[k] {
					picked = append(picked, files[k])
				}
			}
		}
		jr := &t.res.Jobs[i]
		for _, f := range picked {
			it := &item{job: i, file: f, out: path.Join(j.ID, f.Rel)}
			if used+f.Version.Size > t.set.MaxBytes {
				it.cap = true
				it.status, it.detail = fileNotTested, "plafond max_bytes atteint"
				jr.NotTested++
			} else {
				used += f.Version.Size
				jr.SampledBytes += f.Version.Size
			}
			jr.Sampled++
			t.items = append(t.items, it)
		}
	}
	sort.SliceStable(t.items, func(a, b int) bool { return t.items[a].job < t.items[b].job })
}
