// Package runner orchestre une exécution de `kura-agent run` :
// pré-tâches, garde-fou, synchronisations, état, journaux et code de sortie.
//
// Il ne dépend d'aucune interface graphique : les dépendances système
// (processus, CLI AWS, horloge) sont injectées, ce qui permet de le tester
// avec une fausse CLI.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/E-C-G/kura-agent/internal/awscli"
	"github.com/E-C-G/kura-agent/internal/diskfree"
	"github.com/E-C-G/kura-agent/internal/execx"
	"github.com/E-C-G/kura-agent/internal/guard"
	"github.com/E-C-G/kura-agent/internal/ipc"
	"github.com/E-C-G/kura-agent/internal/power"
	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/procs"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/schedtask"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/vss"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Codes de sortie de `kura-agent run` (specs §7), visibles dans l'historique du Planificateur.
const (
	ExitOK        = 0 // tous les jobs OK
	ExitWarning   = 1 // fichiers ignorés, job sauté car Outlook ouvert…
	ExitError     = 2 // au moins un job en erreur
	ExitConfig    = 3 // configuration invalide
	ExitBusy      = 4 // une exécution est déjà en cours
	ExitGuard     = 5 // au moins un job bloqué par le garde-fou
	ExitCancelled = 6 // annulée
)

// ExitCodeFor traduit le résultat global en code de sortie.
func ExitCodeFor(result string) int {
	switch result {
	case state.ResultOK:
		return ExitOK
	case state.ResultWarning, state.ResultSkipped:
		return ExitWarning
	case state.ResultGuard:
		return ExitGuard
	case state.ResultCancelled:
		return ExitCancelled
	default:
		return ExitError
	}
}

// Options sont les choix de la ligne de commande.
type Options struct {
	JobIDs       []string // vide = tous les jobs dus ; un job choisi tourne même s'il n'est pas dû
	All          bool     // tous les jobs, dus ou non (every, days ignorés)
	DryRun       bool     // simulation : rien n'est copié ni supprimé, Outlook n'est pas fermé
	ForceDeletes bool     // lève le garde-fou de suppressions pour cette exécution
	// Warnings : avertissements notés avant l'exécution (configuration modifiée hors
	// de Kura, EVO-31), repris dans le bilan après ceux de l'espace libre.
	Warnings []string
}

// Deps sont les dépendances système, remplaçables en test.
type Deps struct {
	Exec        execx.Executor
	Procs       procs.Manager
	AWSCLI      string // chemin de aws.exe résolu
	StatusFile  string
	HistoryFile string
	RunsDir     string
	Console     io.Writer       // copie du journal à l'écran ; nil = aucune
	Reporter    report.Reporter // destination du bilan ; nil = aucune
	// AWSEnv complète l'environnement de aws (clés lues dans le coffre). Jamais journalisé.
	AWSEnv []string
	// Trays dialogue avec les icônes des sessions (ipc.Hub) ; nil = aucune icône :
	// préavis par simple attente puis arrêt forcé, pas de relance.
	Trays Trays
	// Quarantine note les préfixes du bucket envoyés à travers un lien ou une jonction
	// apparu pendant la synchronisation : la restauration depuis l'icône les refuse.
	// nil : rien n'est noté.
	Quarantine func(prefixes []string) error

	// Préparations (prepare) : zone de préparation, lanceur des outils, dossiers de
	// l'agent jamais archivés. StagingDir vide : toute préparation échoue.
	StagingDir  string
	PrepareExec prepare.Runner
	AgentDirs   []string
	// PrepareCheckTool remplace la vérification des outils (tests : outils hors de root).
	PrepareCheckTool func(ctx context.Context, r prepare.Runner, path string) (string, error)
	// EnsureStaging crée ou vérifie la zone de préparation ; défaut prepare.EnsureStaging.
	EnsureStaging func(dir string) error
	// FreeSpace lit l'espace libre de la zone de préparation ; nil : diskfree.Free.
	FreeSpace func(dir string) (uint64, error)
	// Secret lit un secret du coffre (credential:<nom>) : mot de passe d'une base.
	Secret func(ref string) (string, error)
	// docker_volume : client de l'API Docker, contrôle du socket (nil : ceux de
	// prepare), fichier de reprise des conteneurs gelés (vide : ni note ni reprise).
	Docker      func(socket string) prepare.DockerAPI
	CheckSocket func(socket string) error
	PausedFile  string
	// LockedFile : suivi des fichiers verrouillés tolérés (locked.json) ; vide : pas de
	// suivi (la tolérance s'applique, sans rappel ni vérification dans le bucket).
	LockedFile string
	// SuspendFile : suspension de la planification (suspend.json), pour annoncer la
	// prochaine exécution ; vide : pas de suspension lue.
	SuspendFile string
	// Machine : système de la machine (machine.Collect), recopié dans le bilan ; nil : omis.
	Machine *state.Machine
	// DiskUsage lit le volume (racine ou point de montage), l'espace libre et la taille
	// d'un dossier ; nil : diskfree.
	DiskUsage func(dir string) (volume string, free, total uint64, err error)

	// Snapshots prend les clichés VSS (EVO-06) ; nil : vss.System(). VolumeOf lit le
	// volume d'une source ; nil : vss.VolumeOf.
	Snapshots vss.Snapshotter
	VolumeOf  func(path string) (vss.Volume, error)

	// Asleep : veilles de la machine depuis le début de l'exécution et leur durée totale
	// (power.Watch) ; nil : aucune.
	Asleep func() (count int, total time.Duration)

	Now        func() time.Time                                 // défaut : time.Now
	Sleep      func(ctx context.Context, d time.Duration) error // défaut : attente annulable
	Retries    int                                              // nouvelles tentatives ; défaut 2
	RetryDelay time.Duration                                    // défaut 5 min
}

// Trays est le côté run du dialogue avec les icônes (voir ipc.Hub).
type Trays interface {
	Broadcast(m ipc.Msg)
	Has(session int) bool
	Request(ctx context.Context, session int, m ipc.Msg) (ipc.Msg, error)
}

// replyMargin s'ajoute au délai laissé à l'icône pour répondre.
const replyMargin = 30 * time.Second

