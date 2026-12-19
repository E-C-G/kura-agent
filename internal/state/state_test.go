package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorst(t *testing.T) {
	if got := Worst(ResultOK, ResultWarning, ResultError, ResultSkipped); got != ResultError {
		t.Errorf("Worst = %s", got)
	}
	if got := Worst(ResultError, ResultGuard); got != ResultGuard {
		t.Errorf("le garde-fou prime sur l'erreur : %s", got)
	}
	if got := Worst(); got != ResultOK {
		t.Errorf("Worst() = %s", got)
	}
}

func TestWriteAtomicAndRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sous", "status.json")
	now := time.Now().Truncate(time.Second)
	if err := WriteAtomic(p, Status{State: "running", RunID: "r1", StartedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(p, Status{State: "idle", RunID: "r1", StartedAt: now, Result: ResultOK}); err != nil {
		t.Fatal(err)
	}
	s, err := Read(p)
	if err != nil || s.State != "idle" || s.Result != ResultOK || !s.StartedAt.Equal(now) {
		t.Fatalf("relecture : %+v (%v)", s, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Errorf("aucun fichier temporaire ne doit rester : %v", entries)
	}
	if s, err := Read(filepath.Join(t.TempDir(), "absent.json")); s != nil || err != nil {
		t.Errorf("fichier absent : (nil, nil) attendu, reçu (%v, %v)", s, err)
	}
}

func TestHistoryKeepsDays(t *testing.T) {
	p := filepath.Join(t.TempDir(), "history.jsonl")
	now := time.Date(2026, 12, 19, 22, 30, 0, 0, time.UTC)
	for d := 400; d >= 1; d-- {
		at := now.AddDate(0, 0, -d)
		if _, err := AppendHistory(p, Status{RunID: "r", StartedAt: at}, 0, at); err != nil {
			t.Fatal(err)
		}
	}
	purge, err := AppendHistory(p, Status{RunID: "dernière", StartedAt: now}, 365, now)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if n := strings.Count(string(data), "\n"); n != 366 || purge.Expired != 35 || purge.Capped != 0 {
		t.Errorf("366 lignes attendues (365 jours et la nouvelle), reçu %d, purge %+v", n, purge)
	}
	if !strings.Contains(string(data), `"run_id":"dernière"`) {
		t.Error("la nouvelle ligne manque")
	}
}

func TestHistoryIsCapped(t *testing.T) {
	p := filepath.Join(t.TempDir(), "history.jsonl")
	now := time.Now()
	var b strings.Builder
	for i := 0; i < HistoryMaxLines+5; i++ {
		b.WriteString(`{"run_id":"r","started_at":"` + now.Format(time.RFC3339) + `"}` + "\n")
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	purge, err := AppendHistory(p, Status{RunID: "r", StartedAt: now}, 365, now)
	if err != nil || purge.Capped != 6 {
		t.Fatalf("garde-fou de taille : %+v, %v", purge, err)
	}
	data, _ := os.ReadFile(p)
	if n := strings.Count(string(data), "\n"); n != HistoryMaxLines {
		t.Errorf("%d lignes attendues, reçu %d", HistoryMaxLines, n)
	}
}

func TestSuspension(t *testing.T) {
	p := filepath.Join(t.TempDir(), "suspend.json")
	if s, err := ReadSuspension(p); s != nil || err != nil {
		t.Fatalf("absente : %+v, %v", s, err)
	}
	now := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
	if err := WriteSuspension(p, Suspension{Until: now.Add(time.Hour), By: "alice", At: now}); err != nil {
		t.Fatal(err)
	}
	s, err := ReadSuspension(p)
	if err != nil || !s.Active(now) || s.Active(now.Add(time.Hour)) || s.By != "alice" {
		t.Fatalf("relue : %+v, %v", s, err)
	}
	if err := ClearSuspension(p); err != nil || ClearSuspension(p) != nil {
		t.Fatal("reprise :", err)
	}
	// Journal : la suspension, puis rien de plus (elle n'était plus active à la reprise).
	if log := ReadSuspensionLog(p); len(log) != 1 || !log[0].Until.Equal(now.Add(time.Hour)) {
		t.Errorf("journal des suspensions : %+v", log)
	}
	// Reprise d'une suspension en cours : notée close.
	if err := WriteSuspension(p, Suspension{Until: time.Now().Add(time.Hour), At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := ClearSuspension(p); err != nil {
		t.Fatal(err)
	}
	if log := ReadSuspensionLog(p); len(log) != 3 || log[2].Until.After(time.Now()) {
		t.Errorf("reprise non notée : %+v", log)
	}
	var none *Suspension
	if none.Active(now) {
		t.Fatal("suspension nil active")
	}
}

// history lit sans verrou pendant qu'une exécution réécrit le fichier : toujours une
// version complète (go test -race).
func TestReadHistoryDuringAppend(t *testing.T) {
	p := filepath.Join(t.TempDir(), "history.jsonl")
	now := time.Now()
	if _, err := AppendHistory(p, Status{RunID: "0", StartedAt: now}, 365, now); err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() {
		for i := 1; i <= 200; i++ {
			if _, err := AppendHistory(p, Status{RunID: "r", StartedAt: now, Message: strings.Repeat("x", 500)}, 365, now); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		runs, bad, err := ReadHistory(p)
		if err != nil || bad != 0 || len(runs) == 0 {
			t.Fatalf("lecture pendant l'écriture : %d lignes, %d illisibles, %v", len(runs), bad, err)
		}
	}
}
