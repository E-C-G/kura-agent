package confedit

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/schedtask"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Weakenings liste ce qu'une nouvelle configuration retire de la protection
// (EVO-31) : bilan retiré ou changé, job retiré ou source changée, exclusions
// ajoutées, delete posé, garde-fou relâché, filtre include, every ou days
// restreints, planification moins fréquente,
// préparation retirée, test de restauration retiré ; et ce qui étend ce que
// l'agent lance : préparation ajoutée, gel docker, pre_tasks/post_tasks, outils. Vide : rien d'affaibli (ou
// ancienne configuration inconnue).
func Weakenings(old, cur *config.Config) []string {
	if old == nil || cur == nil {
		return nil
	}
	var out []string
	add := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }

	switch {
	case old.Notify.Report != nil && cur.Notify.Report == nil:
		add("destination du bilan (notify.report) retirée")
	case ReportChanged(old, cur):
		add("destination du bilan (notify.report) changée")
	}

	jobs := map[string]config.Job{}
	for _, j := range cur.Jobs {
		jobs[j.ID] = j
	}
	for _, o := range old.Jobs {
		n, ok := jobs[o.ID]
		if !ok {
			add("job %s retiré", o.ID)
			continue
		}
		if o.Source != n.Source {
			add("source du job %s changée (%s → %s)", o.ID, o.Source, n.Source)
		}
		if extra := newItems(o.Exclude, n.Exclude); len(extra) > 0 {
			add("exclusions ajoutées au job %s (%s)", o.ID, strings.Join(extra, ", "))
		}
		if n.Delete && !o.Delete {
			add("delete: true posé sur le job %s", o.ID)
		}
		if g := guardLoosened(o.Guard, n.Guard); g != "" {
			add("garde-fou du job %s relâché (%s)", o.ID, g)
		}
		// Fréquence et filtre par job (EVO-01) : un filtre include posé ou élargi à moins
		// de fichiers, un intervalle every plus long, moins de jours permis.
		switch {
		case len(o.Include) == 0 && len(n.Include) > 0:
			add("filtre include posé sur le job %s (%s)", o.ID, strings.Join(n.Include, ", "))
		case len(o.Include) > 0 && len(n.Include) > 0:
			if gone := newItems(n.Include, o.Include); len(gone) > 0 {
				add("motifs include retirés du job %s (%s)", o.ID, strings.Join(gone, ", "))
			}
		}
		if n.Every.Duration > o.Every.Duration {
			from := "chaque exécution"
			if o.Every.Duration > 0 {
				from = shortDur(o.Every.Duration)
			}
			add("job %s moins fréquent (every : %s → %s)", o.ID, from, shortDur(n.Every.Duration))
		}
		if gone := fewerDays(o.Days, n.Days); len(gone) > 0 {
			add("job %s privé de jours (%s)", o.ID, strings.Join(gone, ", "))
		}
	}

	if a, b := runsIn(old.Schedule), runsIn(cur.Schedule); b < a {
		add("planification moins fréquente (%d → %d exécutions sur 14 jours)", a, b)
	}

	preps := map[string]bool{}
	for _, p := range cur.Prepare {
		preps[p.ID] = true
	}
	for _, p := range old.Prepare {
		if !preps[p.ID] {
			add("préparation %s (%s) retirée", p.ID, p.Type)
		}
	}

	// Ce qui étend ce que l'agent lance ou touche sur le poste : une préparation
	// ajoutée, un gel de conteneurs (le service rejoint le groupe docker), une tâche
	// avant ou après la sauvegarde, un outil changé. Signalé en alerte : un tel
	// changement doit être voulu.
	oldPreps := map[string]config.Prepare{}
	for _, p := range old.Prepare {
		oldPreps[p.ID] = p
	}
	for _, p := range cur.Prepare {
		o, ok := oldPreps[p.ID]
		switch {
		case !ok:
			add("préparation %s (%s) ajoutée", p.ID, p.Type)
		case o.Type != p.Type:
			add("préparation %s changée de type (%s → %s)", p.ID, o.Type, p.Type)
		}
		if p.Type == config.PrepareDocker && p.Paused() && (!ok || o.Type != config.PrepareDocker || !o.Paused()) {
			add("préparation %s : gel des conteneurs (le service rejoint le groupe docker)", p.ID)
		}
		if ok && p.Type == config.PrepareSystem && o.Type == config.PrepareSystem {
			was, _ := o.SystemPaths()
			now, _ := p.SystemPaths()
			if gone := newItems(now, was); len(gone) > 0 {
				add("dossiers retirés de la préparation %s (%s)", p.ID, strings.Join(gone, ", "))
			}
			if gone := newItems(p.Manifest, o.Manifest); len(gone) > 0 {
				add("droits de dossiers retirés de la préparation %s (%s)", p.ID, strings.Join(gone, ", "))
			}
			if extra := newItems(o.Exclude, p.Exclude); len(extra) > 0 {
				add("exclusions ajoutées à la préparation %s (%s)", p.ID, strings.Join(extra, ", "))
			}
		}
	}
	if !reflect.DeepEqual(old.PreTasks, cur.PreTasks) {
		add("tâches avant la sauvegarde (pre_tasks) changées")
	}
	if !reflect.DeepEqual(old.PostTasks, cur.PostTasks) {
		add("tâches après la sauvegarde (post_tasks) changées")
	}
	for _, t := range toolChanges(old.Tools, cur.Tools) {
		add("outil %s changé", t)
	}

	if verifyOn(old) && !verifyOn(cur) {
		add("test de restauration (verify) retiré")
	}
	return out
}