func (d *Deps) defaults() {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Sleep == nil {
		d.Sleep = sleepCtx
	}
	if d.Retries == 0 {
		d.Retries = 2
	}
	if d.Retries < 0 {
		d.Retries = 0
	}
	if d.RetryDelay == 0 {
		d.RetryDelay = 5 * time.Minute
	}
	if d.Asleep == nil {
		d.Asleep = func() (int, time.Duration) { return 0, 0 }
	}
	if d.EnsureStaging == nil {
		d.EnsureStaging = prepare.EnsureStaging
	}
	if d.Snapshots == nil {
		d.Snapshots = vss.System()
	}
	if d.VolumeOf == nil {
		d.VolumeOf = vss.VolumeOf
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run exécute une sauvegarde complète. Le verrou machine doit être pris par l'appelant.
func Run(ctx context.Context, cfg *config.Config, opt Options, d Deps) (state.Status, error) {
	d.defaults()
	jobs, err := selectJobs(cfg, opt.JobIDs)
	if err != nil {
		return state.Status{}, err
	}

	start := d.Now()
	runID, runDir, err := newRunDir(d.RunsDir, start)
	if err != nil {
		return state.Status{}, fmt.Errorf("dossier de journaux : %w", err)
	}
	runLog, err := os.OpenFile(filepath.Join(runDir, "run.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return state.Status{}, fmt.Errorf("journal : %w", err)
	}
	defer runLog.Close()
	var w io.Writer = runLog
	if d.Console != nil {
		w = io.MultiWriter(runLog, d.Console)
	}
	log := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: levelOf(cfg.Logging.Level)}))

	r := &run{cfg: cfg, opt: opt, d: d, log: log, runDir: runDir}
	r.st = state.Status{State: "running", RunID: runID, DryRun: opt.DryRun, Partial: len(jobs) != len(cfg.Jobs), StartedAt: start}
	if prev, err := state.Read(d.StatusFile); err != nil {
		log.Warn("état précédent illisible, il sera remplacé", "err", err)
	} else if prev != nil {
		r.st.LastSuccess = prev.LastSuccess
		r.st.JobLastSuccess = prev.JobLastSuccess
		r.st.JobLastResult = prev.JobLastResult
		r.st.JobSince = prev.JobSince
		r.st.PrepareLastSize = prev.PrepareLastSize
	}
	// Une exécution complète (sans --job) ne lance que les jobs dus ; les autres figurent
	// au bilan en not_due, avec leur prochaine date.
	full := len(opt.JobIDs) == 0
	jobs = r.dueJobs(jobs, full && !opt.All, start)
	r.save()
	r.broadcast(ipc.Msg{Type: ipc.TypeStarted, RunID: runID, Total: len(jobs), DryRun: opt.DryRun})

	runCtx := ctx
	if max := cfg.Schedule.MaxDuration.Duration; max > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, max)
		defer cancel()
	}
	if err := execx.KillChildrenOnExit(); err != nil {
		log.Warn("impossible de lier aws.exe à l'agent (Job Object)", "err", err)
	}

	if d.Reporter != nil && !opt.DryRun {
		sctx, cancel := context.WithTimeout(ctx, time.Minute)
		if err := d.Reporter.Start(sctx, r.st, full); err != nil {
			log.Warn("bilan : signal de début non envoyé", "destination", d.Reporter.Name(), "err", err)
		}
		cancel()
	}

	log.Info("début de l'exécution", "run_id", runID, "profil", cfg.Profile.Name,
		"bucket", cfg.Profile.Bucket, "jobs", jobIDs(jobs), "simulation", opt.DryRun, "force_deletes", opt.ForceDeletes)
	for _, js := range r.st.Jobs {
		log.Info("job pas dû, non lancé", "job", js.ID, "raison", js.Message)
	}

	// Les pré-tâches (préavis et fermeture d'Outlook, reports compris) avancent en même
	// temps que les jobs qui n'en dépendent pas : un report d'une heure ne retarde que
	// les jobs marqués depends_on_pre_task, lancés en dernier.
	var preOK map[string]bool
	var preTasksS float64
	preDone := make(chan struct{})
	go func() {
		defer close(preDone)
		t0 := d.Now()
		preOK = r.preTasks(runCtx, jobs)
		preTasksS = d.Now().Sub(t0).Seconds()
	}()

	// Préparations (archives…) : celles dont dépend un job choisi, avant lui. Celles qui
	// attendent une pré-tâche passent après elle, avec les jobs qui en dépendent.
	r.prepOK, r.prepSkipped, r.prepUsers = map[string]bool{}, map[string]bool{}, map[string]int{}
	for _, j := range jobs {
		if j.Prepare != "" {
			r.prepUsers[j.Prepare]++
		}
	}
	r.initHolds(jobs)
	r.recoverPaused(runCtx)
	r.stagingReady = r.openStaging(jobs)
	ordered := r.independentFirst(jobs)
	// Clichés VSS : un jeu au départ des jobs qui n'attendent aucune pré-tâche, pris
	// avant les préparations qu'ils envoient (archive et synchronisation du même
	// instant) ; un second pour ceux qui attendent une pré-tâche, et leurs
	// préparations, pris une fois la pré-tâche finie.
	var first, second []config.Job
	var firstPrep, secondPrep []config.Prepare
	for _, j := range ordered {
		if r.waitsForPreTask(j) {
			second = append(second, j)
		} else {
			first = append(first, j)
		}
	}
	for _, id := range r.neededPrepares(jobs) {
		if p, ok := cfg.PrepareByID(id); ok && r.stagingReady == nil {
			if r.prepareDep(p) == "" {
				firstPrep = append(firstPrep, p)
			} else {
				secondPrep = append(secondPrep, p)
			}
		}
	}
	r.takeSnapshots(runCtx, r.snapshotUsers(first, firstPrep))
	for _, id := range r.neededPrepares(jobs) {
		if p, _ := cfg.PrepareByID(id); r.prepareDep(p) == "" {
			r.runPrepare(runCtx, p, nil)
		}
	}
	secondTaken := false
	for i, j := range ordered {
		if r.waitsForPreTask(j) {
			<-preDone
			if !secondTaken {
				secondTaken = true
				// Pas de cliché pour un job qui sera sauté (Outlook resté ouvert).
				var ready []config.Job
				for _, sj := range second {
					if sj.DependsOnPreTask == "" || preOK[strings.ToLower(sj.DependsOnPreTask)] {
						ready = append(ready, sj)
					}
				}
				var readyPrep []config.Prepare
				for _, sp := range secondPrep {
					if preOK[strings.ToLower(r.prepareDep(sp))] {
						readyPrep = append(readyPrep, sp)
					}
				}
				r.takeSnapshots(runCtx, r.snapshotUsers(ready, readyPrep))
			}
		}
		if j.Prepare != "" {
			if p, ok := cfg.PrepareByID(j.Prepare); ok && r.prepareDep(p) != "" {
				r.runPrepare(runCtx, p, preOK)
			}
		}
		r.update(func(st *state.Status) {
			st.Current = &state.Progress{Job: j.Name, Index: i + 1, Total: len(ordered)}
		})
		r.broadcast(ipc.Msg{Type: ipc.TypeJob, RunID: runID, Job: j.Name, Index: i + 1, Total: len(ordered)})
		var ok map[string]bool
		select {
		case <-preDone:
			ok = preOK
		default: // job indépendant : n'a pas besoin du résultat des pré-tâches
		}
		js := r.job(runCtx, j, ok)
		r.update(func(st *state.Status) { st.Jobs = append(st.Jobs, js) })
		if j.DependsOnPreTask != "" {
			r.releaseHold(j.DependsOnPreTask)
		}
	}
	<-preDone
	r.releaseSnapshots()
	r.update(func(st *state.Status) { st.Current = nil })
	r.postTasks()
	r.closeStaging()

	// Bilan
	results := make([]string, 0, len(r.st.Jobs)+len(r.st.PreTasks)+len(r.st.Prepares))
	for _, j := range r.st.Jobs {
		results = append(results, j.Result)
	}
	for _, p := range r.st.PreTasks {
		results = append(results, p.Result)
	}
	for _, p := range r.st.Prepares {
		results = append(results, p.Result)
	}
	if r.recovered != "" {
		results = append(results, state.ResultWarning)
		r.st.Message = r.recovered
	}
	overall := state.Worst(results...)
	if overall == state.ResultSkipped {
		overall = state.ResultWarning // un job sauté n'est pas un échec, mais doit se voir
	}
	// Un job pas dû mais en retard, ou en échec à son dernier passage, n'est pas à jour :
	// l'exécution le signale (avertissement) et la réussite globale n'avance pas.
	if len(r.behind) > 0 {
		overall = state.Worst(overall, state.ResultWarning)
		ids := make([]string, 0, len(r.behind))
		for _, js := range r.st.Jobs {
			if r.behind[js.ID] {
				ids = append(ids, js.ID)
			}
		}
		r.st.Message = joinMessages(r.st.Message, "job(s) pas dû(s) mais pas à jour : "+strings.Join(ids, ", "))
	}
	switch {
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		overall = state.Worst(overall, state.ResultError)
		r.st.Message = fmt.Sprintf("durée maximale de %s dépassée", cfg.Schedule.MaxDuration)
	case ctx.Err() != nil:
		overall = state.ResultCancelled
		r.st.Message = r.interruptReason(ctx)
	}
	end := d.Now()
	r.st.State = "idle"
	r.st.Result = overall
	r.st.EndedAt = &end
	r.st.ExitCode = ExitCodeFor(overall)
	r.st.DurationS = end.Sub(start).Seconds()
	ph := state.Phases{PreTasksS: preTasksS, PostTasksS: r.postTasksS, SnapshotS: r.snapshotS}
	for _, p := range r.st.Prepares {
		ph.PrepareS += p.DurationS
	}
	for _, j := range r.st.Jobs {
		ph.JobsS += j.DurationS
	}
	r.st.Phases = &ph
	r.schedule(end)
	r.st.Machine = d.Machine
	r.disks()
	if msg := power.Message(d.Asleep()); msg != "" {
		r.st.Warnings = append(r.st.Warnings, msg)
		log.Warn(msg)
	}
	r.st.Warnings = append(r.st.Warnings, opt.Warnings...)
	if !opt.DryRun {
		// Dernière réussite et dernier résultat par job : seuls les jobs réellement
		// lancés comptent ; un job pas dû garde les siens.
		allDone := full
		if r.st.JobLastResult == nil {
			r.st.JobLastResult = map[string]string{}
		}
		for _, j := range r.st.Jobs {
			switch j.Result {
			case state.ResultNotDue:
				allDone = allDone && !r.behind[j.ID]
			case state.ResultOK, state.ResultWarning:
				if r.st.JobLastSuccess == nil {
					r.st.JobLastSuccess = map[string]time.Time{}
				}
				r.st.JobLastSuccess[j.ID] = end
				r.st.JobLastResult[j.ID] = j.Result
			default:
				r.st.JobLastResult[j.ID] = j.Result
				allDone = false
			}
		}
		// Dernière réussite globale : chaque job configuré a réussi, ou n'était pas dû et
		// reste à jour. Un job sauté (Outlook resté ouvert) ou une exécution partielle
		// (--job) ne compte pas.
		if allDone {
			r.st.LastSuccess = &end
		}
		r.noteJobSince(start)
	}
	r.save()
	if purge, err := state.AppendHistory(d.HistoryFile, r.st, cfg.Logging.HistoryDays, end); err != nil {
		log.Warn("historique non mis à jour", "err", err)
	} else if purge.Capped > 0 {
		log.Warn("history.jsonl dépasse la taille maximale : lignes les plus anciennes retirées malgré logging.history_days",
			"lignes", purge.Capped, "maximum", state.HistoryMaxLines, "history_days", cfg.Logging.HistoryDays)
	}
	purgeRuns(d.RunsDir, cfg.Logging.RetentionDays, end, log)
	if d.Reporter != nil {
		if opt.DryRun {
			log.Info("simulation : aucun bilan envoyé", "destination", d.Reporter.Name())
		} else {
			// Contexte propre : une exécution annulée ou hors délai doit quand même être signalée.
			fctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			if err := d.Reporter.Finish(fctx, r.st, full); err != nil {
				log.Warn("bilan non envoyé", "destination", d.Reporter.Name(), "err", err)
			} else {
				log.Info("bilan envoyé", "destination", d.Reporter.Name())
			}
			cancel()
		}
	}
	r.broadcast(ipc.Msg{Type: ipc.TypeFinished, RunID: runID, Result: overall, ExitCode: r.st.ExitCode, Message: r.st.Message})
	log.Info("fin de l'exécution", "résultat", overall, "code", r.st.ExitCode,
		"durée", end.Sub(start).Round(time.Second).String())
	return r.st, nil
}

