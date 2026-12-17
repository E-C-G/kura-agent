// Package history calcule le bilan d'une période à partir de history.jsonl :
// exécutions prévues et manquées, taux de réussite, plus long trou sans sauvegarde
// réussie, durées, détail par job et par préparation. Séparé de l'affichage pour que
// la commande kura-agent history, l'icône et les évolutions à venir (anomalies,
// Prometheus, certificat de PRA) partagent les mêmes chiffres.
package history

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/E-C-G/kura-agent/internal/schedtask"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Schema : version du format JSON de Report. Un champ n'est jamais retiré.
const Schema = 1

// startTolerance : une exécution partie jusqu'à 5 min avant un déclenchement prévu
// (horloge, démarrage anticipé du planificateur) compte pour lui.
const startTolerance = 5 * time.Minute

// startGrace : un déclenchement de moins de 15 min sans ligne n'est pas encore
// « manqué » (démarrage en retard, exécution en cours).
const startGrace = 15 * time.Minute

// Interval : intervalle de temps [From, To).
type Interval struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

func (i Interval) contains(t time.Time) bool { return !t.Before(i.From) && t.Before(i.To) }

// Options règle le calcul.
type Options struct {
	Now  time.Time
	From time.Time // début demandé de la période ; fin : Now
	// Schedule : planification du poste (configuration) ; nil si illisible, auquel
	// cas ni prévues ni manquées ne sont calculées.
	Schedule *config.Schedule
	// ConfiguredJobs : jobs de la configuration, pour reconnaître une exécution
	// partielle (--job) dans les lignes d'avant le champ partial ; nil si inconnus.
	ConfiguredJobs []string
	// Suspensions : périodes où la planification était suspendue.
	Suspensions []Interval
	// RunningSince : début de l'exécution en cours (status.json), sinon nil.
	RunningSince *time.Time
	Job, Prepare string // filtres (au plus un)
	Failures     bool   // liste : seulement erreurs, garde-fou, avertissements, annulations
	Runs         int    // exécutions listées ; < 0 : toutes
	// LogDir donne le dossier des journaux d'une exécution s'il existe encore.
	LogDir func(runID string) (string, bool)
}

// Report : bilan d'une période.
type Report struct {
	Schema          int            `json:"schema"`
	Host            string         `json:"host,omitempty"`
	Period          Period         `json:"period"`
	Summary         Summary        `json:"summary"`
	Jobs            []JobStats     `json:"jobs"`
	Prepares        []PrepareStats `json:"prepares"`
	Runs            []RunEntry     `json:"runs"`
	UnreadableLines int            `json:"unreadable_lines"`
	Warnings        []string       `json:"warnings,omitempty"`
	// Verifications : tests de restauration de la période (verifications.jsonl) ; nil :
	// aucun test configuré ni enregistré.
	Verifications *Verifications `json:"verifications,omitempty"`
}

// Verifications : tests de restauration (kura-agent verify) d'une période.
type Verifications struct {
	Count      int        `json:"count"`
	Last       *time.Time `json:"last,omitempty"`
	LastResult string     `json:"last_result,omitempty"` // ok | partial | failed | cancelled
	LastLabel  string     `json:"-"`                     // résultat en français
	LastOK     *time.Time `json:"last_ok,omitempty"`
}

// Period : période couverte.
type Period struct {
	From          time.Time `json:"from"`
	To            time.Time `json:"to"`
	RequestedFrom time.Time `json:"requested_from"`
	// AvailableSince : première exécution de l'historique, quand elle est plus récente
	// que le début demandé (période raccourcie).
	AvailableSince *time.Time       `json:"available_since,omitempty"`
	Schedule       *config.Schedule `json:"schedule,omitempty"`
	Job            string           `json:"job,omitempty"`
	Prepare        string           `json:"prepare,omitempty"`
}

// Days : longueur de la période en jours.
func (p Period) Days() float64 { return p.To.Sub(p.From).Hours() / 24 }

