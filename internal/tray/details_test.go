package tray

import (
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

const gib = uint64(1 << 30)

func lowDiskStatus(end time.Time) *state.Status {
	st := okStatus(end)
	st.DurationS = 17*60 + 13
	st.Disks = []state.Disk{
		{Path: `C:\`, FreeBytes: 38 * gib, TotalBytes: 237 * gib, UsedBy: []string{"staging"}},
		{Path: `D:\`, FreeBytes: 3435973836, TotalBytes: 1000202273280, UsedBy: []string{"data"}, Low: true},
	}
	return st
}

// EVO-19 lot 3 : orange sous le seuil d'espace libre, après l'erreur et le retard.
func TestLowDiskIcon(t *testing.T) {
	yesterday := now.Add(-11 * time.Hour)
	in := Input{Status: lowDiskStatus(yesterday), Config: cfg(), User: `SRV01\alice`, Now: now}
	v := Compute(in)
	if v.Icon != IconWarning || !v.LowDisk || !strings.Contains(v.Tooltip, "Espace disque faible : D: 3,2 Go libres") {
		t.Errorf("espace faible : icône %d, %q", v.Icon, v.Tooltip)
	}

	failed := lowDiskStatus(yesterday)
	failed.Result = state.ResultError
	failed.LastSuccess = tp(yesterday.Add(-24 * time.Hour))
	if v := Compute(Input{Status: failed, Config: cfg(), Now: now}); v.Icon != IconError {
		t.Errorf("une erreur reste rouge : %d %q", v.Icon, v.Tooltip)
	}
	old := lowDiskStatus(now.Add(-72 * time.Hour))
	if v := Compute(Input{Status: old, Config: cfg(), Now: now}); v.Icon != IconLate {
		t.Errorf("un retard reste prioritaire : %d %q", v.Icon, v.Tooltip)
	}

	// Le seuil de la configuration en cours prime sur celui noté par l'exécution.
	c := cfg()
	zero := 0.0
	c.Notify.DiskFreeWarning = &config.DiskFreeWarning{Percent: &zero, Min: &config.Size{}}
	if v := Compute(Input{Status: lowDiskStatus(yesterday), Config: c, Now: now}); v.LowDisk || v.Icon != IconOK {
		t.Errorf("seuils à 0 : plus d'avertissement : %d %q", v.Icon, v.Tooltip)
	}
	// Sans configuration lisible : l'indication de status.json.
	if len(lowDisks(Input{Status: lowDiskStatus(yesterday)})) != 1 {
		t.Error("sans configuration, low de status.json")
	}
}

func TestLastLineWithDuration(t *testing.T) {
	end := now.Add(-11 * time.Hour)
	v := Compute(Input{Status: lowDiskStatus(end), Config: cfg(), Now: now})
	if v.LastLine != "Dernière sauvegarde réussie : 25/10 22:00, en 17 min" {
		t.Errorf("menu : %q", v.LastLine)
	}
	// Dernière exécution en échec : la durée n'est pas celle de la réussite.
	st := lowDiskStatus(end)
	st.LastSuccess = tp(end.Add(-24 * time.Hour))
	if v := Compute(Input{Status: st, Config: cfg(), Now: now}); strings.Contains(v.LastLine, "en ") {
		t.Errorf("durée d'une autre exécution : %q", v.LastLine)
	}
	for in, want := range map[float64]string{41: "41 s", 1033: "17 min", 3600 + 5*60: "1 h 05", 3590: "1 h 00"} {
		if got := shortDuration(in); got != want {
			t.Errorf("%v : %q, attendu %q", in, got, want)
		}
	}
}

func TestDetailsMenuAndText(t *testing.T) {
	end := now.Add(-11 * time.Hour)
	st := lowDiskStatus(end)
	st.Phases = &state.Phases{PreTasksS: 12, PrepareS: 240, JobsS: 778, PostTasksS: 3, SnapshotS: 5}
	st.Jobs = []state.JobStatus{{ID: "data", Name: "Données", Result: state.ResultOK, Uploaded: 214, Deleted: 3, Attempts: 1, DurationS: 612,
		Snapshot: state.SnapshotVSS},
		{ID: "outlook", Name: "Outlook alice", Result: state.ResultWarning, Uploaded: 2, Skipped: 1, Attempts: 3, DurationS: 166, Message: "1 fichier(s) ignoré(s)",
			Snapshot: state.SnapshotLive}}
	st.Prepares = []state.PrepareStatus{{ID: "compta-db", Type: "db_export", Result: state.ResultOK, DurationS: 41}}
	st.PreTasks = []state.PreTaskStatus{{Process: "outlook.exe", Result: state.ResultOK, Found: 1, Closed: 1, Graceful: 1, Postponed: 2}}
	st.Machine = &state.Machine{OS: "windows", OSName: "Windows 11 Pro 24H2"}

	if v := Compute(Input{Status: st, Config: cfg(), User: `SRV01\bob`, Now: now}); !v.ShowDetails {
		t.Error("détails visibles pour tray.users")
	}
	if v := Compute(Input{Status: st, Config: cfg(), User: `SRV01\eve`, Now: now}); v.ShowDetails {
		t.Error("détails cachés hors de tray.users")
	}
	if v := Compute(Input{Config: cfg(), User: `SRV01\bob`, Now: now}); v.ShowDetails {
		t.Error("rien à détailler sans exécution")
	}

	txt := Details(st, cfg(), nil, now)
	for _, want := range []string{
		"Sauvegarde " + st.RunID + " : OK (code 0)",
		"Durée : 17 min 13 s (pré-tâches 12 s, préparations 4 min 0 s, jobs 12 min 58 s, post-tâches 3 s, clichés 5 s)",
		"Lus dans un cliché VSS : Données\n", "Lus en direct : Outlook alice\n",
		"Données", "Outlook alice", "Tentatives",
		"compta-db (db_export) : OK, 41 s",
		"outlook.exe : OK, 1 trouvé(s), 1 fermé(s) (dont 1 depuis l'icône), 2 report(s) accordé(s)",
		"D: 3,2 Go libres sur 932 Go  ← espace disque faible",
		"C: 38 Go libres sur 237 Go\n",
		"Prochaine exécution : lun. 26/10 22:30",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("détails sans %q :\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "Windows 11") {
		t.Error("pas de rubrique machine dans la fenêtre")
	}
	if got := Details(nil, nil, nil, now); !strings.Contains(got, "Aucune sauvegarde") {
		t.Errorf("sans status.json : %q", got)
	}
	if got := Details(st, cfg(), &state.Suspension{Until: now.Add(time.Hour)}, now); !strings.Contains(got, "suspendue jusqu'au") {
		t.Errorf("suspension : %q", got)
	}
}

// EVO-20 lot 2 : onglet « 30 derniers jours », mêmes chiffres que kura-agent history.
func TestHistoryDetails(t *testing.T) {
	dir := t.TempDir()
	hist := dir + "/history.jsonl"
	in := HistoryInput{HistoryFile: hist, SuspendFile: dir + "/suspend.json", Config: cfg(), Host: "SRV01", Now: now}
	if got := HistoryDetails(in); !strings.Contains(got, "Aucune exécution") {
		t.Errorf("historique absent : %q", got)
	}
	start := now.AddDate(0, 0, -3)
	for i := 0; i < 3; i++ {
		st := *okStatus(start.Add(time.Duration(i) * 24 * time.Hour))
		st.StartedAt = st.EndedAt.Add(-17 * time.Minute)
		st.Jobs = []state.JobStatus{{ID: "data", Name: "Données", Result: state.ResultOK, Uploaded: 10, Attempts: 1, DurationS: 600}}
		if _, err := state.AppendHistory(hist, st, 365, now); err != nil {
			t.Fatal(err)
		}
	}
	got := HistoryDetails(in)
	for _, want := range []string{"SRV01 – ", "historique disponible depuis le", "Réussite", "Plus long trou", "Job", "kura-agent history"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q absent de :\n%s", want, got)
		}
	}
	if strings.Contains(got, "Dernières exécutions") || strings.Contains(got, "Préparation ") {
		t.Errorf("l'onglet ne montre que le résumé et les jobs :\n%s", got)
	}
}