func (r *run) broadcast(m ipc.Msg) {
	if r.d.Trays != nil {
		r.d.Trays.Broadcast(m)
	}
}

type run struct {
	cfg    *config.Config
	opt    Options
	d      Deps
	log    *slog.Logger
	runDir string
	mu     sync.Mutex // st : pré-tâches et jobs s'exécutent en parallèle
	st     state.Status
	// behind : jobs pas dus à cette exécution mais pas à jour (en retard, ou en échec à
	// leur dernier passage).
	behind map[string]bool

	// closed : par processus (en minuscules), sessions où il a été fermé et chemin de
	// son exécutable, pour la relance par l'icône.
	closed map[string]map[int]string

	// holds : par processus (en minuscules), ce qui a encore besoin qu'il reste fermé :
	// jobs choisis qui en dépendent, préparations choisies qui n'ont pas fini de copier
	// leur source. À zéro, ses post-tâches le relancent sans attendre la fin de
	// l'exécution ; restarted note les post-tâches déjà faites.
	holds        map[string]int
	holdReleased map[string]bool // préparations dont la retenue est déjà levée
	restarted    map[int]bool    // index dans cfg.PostTasks

	// prepOK : préparations faites (id → réussie) ; stagingReady : zone de préparation
	// prête (créée ou vérifiée, vidée des restes), sinon la raison.
	prepOK       map[string]bool
	prepSkipped  map[string]bool
	prepUsers    map[string]int // jobs choisis qui n'ont pas encore envoyé chaque résultat
	stagingReady error
	// recovered : conteneurs dégelés (ou à dégeler) au démarrage ; avertissement.
	recovered string
	// postTasksS : temps passé dans les post-tâches, faites en cours ou en fin d'exécution.
	postTasksS float64
	// snaps : lecture des sources dans les clichés VSS, par job ("job:<id>") ;
	// snapshotS : temps de création et de libération des clichés.
	snaps     map[string]*snapUse
	snapshotS float64
}

// disks relève l'espace libre des volumes utilisés : celui de la zone de préparation
// d'abord (une archive qui ne tient plus fera échouer la prochaine préparation), puis
// les sources des jobs. Un volume qui passe sous le seuil de
// notify.disk_free_warning donne un avertissement, sans changer le résultat.
func (r *run) disks() {
	r.st.Disks, r.st.Warnings = nil, nil
	usage := r.d.DiskUsage
	if usage == nil {
		usage = diskUsage
	}
	index := map[string]int{}
	note := func(dir, user string) {
		if dir == "" {
			return
		}
		vol, free, total, err := usage(dir)
		if err != nil || vol == "" || total == 0 {
			return // volume illisible : omis, jamais une erreur
		}
		key := strings.ToLower(vol)
		i, ok := index[key]
		if !ok {
			i = len(r.st.Disks)
			index[key] = i
			r.st.Disks = append(r.st.Disks, state.Disk{Path: vol, FreeBytes: free, TotalBytes: total, UsedBy: []string{}})
		}
		if !slices.Contains(r.st.Disks[i].UsedBy, user) {
			r.st.Disks[i].UsedBy = append(r.st.Disks[i].UsedBy, user)
		}
	}
	note(r.d.StagingDir, "staging")
	for _, j := range r.cfg.Jobs {
		if j.Unavailable == "" {
			note(j.Source, j.ID)
		}
	}
	for i := range r.st.Disks {
		dk := &r.st.Disks[i]
		if r.cfg.Notify.DiskFreeWarning.Low(dk.FreeBytes, dk.TotalBytes) {
			dk.Low = true
			msg := report.DiskWarning(*dk)
			r.st.Warnings = append(r.st.Warnings, msg)
			r.log.Warn("espace libre faible", "volume", dk.Path, "message", msg)
		}
	}
}

func diskUsage(dir string) (string, uint64, uint64, error) {
	vol, err := diskfree.Volume(dir)
	if err != nil {
		return "", 0, 0, err
	}
	free, total, err := diskfree.Usage(dir)
	return vol, free, total, err
}

// schedule note la prochaine exécution planifiée et la suspension en cours. Une
// suspension illisible est journalisée et ignorée : elle ne fait pas échouer l'exécution.
func (r *run) schedule(end time.Time) {
	r.st.NextRun, r.st.SuspendedUntil = nil, nil
	from := end // Next : strictement après
	if r.d.SuspendFile != "" {
		sus, err := state.ReadSuspension(r.d.SuspendFile)
		if err != nil {
			r.log.Warn("suspension illisible, prochaine exécution annoncée sans elle", "err", err)
		}
		if sus.Active(end) {
			until := sus.Until
			r.st.SuspendedUntil = &until
			// Un déclenchement à l'instant même de la fin de suspension a lieu
			// (Active : strictement avant Until).
			from = until.Add(-time.Nanosecond)
		}
	}
	if n := schedtask.Next(r.cfg.Schedule, from); !n.IsZero() {
		r.st.NextRun = &n
	}
}

func (r *run) save() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := state.WriteAtomic(r.d.StatusFile, r.st); err != nil {
		r.log.Warn("status.json non écrit", "err", err)
	}
}

// update modifie l'état puis l'écrit ; pré-tâches et jobs tournent en parallèle.
func (r *run) update(f func(*state.Status)) {
	r.mu.Lock()
	f(&r.st)
	r.mu.Unlock()
	r.save()
}

// independentFirst place en tête les jobs qui n'attendent aucune pré-tâche (ni
// directement, ni par leur préparation), en gardant l'ordre du fichier dans chaque groupe.
func (r *run) independentFirst(jobs []config.Job) []config.Job {
	out := make([]config.Job, 0, len(jobs))
	for _, j := range jobs {
		if !r.waitsForPreTask(j) {
			out = append(out, j)
		}
	}
	for _, j := range jobs {
		if r.waitsForPreTask(j) {
			out = append(out, j)
		}
	}
	return out
}

// waitsForPreTask : le job, ou la préparation dont il envoie le résultat, dépend d'une
// pré-tâche.
func (r *run) waitsForPreTask(j config.Job) bool {
	if j.DependsOnPreTask != "" {
		return true
	}
	p, ok := r.cfg.PrepareByID(j.Prepare)
	return ok && r.prepareDep(p) != ""
}

// prepareDep : pré-tâche que la préparation attend, elle ou l'entrée qu'elle chiffre.
func (r *run) prepareDep(p config.Prepare) string {
	if p.DependsOnPreTask != "" || p.Input == "" {
		return p.DependsOnPreTask
	}
	in, _ := r.cfg.PrepareByID(p.Input)
	return in.DependsOnPreTask
}

// streams : p (age) fait lui-même l'export de son entrée, chiffré au fil de l'eau ;
// l'entrée ne tourne pas à part.
func (r *run) streams(p config.Prepare) bool {
	in, ok := r.cfg.PrepareByID(p.Input)
	return ok && p.Type == config.PrepareAge && (in.Type == config.PrepareDBExport || in.Type == config.PrepareDocker || in.Type == config.PrepareSystem)
}

