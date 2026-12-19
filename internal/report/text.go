package report

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/E-C-G/kura-agent/internal/state"
)

// Text est le corps de fin envoyé à healthchecks (journal du check, limit octets au
// plus) : lignes de tête (version, machine, durées, prochaine exécution), puis le
// résumé de Summary. Trop long, il perd d'abord le détail des préparations, puis
// celui des pré-tâches, puis les messages des jobs ; jamais les lignes de tête ni le
// résultat d'un job.
func Text(st state.Status, o Options, limit int) string {
	head := headLines(st, o)
	first, msg, pre, prep, jobs := summaryParts(st)

	build := func(pre, prep []string, jobs []string) string {
		var b strings.Builder
		for _, l := range head {
			b.WriteString(l + "\n")
		}
		b.WriteString(first)
		b.WriteString(msg)
		for _, l := range pre {
			b.WriteString(l)
		}
		for _, l := range prep {
			b.WriteString(l)
		}
		for _, l := range jobs {
			b.WriteString(l)
		}
		return b.String()
	}
	out := build(pre, prep, jobs)
	if len(out) <= limit {
		return out
	}
	if len(prep) > 0 {
		prep = []string{fmt.Sprintf("%d préparation(s) non détaillée(s) (bilan trop long)\n", len(prep))}
		if out = build(pre, prep, jobs); len(out) <= limit {
			return out
		}
	}
	if len(pre) > 0 {
		pre = []string{fmt.Sprintf("%d pré-tâche(s) non détaillée(s) (bilan trop long)\n", len(pre))}
		if out = build(pre, prep, jobs); len(out) <= limit {
			return out
		}
	}
	short := make([]string, len(st.Jobs))
	for i, j := range st.Jobs {
		short[i] = jobLine(j, false)
	}
	return cut(build(pre, prep, short), limit)
}

// cut coupe s à limit octets au plus, sans couper un caractère.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// headLines : version et machine ; durée et phases, prochaine exécution.
func headLines(st state.Status, o Options) []string {
	version := o.Version
	if version == "" {
		version = "dev"
	}
	l1 := "kura-agent " + version
	if o.Host != "" {
		l1 += " sur " + o.Host
	}
	lines := []string{l1}

	var parts []string
	if st.DurationS > 0 || st.Phases != nil {
		d := "Durée " + HumanSeconds(st.DurationS)
		if ph := st.Phases; ph != nil {
			var p []string
			for _, x := range []struct {
				name string
				s    float64
			}{{"pré-tâches", ph.PreTasksS}, {"préparations", ph.PrepareS}, {"jobs", ph.JobsS}, {"post-tâches", ph.PostTasksS}} {
				if x.s >= 1 {
					p = append(p, x.name+" "+roundMinutes(x.s))
				}
			}
			if len(p) > 0 {
				d += " (" + strings.Join(p, ", ") + ")"
			}
		}
		parts = append(parts, d)
	}
	if st.SuspendedUntil != nil {
		parts = append(parts, "planification suspendue jusqu'au "+DayTime(*st.SuspendedUntil))
	}
	if st.NextRun != nil {
		parts = append(parts, "prochaine exécution "+DayTime(*st.NextRun))
	}
	if len(parts) > 0 {
		lines = append(lines, strings.Join(parts, " ; "))
	}
	return lines
}

var frenchDays = [...]string{"dim.", "lun.", "mar.", "mer.", "jeu.", "ven.", "sam."}

// DayTime : « dim. 20/12 22:30 », à l'heure de la machine.
func DayTime(t time.Time) string {
	t = t.Local()
	return frenchDays[t.Weekday()] + " " + t.Format("02/01 15:04")
}

// HumanSeconds écrit une durée en secondes : « 17 min 13 s », « 1 h 02 min 05 s », « 41 s ».
func HumanSeconds(s float64) string {
	n := int64(math.Round(s))
	h, m, sec := n/3600, n/60%60, n%60
	switch {
	case h > 0:
		return fmt.Sprintf("%d h %02d min %02d s", h, m, sec)
	case m > 0:
		return fmt.Sprintf("%d min %d s", m, sec)
	default:
		return fmt.Sprintf("%d s", sec)
	}
}

// roundMinutes : durée d'une phase, à la minute près au-delà d'une minute.
func roundMinutes(s float64) string {
	if s < 60 {
		return fmt.Sprintf("%.0f s", math.Round(s))
	}
	m := int64(math.Round(s / 60))
	if m >= 60 {
		return fmt.Sprintf("%d h %02d min", m/60, m%60)
	}
	return fmt.Sprintf("%d min", m)
}

func plural(n int, one, many string) string {
	if n <= 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// summaryParts découpe le résumé : première ligne, message, pré-tâches,
// préparations, jobs (chaque ligne terminée par \n).
func summaryParts(st state.Status) (first, msg string, pre, prep, jobs []string) {
	first = fmt.Sprintf("kura-agent %s : %s (code %d)\n", st.RunID, st.Result, st.ExitCode)
	if st.Message != "" {
		msg = st.Message + "\n"
	}
	for _, p := range st.PreTasks {
		l := fmt.Sprintf("pré-tâche %s : %s, %d trouvé(s), %d arrêté(s)", p.Process, p.Result, p.Found, p.Closed)
		if p.Graceful > 0 {
			l += fmt.Sprintf(", %d fermé(s) depuis l'icône", p.Graceful)
		}
		if p.Postponed > 0 {
			l += fmt.Sprintf(", %s", plural(p.Postponed, "report accordé", "reports accordés"))
		}
		if p.Message != "" {
			l += " — " + p.Message
		}
		pre = append(pre, l+"\n")
	}
	for _, p := range st.Prepares {
		l := fmt.Sprintf("préparation %s (%s) : %s, %d fichier(s), %d octet(s), %s", p.ID, p.Type, p.Result, p.Files, p.Size, HumanSeconds(p.DurationS))
		if len(p.Paused) > 0 || p.PauseS > 0 {
			l += fmt.Sprintf(", %d conteneur(s) gelé(s) %s", len(p.Paused), HumanSeconds(p.PauseS))
		}
		if p.Message != "" {
			l += " — " + p.Message
		}
		prep = append(prep, l+"\n")
	}
	for _, j := range st.Jobs {
		jobs = append(jobs, jobLine(j, true))
	}
	return
}

func jobLine(j state.JobStatus, withMessage bool) string {
	l := fmt.Sprintf("job %s : %s, %d envoi(s), %d suppression(s)", j.ID, j.Result, j.Uploaded, j.Deleted)
	if j.Skipped > 0 {
		l += fmt.Sprintf(", %d ignoré(s)", j.Skipped)
	}
	if j.Locked > 0 {
		l += fmt.Sprintf(", %d verrouillé(s)", j.Locked)
	}
	if j.Attempts > 0 {
		l += ", " + plural(j.Attempts, "tentative", "tentatives")
	}
	l += ", " + HumanSeconds(j.DurationS)
	if withMessage && j.Message != "" {
		l += " — " + j.Message
	}
	return l + "\n"
}
