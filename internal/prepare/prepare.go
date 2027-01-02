// Package prepare fait les préparations de kura-agent : avant les jobs, il écrit dans la
// zone de préparation de l'agent ce que la synchronisation seule ne sait pas sauvegarder
// proprement (archive zip d'un dossier ; plus tard exports de bases et chiffrés). Un job
// ordinaire envoie ensuite ce dossier au bucket (source ${STAGING:<id>}).
//
// Chaque préparation écrit dans <zone>/<id>.tmp, puis, réussie, le renomme en <zone>/<id> :
// un job ne voit jamais un résultat partiel. La zone est réservée à l'agent et vidée à la
// fin de chaque exécution.
package prepare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/diskfree"
	"github.com/E-C-G/kura-agent/internal/execx"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// LargeFile : au-delà, un fichier produit par une préparation donne un avertissement :
// il repart en entier à chaque sauvegarde, et chaque version reste 90 jours dans le bucket.
var LargeFile int64 = 10 << 30 // variable : abaissée en test

// MinFree : espace que les préparations laissent toujours libre sur le disque de la zone
// de préparation, qui est sous Windows le disque système : plein, il bloquerait le poste
// entier, pas seulement la sauvegarde.
const MinFree uint64 = 2 << 30

// lowSpaceError : l'espace libre de la zone de préparation est passé sous MinFree, ou
// n'atteint pas ce qu'un export demande.
type lowSpaceError struct {
	free uint64
	need uint64 // espace demandé avant de commencer ; 0 : seulement la réserve MinFree
	hint string // ce qu'il faut prévoir
}

func (e *lowSpaceError) Error() string {
	if e.need > 0 {
		return fmt.Sprintf("espace disque insuffisant dans la zone de préparation : %s libres, %s demandés (%s)",
			humanSize(e.free), humanSize(e.need), e.hint)
	}
	msg := fmt.Sprintf("espace disque insuffisant dans la zone de préparation : %s libres, %s à garder sur ce disque",
		humanSize(e.free), humanSize(MinFree))
	if e.hint != "" {
		msg += " ; " + e.hint
	}
	return msg
}

// spaceHint : ce qu'une préparation demande d'espace, pour le message d'échec.
func spaceHint(p config.Prepare) string {
	switch p.Type {
	case config.PrepareZip:
		return "prévoir deux fois la taille de la source"
	case config.PrepareDBExport:
		return "prévoir la taille des exports"
	case config.PrepareDocker:
		return "prévoir la taille des volumes"
	}
	return "prévoir la taille des fichiers chiffrés, en plus de leur clair"
}

// humanSize : taille lisible, à la française (1,2 Go).
func humanSize(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d o", n)
	}
	v, i := float64(n)/unit, 0
	for v >= unit && i < 3 {
		v /= unit
		i++
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", v, []string{"Ko", "Mo", "Go", "To"}[i]), ".", ",", 1)
}

// Runner lance un outil (execx.System en production).
type Runner interface {
	RunSpec(ctx context.Context, s execx.Spec) (int, error)
}

// Deps sont les dépendances d'une préparation.
type Deps struct {
	Exec       Runner
	StagingDir string
	// AgentDirs : dossiers de l'agent (données, coffre, configuration, journaux),
	// jamais archivés même s'ils se trouvent sous une source.
	AgentDirs []string
	// CheckTool vérifie l'outil avant usage (défaut : CheckZip) ; remplaçable en test,
	// où les outils ne sont pas à root.
	CheckTool func(ctx context.Context, r Runner, path string) (string, error)
	Out       io.Writer // sortie des outils (journal de la préparation)
	Log       *slog.Logger
	Now       func() time.Time

	// FreeSpace lit l'espace libre du disque de la zone de préparation (défaut :
	// diskfree.Free), surveillé toutes les SpaceCheck (défaut 2 s) pendant la
	// préparation : sous MinFree, elle s'arrête et échoue.
	FreeSpace  func(dir string) (uint64, error)
	SpaceCheck time.Duration
	// LastSize : taille du dernier résultat réussi de cette préparation (0 : inconnue).
	// Un export ne commence que si l'espace libre la dépasse de 20 %, réserve comprise.
	LastSize int64

	// Secret lit un secret du coffre (credential:<nom>) : mot de passe d'une base.
	Secret func(ref string) (string, error)

	// docker_volume : client de l'API Docker (défaut docker.New), contrôle du socket
	// (défaut docker.CheckSocket), fichier de reprise des conteneurs gelés (vide : aucun).
	Docker      func(socket string) DockerAPI
	CheckSocket func(socket string) error
	PausedFile  string

	// Copied, s'il est donné, est appelé une fois la copie de la source terminée,
	// réussie ou non : un programme fermé pour elle (pre_tasks) peut alors être relancé
	// sans attendre l'archive ni l'envoi.
	Copied func()
}