// holdDep : pré-tâche dont le programme doit rester fermé pendant p (la sienne, ou celle
// de l'export qu'elle fait elle-même).
func (r *run) holdDep(p config.Prepare) string {
	if r.streams(p) {
		return r.prepareDep(p)
	}
	return p.DependsOnPreTask
}

// neededPrepares : préparations dont dépend au moins un job choisi, directement ou par le
// chiffrement de leur résultat, dans l'ordre du fichier (une entrée précède toujours ce
// qui la chiffre). L'export qu'un age chiffre au fil de l'eau ne tourne pas à part.
func (r *run) neededPrepares(jobs []config.Job) []string {
	used := map[string]bool{}
	for _, j := range jobs {
		if j.Prepare != "" {
			used[j.Prepare] = true
		}
	}
	for i := len(r.cfg.Prepare) - 1; i >= 0; i-- {
		if p := r.cfg.Prepare[i]; used[p.ID] && p.Input != "" && !r.streams(p) {
			used[p.Input] = true
		}
	}
	var out []string
	for _, p := range r.cfg.Prepare {
		if used[p.ID] {
			out = append(out, p.ID)
		}
	}
	return out
}

// recoverPaused dégèle les conteneurs qu'une exécution interrompue a laissés gelés
// (docker_volume) ; un dégel fait ou impossible se voit au bilan (avertissement).
func (r *run) recoverPaused(ctx context.Context) {
	if r.d.PausedFile == "" || r.opt.DryRun {
		return
	}
	if _, err := os.Stat(r.d.PausedFile); err != nil {
		return
	}
	d := prepare.Deps{Docker: r.d.Docker, CheckSocket: r.d.CheckSocket}
	thawed, err := prepare.RecoverPaused(ctx, r.d.PausedFile, d.Client)
	switch {
	case err != nil:
		r.recovered = fmt.Sprintf("conteneurs laissés gelés par une exécution interrompue, dégel impossible : %v", err)
		r.log.Error("reprise du gel", "err", err)
	case len(thawed) > 0:
		r.recovered = "conteneurs laissés gelés par une exécution interrompue, dégelés au démarrage : " + strings.Join(thawed, ", ")
		r.log.Warn("reprise du gel", "conteneurs", thawed)
	}
}

// openStaging prépare la zone de préparation : créée ou vérifiée si un job choisi en a
// besoin, puis vidée des restes d'une exécution interrompue (même sans préparation à
// faire, pour qu'aucun export ne reste sur le disque). Rien en simulation.
func (r *run) openStaging(jobs []config.Job) error {
	if r.opt.DryRun || r.d.StagingDir == "" && len(r.neededPrepares(jobs)) == 0 {
		return nil
	}
	if r.d.StagingDir == "" {
		return errors.New("zone de préparation inconnue")
	}
	if len(r.neededPrepares(jobs)) == 0 {
		if _, err := os.Lstat(r.d.StagingDir); err != nil {
			return nil // rien à vider
		}
	}
	if err := r.d.EnsureStaging(r.d.StagingDir); err != nil {
		return err
	}
	if err := prepare.Clear(r.d.StagingDir); err != nil {
		return fmt.Errorf("zone de préparation : restes d'une exécution précédente non supprimés : %w", err)
	}
	return nil
}

// closeStaging vide la zone de préparation : aucun export ni archive ne reste sur le
// disque entre deux exécutions.
func (r *run) closeStaging() {
	if len(r.prepOK) == 0 || r.opt.DryRun || r.stagingReady != nil {
		return
	}
	if err := prepare.Clear(r.d.StagingDir); err != nil {
		r.log.Warn("zone de préparation non vidée", "err", err)
	}
}

// releasePrepare : un job a fini avec le résultat de la préparation id ; après le
// dernier, le résultat est effacé.
func (r *run) releasePrepare(id string) {
	if r.prepUsers[id]--; r.prepUsers[id] > 0 || r.d.StagingDir == "" {
		return
	}
	if err := os.RemoveAll(filepath.Join(r.d.StagingDir, id)); err != nil {
		r.log.Warn("résultat de préparation non effacé", "id", id, "err", err)
	}
}

// runPrepare fait une préparation (une seule fois par exécution) et note son résultat.
// preOK : résultat des pré-tâches, pour une préparation qui en dépend ; nil sinon.
func (r *run) runPrepare(ctx context.Context, p config.Prepare, preOK map[string]bool) {
	if _, done := r.prepOK[p.ID]; done {
		return
	}
	// L'entrée d'un chiffrement passe avant lui (sauf l'export chiffré au fil de l'eau).
	inputFailed := ""
	if in, ok := r.cfg.PrepareByID(p.Input); ok && !r.streams(p) {
		r.runPrepare(ctx, in, preOK)
		if !r.prepOK[in.ID] {
			inputFailed = in.ID
		}
	}
	defer r.doneWithSnapshot(prepareKey(p.ID))
	ps := state.PrepareStatus{ID: p.ID, Type: p.Type, Result: state.ResultOK}
	dep := r.prepareDep(p)
	snapStop := !r.opt.DryRun && r.snapshotState(prepareKey(p.ID), "préparation "+p.ID, &ps.Snapshot, &ps.SnapshotError, &ps.Result, &ps.Message)
	switch {
	case snapStop:
		// Cliché impossible, vss.on_failure: error : rien n'est archivé.
	case r.opt.DryRun:
		ps.Message = "simulation : préparation non exécutée"
	case ctx.Err() != nil:
		ps.Result, ps.Message = r.interrupted(ctx), "non exécutée : "+r.interruptReason(ctx)
	case r.stagingReady != nil:
		ps.Result, ps.Message = state.ResultError, r.stagingReady.Error()
	case dep != "" && !preOK[strings.ToLower(dep)]:
		ps.Result, ps.Message = state.ResultSkipped, dep+" n'a pas pu être fermé : préparation sautée"
	case inputFailed != "" && r.prepSkipped[inputFailed]:
		ps.Result, ps.Message = state.ResultSkipped, "préparation "+inputFailed+" sautée : rien à chiffrer"
	case inputFailed != "":
		ps.Result, ps.Message = state.ResultError, "préparation "+inputFailed+" en échec : rien à chiffrer"
	default:
		r.update(func(st *state.Status) { st.Current = &state.Progress{Job: "préparation " + p.ID} })
		out := io.Discard
		if f, err := os.OpenFile(filepath.Join(r.runDir, "prepare-"+p.ID+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			defer f.Close()
			out = f
		}
		// Dans un cliché, la préparation lit le même dossier dans le cliché ; les
		// dossiers de l'agent s'y reconnaissent par leur chemin dans le cliché (leur
		// identité de fichier y diffère), et ses messages reviennent au chemin d'origine.
		pr, agentDirs := p, r.d.AgentDirs
		m, snap := r.readingKey(prepareKey(p.ID))
		var mapper *lineMapper
		if snap {
			pr.Source = m.Read
			agentDirs = append([]string(nil), r.d.AgentDirs...)
			for _, a := range r.d.AgentDirs {
				if ra := m.ToRead(a); ra != a {
					agentDirs = append(agentDirs, ra)
				}
			}
			mapper = newLineMapper(out, m.ToOriginal)
			out = mapper
			r.log.Info("source de la préparation lue dans le cliché VSS", "préparation", p.ID, "source", m.Original, "cliché", m.Read)
		}
		snapState, snapErr := ps.Snapshot, ps.SnapshotError
		ps = prepare.Run(ctx, r.cfg, pr, prepare.Deps{
			Exec: r.d.PrepareExec, StagingDir: r.d.StagingDir, AgentDirs: agentDirs,
			CheckTool: r.d.PrepareCheckTool, Out: out, Log: r.log, Now: r.d.Now,
			FreeSpace: r.d.FreeSpace, Copied: func() { r.releasePrepareHold(p) },
			LastSize: r.st.PrepareLastSize[p.ID], Secret: r.d.Secret,
			Docker: r.d.Docker, CheckSocket: r.d.CheckSocket, PausedFile: r.d.PausedFile,
		})
		if mapper != nil {
			mapper.Flush()
			ps.Message = m.ToOriginal(ps.Message)
		}
		ps.Snapshot, ps.SnapshotError = snapState, snapErr
		snapshotWarn(ps.SnapshotError, &ps.Result, &ps.Message)
		if ps.Result == state.ResultOK || ps.Result == state.ResultWarning {
			r.update(func(st *state.Status) {
				if st.PrepareLastSize == nil {
					st.PrepareLastSize = map[string]int64{}
				}
				st.PrepareLastSize[p.ID] = ps.Size
			})
		}
	}
	r.releasePrepareHold(p) // sautée, en échec avant la copie, ou simulation
	r.prepOK[p.ID] = ps.Result == state.ResultOK || ps.Result == state.ResultWarning
	r.prepSkipped[p.ID] = ps.Result == state.ResultSkipped
	if ps.Result != state.ResultOK {
		r.log.Warn("préparation", "id", p.ID, "résultat", ps.Result, "message", ps.Message)
	}
	r.update(func(st *state.Status) { st.Prepares = append(st.Prepares, ps) })
}

// preTasks ferme les processus déclarés et renvoie, par processus, s'il est bien fermé.
func (r *run) preTasks(ctx context.Context, jobs []config.Job) map[string]bool {
	ok := map[string]bool{}
	for _, p := range r.cfg.PreTasks {
		key := strings.ToLower(p.Process)
		if !r.preTaskNeeded(p, jobs) {
			ok[key] = true
			continue
		}
		ps := state.PreTaskStatus{Process: p.Process, Result: state.ResultOK}
		if r.opt.DryRun {
			ps.Message = "simulation : le processus n'est pas fermé"
			r.log.Info("pré-tâche ignorée en simulation", "processus", p.Process)
			r.update(func(st *state.Status) { st.PreTasks = append(st.PreTasks, ps) })
			ok[key] = true
			continue
		}
		ok[key] = r.closeProcess(ctx, p, &ps)
		r.update(func(st *state.Status) { st.PreTasks = append(st.PreTasks, ps) })
	}
	return ok
}

// preTaskNeeded : une pré-tâche dont dépendent des jobs ne sert que si l'un d'eux est exécuté ;
// une pré-tâche dont aucun job ne dépend s'exécute toujours.
func (r *run) preTaskNeeded(p config.PreTask, selected []config.Job) bool {
	// dependsOn : le job, ou la préparation dont il envoie le résultat, attend p.
	dependsOn := func(j config.Job) bool {
		if strings.EqualFold(j.DependsOnPreTask, p.Process) {
			return true
		}
		pr, ok := r.cfg.PrepareByID(j.Prepare)
		return ok && strings.EqualFold(r.prepareDep(pr), p.Process)
	}
	declared := false
	for _, j := range r.cfg.Jobs {
		declared = declared || dependsOn(j)
	}
	for _, pr := range r.cfg.Prepare {
		declared = declared || strings.EqualFold(pr.DependsOnPreTask, p.Process)
	}
	if !declared {
		return true
	}
	for _, j := range selected {
		if dependsOn(j) {
			return true
		}
	}
	return false
}

func (r *run) closeProcess(ctx context.Context, p config.PreTask, ps *state.PreTaskStatus) bool {
	found, err := r.d.Procs.Find(p.Process)
	if err != nil {
		ps.Result, ps.Message = state.ResultWarning, "liste des processus impossible : "+err.Error()
		r.log.Warn("pré-tâche : liste des processus impossible", "processus", p.Process, "err", err)
		return false
	}
	ps.Found = len(found)
	if len(found) == 0 {
		r.log.Info("pré-tâche : processus absent, rien à fermer", "processus", p.Process)
		return true
	}
	bySession := map[int][]procs.Process{}
	for _, f := range found {
		ps.Sessions = appendUnique(ps.Sessions, f.Session)
		bySession[f.Session] = append(bySession[f.Session], f)
	}
	// Une session à la fois serait plus simple, mais un report d'une heure accordé à
	// un utilisateur retarderait le préavis de l'autre : les sessions avancent ensemble.
	results := make([]sessionClose, len(ps.Sessions))
	var wg sync.WaitGroup
	for i, s := range ps.Sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = r.closeInSession(ctx, p, s, bySession[s])
		}()
	}
	wg.Wait()

	ok := true
	var msgs []string
	for i, res := range results {
		ps.Closed += res.closed
		ps.Graceful += res.graceful
		ps.Postponed += res.postponed
		if res.closed > 0 {
			r.noteClosed(p.Process, ps.Sessions[i], bySession[ps.Sessions[i]])
		}
		if !res.ok {
			ok = false
			if res.result != "" && state.Worst(ps.Result, res.result) == res.result {
				ps.Result = res.result
			}
			msgs = append(msgs, res.message)
		}
	}
	if !ok {
		if ps.Result == state.ResultOK {
			ps.Result = state.ResultWarning
		}
		ps.Message = strings.Join(msgs, " ; ")
	}
	return ok
}

