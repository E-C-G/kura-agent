package history

import (
	"math"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

var daily = config.Schedule{Type: "daily", Time: "22:30", RunIfMissed: true}

func at(month time.Month, day, h, m int) time.Time {
	return time.Date(2026, month, day, h, m, 0, 0, time.Local)
}

// fakeRun : une exécution complète des jobs data et outlook, avec deux préparations.
func fakeRun(start time.Time, dur time.Duration, outlook string) state.Status {
	end := start.Add(dur)
	overall := state.Worst(outlook)
	st := state.Status{
		State: "idle", RunID: start.Format("2006-01-02_1504"), Result: overall, StartedAt: start, EndedAt: &end,
		ExitCode:  map[string]int{state.ResultOK: 0, state.ResultWarning: 1, state.ResultError: 2}[overall],
		DurationS: dur.Seconds(),
		Jobs: []state.JobStatus{
			{ID: "data", Name: "Données", Result: state.ResultOK, Uploaded: 214, Attempts: 1, DurationS: 12 * 60},
			{ID: "outlook", Name: "Outlook", Result: outlook, Uploaded: 2, Attempts: 1, DurationS: 4 * 60},
		},
		Prepares: []state.PrepareStatus{
			{ID: "compta-db", Type: "db_export", Result: state.ResultOK, Size: 48_100_000, DurationS: 30},
		},
	}
	if outlook == state.ResultWarning {
		st.Jobs[1].Message = "1 fichier ignoré"
	}
	if outlook == state.ResultError {
		st.Jobs[1].Message = "aws : code 2"
		st.Jobs[1].Attempts = 3
	}
	return st
}

// month30 : 30 jours de sauvegardes quotidiennes à 22:30 (du 20/11 au 19/12), une
// exécution manquée (07/12), une erreur (15/12), deux avertissements (10/12 et 17/12),
// un rattrapage (03/12, lancé le 04/12 à 08:10), une exécution partielle et une
// simulation qui ne comptent pas.
func month30() []state.Status {
	var runs []state.Status
	var last *time.Time
	size := int64(48_100_000)
	for d := at(11, 20, 22, 30); !d.After(at(12, 19, 22, 30)); d = d.AddDate(0, 0, 1) {
		start, dur, outlook := d.Add(30*time.Second), 17*time.Minute, state.ResultOK
		switch d.Format("01-02") {
		case "12-07":
			continue // poste éteint
		case "12-03":
			start = at(12, 4, 8, 10) // rattrapage au démarrage
		case "12-15":
			outlook = state.ResultError
		case "12-10", "12-17":
			outlook = state.ResultWarning
		case "12-08":
			dur = 70 * time.Minute
		}
		st := fakeRun(start, dur, outlook)
		size += 150_000
		st.Prepares[0].Size = size
		if st.Result != state.ResultError {
			end := *st.EndedAt
			last = &end
			st.JobLastSuccess = map[string]time.Time{"data": end, "outlook": end}
		} else {
			st.JobLastSuccess = map[string]time.Time{"data": *st.EndedAt, "outlook": *last}
		}
		st.LastSuccess = last
		runs = append(runs, st)
		if d.Format("01-02") == "12-11" {
			p := fakeRun(at(12, 12, 10, 0), 5*time.Minute, state.ResultOK)
			p.Partial, p.Result, p.Jobs = true, state.ResultError, p.Jobs[:1]
			p.Jobs[0].Result = state.ResultError
			p.LastSuccess = last
			runs = append(runs, p)
			s := fakeRun(at(12, 12, 14, 0), time.Minute, state.ResultError)
			s.DryRun = true
			runs = append(runs, s)
		}
	}
	return runs
}

func baseOptions() Options {
	now := at(12, 19, 23, 0)
	s := daily
	return Options{Now: now, From: now.AddDate(0, 0, -30), Schedule: &s, ConfiguredJobs: []string{"data", "outlook"}, Runs: 10}
}

func TestMonthSummary(t *testing.T) {
	rep := Compute(month30(), 0, baseOptions())
	s := rep.Summary
	if s.Planned == nil || *s.Planned != 30 || s.Executed != 29 {
		t.Fatalf("29 sur 30 attendu : %+v", s)
	}
	if len(s.Missed) != 1 || !s.Missed[0].Equal(at(12, 7, 22, 30)) {
		t.Errorf("manquée : %v", s.Missed)
	}
	if s.OK != 26 || s.Warning != 2 || s.Error != 1 || s.Guard != 0 {
		t.Errorf("résultats : %d OK, %d avert., %d erreurs, %d garde-fou", s.OK, s.Warning, s.Error, s.Guard)
	}
	if s.SuccessRate == nil || math.Round(*s.SuccessRate*100) != 93 {
		t.Errorf("réussite 93 %% attendue : %v", s.SuccessRate)
	}
	g := s.LongestGap
	wantFrom, wantTo := at(12, 6, 22, 47).Add(30*time.Second), at(12, 8, 23, 40).Add(30*time.Second)
	if g == nil || g.Ongoing || g.From == nil || !g.From.Equal(wantFrom) || !g.To.Equal(wantTo) {
		t.Errorf("plus long trou du 06/12 22:47 au 08/12 23:40 attendu : %+v", g)
	}
	d := s.Duration
	if d.MedianS == nil || *d.MedianS != 17*60 || *d.MaxS != 70*60 || !d.MaxAt.Equal(at(12, 8, 22, 30).Add(30*time.Second)) || *d.LastS != 17*60 {
		t.Errorf("durées : %+v", d)
	}
	if len(rep.Jobs) != 2 || rep.Jobs[1].ID != "outlook" || rep.Jobs[1].Error != 1 || rep.Jobs[1].Warning != 2 || rep.Jobs[1].OK != 26 {
		t.Errorf("jobs : %+v", rep.Jobs)
	}
	// data : 29 complètes + 1 partielle en erreur.
	if j := rep.Jobs[0]; j.Runs != 30 || j.Error != 1 || *j.AvgAttempts != 1 || math.Abs(j.UploadedPerDay-214) > 1e-9 {
		t.Errorf("job data : %+v", j)
	}
	if p := rep.Prepares; len(p) != 1 || *p[0].FirstSize != 48_250_000 || *p[0].LastSize != 48_100_000+29*150_000 || p[0].ChangePct == nil {
		t.Errorf("préparations : %+v", p)
	}
	if len(rep.Runs) != 10 || !rep.Runs[0].StartedAt.Equal(at(12, 19, 22, 30).Add(30*time.Second)) {
		t.Errorf("liste : %d exécutions, première %v", len(rep.Runs), rep.Runs[0].StartedAt)
	}
	for _, r := range Compute(month30(), 0, Options{Now: baseOptions().Now, From: baseOptions().From, Runs: -1}).Runs {
		if r.StartedAt.Equal(at(12, 12, 14, 0)) {
			t.Error("une simulation ne doit pas être listée")
		}
	}
}

func TestPartialListedButNotCounted(t *testing.T) {
	opt := baseOptions()
	opt.Runs = -1
	rep := Compute(month30(), 0, opt)
	found := false
	for _, r := range rep.Runs {
		if r.StartedAt.Equal(at(12, 12, 10, 0)) {
			found = r.Partial && r.Result == state.ResultError
		}
	}
	if !found {
		t.Error("l'exécution partielle doit être listée, marquée partielle")
	}
	if rep.Summary.Error != 1 {
		t.Errorf("la partielle en erreur ne compte pas dans le taux : %d erreurs", rep.Summary.Error)
	}
	// Ancienne ligne sans le champ partial : déduite des jobs configurés.
	runs := month30()
	for i := range runs {
		runs[i].Partial = false
	}
	if rep := Compute(runs, 0, opt); rep.Summary.Error != 1 {
		t.Errorf("partielle d'une ancienne version comptée : %d erreurs", rep.Summary.Error)
	}
}

func TestFailuresAndJobFilter(t *testing.T) {
	opt := baseOptions()
	opt.Failures, opt.Runs = true, -1
	rep := Compute(month30(), 0, opt)
	if len(rep.Runs) != 4 { // 2 avertissements, 1 erreur, la partielle en erreur
		t.Errorf("--failures : %d exécutions, 4 attendues", len(rep.Runs))
	}
	opt = baseOptions()
	opt.Job = "outlook"
	rep = Compute(month30(), 0, opt)
	if len(rep.Jobs) != 1 || rep.Jobs[0].ID != "outlook" || len(rep.Prepares) != 0 {
		t.Errorf("--job : jobs %+v, préparations %+v", rep.Jobs, rep.Prepares)
	}
	if rep.Summary.Executed != 29 || rep.Summary.Error != 1 || rep.Summary.Warning != 2 {
		t.Errorf("--job outlook : %+v", rep.Summary)
	}
	if rep.Runs[0].Message != "" || rep.Runs[2].Message != "1 fichier ignoré" || *rep.Runs[0].DurationS != 4*60 {
		t.Errorf("liste du job : %+v", rep.Runs[:3])
	}
	opt = baseOptions()
	opt.Prepare = "compta-db"
	rep = Compute(month30(), 0, opt)
	if len(rep.Jobs) != 0 || len(rep.Prepares) != 1 || rep.Summary.OK != 29 {
		t.Errorf("--prepare : %+v", rep)
	}
}

func TestShortHistory(t *testing.T) {
	// Poste installé il y a 12 jours : rien n'est calculé sur 30 jours.
	var runs []state.Status
	for d := at(12, 8, 22, 30); !d.After(at(12, 19, 22, 30)); d = d.AddDate(0, 0, 1) {
		st := fakeRun(d.Add(30*time.Second), 17*time.Minute, state.ResultOK)
		end := *st.EndedAt
		st.LastSuccess = &end
		runs = append(runs, st)
	}
	rep := Compute(runs, 0, baseOptions())
	if rep.Period.AvailableSince == nil || !rep.Period.AvailableSince.Equal(at(12, 8, 22, 30).Add(30*time.Second)) {
		t.Fatalf("historique disponible depuis le 08/12 attendu : %+v", rep.Period)
	}
	if s := rep.Summary; *s.Planned != 12 || s.Executed != 12 || *s.SuccessRate != 1 {
		t.Errorf("12 sur 12 attendu : %+v", s)
	}
}

func TestSuspendedHoursAreNotMissed(t *testing.T) {
	runs := month30()
	// Suspension du 07/12 20:00 au 08/12 08:00 : le 07/12 22:30 n'était pas prévu.
	log := []state.Suspension{{At: at(12, 7, 20, 0), Until: at(12, 8, 8, 0)}}
	opt := baseOptions()
	opt.Suspensions = SuspensionIntervals(log, nil, runs)
	s := Compute(runs, 0, opt).Summary
	if *s.Planned != 29 || s.Executed != 29 || len(s.Missed) != 0 || s.Suspended != 1 {
		t.Errorf("29 sur 29, une suspendue attendu : %+v", s)
	}
	// Reprise anticipée (off) à 21:00 : le déclenchement de 22:30 était bien prévu.
	log = append(log, state.Suspension{At: at(12, 7, 21, 0), Until: at(12, 7, 21, 0)})
	opt.Suspensions = SuspensionIntervals(log, nil, runs)
	if s := Compute(runs, 0, opt).Summary; *s.Planned != 30 || len(s.Missed) != 1 {
		t.Errorf("reprise anticipée ignorée : %+v", s)
	}
	// Ancienne version : suspended_until noté par l'exécution du 06/12.
	for i := range runs {
		if runs[i].StartedAt.Format("01-02") == "12-06" {
			u := at(12, 8, 8, 0)
			runs[i].SuspendedUntil = &u
		}
	}
	opt.Suspensions = SuspensionIntervals(nil, nil, runs)
	if s := Compute(runs, 0, opt).Summary; *s.Planned != 29 || s.Suspended != 1 {
		t.Errorf("suspended_until ignoré : %+v", s)
	}
}

func TestRunInProgressIsNotMissed(t *testing.T) {
	runs := month30()
	runs = runs[:len(runs)-1] // le 19/12 22:30 n'a pas encore sa ligne
	opt := baseOptions()
	running := at(12, 19, 22, 30)
	opt.RunningSince = &running
	if s := Compute(runs, 0, opt).Summary; *s.Planned != 29 || len(s.Missed) != 1 {
		t.Errorf("exécution en cours comptée manquée : %+v", s)
	}
}

func TestMissingFieldsGiveNil(t *testing.T) {
	// Ancienne version : ni durée totale, ni tentatives, ni fin.
	st := state.Status{RunID: "r", Result: state.ResultOK, StartedAt: at(12, 19, 22, 30),
		Jobs: []state.JobStatus{{ID: "data", Result: state.ResultOK}, {ID: "outlook", Result: state.ResultOK}}}
	rep := Compute([]state.Status{st}, 2, baseOptions())
	if rep.Summary.Duration.MedianS != nil || rep.Jobs[0].AvgAttempts != nil || rep.Jobs[0].MedianS != nil || rep.Runs[0].DurationS != nil {
		t.Errorf("champs absents : nil attendu, reçu %+v / %+v", rep.Summary.Duration, rep.Jobs[0])
	}
	if rep.UnreadableLines != 2 {
		t.Errorf("lignes illisibles : %d", rep.UnreadableLines)
	}
	if g := rep.Summary.LongestGap; g == nil || g.From != nil || !g.Ongoing {
		t.Errorf("aucune réussite connue : %+v", g)
	}
}

func TestHourlyTriggers(t *testing.T) {
	s := config.Schedule{Type: "hourly", Time: "08:00"}
	got := Triggers(s, at(12, 18, 23, 0), at(12, 19, 23, 0))
	if len(got) != 24 {
		t.Errorf("24 déclenchements par jour attendus, reçu %d", len(got))
	}
}

// Job à fréquence propre (every: 7d) : les soirs où il n'est pas dû, il n'est ni compté
// dans ses statistiques, ni manqué, ni cité comme échec.
func TestNotDueJobIsNeitherCountedNorMissed(t *testing.T) {
	runs := month30()
	for i := range runs {
		if runs[i].DryRun || runs[i].Partial || runs[i].StartedAt.Weekday() == time.Sunday {
			continue
		}
		o := &runs[i].Jobs[1]
		*o = state.JobStatus{ID: "outlook", Name: "Outlook", Result: state.ResultNotDue,
			Message: "pas dû : prochain passage possible dimanche"}
	}
	opt := baseOptions()
	opt.Job = "outlook"
	rep := Compute(runs, 0, opt)
	s := rep.Summary
	// Le 07/12 (poste éteint) reste manqué : rien ne dit qu'outlook n'y était pas dû.
	if s.Planned == nil || *s.Planned != 5 || len(s.Missed) != 1 || s.Executed != 4 || s.Error != 0 {
		t.Errorf("--job outlook : %+v", s)
	}
	if len(rep.Jobs) != 1 || rep.Jobs[0].Runs != 4 || rep.Jobs[0].Error != 0 {
		t.Errorf("statistiques du job : %+v", rep.Jobs)
	}
	opt = baseOptions()
	opt.Failures, opt.Runs = true, -1
	rep = Compute(runs, 0, opt)
	for _, r := range rep.Runs {
		if r.Result == state.ResultNotDue {
			t.Errorf("--failures cite un job pas dû : %+v", r)
		}
	}
	all := Compute(runs, 0, baseOptions())
	for _, j := range all.Jobs {
		if j.ID == "outlook" && (j.Error != 0 || j.Runs > 5) {
			t.Errorf("outlook pas dû compté : %+v", j)
		}
	}
}
