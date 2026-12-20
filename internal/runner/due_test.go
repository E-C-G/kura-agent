package runner

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/procs"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// benchAt : banc dont l'horloge est figée au jeudi 17/12/2026 22:30 (heure locale) et
// dont le job outlook ne tourne qu'une fois par semaine.
func benchAt(t *testing.T) (*bench, time.Time) {
	t.Helper()
	b := newBench(t)
	now := time.Date(2026, 12, 17, 22, 30, 0, 0, time.Local)
	b.now = func() time.Time { return now }
	b.cfg.Jobs[1].Every = config.Duration{Duration: 7 * 24 * time.Hour}
	return b, now
}

// seed écrit l'état d'une exécution précédente.
func (b *bench) seed(st state.Status) {
	b.t.Helper()
	st.State, st.RunID = "idle", "avant"
	if err := state.WriteAtomic(filepath.Join(b.dir, "status.json"), st); err != nil {
		b.t.Fatal(err)
	}
}

func TestNotDueJobDoesNotRun(t *testing.T) {
	b, now := benchAt(t)
	b.seed(state.Status{
		JobLastSuccess: map[string]time.Time{"data": now.Add(-24 * time.Hour), "outlook": now.Add(-2 * 24 * time.Hour)},
		JobLastResult:  map[string]string{"data": "ok", "outlook": "ok"},
	})
	st := b.run(context.Background(), Options{})

	if n := b.aws.real("C/alice/Outlook") + b.aws.dry("C/alice/Outlook"); n != 0 {
		t.Fatalf("job pas dû : aucune commande aws attendue, reçu %d", n)
	}
	if b.aws.real("DATA") != 1 {
		t.Fatalf("le job data, sans fréquence propre, doit tourner")
	}
	js := b.job(st, "outlook")
	if js.Result != state.ResultNotDue || js.NextDue == nil || !strings.Contains(js.Message, "15/12/2026") {
		t.Fatalf("job outlook : not_due avec dernière réussite et prochaine date attendus, reçu %+v", js)
	}
	if want := time.Date(2026, 12, 22, 0, 0, 0, 0, time.Local); !js.NextDue.Equal(want) {
		t.Errorf("prochain passage = %v, attendu %v", js.NextDue, want)
	}
	if st.Result != state.ResultOK || st.ExitCode != ExitOK {
		t.Errorf("exécution OK (code 0) attendue, reçu %s (code %d)", st.Result, st.ExitCode)
	}
	if st.LastSuccess == nil || !st.LastSuccess.Equal(*st.EndedAt) {
		t.Errorf("job pas dû et à jour : la réussite globale doit avancer, reçu %v", st.LastSuccess)
	}
	if got := st.JobLastSuccess["outlook"]; !got.Equal(now.Add(-2 * 24 * time.Hour)) {
		t.Errorf("la dernière réussite d'un job pas dû ne doit pas bouger, reçu %v", got)
	}
}

// Outlook n'est fermé que si un job qui en dépend est dû.
func TestPreTaskOnlyWhenDependentJobDue(t *testing.T) {
	b, now := benchAt(t)
	b.procs.running = []procs.Process{{PID: 42, Name: "OUTLOOK.EXE", Session: 1}}
	b.seed(state.Status{JobLastSuccess: map[string]time.Time{"outlook": now.Add(-24 * time.Hour)}})
	st := b.run(context.Background(), Options{})
	if len(b.procs.killed) != 0 || len(st.PreTasks) != 0 {
		t.Fatalf("Outlook ne doit pas être fermé : arrêtés %v, pré-tâches %+v", b.procs.killed, st.PreTasks)
	}

	// Une semaine plus tard, le job est dû : Outlook est fermé.
	later := now.Add(7 * 24 * time.Hour)
	b.now = func() time.Time { return later }
	st = b.run(context.Background(), Options{})
	if b.job(st, "outlook").Result != state.ResultOK || len(st.PreTasks) != 1 {
		t.Fatalf("job dû : Outlook fermé et job lancé attendus, reçu %+v / %+v", b.job(st, "outlook"), st.PreTasks)
	}
}

