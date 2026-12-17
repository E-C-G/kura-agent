package runner

import (
	"fmt"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Jobs à fréquence propre (every, days) : une exécution complète ne lance que les jobs
// dus ; les autres figurent au bilan en not_due, avec leur prochaine date. Un job pas dû
// reste « à jour » tant que son dernier passage a réussi et qu'il n'est pas en retard
// (config.LateThreshold) ; sinon l'exécution le signale et la réussite globale n'avance pas.

const dateFmt = "02/01/2006"

// dueJobs renvoie les jobs à lancer. Avec filter, les jobs pas dus sont retirés et
// notés dans r.st.Jobs (not_due) ; sans (--job, --all), tous sont lancés.
func (r *run) dueJobs(jobs []config.Job, filter bool, now time.Time) []config.Job {
	r.behind = map[string]bool{}
	if !filter {
		return jobs
	}
	var out []config.Job
	for _, j := range jobs {
		var last *time.Time
		if t, ok := r.st.JobLastSuccess[j.ID]; ok {
			last = &t
		}
		if !j.HasFrequency() || config.JobDue(j, last, now) {
			out = append(out, j)
			continue
		}
		next := config.NextDue(j, last, now)
		msg := "pas dû : jamais réussi"
		if last != nil {
			msg = "pas dû : dernière réussite le " + last.Local().Format(dateFmt)
		}
		msg += ", prochain passage possible le " + next.Local().Format(dateFmt)
		if why := r.notUpToDate(j, now); why != "" {
			r.behind[j.ID] = true
			msg += " — pas à jour : " + why
		}
		r.st.Jobs = append(r.st.Jobs, state.JobStatus{ID: j.ID, Name: j.Name, Result: state.ResultNotDue, Message: msg, NextDue: &next})
	}
	return out
}

// notUpToDate dit pourquoi un job pas dû n'est pas à jour ("" s'il l'est) : dernier
// passage en échec, ou aucune réussite depuis plus que son seuil de retard (compté
// depuis sa première apparition s'il n'a jamais réussi).
func (r *run) notUpToDate(j config.Job, now time.Time) string {
	switch res := r.st.JobLastResult[j.ID]; res {
	case "", state.ResultOK, state.ResultWarning:
	default:
		return fmt.Sprintf("dernier passage en %s", res)
	}
	limit := config.LateThreshold(j)
	if limit <= 0 {
		return ""
	}
	ref, ok := r.st.JobLastSuccess[j.ID]
	what := "aucune réussite depuis le "
	if !ok {
		if ref, ok = r.st.JobSince[j.ID]; !ok {
			return "" // première exécution qui voit ce job : rien à reprocher
		}
		what = "jamais réussi depuis sa mise en place le "
	}
	if now.Sub(ref) <= limit {
		return ""
	}
	return fmt.Sprintf("en retard, %s%s (seuil %s)", what, ref.Local().Format(dateFmt), formatDays(limit))
}

// noteJobSince note la première exécution où chaque job configuré figure, et oublie
// les jobs retirés de la configuration.
func (r *run) noteJobSince(now time.Time) {
	known := map[string]bool{}
	for _, j := range r.cfg.Jobs {
		known[j.ID] = true
		if _, ok := r.st.JobSince[j.ID]; !ok {
			if r.st.JobSince == nil {
				r.st.JobSince = map[string]time.Time{}
			}
			r.st.JobSince[j.ID] = now
		}
	}
	for id := range r.st.JobSince {
		if !known[id] {
			delete(r.st.JobSince, id)
		}
	}
}

func formatDays(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d jours", d/(24*time.Hour))
	}
	return d.String()
}

func joinMessages(a, b string) string {
	if a == "" {
		return b
	}
	return a + " ; " + b
}