// Summary : résumé de la période.
type Summary struct {
	// Planned : exécutions prévues par la planification, heures suspendues retirées ;
	// nil si la planification est inconnue.
	Planned   *int        `json:"planned"`
	Executed  int         `json:"executed"`
	Missed    []time.Time `json:"missed"`
	Suspended int         `json:"suspended"` // déclenchements retirés car suspendus
	OK        int         `json:"ok"`
	Warning   int         `json:"warning"`
	Error     int         `json:"error"`
	Guard     int         `json:"guard"`
	Cancelled int         `json:"cancelled"`
	// SuccessRate : OK et avertissements sur les exécutions prévues (sur les
	// exécutions faites si la planification est inconnue), entre 0 et 1.
	SuccessRate *float64  `json:"success_rate"`
	LongestGap  *Gap      `json:"longest_gap"`
	Duration    Durations `json:"duration"`
}

// Gap : plus long écart entre deux sauvegardes réussies successives, ou entre la
// dernière et maintenant (Ongoing). From nil : aucune réussite connue.
type Gap struct {
	Seconds float64    `json:"seconds"`
	From    *time.Time `json:"from"`
	To      time.Time  `json:"to"`
	Ongoing bool       `json:"ongoing,omitempty"`
}

// Durations : durées des exécutions, en secondes ; nil sans valeur.
type Durations struct {
	MedianS *float64   `json:"median_s"`
	MaxS    *float64   `json:"max_s"`
	MaxAt   *time.Time `json:"max_at,omitempty"`
	LastS   *float64   `json:"last_s"`
}

// JobStats : un job sur la période (exécutions complètes et partielles).
type JobStats struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Runs      int      `json:"runs"`
	OK        int      `json:"ok"`
	Warning   int      `json:"warning"`
	Skipped   int      `json:"skipped"`
	Error     int      `json:"error"`
	Guard     int      `json:"guard"`
	Cancelled int      `json:"cancelled"`
	MedianS   *float64 `json:"median_s"`
	// AvgAttempts : nil si aucune ligne ne donne le nombre de tentatives.
	AvgAttempts    *float64 `json:"avg_attempts"`
	Uploaded       int      `json:"uploaded"`
	Deleted        int      `json:"deleted"`
	UploadedPerDay float64  `json:"uploaded_per_day"`
}

// PrepareStats : une préparation sur la période.
type PrepareStats struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Runs  int    `json:"runs"`
	OK    int    `json:"ok"`
	Error int    `json:"error"` // tout autre résultat
	// Première et dernière taille réussies de la période, écart en pour cent.
	FirstSize *int64     `json:"first_size"`
	FirstAt   *time.Time `json:"first_at,omitempty"`
	LastSize  *int64     `json:"last_size"`
	LastAt    *time.Time `json:"last_at,omitempty"`
	ChangePct *float64   `json:"change_pct"`
}