// ReportChanged : la destination du bilan a changé (type, adresse, jeton), ou a été
// retirée. L'alerte part alors aussi sur l'ancienne destination.
func ReportChanged(old, cur *config.Config) bool {
	if old == nil || cur == nil || old.Notify.Report == nil {
		return false
	}
	if cur.Notify.Report == nil {
		return true
	}
	o, n := *old.Notify.Report, *cur.Notify.Report
	return o.Type != n.Type || o.URL != n.URL || o.Token != n.Token
}

// newItems : éléments de b absents de a.
// shortDur : 7d, 12h ou 90m, comme dans la configuration.
func shortDur(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return d.String()
}

// fewerDays : jours permis par old et plus par cur (une liste vide permet tous les jours).
func fewerDays(old, cur []string) []string {
	if len(cur) == 0 {
		return nil
	}
	if len(old) == 0 {
		old = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	}
	return newItems(cur, old)
}

func newItems(a, b []string) []string {
	seen := map[string]bool{}
	for _, s := range a {
		seen[s] = true
	}
	var out []string
	for _, s := range b {
		if !seen[s] {
			out = append(out, s)
		}
	}
	return out
}

// guardLoosened décrit le relâchement du garde-fou, ou "". Un plafond à 0 veut
// dire « pas de plafond » : passer d'une valeur à 0 relâche.
func guardLoosened(o, n *config.Guard) string {
	if o == nil {
		return ""
	}
	if n == nil {
		return "retiré"
	}
	var parts []string
	if n.MinSourceFiles < o.MinSourceFiles {
		parts = append(parts, fmt.Sprintf("min_source_files %d → %d", o.MinSourceFiles, n.MinSourceFiles))
	}
	if looser(float64(o.MaxDeletes), float64(n.MaxDeletes)) {
		parts = append(parts, fmt.Sprintf("max_deletes %d → %d", o.MaxDeletes, n.MaxDeletes))
	}
	if looser(o.MaxDeleteRatio, n.MaxDeleteRatio) {
		parts = append(parts, fmt.Sprintf("max_delete_ratio %g → %g", o.MaxDeleteRatio, n.MaxDeleteRatio))
	}
	return strings.Join(parts, ", ")
}

// looser : le plafond n est plus large que o (0 : sans plafond).
func looser(o, n float64) bool {
	switch {
	case o == 0:
		return false
	case n == 0:
		return true
	}
	return n > o
}

// weakeningRef : date fixe de comparaison des planifications (un lundi), pour que
// le résultat ne dépende pas du jour où la modification est faite.
var weakeningRef = time.Date(2026, 1, 5, 0, 0, 0, 0, time.Local)

// runsIn compte les déclenchements de la planification sur 14 jours.
func runsIn(s config.Schedule) int {
	end := weakeningRef.AddDate(0, 0, 14)
	n := 0
	for c := schedtask.Next(s, weakeningRef); !c.IsZero() && c.Before(end); c = schedtask.Next(s, c) {
		n++
	}
	return n
}

// toolChanges : noms (tels qu'écrits dans tools) des outils dont le chemin a changé
// ou qui ont été ajoutés.
func toolChanges(o, n config.Tools) []string {
	var out []string
	for _, t := range []struct{ name, o, n string }{
		{"pg_dump", o.PgDump, n.PgDump}, {"mysqldump", o.MySQLDump, n.MySQLDump},
		{"sqlcmd", o.SQLCmd, n.SQLCmd}, {"zip", o.Zip, n.Zip}, {"gpg", o.GPG, n.GPG},
	} {
		if t.n != "" && t.n != t.o {
			out = append(out, t.name)
		}
	}
	return out
}

// verifyOn : un test de restauration est planifié.
func verifyOn(c *config.Config) bool {
	return c.Verify != nil && !c.Verify.Every.Off
}
