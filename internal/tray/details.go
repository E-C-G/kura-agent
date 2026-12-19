package tray

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/schedtask"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// DetailsTitle : titre de la fenêtre « Détails de la dernière sauvegarde ».
const DetailsTitle = "Kura – détails de la dernière sauvegarde"

var resultLabels = map[string]string{
	state.ResultOK: "OK", state.ResultWarning: "avertissement", state.ResultError: "erreur",
	state.ResultGuard: "bloqué par le garde-fou", state.ResultCancelled: "annulée", state.ResultSkipped: "sauté",
}

func resultLabel(r string) string {
	if l, ok := resultLabels[r]; ok {
		return l
	}
	return r
}

// Details : texte de la fenêtre de détails (lecture seule, copiable pour le support),
// tiré de status.json seul. Pas de rubrique machine : l'utilisateur la connaît, elle
// reste réservée au bilan.
func Details(st *state.Status, cfg *config.Config, susp *state.Suspension, now time.Time) string {
	if st == nil || st.EndedAt == nil {
		return "Aucune sauvegarde terminée n'est enregistrée sur ce poste."
	}
	var b strings.Builder
	const when = "02/01/2006 15:04:05"
	kind := "Sauvegarde"
	if st.DryRun {
		kind = "Simulation"
	}
	fmt.Fprintf(&b, "%s %s : %s (code %d)\n", kind, st.RunID, resultLabel(st.Result), st.ExitCode)
	if st.Message != "" {
		fmt.Fprintf(&b, "%s\n", st.Message)
	}
	fmt.Fprintf(&b, "Début : %s\nFin :   %s\n", st.StartedAt.Local().Format(when), st.EndedAt.Local().Format(when))
	dur := st.DurationS
	if dur == 0 {
		dur = st.EndedAt.Sub(st.StartedAt).Seconds()
	}
	fmt.Fprintf(&b, "Durée : %s", report.HumanSeconds(dur))
	if ph := st.Phases; ph != nil {
		fmt.Fprintf(&b, " (pré-tâches %s, préparations %s, jobs %s, post-tâches %s)", report.HumanSeconds(ph.PreTasksS),
			report.HumanSeconds(ph.PrepareS), report.HumanSeconds(ph.JobsS), report.HumanSeconds(ph.PostTasksS))
	}
	b.WriteString("\n")
	if st.LastSuccess != nil && !st.LastSuccess.Equal(*st.EndedAt) {
		fmt.Fprintf(&b, "Dernière sauvegarde complète réussie : %s\n", st.LastSuccess.Local().Format(when))
	}

	if len(st.Jobs) > 0 {
		b.WriteString("\nJobs\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  Job\tRésultat\tEnvoyés\tSupprimés\tIgnorés\tTentatives\tDurée")
		for _, j := range st.Jobs {
			name := j.Name
			if name == "" {
				name = j.ID
			}
			fmt.Fprintf(tw, "  %s\t%s\t%d\t%d\t%d\t%d\t%s\n", name, resultLabel(j.Result), j.Uploaded, j.Deleted, j.Skipped, j.Attempts, report.HumanSeconds(j.DurationS))
		}
		tw.Flush()
		for _, j := range st.Jobs {
			if j.Message != "" {
				name := j.Name
				if name == "" {
					name = j.ID
				}
				fmt.Fprintf(&b, "  %s : %s\n", name, firstLine(j.Message))
			}
		}
	}
	if len(st.Prepares) > 0 {
		b.WriteString("\nPréparations\n")
		for _, p := range st.Prepares {
			fmt.Fprintf(&b, "  %s (%s) : %s, %s", p.ID, p.Type, resultLabel(p.Result), report.HumanSeconds(p.DurationS))
			if len(p.Paused) > 0 {
				fmt.Fprintf(&b, ", %d conteneur(s) gelé(s) %s", len(p.Paused), report.HumanSeconds(p.PauseS))
			}
			if p.Message != "" {
				fmt.Fprintf(&b, " — %s", firstLine(p.Message))
			}
			b.WriteString("\n")
		}
	}
	if len(st.PreTasks) > 0 {
		b.WriteString("\nFermeture des applications\n")
		for _, p := range st.PreTasks {
			fmt.Fprintf(&b, "  %s : %s, %d trouvé(s), %d fermé(s)", p.Process, resultLabel(p.Result), p.Found, p.Closed)
			if p.Graceful > 0 {
				fmt.Fprintf(&b, " (dont %d depuis l'icône)", p.Graceful)
			}
			if p.Postponed > 0 {
				fmt.Fprintf(&b, ", %d report(s) accordé(s)", p.Postponed)
			}
			if p.Message != "" {
				fmt.Fprintf(&b, " — %s", firstLine(p.Message))
			}
			b.WriteString("\n")
		}
	}
	if len(st.Disks) > 0 {
		b.WriteString("\nEspace libre\n")
		for _, d := range st.Disks {
			low := d.Low
			if cfg != nil {
				low = cfg.Notify.DiskFreeWarning.Low(d.FreeBytes, d.TotalBytes)
			}
			fmt.Fprintf(&b, "  %s %s libres sur %s", report.VolumeLabel(d.Path), report.Gigabytes(d.FreeBytes), report.Gigabytes(d.TotalBytes))
			if low {
				b.WriteString("  ← espace disque faible")
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("\n")
	switch {
	case susp.Active(now):
		fmt.Fprintf(&b, "Planification suspendue jusqu'au %s\n", susp.Until.Local().Format("02/01/2006 15:04"))
	case cfg != nil:
		if n := schedtask.Next(cfg.Schedule, now); !n.IsZero() {
			fmt.Fprintf(&b, "Prochaine exécution : %s\n", report.DayTime(n))
		}
	case st.NextRun != nil && st.NextRun.After(now):
		fmt.Fprintf(&b, "Prochaine exécution : %s\n", report.DayTime(*st.NextRun))
	}
	return b.String()
}