// sessionClose est le résultat de la fermeture d'un processus dans une session.
type sessionClose struct {
	ok        bool
	closed    int // instances fermées (par l'icône ou arrêtées)
	graceful  int // dont fermées par l'icône
	postponed int
	result    string // résultat de la pré-tâche si !ok
	message   string
}

// closeInSession : préavis et fermeture douce par l'icône de la session si elle répond,
// sinon simple attente du préavis ; puis arrêt forcé de ce qui reste (force: true).
func (r *run) closeInSession(ctx context.Context, p config.PreTask, session int, list []procs.Process) sessionClose {
	log := r.log.With("processus", p.Process, "session", session)
	res := sessionClose{}
	notice := time.Duration(p.NoticeSeconds) * time.Second
	interrupted := func(when string) sessionClose {
		res.result, res.message = r.interrupted(ctx), "interrompu pendant "+when+" : "+r.interruptReason(ctx)
		return res
	}
	remaining := func() ([]procs.Process, error) {
		all, err := r.d.Procs.Find(p.Process)
		var in []procs.Process
		for _, f := range all {
			if f.Session == session {
				in = append(in, f)
			}
		}
		return in, err
	}

	waited := false   // le préavis s'est déjà écoulé (réponse de l'icône ou délai)
	answered := false // l'icône a accepté la fermeture et l'a faite
	if r.d.Trays != nil && r.d.Trays.Has(session) {
		left, delay := 0, time.Duration(0)
		if pp := p.AllowPostpone; pp != nil && pp.Max > 0 && pp.Delay.Duration > 0 {
			left, delay = pp.Max, pp.Delay.Duration
		}
		for {
			req := ipc.Msg{Type: ipc.TypePromptClose, Process: p.Process, NoticeS: p.NoticeSeconds}
			if left > 0 {
				req.PostponeS, req.PostponesLeft = int(delay/time.Second), left
			}
			log.Info("pré-tâche : préavis affiché par l'icône", "préavis_s", p.NoticeSeconds, "reports_restants", left)
			rctx, cancel := context.WithTimeout(ctx, notice+replyMargin)
			ans, err := r.d.Trays.Request(rctx, session, req)
			cancel()
			if ctx.Err() != nil {
				return interrupted("le préavis")
			}
			if err != nil {
				waited = errors.Is(err, context.DeadlineExceeded)
				log.Warn("pré-tâche : pas de réponse de l'icône au préavis", "err", err)
				break
			}
			if ans.Choice == ipc.ChoicePostpone && left > 0 {
				left--
				res.postponed++
				log.Info("pré-tâche : report demandé par l'utilisateur", "délai", delay.String(), "reports_restants", left)
				if err := r.d.Sleep(ctx, delay); err != nil {
					return interrupted("le report")
				}
				if still, err := remaining(); err == nil && len(still) == 0 {
					log.Info("pré-tâche : processus fermé par l'utilisateur pendant le report")
					res.ok = true
					return res
				}
				continue
			}
			log.Info("pré-tâche : fermeture acceptée", "choix", ans.Choice)
			answered, waited = true, true
			break
		}
		if answered {
			// Ce qui tourne au moment de la demande : ce qui en disparaît ensuite a été
			// fermé par l'icône et sera relancé. Ce que l'utilisateur a fermé lui-même
			// pendant le compte à rebours n'est pas relancé.
			before, _ := remaining()
			graceful := p.GracefulTimeout.Duration
			rctx, cancel := context.WithTimeout(ctx, graceful+replyMargin)
			ans, err := r.d.Trays.Request(rctx, session, ipc.Msg{Type: ipc.TypeClose, Process: p.Process,
				GracefulS: int(graceful / time.Second)})
			cancel()
			countClosed := func() {
				if after, err := remaining(); err == nil && len(before) > len(after) {
					res.closed += len(before) - len(after)
					res.graceful += len(before) - len(after)
				}
			}
			if ctx.Err() != nil {
				// Annulation pendant la fermeture : ce qui a été fermé doit être relancé.
				countClosed()
				return interrupted("la fermeture douce")
			}
			if err != nil {
				log.Warn("pré-tâche : fermeture douce sans réponse de l'icône", "err", err)
			} else {
				log.Info("pré-tâche : fermeture douce faite par l'icône", "restants", ans.Remaining)
			}
			countClosed()
		}
	} else {
		log.Info("pré-tâche : pas d'icône dans la session, attente du préavis avant arrêt forcé", "préavis_s", p.NoticeSeconds)
	}
	if !waited {
		if err := r.d.Sleep(ctx, notice); err != nil {
			return interrupted("le préavis")
		}
	}

	// Rechercher de nouveau : l'utilisateur a pu fermer le processus, et Windows
	// réattribuer son PID. On n'arrête que ce qui tourne encore sous ce nom
	// (Terminate revérifie le nom sur le processus lui-même).
	still, err := remaining()
	if err != nil {
		res.result, res.message = state.ResultWarning, "liste des processus impossible : "+err.Error()
		return res
	}
	if len(still) == 0 {
		log.Info("pré-tâche : processus fermé")
		res.ok = true
		return res
	}
	if !p.Force {
		res.result, res.message = state.ResultWarning, fmt.Sprintf("session %d : processus toujours ouvert (force: false)", session)
		log.Warn("pré-tâche : processus laissé ouvert (force: false)")
		return res
	}
	for _, f := range still {
		if err := r.d.Procs.Terminate(f); err != nil {
			log.Warn("pré-tâche : arrêt impossible", "pid", f.PID, "err", err)
			continue
		}
		res.closed++
		log.Info("pré-tâche : processus arrêté", "pid", f.PID)
	}
	if after, err := remaining(); err == nil && len(after) == 0 {
		res.ok = true
		return res
	} else if err == nil {
		res.message = fmt.Sprintf("session %d : %d instance(s) toujours ouverte(s)", session, len(after))
	} else {
		res.message = "liste des processus impossible : " + err.Error()
	}
	res.result = state.ResultWarning
	log.Warn("pré-tâche : processus toujours ouvert après arrêt forcé")
	return res
}