func TestLastSuccessWithNotDue(t *testing.T) {
	cases := []struct {
		name        string
		job         func(j *config.Job)
		seed        func(now time.Time) state.Status
		advances    bool
		wantMessage string
	}{
		{"à jour", nil, func(now time.Time) state.Status {
			return state.Status{JobLastSuccess: map[string]time.Time{"outlook": now.Add(-24 * time.Hour)}, JobLastResult: map[string]string{"outlook": "ok"}}
		}, true, ""},
		{"dernier passage en échec", nil, func(now time.Time) state.Status {
			return state.Status{JobLastSuccess: map[string]time.Time{"outlook": now.Add(-3 * 24 * time.Hour)}, JobLastResult: map[string]string{"outlook": "error"}}
		}, false, "dernier passage en error"},
		// Jamais tourné, pas son jour (jeudi) : pas de retard tant que la configuration est neuve.
		{"jamais tourné, configuration neuve", func(j *config.Job) { j.Every = config.Duration{}; j.Days = []string{"sat", "sun"} },
			func(time.Time) state.Status { return state.Status{} }, true, ""},
		// days seul, serveur éteint chaque week-end : en retard au-delà de 8 jours.
		{"days seul, en retard", func(j *config.Job) { j.Every = config.Duration{}; j.Days = []string{"sat", "sun"} },
			func(now time.Time) state.Status {
				return state.Status{JobLastSuccess: map[string]time.Time{"outlook": now.Add(-9 * 24 * time.Hour)}, JobLastResult: map[string]string{"outlook": "ok"}}
			}, false, "en retard, aucune réussite depuis le 08/12/2026 (seuil 8 jours)"},
		{"days seul, jamais réussi depuis sa mise en place", func(j *config.Job) { j.Every = config.Duration{}; j.Days = []string{"sat", "sun"} },
			func(now time.Time) state.Status {
				return state.Status{JobSince: map[string]time.Time{"outlook": now.Add(-10 * 24 * time.Hour)}}
			}, false, "jamais réussi depuis sa mise en place le 07/12/2026"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, now := benchAt(t)
			if tc.job != nil {
				tc.job(&b.cfg.Jobs[1])
			}
			before := now.Add(-48 * time.Hour)
			seed := tc.seed(now)
			seed.LastSuccess = &before
			b.seed(seed)
			st := b.run(context.Background(), Options{})
			js := b.job(st, "outlook")
			if js.Result != state.ResultNotDue {
				t.Fatalf("not_due attendu, reçu %+v", js)
			}
			advanced := st.LastSuccess != nil && st.LastSuccess.Equal(*st.EndedAt)
			if advanced != tc.advances {
				t.Fatalf("réussite globale avancée = %v, attendu %v (message %q)", advanced, tc.advances, js.Message)
			}
			if tc.advances {
				if st.Result != state.ResultOK {
					t.Errorf("exécution OK attendue, reçu %s", st.Result)
				}
				return
			}
			if !strings.Contains(js.Message, tc.wantMessage) || !strings.Contains(st.Message, "outlook") {
				t.Errorf("message du job %q (attendu %q), de l'exécution %q", js.Message, tc.wantMessage, st.Message)
			}
			if st.Result != state.ResultWarning || st.ExitCode != ExitWarning {
				t.Errorf("job pas à jour : avertissement (code 1) attendu, reçu %s (%d)", st.Result, st.ExitCode)
			}
		})
	}
}

// --job et --all lancent un job pas dû et recalent son prochain passage.
func TestRunJobAndAllForceDue(t *testing.T) {
	for _, opt := range []Options{{JobIDs: []string{"outlook"}}, {All: true}} {
		b, now := benchAt(t)
		b.seed(state.Status{JobLastSuccess: map[string]time.Time{"outlook": now.Add(-24 * time.Hour)}})
		st := b.run(context.Background(), opt)
		if js := b.job(st, "outlook"); js.Result != state.ResultOK || b.aws.real("C/alice/Outlook") != 1 {
			t.Fatalf("%+v : job lancé attendu, reçu %+v", opt, js)
		}
		end := *st.EndedAt
		if got := st.JobLastSuccess["outlook"]; !got.Equal(end) {
			t.Errorf("%+v : dernière réussite du job recalée attendue, reçu %v", opt, got)
		}
		full := st.LastSuccess != nil && st.LastSuccess.Equal(end)
		if full != opt.All {
			t.Errorf("%+v : réussite globale avancée = %v, attendu %v (--job reste partiel)", opt, full, opt.All)
		}
	}
}

// La simulation classe les jobs mais ne note rien.
func TestDryRunShowsNotDue(t *testing.T) {
	b, now := benchAt(t)
	b.seed(state.Status{JobLastSuccess: map[string]time.Time{"outlook": now.Add(-24 * time.Hour)}})
	st := b.run(context.Background(), Options{DryRun: true})
	if b.job(st, "outlook").Result != state.ResultNotDue {
		t.Fatalf("not_due attendu en simulation, reçu %+v", b.job(st, "outlook"))
	}
	if len(st.JobSince) != 0 {
		t.Errorf("la simulation ne doit rien noter, reçu job_since %v", st.JobSince)
	}
}

// job_since : posé à la première exécution qui voit le job, oublié quand il disparaît.
func TestJobSinceSetOnFirstRun(t *testing.T) {
	b, now := benchAt(t)
	st := b.run(context.Background(), Options{})
	if !st.JobSince["data"].Equal(now) || !st.JobSince["outlook"].Equal(now) {
		t.Fatalf("job_since attendu pour chaque job, reçu %v", st.JobSince)
	}
	later := now.Add(24 * time.Hour)
	b.now = func() time.Time { return later }
	b.cfg.Jobs = b.cfg.Jobs[:1]
	st = b.run(context.Background(), Options{})
	if !st.JobSince["data"].Equal(now) {
		t.Errorf("job_since ne doit pas bouger, reçu %v", st.JobSince["data"])
	}
	if _, ok := st.JobSince["outlook"]; ok {
		t.Errorf("job retiré de la configuration : job_since oublié attendu, reçu %v", st.JobSince)
	}
}

// Une exécution dont un job n'est pas dû reste complète pour le bilan (healthchecks
// ignore les exécutions partielles) et compte comme réussie.
func TestReporterFullWithNotDue(t *testing.T) {
	b, now := benchAt(t)
	b.seed(state.Status{JobLastSuccess: map[string]time.Time{"outlook": now.Add(-24 * time.Hour)}})
	rep := &fakeReporter{}
	st := b.runWith(context.Background(), Options{}, rep)
	if b.job(st, "outlook").Result != state.ResultNotDue {
		t.Fatalf("not_due attendu, reçu %+v", b.job(st, "outlook"))
	}
	if len(rep.full) != 1 || !rep.full[0] || !rep.startFull[0] {
		t.Fatalf("bilan complet attendu malgré le job pas dû : %+v / %+v", rep.startFull, rep.full)
	}
	if f := rep.finishes[0]; f.LastSuccess == nil || !f.LastSuccess.Equal(*f.EndedAt) {
		t.Errorf("réussite globale attendue dans le bilan : %+v", f.LastSuccess)
	}
}
