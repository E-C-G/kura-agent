package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/E-C-G/kura-agent/internal/awscli"
	"github.com/E-C-G/kura-agent/internal/confedit"
	"github.com/E-C-G/kura-agent/internal/guard"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/tray"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Aides de l'éditeur de configuration (lot 2) : simulation d'un job avec le texte en
// cours d'édition, fichiers en échec de la dernière sauvegarde à exclure.

// simDeps : ce que la simulation demande au système (remplacé dans les tests).
type simDeps struct {
	resolveAWS func(configured string) (string, error)
	keysEnv    func(cfg *config.Config) ([]string, error)
	// runAWS lance aws avec args et env, sortie (stdout et stderr) vers out.
	runAWS     func(ctx context.Context, aws string, args, env []string, out io.Writer) (int, error)
	stagingDir string
}

func realSimDeps() simDeps {
	return simDeps{
		// Le chemin vient du texte en cours d'édition, lancé avec les droits de
		// l'éditeur : comme les outils des préparations, il doit être un fichier que
		// seuls les administrateurs peuvent modifier.
		resolveAWS: func(configured string) (string, error) {
			p, err := resolveAWS(configured)
			if err != nil {
				return "", err
			}
			if err := prepare.CheckTool(p); err != nil {
				return "", fmt.Errorf("CLI AWS refusée pour la simulation : %w", err)
			}
			return p, nil
		},
		keysEnv: awsKeysEnv,
		runAWS: func(ctx context.Context, aws string, args, env []string, out io.Writer) (int, error) {
			cmd := exec.CommandContext(ctx, aws, args...)
			cmd.Env = env
			cmd.Stdout, cmd.Stderr = out, out
			hideConsole(cmd)
			err := cmd.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return ee.ExitCode(), nil
			}
			return 0, err
		},
		stagingDir: paths.StagingDir(),
	}
}

// simTimeout : durée maximale d'une simulation (liste du bucket comprise).
const simTimeout = 20 * time.Minute

// simShown : lignes d'envoi et de suppression recopiées dans le rapport, par sorte.
const simShown = 30

// simulateJob simule le job jobID de la configuration text (aws s3 sync --dryrun),
// sans verrou ni état : status.json, l'historique et les icônes ne voient rien. Le
// rapport (envois et suppressions prévus, les premiers de chaque) va dans out ; la
// valeur rendue est la ligne de bilan.
func simulateJob(d simDeps, text []byte, jobID string, out io.Writer) (string, error) {
	cfg, err := config.Parse(text, config.LoadOptions{StagingDir: d.stagingDir})
	if err != nil {
		return "", errors.New("configuration invalide : corriger d'abord les erreurs signalées")
	}
	var job *config.Job
	for i := range cfg.Jobs {
		if cfg.Jobs[i].ID == jobID {
			job = &cfg.Jobs[i]
		}
	}
	if job == nil {
		return "", fmt.Errorf("job %q introuvable", jobID)
	}
	if d.stagingDir != "" && strings.HasPrefix(filepath.Clean(job.Source), filepath.Clean(d.stagingDir)) {
		return "", fmt.Errorf("le job %s envoie une préparation (archive, export) : elle n'existe que pendant une sauvegarde, rien à simuler ici", jobID)
	}
	if fi, err := os.Stat(job.Source); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("source %s introuvable (disque absent ?)", job.Source)
	}
	// Même parcours que run (preflight) : source refusée si c'est un lien, liens et
	// jonctions de la source exclus, sans quoi la simulation montrerait des fichiers que
	// la sauvegarde n'enverra jamais (aws suit les jonctions sous Windows).
	if err := guard.CheckSourceNotLink(job.Source); err != nil {
		return "", err
	}
	census, err := guard.ScanFiltered(job.Source, job.Include, job.Exclude)
	if err != nil {
		return "", err
	}
	j := *job
	if len(census.Links) > 0 {
		excl := append([]string(nil), j.Exclude...)
		for _, l := range census.Links {
			excl = append(excl, guard.ExcludePattern(l)...)
		}
		j.Exclude = excl
	}
	job = &j
	aws, err := d.resolveAWS(cfg.Profile.AWSCLI)
	if err != nil {
		return "", err
	}
	keys, err := d.keysEnv(cfg)
	if err != nil {
		return "", err
	}
	env := append(append(os.Environ(), awscli.Env(cfg.Profile)...), keys...)

	ctx, cancel := context.WithTimeout(context.Background(), simTimeout)
	defer cancel()
	lines := &simLines{}
	counter := awscli.NewCounter(lines)
	counter.Excluded = awscli.FilterMatcher(job.Source, job.Include, job.Exclude)
	fmt.Fprintf(out, "Simulation de %s (%s → s3://%s/%s)…\n", job.ID, job.Source, cfg.Profile.Bucket, job.Destination)
	if len(census.Links) > 0 {
		fmt.Fprintf(out, "%d lien(s) ou jonction(s) non suivi(s), exclu(s) : %s\n", len(census.Links), strings.Join(census.Links, ", "))
	}
	start := time.Now()
	code, err := d.runAWS(ctx, aws, awscli.SyncArgs(cfg.Profile, *job, true), env, counter)
	counts := counter.Counts()
	if ctx.Err() != nil {
		return "", fmt.Errorf("simulation arrêtée au bout de %s", simTimeout)
	}
	if err != nil {
		return "", fmt.Errorf("lancement de aws : %w", err)
	}
	if outcome := awscli.Classify(code); outcome != awscli.OK && outcome != awscli.Warning {
		fmt.Fprintln(out, lines.tail())
		return "", fmt.Errorf("aws s3 sync --dryrun a échoué (code %d) : voir ci-dessus", code)
	}
	lines.report(out, counts)
	summary := fmt.Sprintf("Simulation de %s : %d envoi(s), %d suppression(s)", job.ID, counts.Uploaded, counts.Deleted)
	if counts.Skipped > 0 {
		summary += fmt.Sprintf(", %d fichier(s) ignoré(s)", counts.Skipped)
	}
	summary += fmt.Sprintf(" (%s)", time.Since(start).Round(time.Second))
	return summary, nil
}

