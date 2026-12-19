package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/schedtask"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// tickingClock avance d'une seconde à chaque lecture : durées non nulles et reproductibles.
func tickingClock(start time.Time) func() time.Time {
	var mu sync.Mutex
	t := start
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		t = t.Add(time.Second)
		return t
	}
}

// EVO-19 : durée totale, phases, durée des contrôles du garde-fou, gardées dans
// status.json et history.jsonl.
func TestRunRecordsDurationsAndPhases(t *testing.T) {
	b := newBench(t)
	b.now = tickingClock(time.Date(2026, 12, 19, 22, 30, 0, 0, time.Local))
	st := b.run(context.Background(), Options{})

	if want := st.EndedAt.Sub(st.StartedAt).Seconds(); st.DurationS != want || want <= 0 {
		t.Errorf("duration_s %v, attendu %v (fin - début)", st.DurationS, want)
	}
	if st.Phases == nil {
		t.Fatal("phases absentes")
	}
	var jobs float64
	for _, j := range st.Jobs {
		jobs += j.DurationS
	}
	if st.Phases.JobsS != jobs || jobs <= 0 {
		t.Errorf("phases.jobs_s %v, somme des jobs %v", st.Phases.JobsS, jobs)
	}
	if st.Phases.PreTasksS <= 0 {
		t.Errorf("pré-tâche Outlook déclarée : pre_tasks_s attendu, %+v", st.Phases)
	}
	if d := b.job(st, "data"); d.Attempts != 1 || d.GuardS <= 0 || d.GuardS >= d.DurationS {
		t.Errorf("data : 1 tentative et guard_s compris dans la durée attendus : %+v", d)
	}

	saved, _ := state.Read(filepath.Join(b.dir, "status.json"))
	if saved == nil || saved.Phases == nil || saved.NextRun == nil || saved.DurationS != st.DurationS {
		t.Errorf("status.json doit garder duration_s, phases et next_run : %+v", saved)
	}
	hist, _ := os.ReadFile(filepath.Join(b.dir, "history.jsonl"))
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(hist))), &line); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"duration_s", "phases", "next_run"} {
		if _, ok := line[k]; !ok {
			t.Errorf("history.jsonl : %s absent", k)
		}
	}
}

// next_run égale schedtask.Next pour chaque type de planification.
func TestNextRunMatchesSchedule(t *testing.T) {
	for _, s := range []config.Schedule{
		{Type: "daily", Time: "22:30"},
		{Type: "weekly", Time: "03:15", Days: []string{"sun"}},
		{Type: "hourly", Time: "07:05"},
	} {
		t.Run(s.Type, func(t *testing.T) {
			b := newBench(t)
			b.cfg.Schedule = s
			st := b.run(context.Background(), Options{})
			want := schedtask.Next(s, *st.EndedAt)
			if st.NextRun == nil || !st.NextRun.Equal(want) || want.IsZero() {
				t.Errorf("next_run %v, attendu %v", st.NextRun, want)
			}
			if st.SuspendedUntil != nil {
				t.Errorf("aucune suspension : suspended_until %v", st.SuspendedUntil)
			}
		})
	}
}

