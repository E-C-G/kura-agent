package config

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Fréquence propre à un job (every, days) et filtre positif (include).
//
// La tâche planifiée reste unique : à chaque exécution, le runner demande à JobDue si
// chaque job est dû ; un job pas dû ne tourne pas ce soir-là, sans être ni sauté ni en
// échec. Le calcul ne dépend que de la dernière réussite du job et de l'horloge, pour
// que kura-ctl puisse aussi afficher la prochaine sauvegarde (NextDue).

const (
	minEvery = time.Hour
	// maxEvery : au-delà de 90 jours, plus aucune version ne resterait dans le bucket
	// entre deux passages (le versioning garde chaque version 90 jours).
	maxEvery = 90 * 24 * time.Hour
	// daysOnlyLate : seuil de retard d'un job avec days sans every. En 8 jours, chaque
	// jour de la semaine a eu lieu au moins une fois.
	daysOnlyLate = 8 * 24 * time.Hour
)

var weekdayNames = [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// HasFrequency dit si le job a une fréquence propre (every ou days).
func (j Job) HasFrequency() bool { return j.Every.Duration > 0 || len(j.Days) > 0 }

// JobDue dit si le job doit tourner à l'instant now (heure locale de la machine),
// sachant sa dernière réussite (nil : jamais réussi).
//
// Les deux conditions doivent être remplies :
//   - days absent, ou le jour de now y figure ;
//   - every absent, ou jamais réussi, ou dernière réussite assez ancienne. Un every
//     multiple de 24 h se compte en dates locales : réussi samedi 22:47 avec every: 7d,
//     le job est dû dès le samedi suivant, quelle que soit l'heure (sinon il glisserait
//     d'un jour à chaque passage). Un every plus court se compte en durée, avec une
//     tolérance de 10 %.
func JobDue(j Job, last *time.Time, now time.Time) bool {
	return dayAllowed(j, now) && intervalElapsed(j, last, now)
}

// NextDue renvoie le début du prochain jour (ou, pour un every de moins de 24 h,
// l'instant) où le job sera dû. Renvoie now si le job est déjà dû.
func NextDue(j Job, last *time.Time, now time.Time) time.Time {
	if JobDue(j, last, now) {
		return now
	}
	every := j.Every.Duration
	if every > 0 && every%(24*time.Hour) != 0 && last != nil {
		t := last.Add(every - every/10)
		if t.Before(now) {
			t = now
		}
		for i := 0; i < 8 && !dayAllowed(j, t); i++ {
			t = startOfDay(t).AddDate(0, 0, 1)
		}
		return t
	}
	day := startOfDay(now)
	for i := 1; i <= 400; i++ {
		d := day.AddDate(0, 0, i)
		if JobDue(j, last, d) {
			return d
		}
	}
	return day.AddDate(0, 0, 400)
}

// LateThreshold : durée sans réussite au-delà de laquelle un job à fréquence propre est
// en retard (2 × every, ou 8 jours pour days seul) ; 0 pour un job sans fréquence propre,
// couvert par tray.late_after et la règle de réussite globale.
func LateThreshold(j Job) time.Duration {
	switch {
	case j.Every.Duration > 0:
		return 2 * j.Every.Duration
	case len(j.Days) > 0:
		return daysOnlyLate
	}
	return 0
}

func dayAllowed(j Job, t time.Time) bool {
	return len(j.Days) == 0 || slices.Contains(j.Days, weekdayNames[t.Weekday()])
}

func intervalElapsed(j Job, last *time.Time, now time.Time) bool {
	every := j.Every.Duration
	if every <= 0 || last == nil {
		return true
	}
	if every%(24*time.Hour) == 0 {
		return calendarDays(*last, now) >= int(every/(24*time.Hour))
	}
	return now.Sub(*last) >= every-every/10
}

// calendarDays compte les changements de date locale entre a et b (heure d'été comprise).
func calendarDays(a, b time.Time) int {
	da, db := startOfDay(a.In(b.Location())), startOfDay(b)
	return int(math.Round(db.Sub(da).Hours() / 24))
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// scheduleStep : durée minimale entre deux exécutions de la tâche planifiée.
func scheduleStep(s Schedule) time.Duration {
	switch s.Type {
	case "hourly":
		return time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// validateFrequency vérifie include, every et days d'un job.
func (c *Config) validateFrequency(f string, j Job, add func(field, format string, a ...any)) {
	if j.Include != nil {
		if len(j.Include) == 0 {
			add(f+".include", "liste vide : aucun fichier ne serait pris (retirer la clé pour tout prendre)")
		}
		for i, p := range j.Include {
			if strings.TrimSpace(p) == "" {
				add(fmt.Sprintf("%s.include[%d]", f, i), "motif vide")
			}
		}
		if j.Prepare != "" {
			add(f+".include", "sans objet pour une source ${STAGING:%s}, qui ne contient que le fichier produit par l'agent", j.Prepare)
		}
	}
	if e := j.Every.Duration; e != 0 {
		step := scheduleStep(c.Schedule)
		switch {
		case e < minEvery || e > maxEvery:
			add(f+".every", "entre 1h et 90d attendu, reçu %s", formatDuration(e))
		case e < step:
			add(f+".every", "%s est plus court que la planification %s (%s) : sans effet", formatDuration(e), c.Schedule.Type, formatDuration(step))
		}
	}
	for i, d := range j.Days {
		switch {
		case !validDays[d]:
			add(fmt.Sprintf("%s.days[%d]", f, i), "jour %q inconnu (mon, tue, wed, thu, fri, sat, sun)", d)
		case len(c.Schedule.Days) > 0 && !slices.Contains(c.Schedule.Days, d):
			add(fmt.Sprintf("%s.days[%d]", f, i), "%q absent de schedule.days : le job ne tournerait jamais ce jour-là", d)
		}
	}
}

// frequencyWarnings : fichiers envoyés deux fois par deux jobs sur la même source, l'un
// avec include, l'autre sans exclure ces motifs.
func (c *Config) frequencyWarnings() []string {
	var out []string
	for _, a := range c.Jobs {
		if len(a.Include) == 0 || a.Prepare != "" {
			continue
		}
		for _, b := range c.Jobs {
			if b.ID == a.ID || b.Prepare != "" || !sameSource(a.Source, b.Source) {
				continue
			}
			var missing []string
			for _, p := range a.Include {
				if !slices.Contains(b.Exclude, p) && (len(b.Include) == 0 || slices.Contains(b.Include, p)) {
					missing = append(missing, p)
				}
			}
			if len(missing) > 0 {
				out = append(out, fmt.Sprintf("jobs %s et %s : même source, les fichiers %s partent deux fois (ajouter exclude: [%s] à %s)",
					a.ID, b.ID, strings.Join(missing, ", "), quoteList(missing), b.ID))
			}
		}
	}
	return out
}

func sameSource(a, b string) bool {
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, `\`, "/"), "/") }
	return strings.EqualFold(norm(a), norm(b))
}

func quoteList(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(q, ", ")
}

// formatDuration écrit une durée en jours quand elle en compte un nombre entier (7d).
func formatDuration(d time.Duration) string {
	switch {
	case d > 0 && d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d > 0 && d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d > 0 && d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}