// Run fait une préparation et renvoie son résultat ; le dossier <zone>/<id> n'existe
// qu'en cas de réussite (ou d'avertissement).
func Run(ctx context.Context, cfg *config.Config, p config.Prepare, d Deps) (ps state.PrepareStatus) {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
	if d.FreeSpace == nil {
		d.FreeSpace = diskfree.Free
	}
	if d.SpaceCheck <= 0 {
		d.SpaceCheck = 2 * time.Second
	}
	ps = state.PrepareStatus{ID: p.ID, Type: p.Type, Result: state.ResultOK}
	start := d.Now()
	defer func() { ps.DurationS = d.Now().Sub(start).Seconds() }()
	log := d.Log.With("préparation", p.ID)

	fail := func(format string, a ...any) state.PrepareStatus {
		ps.Result, ps.Message = state.ResultError, fmt.Sprintf(format, a...)
		var low *lowSpaceError
		switch {
		case errors.As(context.Cause(ctx), &low):
			// Copie ou outil arrêtés faute de place : l'erreur qu'ils rendent (« context
			// canceled ») n'apprend rien, la cause seule est utile.
			ps.Message = low.Error()
		case ctx.Err() != nil:
			ps.Message += " (" + interruption(ctx) + ")"
		}
		log.Error("préparation en échec", "raison", ps.Message)
		return ps
	}
	if p.Unavailable != "" {
		return fail("%s", p.Unavailable)
	}
	if d.StagingDir == "" {
		return fail("zone de préparation inconnue")
	}
	if p.Timeout.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.Timeout.Duration)
		defer cancel()
	}
	tmp, final := filepath.Join(d.StagingDir, p.ID+".tmp"), filepath.Join(d.StagingDir, p.ID)
	for _, dir := range []string{tmp, final} {
		if err := os.RemoveAll(dir); err != nil {
			return fail("nettoyage de %s : %v", dir, err)
		}
	}
	switch free, err := d.FreeSpace(d.StagingDir); {
	case err != nil:
		log.Warn("espace libre de la zone de préparation illisible : non surveillé", "err", err)
	case free < MinFree:
		return fail("%v", &lowSpaceError{free: free, hint: spaceHint(p)})
	default:
		var stop func()
		ctx, stop = watchSpace(ctx, d, spaceHint(p))
		defer stop()
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return fail("dossier de travail : %v", err)
	}
	defer os.RemoveAll(tmp) // sans effet après le renommage

	var err error
	switch p.Type {
	case config.PrepareZip:
		err = runZip(ctx, cfg, p, d, tmp, &ps, log)
	case config.PrepareDBExport:
		err = runDBExport(ctx, cfg, p, d, tmp, &ps, log)
	case config.PrepareAge:
		err = runAge(ctx, cfg, p, d, tmp, &ps, log)
	case config.PrepareGPG:
		err = runGPG(ctx, cfg, p, d, tmp, &ps, log)
	case config.PrepareDocker:
		err = runDocker(ctx, cfg, p, d, tmp, &ps, log, nil)
	case config.PrepareSystem:
		// Refusé par la validation ; jamais d'archive du système en clair.
		err = errors.New("system : chiffrement par une préparation age obligatoire")
	default:
		err = fmt.Errorf("type %q non pris en charge par cette version de l'agent", p.Type)
	}
	if err != nil {
		return fail("%v", err)
	}
	if big := largeFiles(tmp); len(big) > 0 {
		msg := fmt.Sprintf("%s de plus de %s : renvoyé en entier à chaque sauvegarde, chaque version gardée 90 jours ; scinder ou espacer",
			strings.Join(big, ", "), humanSize(uint64(LargeFile)))
		if ps.Message != "" {
			msg = ps.Message + " ; " + msg
		}
		ps.Result, ps.Message = state.ResultWarning, msg
		log.Warn("gros fichier produit", "fichiers", big)
	}
	if err := os.Rename(tmp, final); err != nil {
		return fail("mise en place du résultat : %v", err)
	}
	log.Info("préparation terminée", "résultat", ps.Result, "fichiers", ps.Files, "taille", ps.Size,
		"manquants", ps.Missing)
	return ps
}

// watchSpace surveille l'espace libre de la zone de préparation : passé sous MinFree, le
// contexte rendu est annulé avec lowSpaceError pour cause (la copie s'arrête, l'outil est
// arrêté), et la préparation échoue ; ses fichiers sont effacés comme pour tout échec.
// stop arrête la surveillance.
func watchSpace(ctx context.Context, d Deps, hint string) (watched context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	quit, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(d.SpaceCheck)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				if free, err := d.FreeSpace(d.StagingDir); err == nil && free < MinFree {
					cancel(&lowSpaceError{free: free, hint: hint})
					return
				}
			}
		}
	}()
	return ctx, func() {
		close(quit)
		<-finished
		cancel(nil)
	}
}

// largeFiles : fichiers de dir (chemins relatifs, avec leur taille) de plus de LargeFile.
func largeFiles(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.Size() > LargeFile {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, fmt.Sprintf("%s (%s)", filepath.ToSlash(rel), humanSize(uint64(fi.Size()))))
		}
		return nil
	})
	return out
}

// interruption décrit pourquoi ctx s'est arrêté.
func interruption(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "durée maximale dépassée"
	}
	return "interrompue"
}

// Clear vide la zone de préparation (fin d'exécution, ou reste d'une exécution
// interrompue) sans supprimer la zone elle-même.
func Clear(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