// RunEntry : une exécution de la liste.
type RunEntry struct {
	RunID     string     `json:"run_id"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	// Result : résultat de l'exécution, ou du job (--job) ou de la préparation (--prepare).
	Result    string   `json:"result"`
	ExitCode  int      `json:"exit_code"`
	DurationS *float64 `json:"duration_s"`
	Partial   bool     `json:"partial,omitempty"`
	Message   string   `json:"message,omitempty"`
	LogDir    string   `json:"log_dir,omitempty"`
	LogPurged bool     `json:"log_purged,omitempty"`
}

// entry : une exécution réelle vue par le filtre.
type entry struct {
	st      *state.Status
	partial bool
	result  string
	// notDue : le job filtré (--job) n'était pas dû à cette exécution (every, days) :
	// ni manquée ni comptée, seulement listée.
	notDue   bool
	duration *float64
	message  string
}

func (e entry) success() bool { return e.result == state.ResultOK || e.result == state.ResultWarning }

// Compute calcule le bilan de la période [opt.From, opt.Now] à partir des exécutions
// de l'historique (dans l'ordre du fichier).
func Compute(runs []state.Status, unreadable int, opt Options) Report {
	rep := Report{Schema: Schema, UnreadableLines: unreadable, Jobs: []JobStats{}, Prepares: []PrepareStats{}, Runs: []RunEntry{}}
	now := opt.Now
	from := opt.From
	rep.Period = Period{From: from, To: now, RequestedFrom: opt.From, Schedule: opt.Schedule, Job: opt.Job, Prepare: opt.Prepare}

	sorted := slices.Clone(runs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartedAt.Before(sorted[j].StartedAt) })
	if len(sorted) > 0 {
		// Période raccourcie si la première exécution connue est postérieure au premier
		// déclenchement prévu (un jour sans planification connue).
		first := sorted[0].StartedAt
		limit := from.Add(24 * time.Hour)
		if opt.Schedule != nil {
			if t := schedtask.Next(*opt.Schedule, from); !t.IsZero() {
				limit = t
			}
		}
		if first.After(limit.Add(startTolerance)) {
			from = first.Add(-startTolerance)
			rep.Period.From = from
			rep.Period.AvailableSince = &first
		}
	}

	// Exécutions réelles de la période, vues par le filtre.
	var real []entry
	for i := range sorted {
		st := &sorted[i]
		if st.DryRun || st.StartedAt.Before(from) || st.StartedAt.After(now) {
			continue
		}
		e := entry{st: st, partial: isPartial(st, opt.ConfiguredJobs), result: st.Result,
			duration: runDuration(st), message: runMessage(st)}
		switch {
		case opt.Job != "":
			j := findJob(st, opt.Job)
			if j == nil {
				continue
			}
			e.result, e.message = j.Result, j.Message
			e.duration = positive(j.DurationS)
			e.notDue = j.Result == state.ResultNotDue
		case opt.Prepare != "":
			p := findPrepare(st, opt.Prepare)
			if p == nil {
				continue
			}
			e.result, e.message = p.Result, p.Message
			e.duration = positive(p.DurationS)
		}
		real = append(real, e)
	}
	// Exécutions qui comptent pour le poste : complètes, ou celles qui ont fait
	// tourner le job ou la préparation filtrés.
	counted := real
	if opt.Job == "" && opt.Prepare == "" {
		counted = nil
		for _, e := range real {
			if !e.partial {
				counted = append(counted, e)
			}
		}
	}

	rep.Summary = summarize(counted, opt, from, now)
	rep.Summary.LongestGap = longestGap(sorted, opt, from, now)
	rep.Summary.Duration = durations(counted)
	if opt.Prepare == "" {
		rep.Jobs = jobStats(real, opt.Job, rep.Period.Days())
	}
	if opt.Job == "" {
		rep.Prepares = prepareStats(real, opt.Prepare)
	}
	rep.Runs = runList(real, opt)
	return rep
}

func summarize(counted []entry, opt Options, from, now time.Time) Summary {
	s := Summary{Missed: []time.Time{}}
	tally := func(e entry) {
		switch e.result {
		case state.ResultOK:
			s.OK++
		case state.ResultWarning, state.ResultSkipped:
			if e.result == state.ResultSkipped && (opt.Job != "" || opt.Prepare != "") {
				s.Error++ // job sauté : rien n'a été envoyé
			} else {
				s.Warning++
			}
		case state.ResultGuard:
			s.Guard++
		case state.ResultCancelled:
			s.Cancelled++
		default:
			s.Error++
		}
	}
	succeeded := 0
	if opt.Schedule == nil {
		var ran []entry
		for _, e := range counted {
			if !e.notDue {
				ran = append(ran, e)
			}
		}
		counted = ran
		for _, e := range counted {
			tally(e)
			if e.success() {
				succeeded++
			}
		}
		s.Executed = len(counted)
		if s.Executed > 0 {
			r := float64(succeeded) / float64(s.Executed)
			s.SuccessRate = &r
		}
		return s
	}

	triggers := Triggers(*opt.Schedule, from, now)
	planned := 0
	for i, t := range triggers {
		end := now.Add(time.Nanosecond)
		if i+1 < len(triggers) {
			end = triggers[i+1]
		}
		slot := Interval{From: t.Add(-startTolerance), To: end.Add(-startTolerance)}
		if i+1 == len(triggers) {
			slot.To = end
		}
		var last *entry
		for k := range counted {
			if slot.contains(counted[k].st.StartedAt) {
				last = &counted[k]
			}
		}
		if last != nil && last.notDue {
			continue // job à fréquence propre pas dû : ni prévu ni manqué
		}
		if last == nil && suspended(t, opt.Suspensions) {
			s.Suspended++
			continue
		}
		if last == nil && (now.Sub(t) < startGrace || (opt.RunningSince != nil && slot.contains(*opt.RunningSince))) {
			continue // pas encore lancée, ou en cours
		}
		planned++
		if last == nil {
			s.Missed = append(s.Missed, t)
			continue
		}
		s.Executed++
		tally(*last)
		if last.success() {
			succeeded++
		}
	}
	s.Planned = &planned
	if planned > 0 {
		r := float64(succeeded) / float64(planned)
		s.SuccessRate = &r
	}
	return s
}

// Triggers renvoie les déclenchements de la planification dans ]from, to].
func Triggers(s config.Schedule, from, to time.Time) []time.Time {
	var out []time.Time
	for t := schedtask.Next(s, from); !t.IsZero() && !t.After(to); t = schedtask.Next(s, t) {
		out = append(out, t)
	}
	return out
}

func suspended(t time.Time, list []Interval) bool {
	for _, i := range list {
		if i.contains(t) {
			return true
		}
	}
	return false
}

// SuspensionIntervals reconstitue les périodes suspendues : journal des suspensions
// (chaque entrée vaut jusqu'à son Until ou jusqu'à l'entrée suivante), suspension en
// cours, et suspended_until noté par les exécutions (lignes d'avant le journal).
func SuspensionIntervals(log []state.Suspension, current *state.Suspension, runs []state.Status) []Interval {
	var out []Interval
	entries := slices.Clone(log)
	if current != nil {
		entries = append(entries, *current)
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].At.Before(entries[j].At) })
	for i, e := range entries {
		end := e.Until
		if i+1 < len(entries) && entries[i+1].At.Before(end) {
			end = entries[i+1].At
		}
		if end.After(e.At) {
			out = append(out, Interval{From: e.At, To: end})
		}
	}
	for _, st := range runs {
		if st.SuspendedUntil != nil && st.EndedAt != nil && st.SuspendedUntil.After(*st.EndedAt) {
			out = append(out, Interval{From: *st.EndedAt, To: *st.SuspendedUntil})
		}
	}
	return out
}

// longestGap : plus grand écart entre deux réussites successives (last_success du
// poste, job_last_success du job, fin d'exécution pour une préparation), ou entre la
// dernière et maintenant. La dernière réussite d'avant la période sert de départ.
func longestGap(sorted []state.Status, opt Options, from, now time.Time) *Gap {
	var times []time.Time
	for i := range sorted {
		st := &sorted[i]
		if st.DryRun {
			continue
		}
		switch {
		case opt.Job != "":
			if t, ok := st.JobLastSuccess[opt.Job]; ok {
				times = append(times, t)
			}
		case opt.Prepare != "":
			if p := findPrepare(st, opt.Prepare); p != nil && p.Result == state.ResultOK && st.EndedAt != nil {
				times = append(times, *st.EndedAt)
			}
		default:
			if st.LastSuccess != nil {
				times = append(times, *st.LastSuccess)
			}
		}
	}
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	times = slices.CompactFunc(times, func(a, b time.Time) bool { return a.Equal(b) })
	var points []time.Time
	for _, t := range times {
		if t.After(now) {
			break
		}
		if !t.After(from) {
			points = []time.Time{t} // dernière réussite avant la période
			continue
		}
		points = append(points, t)
	}
	if len(points) == 0 {
		return &Gap{Seconds: now.Sub(from).Seconds(), To: now, Ongoing: true}
	}
	var best *Gap
	for i := 1; i < len(points); i++ {
		if d := points[i].Sub(points[i-1]); best == nil || d.Seconds() > best.Seconds {
			f := points[i-1]
			best = &Gap{Seconds: d.Seconds(), From: &f, To: points[i]}
		}
	}
	last := points[len(points)-1]
	if d := now.Sub(last); best == nil || d.Seconds() > best.Seconds {
		best = &Gap{Seconds: d.Seconds(), From: &last, To: now, Ongoing: true}
	}
	return best
}

func durations(counted []entry) Durations {
	var d Durations
	var vals []float64
	for _, e := range counted {
		if e.duration == nil {
			continue
		}
		v := *e.duration
		vals = append(vals, v)
		if d.MaxS == nil || v > *d.MaxS {
			at := e.st.StartedAt
			d.MaxS, d.MaxAt = ptr(v), &at
		}
		d.LastS = ptr(v)
	}
	d.MedianS = median(vals)
	return d
}

func jobStats(real []entry, only string, days float64) []JobStats {
	out := []JobStats{}
	index := map[string]int{}
	durs := map[string][]float64{}
	attempts := map[string][]float64{}
	for _, e := range real {
		for _, j := range e.st.Jobs {
			if only != "" && j.ID != only {
				continue
			}
			k, ok := index[j.ID]
			if !ok {
				k = len(out)
				index[j.ID] = k
				out = append(out, JobStats{ID: j.ID})
			}
			js := &out[k]
			js.Name = j.Name
			if j.Result == state.ResultNotDue {
				continue // pas dû : le job n'a pas tourné
			}
			js.Runs++
			switch j.Result {
			case state.ResultOK:
				js.OK++
			case state.ResultWarning:
				js.Warning++
			case state.ResultSkipped:
				js.Skipped++
			case state.ResultGuard:
				js.Guard++
			case state.ResultCancelled:
				js.Cancelled++
			default:
				js.Error++
			}
			js.Uploaded += j.Uploaded
			js.Deleted += j.Deleted
			if j.DurationS > 0 {
				durs[j.ID] = append(durs[j.ID], j.DurationS)
			}
			if j.Attempts > 0 {
				attempts[j.ID] = append(attempts[j.ID], float64(j.Attempts))
			}
		}
	}
	for i := range out {
		js := &out[i]
		js.MedianS = median(durs[js.ID])
		if a := attempts[js.ID]; len(a) > 0 {
			sum := 0.0
			for _, v := range a {
				sum += v
			}
			js.AvgAttempts = ptr(sum / float64(len(a)))
		}
		if days > 0 {
			js.UploadedPerDay = float64(js.Uploaded) / days
		}
	}
	return out
}

func prepareStats(real []entry, only string) []PrepareStats {
	out := []PrepareStats{}
	index := map[string]int{}
	for _, e := range real {
		for _, p := range e.st.Prepares {
			if only != "" && p.ID != only {
				continue
			}
			k, ok := index[p.ID]
			if !ok {
				k = len(out)
				index[p.ID] = k
				out = append(out, PrepareStats{ID: p.ID})
			}
			ps := &out[k]
			ps.Type = p.Type
			ps.Runs++
			if p.Result != state.ResultOK {
				ps.Error++
				continue
			}
			ps.OK++
			if p.Size > 0 {
				size, at := p.Size, e.st.StartedAt
				if ps.FirstSize == nil {
					ps.FirstSize, ps.FirstAt = &size, &at
				}
				ps.LastSize, ps.LastAt = &size, &at
			}
		}
	}
	for i := range out {
		ps := &out[i]
		if ps.FirstSize != nil && *ps.FirstSize > 0 {
			ps.ChangePct = ptr(float64(*ps.LastSize-*ps.FirstSize) / float64(*ps.FirstSize) * 100)
		}
	}
	return out
}

func runList(real []entry, opt Options) []RunEntry {
	out := []RunEntry{}
	for i := len(real) - 1; i >= 0; i-- {
		if opt.Runs >= 0 && len(out) >= opt.Runs {
			break
		}
		e := real[i]
		if opt.Failures && (e.result == state.ResultOK || e.result == state.ResultNotDue || e.result == "") {
			continue
		}
		r := RunEntry{RunID: e.st.RunID, StartedAt: e.st.StartedAt, EndedAt: e.st.EndedAt, Result: e.result,
			ExitCode: e.st.ExitCode, DurationS: e.duration, Partial: e.partial, Message: e.message}
		if opt.LogDir != nil && r.RunID != "" {
			if dir, ok := opt.LogDir(r.RunID); ok {
				r.LogDir = dir
			} else {
				r.LogPurged = true
			}
		}
		out = append(out, r)
	}
	return out
}

// isPartial : exécution lancée avec --job. Les lignes d'avant le champ partial le
// déduisent de la configuration : moins de jobs que configurés, tous connus, sans
// annulation (qui arrête aussi la liste des jobs).
func isPartial(st *state.Status, configured []string) bool {
	if st.Partial {
		return true
	}
	if configured == nil || len(st.Jobs) == 0 || len(st.Jobs) >= len(configured) || st.Result == state.ResultCancelled {
		return false
	}
	for _, j := range st.Jobs {
		if !slices.Contains(configured, j.ID) {
			return false
		}
	}
	return true
}

func runDuration(st *state.Status) *float64 {
	if st.DurationS > 0 {
		return ptr(st.DurationS)
	}
	if st.EndedAt != nil {
		if d := st.EndedAt.Sub(st.StartedAt).Seconds(); d > 0 {
			return ptr(d)
		}
	}
	return nil
}

// runMessage : message de l'exécution, sinon celui du premier job ou de la première
// préparation qui n'est pas OK, préfixé de son identifiant.
func runMessage(st *state.Status) string {
	if st.Message != "" {
		return st.Message
	}
	for _, p := range st.Prepares {
		if p.Result != state.ResultOK && p.Message != "" {
			return p.ID + " : " + p.Message
		}
	}
	for _, j := range st.Jobs {
		if j.Result != state.ResultOK && j.Result != state.ResultNotDue && j.Message != "" {
			return j.ID + " : " + j.Message
		}
	}
	return ""
}

func findJob(st *state.Status, id string) *state.JobStatus {
	for i := range st.Jobs {
		if st.Jobs[i].ID == id {
			return &st.Jobs[i]
		}
	}
	return nil
}

func findPrepare(st *state.Status, id string) *state.PrepareStatus {
	for i := range st.Prepares {
		if st.Prepares[i].ID == id {
			return &st.Prepares[i]
		}
	}
	return nil
}

// Names renvoie les jobs et préparations présents dans l'historique, pour refuser un
// filtre inconnu avec la liste des noms connus.
func Names(runs []state.Status) (jobs, prepares []string) {
	for _, st := range runs {
		for _, j := range st.Jobs {
			if !slices.Contains(jobs, j.ID) {
				jobs = append(jobs, j.ID)
			}
		}
		for _, p := range st.Prepares {
			if !slices.Contains(prepares, p.ID) {
				prepares = append(prepares, p.ID)
			}
		}
	}
	sort.Strings(jobs)
	sort.Strings(prepares)
	return jobs, prepares
}

func median(v []float64) *float64 {
	if len(v) == 0 {
		return nil
	}
	s := slices.Clone(v)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return ptr(s[n/2])
	}
	return ptr((s[n/2-1] + s[n/2]) / 2)
}

func positive(v float64) *float64 {
	if v > 0 && !math.IsNaN(v) {
		return ptr(v)
	}
	return nil
}

func ptr[T any](v T) *T { return &v }