func (r *run) noteClosed(process string, session int, list []procs.Process) {
	if r.closed == nil {
		r.closed = map[string]map[int]string{}
	}
	key := strings.ToLower(process)
	if r.closed[key] == nil {
		r.closed[key] = map[int]string{}
	}
	path := ""
	for _, f := range list {
		if f.Path != "" {
			path = f.Path
			break
		}
	}
	r.closed[key][session] = path
}

// Résultat nommé : le defer qui mesure la durée doit modifier la valeur renvoyée
// (avec un résultat anonyme, il modifiait une copie et la durée restait à 0).
func (r *run) job(ctx context.Context, j config.Job, preOK map[string]bool) (js state.JobStatus) {
	js = state.JobStatus{ID: j.ID, Name: j.Name, Result: state.ResultOK}
	start := r.d.Now()
	defer func() { js.DurationS = r.d.Now().Sub(start).Seconds() }()
	defer r.doneWithSnapshot(jobKey(j.ID))
	log := r.log.With("job", j.ID)

	if ctx.Err() != nil {
		js.Result, js.Message = r.interrupted(ctx), "non exécuté : "+r.interruptReason(ctx)
		return js
	}
	if j.Unavailable != "" {
		js.Result, js.Message = state.ResultError, j.Unavailable
		log.Error("job impossible sur cette machine, les autres continuent", "raison", j.Unavailable)
		return js
	}
	if dep := j.DependsOnPreTask; dep != "" && !preOK[strings.ToLower(dep)] {
		js.Result, js.Message = state.ResultSkipped, dep+" n'a pas pu être fermé : job sauté"
		log.Warn("job sauté", "raison", js.Message)
		return js
	}
	if j.Prepare != "" {
		switch {
		case r.opt.DryRun:
			js.Message = "simulation : envoie le résultat de la préparation " + j.Prepare + ", non exécutée"
			return js
		case r.prepSkipped[j.Prepare]:
			// Pré-tâche non faite (Outlook resté ouvert) : sauté, comme un job qui en dépend.
			js.Result, js.Message = state.ResultSkipped, "préparation "+j.Prepare+" sautée : job sauté"
			log.Warn("job sauté", "raison", js.Message)
			return js
		case !r.prepOK[j.Prepare]:
			// Rien d'ancien ni de partiel ne part : la zone ne contient que ce qui a réussi.
			js.Result, js.Message = state.ResultError, "préparation "+j.Prepare+" en échec : job sauté"
			log.Error("job sauté", "raison", js.Message)
			return js
		}
		// Le résultat ne reste pas plus que nécessaire : effacé après son dernier job.
		defer r.releasePrepare(j.Prepare)
	}
	if r.snapshotStart(j, &js) {
		return js
	}
	defer snapshotEnd(&js)
	if m, ok := r.reading(j); ok {
		log.Info("source lue dans le cliché VSS", "source", m.Original, "cliché", m.Read)
	}

	jobLog, err := os.OpenFile(filepath.Join(r.runDir, j.ID+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		js.Result, js.Message = state.ResultError, "journal du job impossible : "+err.Error()
		return js
	}
	defer jobLog.Close()

	if r.opt.DryRun {
		counts, jr, ok := r.timedPreflight(ctx, j, jobLog, log, &js)
		if !ok {
			return js
		}
		j = jr
		if counts == nil { // job sans garde-fou : simulation dédiée
			c, ok := r.simulate(ctx, j, jobLog, log, &js)
			if !ok {
				return js
			}
			counts = &c
		}
		js.Uploaded, js.Deleted, js.Skipped = counts.Uploaded, counts.Deleted, counts.Skipped
		js.Message = fmt.Sprintf("simulation : %d envoi(s) et %d suppression(s) prévus", counts.Uploaded, counts.Deleted)
		log.Info("simulation terminée", "envois", counts.Uploaded, "suppressions", counts.Deleted)
		return js
	}

	// Synchronisation réelle. Le contrôle préalable (source + garde-fou) est refait
	// avant CHAQUE tentative : entre deux essais espacés de plusieurs minutes, le disque
	// a pu être démonté ou vidé, et --delete le propagerait au bucket.
	var last *awscli.Counts // dernière synchronisation menée à son terme (locked_files)
	defer func() { r.trackLocked(ctx, j, last, &js, log) }()
	retries := r.retryBudget()
	for attempt := 0; ; attempt++ {
		_, jr, ok := r.timedPreflight(ctx, j, jobLog, log, &js)
		if !ok {
			return js
		}
		fmt.Fprintf(jobLog, "== synchronisation %s (tentative %d) ==\n", r.d.Now().Format(time.RFC3339), attempt+1)
		counts, code, err := r.syncOnce(ctx, jr, false, jobLog)
		if len(counts.Linked) > 0 {
			// Un lien ou une jonction est apparu pendant la synchronisation et aws l'a
			// suivi : ce qui est passé par lui ne vient pas de la source. Job en erreur,
			// préfixes en quarantaine (jamais servis depuis l'icône).
			var prefixes []string
			for _, rel := range counts.Linked {
				prefixes = append(prefixes, strings.Trim(strings.Trim(j.Destination, "/")+"/"+rel, "/"))
			}
			if r.d.Quarantine != nil {
				if qerr := r.d.Quarantine(prefixes); qerr != nil {
					log.Error("quarantaine non enregistrée", "err", qerr)
				}
			}
			js.Attempts++
			js.ExitCode = code
			js.Uploaded, js.Deleted, js.Skipped = counts.Uploaded, counts.Deleted, counts.Skipped
			js.Result = state.ResultError
			js.Message = fmt.Sprintf("lien ou jonction apparu pendant la sauvegarde (%s) : fichiers envoyés à travers lui mis en quarantaine, "+
				"jamais restaurés depuis l'icône ; à examiner (qui a créé ce lien ?)", strings.Join(counts.Linked, ", "))
			log.Error("lien apparu pendant la sauvegarde", "liens", counts.Linked, "préfixes", prefixes)
			break
		}
		js.Attempts++
		js.ExitCode = code
		js.Uploaded, js.Deleted, js.Skipped = counts.Uploaded, counts.Deleted, counts.Skipped
		js.FailedFiles, js.FailedTotal = counts.Problems, counts.ProblemsTotal
		if err != nil {
			js.Result, js.Message = r.failureOf(ctx, err), err.Error()
			break
		}
		last = &counts
		outcome := awscli.Classify(code)
		if outcome == awscli.OK {
			js.Result, js.Message = state.ResultOK, ""
			break
		}
		if res, msg, ok := tolerateLocked(j, code, counts); ok {
			// Seuls des fichiers verrouillés tolérés ont manqué : pas de nouvelle
			// tentative (le logiciel qui les tient ouverts ne les lâchera pas dans 5 min).
			js.Result, js.Message = res, msg
			log.Info("fichiers verrouillés tolérés", "résultat", res, "message", msg)
			break
		}
		if outcome == awscli.Warning && counts.Skipped == 0 && counts.SkippedExcluded > 0 {
			// Seuls des fichiers exclus ont été signalés (liens cassés d'un .venv…) :
			// rien de ce qui devait être sauvegardé n'a manqué.
			js.Result = state.ResultOK
			js.Message = fmt.Sprintf("%d fichier(s) exclu(s) signalé(s) par aws (liens cassés…), sans effet ; voir %s.log", counts.SkippedExcluded, j.ID)
			break
		}
		if outcome == awscli.Warning {
			js.Result = state.ResultWarning
			js.Message = fmt.Sprintf("%d fichier(s) ignoré(s), souvent verrouillés ; voir %s.log", counts.Skipped, j.ID)
			break
		}
		js.Result = state.ResultError
		js.Message = fmt.Sprintf("aws s3 sync a échoué (code %d) ; voir %s.log", code, j.ID)
		if outcome == awscli.Failed || attempt >= retries() {
			break
		}
		log.Warn("nouvelle tentative", "dans", r.d.RetryDelay.String(), "tentative", attempt+2, "code_précédent", code)
		if err := r.d.Sleep(ctx, r.d.RetryDelay); err != nil {
			js.Result, js.Message = r.interrupted(ctx), "interrompu avant une nouvelle tentative : "+r.interruptReason(ctx)
			break
		}
	}
	log.Info("job terminé", "résultat", js.Result, "envois", js.Uploaded, "suppressions", js.Deleted,
		"ignorés", js.Skipped, "code", js.ExitCode, "tentatives", js.Attempts)
	return js
}

// maxSleepRetries : tentatives ajoutées au plus, par boucle, pour des veilles.
const maxSleepRetries = 3

// retryBudget renvoie le nombre de nouvelles tentatives permises, à lire après chaque
// échec : une tentative coupée par une mise en veille ne compte pas, dans la limite de
// maxSleepRetries.
func (r *run) retryBudget() func() int {
	seen, _ := r.d.Asleep()
	extra := 0
	return func() int {
		if n, _ := r.d.Asleep(); n > seen {
			seen = n
			extra = min(extra+1, maxSleepRetries)
		}
		return r.d.Retries + extra
	}
}

// timedPreflight lance preflight et ajoute sa durée à js.GuardS.
func (r *run) timedPreflight(ctx context.Context, j config.Job, out io.Writer, log *slog.Logger, js *state.JobStatus) (*awscli.Counts, config.Job, bool) {
	t0 := r.d.Now()
	defer func() { js.GuardS += r.d.Now().Sub(t0).Seconds() }()
	return r.preflight(ctx, j, out, log, js)
}

// preflight vérifie la source puis, pour un job avec delete, applique le garde-fou :
// comptage, simulation, seuils. Il renvoie les comptes de la simulation (nil si le job
// n'a pas de garde-fou) et false si le job doit s'arrêter, js étant alors renseigné.
//
// Le parcours de la source relève aussi les liens symboliques et jonctions : chacun est
// ajouté aux exclusions du job renvoyé, celui à passer à aws (qui, sous Windows, suit
// les jonctions malgré --no-follow-symlinks : un utilisateur ferait sinon sauvegarder,
// puis restaurer, le coffre de l'agent ou le profil d'un autre compte).
func (r *run) preflight(ctx context.Context, j config.Job, out io.Writer, log *slog.Logger, js *state.JobStatus) (*awscli.Counts, config.Job, bool) {
	// Dans un cliché, la source se lit dans le cliché ; messages et journal gardent le
	// chemin d'origine.
	read := j.Source
	if m, ok := r.reading(j); ok {
		read = m.Read
	}
	if st, err := os.Stat(read); err != nil || !st.IsDir() {
		js.Result, js.Message = state.ResultError, fmt.Sprintf("source %q inaccessible", j.Source)
		log.Error("source inaccessible", "source", j.Source, "err", err)
		return nil, j, false
	}
	if err := guard.CheckSourceNotLink(read); err != nil {
		js.Result, js.Message = state.ResultError, err.Error()
		log.Error("source refusée", "source", j.Source, "err", err)
		return nil, j, false
	}
	census, err := guard.ScanFiltered(read, j.Include, j.Exclude)
	if err != nil {
		js.Result, js.Message = state.ResultError, err.Error()
		log.Error("parcours de la source impossible", "err", err)
		return nil, j, false
	}
	if len(census.Links) > 0 {
		excl := append([]string(nil), j.Exclude...)
		for _, l := range census.Links {
			excl = append(excl, guard.ExcludePattern(l)...)
		}
		j.Exclude = excl
		fmt.Fprintf(out, "== %d lien(s) ou jonction(s) non suivi(s), exclu(s) : %s ==\n", len(census.Links), strings.Join(census.Links, ", "))
		log.Info("liens et jonctions exclus de la sauvegarde", "nombre", len(census.Links), "liens", census.Links)
	}
	if !j.Delete || j.Guard == nil {
		return nil, j, true
	}
	if census.Unreadable > 0 {
		log.Info("garde-fou : éléments illisibles ignorés au comptage", "nombre", census.Unreadable)
	}
	counts, ok := r.simulate(ctx, j, out, log, js)
	if !ok {
		js.Message = "garde-fou non évaluable : " + js.Message
		return nil, j, false
	}
	dec := guard.Evaluate(*j.Guard, census.Files, counts.Deleted)
	log.Info("garde-fou", "fichiers_source", census.Files, "suppressions_prévues", counts.Deleted, "bloqué", dec.Blocked)
	if !dec.Blocked || r.opt.ForceDeletes && dec.Kind != guard.TooFewFiles {
		// La simulation a pu durer : la source est recomptée juste avant la
		// synchronisation réelle. Vidée ou démontée entre-temps, rien ne part.
		if again, err := guard.ScanFiltered(read, j.Include, j.Exclude); err != nil || guard.Evaluate(*j.Guard, again.Files, 0).Kind == guard.TooFewFiles {
			n := 0
			if err == nil {
				n = again.Files
			}
			js.Result = state.ResultGuard
			js.Message = fmt.Sprintf("source passée à %d fichier(s) pendant la simulation (minimum %d) : synchronisation abandonnée, rien n'est modifié dans le bucket", n, j.Guard.MinSourceFiles)
			log.Error("garde-fou : source changée avant la synchronisation réelle", "fichiers_avant", census.Files, "fichiers_après", n, "err", err)
			return nil, j, false
		}
	}
	if !dec.Blocked {
		return &counts, j, true
	}
	// --force-deletes lève les plafonds de suppressions, jamais le minimum de fichiers :
	// une source vide ou démontée n'est pas un cas à forcer.
	if r.opt.ForceDeletes && dec.Kind != guard.TooFewFiles {
		log.Warn("garde-fou levé par --force-deletes", "raison", dec.Reason)
		return &counts, j, true
	}
	js.Result, js.Deleted = state.ResultGuard, counts.Deleted
	js.Message = dec.Reason
	if dec.Kind != guard.TooFewFiles {
		js.Message += " ; après vérification : kura-agent run --job " + j.ID + " --force-deletes"
	}
	log.Error("garde-fou : job bloqué, rien n'est modifié dans le bucket", "raison", dec.Reason)
	return nil, j, false
}

// simulate lance aws s3 sync --dryrun, avec nouvelles tentatives sur les erreurs passagères.
func (r *run) simulate(ctx context.Context, j config.Job, out io.Writer, log *slog.Logger, js *state.JobStatus) (awscli.Counts, bool) {
	retries := r.retryBudget()
	for attempt := 0; ; attempt++ {
		fmt.Fprintf(out, "== simulation %s ==\n", r.d.Now().Format(time.RFC3339))
		counts, code, err := r.syncOnce(ctx, j, true, out)
		if r.opt.DryRun {
			// En exécution réelle, la simulation du garde-fou n'est pas une tentative de
			// synchronisation : seules ces dernières comptent dans attempts.
			js.Attempts++
		}
		js.ExitCode = code
		if err != nil {
			js.Result, js.Message = r.failureOf(ctx, err), err.Error()
			return counts, false
		}
		outcome := awscli.Classify(code)
		if outcome == awscli.OK || outcome == awscli.Warning {
			// Une tentative précédente en échec a marqué le job en erreur : la
			// simulation a finalement abouti, l'échec passager ne compte plus.
			js.Result, js.Message = state.ResultOK, ""
			return counts, true
		}
		js.Result, js.Message = state.ResultError, fmt.Sprintf("simulation en échec (code %d)", code)
		if outcome == awscli.Failed || attempt >= retries() {
			log.Error("simulation en échec", "code", code)
			return counts, false
		}
		log.Warn("simulation : nouvelle tentative", "dans", r.d.RetryDelay.String(), "code_précédent", code)
		if err := r.d.Sleep(ctx, r.d.RetryDelay); err != nil {
			js.Result, js.Message = r.interrupted(ctx), r.interruptReason(ctx)
			return counts, false
		}
	}
}

// syncOnce lance une fois aws s3 sync et journalise commande, sortie et code.
func (r *run) syncOnce(ctx context.Context, j config.Job, dryRun bool, out io.Writer) (awscli.Counts, int, error) {
	jr := j
	m, snap := r.reading(j)
	if snap {
		jr.Source = m.Read
	}
	args := awscli.SyncArgs(r.cfg.Profile, jr, dryRun)
	fmt.Fprintf(out, "$ %s %s\n", r.d.AWSCLI, strings.Join(quoteArgs(args), " "))
	// Les lignes de aws arrivent au compteur ramenées au chemin d'origine : filtres,
	// fichiers en échec et verrouillés se lisent par rapport à j.Source.
	c := awscli.NewCounter(out)
	c.Excluded = awscli.FilterMatcher(j.Source, j.Include, j.Exclude)
	if !dryRun {
		// Chaque fichier envoyé est contrôlé : un lien posé après le parcours préalable
		// est repéré au passage.
		c.Linked = func(local string) (string, bool) {
			if snap {
				return guard.LinkUnder(m.Read, m.ToRead(local))
			}
			return guard.LinkUnder(j.Source, local)
		}
	}
	var w io.Writer = c
	var mapper *lineMapper
	if snap {
		mapper = newLineMapper(c, m.ToOriginal)
		w = mapper
	}
	env := append(awscli.Env(r.cfg.Profile), r.d.AWSEnv...)
	code, err := r.d.Exec.Run(ctx, r.d.AWSCLI, args, env, w)
	if mapper != nil {
		mapper.Flush()
	}
	fmt.Fprintf(out, "== code de sortie %d ==\n", code)
	if err != nil {
		return c.Counts(), code, fmt.Errorf("lancement de aws : %w", err)
	}
	return c.Counts(), code, nil
}

// interrupted : un dépassement de max_duration est une erreur ; une annulation, cancelled.
func (r *run) interrupted(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return state.ResultError
	}
	return state.ResultCancelled
}