// Pendant une suspension, le bilan annonce sa fin et le premier déclenchement qui suit.
func TestNextRunAfterSuspension(t *testing.T) {
	b := newBench(t)
	b.suspend = filepath.Join(b.dir, "suspend.json")
	// Fin de suspension pile à l'heure planifiée : ce déclenchement a lieu.
	next := schedtask.Next(b.cfg.Schedule, time.Now())
	until := next.AddDate(0, 0, 3)
	if err := state.WriteSuspension(b.suspend, state.Suspension{Until: until, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	st := b.run(context.Background(), Options{})
	if st.SuspendedUntil == nil || !st.SuspendedUntil.Equal(until) {
		t.Errorf("suspended_until %v, attendu %v", st.SuspendedUntil, until)
	}
	if st.NextRun == nil || !st.NextRun.Equal(until) {
		t.Errorf("next_run %v, attendu %v (déclenchement à la fin de la suspension)", st.NextRun, until)
	}

	// Suspension finie : plus de suspended_until, prochaine exécution habituelle.
	state.WriteSuspension(b.suspend, state.Suspension{Until: time.Now().Add(-time.Hour), At: time.Now()})
	st = b.run(context.Background(), Options{})
	if st.SuspendedUntil != nil || st.NextRun == nil || !st.NextRun.Equal(schedtask.Next(b.cfg.Schedule, *st.EndedAt)) {
		t.Errorf("suspension terminée : %v / %v", st.SuspendedUntil, st.NextRun)
	}

	// Fichier illisible : ignoré, jamais une erreur.
	os.WriteFile(b.suspend, []byte("{"), 0o644)
	st = b.run(context.Background(), Options{})
	if st.NextRun == nil || st.ExitCode != ExitOK {
		t.Errorf("suspend.json illisible : %v, code %d", st.NextRun, st.ExitCode)
	}
}

// Espace libre : un volume par entrée (deux sources sur D: n'en font qu'une), celui de
// la zone de préparation en premier ; un volume sous le seuil avertit sans changer le
// résultat ni le code de sortie.
func TestDisksGroupedByVolumeAndWarning(t *testing.T) {
	b := newBench(t)
	const g = uint64(1 << 30)
	b.diskUsage = func(dir string) (string, uint64, uint64, error) {
		switch {
		case strings.HasPrefix(dir, b.data), strings.HasPrefix(dir, b.outlook):
			return `D:\`, 3435973836, 1000202273280, nil // 3,2 Go sur 932 Go
		case strings.HasPrefix(dir, filepath.Join(b.dir, "staging")):
			return `C:\`, 38 * g, 237 * g, nil
		}
		return "", 0, 0, os.ErrNotExist
	}
	st := b.run(context.Background(), Options{})
	if st.ExitCode != ExitOK || st.Result != state.ResultOK {
		t.Fatalf("l'espace libre ne change pas le résultat : %s, code %d", st.Result, st.ExitCode)
	}
	if len(st.Disks) != 2 {
		t.Fatalf("2 volumes attendus : %+v", st.Disks)
	}
	if d := st.Disks[0]; d.Path != `C:\` || strings.Join(d.UsedBy, ",") != "staging" || d.Low {
		t.Errorf("la zone de préparation d'abord, au-dessus du seuil : %+v", d)
	}
	if d := st.Disks[1]; d.Path != `D:\` || strings.Join(d.UsedBy, ",") != "data,outlook" || !d.Low {
		t.Errorf("D: : %+v", d)
	}
	if len(st.Warnings) != 1 || st.Warnings[0] != "D: 3,2 Go libres sur 932 Go (0 %)" {
		t.Errorf("avertissement : %q", st.Warnings)
	}
	saved, _ := state.Read(filepath.Join(b.dir, "status.json"))
	if saved == nil || len(saved.Disks) != 2 || len(saved.Warnings) != 1 {
		t.Errorf("status.json garde disks et warnings : %+v", saved)
	}

	// Volume illisible : omis, jamais une erreur.
	b.diskUsage = func(string) (string, uint64, uint64, error) { return "", 0, 0, os.ErrPermission }
	if st := b.run(context.Background(), Options{}); len(st.Disks) != 0 || st.ExitCode != ExitOK {
		t.Errorf("volumes illisibles : %+v, code %d", st.Disks, st.ExitCode)
	}
}

// Sans DiskUsage, le vrai disque est lu.
func TestDisksOnRealVolume(t *testing.T) {
	b := newBench(t)
	st := b.run(context.Background(), Options{})
	if len(st.Disks) == 0 || st.Disks[0].TotalBytes == 0 {
		t.Errorf("espace libre du vrai disque : %+v", st.Disks)
	}
}