// simLines garde les premières lignes d'envoi et de suppression, et les dernières
// lignes de la sortie (erreur de aws).
type simLines struct {
	mu               sync.Mutex
	buf              bytes.Buffer
	uploads, deletes []string
	last             []string
}

func (s *simLines) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Write(p)
	for {
		i := bytes.IndexByte(s.buf.Bytes(), '\n')
		if i < 0 {
			break
		}
		s.line(strings.TrimRight(string(s.buf.Next(i+1)), "\r\n"))
	}
	return len(p), nil
}

func (s *simLines) line(l string) {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "(dryrun)"))
	switch {
	case strings.HasPrefix(t, "upload:") && len(s.uploads) < simShown:
		s.uploads = append(s.uploads, t)
	case strings.HasPrefix(t, "delete:") && len(s.deletes) < simShown:
		s.deletes = append(s.deletes, t)
	}
	if t != "" {
		s.last = append(s.last, t)
		if len(s.last) > 10 {
			s.last = s.last[1:]
		}
	}
}

func (s *simLines) tail() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.last, "\n")
}

func (s *simLines) report(out io.Writer, c awscli.Counts) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Deleted > 0 {
		fmt.Fprintf(out, "%d suppression(s) prévue(s) dans le bucket :\n", c.Deleted)
		for _, l := range s.deletes {
			fmt.Fprintln(out, "  "+l)
		}
		if c.Deleted > len(s.deletes) {
			fmt.Fprintf(out, "  … et %d autre(s)\n", c.Deleted-len(s.deletes))
		}
	}
	if c.Uploaded > 0 {
		fmt.Fprintf(out, "%d envoi(s) prévu(s) :\n", c.Uploaded)
		for _, l := range s.uploads {
			fmt.Fprintln(out, "  "+l)
		}
		if c.Uploaded > len(s.uploads) {
			fmt.Fprintf(out, "  … et %d autre(s)\n", c.Uploaded-len(s.uploads))
		}
	}
	if c.Uploaded == 0 && c.Deleted == 0 {
		fmt.Fprintln(out, "Rien à envoyer ni à supprimer : le bucket est à jour pour ce job.")
	}
}

// configJobs : identifiants des jobs du texte (dans l'ordre), pour le choix du job à
// simuler. Texte illisible : aucun.
func configJobs(text []byte) []string {
	cfg, err := config.Parse(text, config.LoadOptions{StagingDir: paths.StagingDir()})
	if err != nil {
		return nil
	}
	ids := make([]string, len(cfg.Jobs))
	for i, j := range cfg.Jobs {
		ids[i] = j.ID
	}
	return ids
}

// failedFiles : fichiers en échec ou ignorés à la dernière sauvegarde (status.json),
// avec le motif qui écarterait chacun, d'après le texte en cours d'édition (sources).
func failedFiles(statusFile string, text []byte, windows bool) ([]tray.FailedFile, time.Time) {
	st, err := state.Read(statusFile)
	if err != nil || st == nil {
		return nil, time.Time{}
	}
	cfg, _ := config.Parse(text, config.LoadOptions{StagingDir: paths.StagingDir()})
	var out []tray.FailedFile
	for _, js := range st.Jobs {
		var source string
		if cfg != nil {
			for _, j := range cfg.Jobs {
				if j.ID == js.ID {
					source = j.Source
				}
			}
		}
		for _, p := range js.FailedFiles {
			f := tray.FailedFile{Job: js.ID, Path: p}
			if source == "" {
				f.Problem = "job absent de la configuration"
			} else if pat, err := confedit.ExcludePattern(source, p, windows); err != nil {
				f.Problem = err.Error()
			} else {
				f.Pattern = pat
			}
			out = append(out, f)
		}
	}
	when := st.StartedAt
	return out, when
}