func (r *run) interruptReason(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("durée maximale de %s dépassée", r.cfg.Schedule.MaxDuration)
	}
	// Annulation avec une cause (ex. « annulée depuis l'icône par alice »).
	if c := context.Cause(ctx); c != nil && !errors.Is(c, context.Canceled) {
		return c.Error()
	}
	return "exécution annulée"
}

// failureOf classe une erreur de lancement : interruption ou erreur.
func (r *run) failureOf(ctx context.Context, err error) string {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return r.interrupted(ctx)
	}
	return state.ResultError
}

// postTasks relance les processus fermés par les pré-tâches, dans la session où ils
// tournaient : seule l'icône de cette session peut le faire (un processus de la tâche, sous SYSTEM,
// ne peut pas ouvrir Outlook dans la session d'un utilisateur). Même après une
// annulation : l'utilisateur doit retrouver son Outlook.
// initHolds compte, par processus, ce qui a besoin qu'il reste fermé dans cette
// exécution : jobs choisis marqués depends_on_pre_task, préparations choisies qui en
// dépendent (le temps de copier leur source).
func (r *run) initHolds(jobs []config.Job) {
	r.holds, r.holdReleased, r.restarted = map[string]int{}, map[string]bool{}, map[int]bool{}
	for _, j := range jobs {
		if j.DependsOnPreTask != "" {
			r.holds[strings.ToLower(j.DependsOnPreTask)]++
		}
	}
	for _, id := range r.neededPrepares(jobs) {
		if p, _ := r.cfg.PrepareByID(id); r.holdDep(p) != "" {
			r.holds[strings.ToLower(r.holdDep(p))]++
		}
	}
}

// releasePrepareHold : la préparation p n'a plus besoin de son programme fermé (copie
// faite, ou préparation finie sans copie). Sans effet la seconde fois.
func (r *run) releasePrepareHold(p config.Prepare) {
	if r.holdDep(p) == "" || r.holdReleased[p.ID] {
		return
	}
	r.holdReleased[p.ID] = true
	r.releaseHold(r.holdDep(p))
}

// releaseHold : une chose de moins attend que process reste fermé ; la dernière levée,
// ses post-tâches le relancent tout de suite (Outlook rouvert pendant l'archive et
// l'envoi, plutôt qu'à la fin de l'exécution).
func (r *run) releaseHold(process string) {
	key := strings.ToLower(process)
	if r.holds[key] <= 0 {
		return
	}
	if r.holds[key]--; r.holds[key] > 0 {
		return
	}
	for i, p := range r.cfg.PostTasks {
		if strings.ToLower(p.Process) == key && !r.restarted[i] {
			r.log.Info("post-tâche : plus rien n'attend la fermeture, relance sans attendre la fin", "processus", p.Process)
			r.postTask(i)
		}
	}
}

// postTasks fait les post-tâches qui n'ont pas déjà été faites en cours d'exécution.
func (r *run) postTasks() {
	for i := range r.cfg.PostTasks {
		if !r.restarted[i] {
			r.postTask(i)
		}
	}
}

// postTask relance, par l'icône de chaque session où il a été fermé, le processus de la
// post-tâche i. Une seule fois par exécution ; rien en simulation.
func (r *run) postTask(i int) {
	if r.restarted == nil {
		r.restarted = map[int]bool{}
	}
	r.restarted[i] = true
	if r.opt.DryRun {
		return
	}
	t0 := r.d.Now()
	defer func() {
		r.mu.Lock()
		r.postTasksS += r.d.Now().Sub(t0).Seconds()
		r.mu.Unlock()
	}()
	p := r.cfg.PostTasks[i]
	sessions := r.closed[strings.ToLower(p.Process)]
	if len(sessions) == 0 {
		if !p.OnlyIfWasRunning {
			r.log.Info("post-tâche : aucune session où relancer le processus (il n'a pas été fermé)", "processus", p.Process)
		}
		return
	}
	ids := make([]int, 0, len(sessions))
	for s := range sessions {
		ids = append(ids, s)
	}
	sort.Ints(ids)
	for _, s := range ids {
		log := r.log.With("processus", p.Process, "session", s)
		if r.d.Trays == nil || !r.d.Trays.Has(s) {
			log.Warn("post-tâche : pas d'icône dans la session, processus non relancé")
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), replyMargin)
		ans, err := r.d.Trays.Request(ctx, s, ipc.Msg{Type: ipc.TypeStart, Process: p.Process, Path: sessions[s]})
		cancel()
		switch {
		case err != nil:
			log.Warn("post-tâche : relance sans réponse de l'icône", "err", err)
		case !ans.OK:
			log.Warn("post-tâche : relance refusée ou impossible", "message", ans.Message)
		default:
			log.Info("post-tâche : processus relancé par l'icône")
		}
	}
}

func selectJobs(cfg *config.Config, ids []string) ([]config.Job, error) {
	if len(ids) == 0 {
		return cfg.Jobs, nil
	}
	var out []config.Job
	for _, id := range ids {
		j, ok := cfg.Job(id)
		if !ok {
			return nil, fmt.Errorf("job %q inconnu (jobs disponibles : %s)", id, strings.Join(jobIDs(cfg.Jobs), ", "))
		}
		out = append(out, j)
	}
	return out, nil
}

func jobIDs(jobs []config.Job) []string {
	ids := make([]string, len(jobs))
	for i, j := range jobs {
		ids[i] = j.ID
	}
	return ids
}

func newRunDir(base string, t time.Time) (string, string, error) {
	id := t.Format("2006-01-02_1504")
	for n := 1; ; n++ {
		runID := id
		if n > 1 {
			runID = fmt.Sprintf("%s-%d", id, n)
		}
		dir := filepath.Join(base, runID)
		if err := os.MkdirAll(base, 0o755); err != nil {
			return "", "", err
		}
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			return runID, dir, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", "", err
		}
	}
}

// purgeRuns supprime les dossiers de journaux plus vieux que la durée de conservation.
func purgeRuns(base string, days int, now time.Time, log *slog.Logger) {
	if days <= 0 {
		return
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	limit := now.AddDate(0, 0, -days)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(limit) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(base, e.Name())); err != nil {
			log.Warn("purge des journaux impossible", "dossier", e.Name(), "err", err)
		}
	}
}

func levelOf(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func quoteArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t\"*$") {
			out[i] = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		} else {
			out[i] = a
		}
	}
	return out
}

func appendUnique(s []int, v int) []int {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}
