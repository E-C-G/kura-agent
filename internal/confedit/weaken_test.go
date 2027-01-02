package confedit

import (
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/pkg/config"
)

func weakCfg() *config.Config {
	return &config.Config{
		Schedule: config.Schedule{Type: "daily", Time: "22:30"},
		Jobs: []config.Job{
			{ID: "data", Source: "D:/Data", Exclude: []string{"*.tmp"}, Guard: &config.Guard{MinSourceFiles: 100, MaxDeletes: 500, MaxDeleteRatio: 0.2}},
			{ID: "compta", Source: "D:/Compta"},
		},
		Prepare: []config.Prepare{{ID: "base", Type: config.PrepareDBExport}},
		Notify:  config.Notify{Report: &config.Report{Type: config.ReportHealthchecks, URL: "credential:hc"}},
		Verify:  &config.Verify{},
	}
}

func TestWeakenings(t *testing.T) {
	if w := Weakenings(weakCfg(), weakCfg()); len(w) != 0 {
		t.Fatalf("identiques : %q", w)
	}
	if w := Weakenings(nil, weakCfg()); w != nil {
		t.Fatalf("sans ancienne configuration : %q", w)
	}
	// Changer de canal de mise à jour n'affaiblit pas la protection (EVO-42).
	beta := weakCfg()
	beta.Update.Channel = config.ChannelPreRelease
	if w := Weakenings(weakCfg(), beta); len(w) != 0 {
		t.Fatalf("canal de mise à jour : %q", w)
	}
	cur := weakCfg()
	cur.Jobs = cur.Jobs[:1]
	cur.Jobs[0].Source = "E:/Data"
	cur.Jobs[0].Exclude = []string{"*.tmp", "*.pst"}
	cur.Jobs[0].Delete = true
	cur.Jobs[0].Guard = &config.Guard{MinSourceFiles: 10, MaxDeletes: 0, MaxDeleteRatio: 0.1}
	cur.Schedule = config.Schedule{Type: "weekly", Time: "22:30", Days: []string{"sat"}}
	cur.Prepare = nil
	cur.Verify = &config.Verify{Every: config.Every{Off: true}}
	cur.Notify.Report = nil
	got := strings.Join(Weakenings(weakCfg(), cur), "\n")
	for _, want := range []string{
		"destination du bilan (notify.report) retirée",
		"job compta retiré",
		"source du job data changée (D:/Data → E:/Data)",
		"exclusions ajoutées au job data (*.pst)",
		"delete: true posé sur le job data",
		"garde-fou du job data relâché (min_source_files 100 → 10, max_deletes 500 → 0)",
		"planification moins fréquente (14 → 2 exécutions sur 14 jours)",
		"préparation base (db_export) retirée",
		"test de restauration (verify) retiré",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("absent : %s\nobtenu :\n%s", want, got)
		}
	}
	if strings.Contains(got, "max_delete_ratio") {
		t.Errorf("plafond resserré pris pour un relâchement :\n%s", got)
	}

	// Fréquence et filtre par job (EVO-01).
	cur = weakCfg()
	cur.Jobs[0].Include = []string{"*.docx"}
	cur.Jobs[0].Every = config.Duration{Duration: 7 * 24 * time.Hour}
	cur.Jobs[0].Days = []string{"mon", "fri"}
	got = strings.Join(Weakenings(weakCfg(), cur), "\n")
	for _, want := range []string{
		"filtre include posé sur le job data (*.docx)",
		"job data moins fréquent (every : chaque exécution → 7d)",
		"job data privé de jours (tue, wed, thu, sat, sun)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("absent : %s\nobtenu :\n%s", want, got)
		}
	}
	old := cur
	cur = weakCfg()
	cur.Jobs[0].Include = []string{"*.docx", "*.xlsx"}
	cur.Jobs[0].Every = config.Duration{Duration: 24 * time.Hour}
	cur.Jobs[0].Days = nil
	if w := Weakenings(old, cur); len(w) != 0 {
		t.Fatalf("filtre élargi ou fréquence accrue signalés : %q", w)
	}

	// Renforcements : rien à signaler.
	cur = weakCfg()
	cur.Jobs[0].Exclude = nil
	cur.Jobs[0].Guard = &config.Guard{MinSourceFiles: 200, MaxDeletes: 100, MaxDeleteRatio: 0.1}
	cur.Schedule = config.Schedule{Type: "hourly", Time: "08:00"}
	cur.Jobs = append(cur.Jobs, config.Job{ID: "neuf", Source: "F:/"})
	if w := Weakenings(weakCfg(), cur); len(w) != 0 {
		t.Fatalf("renforcement signalé : %q", w)
	}
}

func TestReportChanged(t *testing.T) {
	a, b := weakCfg(), weakCfg()
	if ReportChanged(a, b) {
		t.Fatal("identiques")
	}
	b.Notify.Report = &config.Report{Type: config.ReportWebhook, URL: "credential:hook"}
	if !ReportChanged(a, b) || !strings.Contains(strings.Join(Weakenings(a, b), ";"), "notify.report) changée") {
		t.Fatal("type changé")
	}
	a.Notify.Report = nil
	if ReportChanged(a, b) {
		t.Fatal("bilan ajouté pris pour un changement")
	}
}

// Ce qui étend ce que l'agent lance compte comme un affaiblissement : préparation
// ajoutée, gel docker, tâches avant/après, outil changé.
func TestWeakeningsWhatTheAgentRuns(t *testing.T) {
	cur := weakCfg()
	cur.Prepare = append(cur.Prepare, config.Prepare{ID: "vols", Type: config.PrepareDocker, Volumes: []string{"pg"}})
	cur.PreTasks = []config.PreTask{{Type: "close_process", Process: "outlook.exe"}}
	cur.PostTasks = []config.PostTask{{Type: "start_process", Process: "outlook.exe"}}
	cur.Tools.PgDump = "/usr/lib/postgresql/16/bin/pg_dump"
	got := strings.Join(Weakenings(weakCfg(), cur), "\n")
	for _, want := range []string{
		"préparation vols (docker_volume) ajoutée",
		"préparation vols : gel des conteneurs (le service rejoint le groupe docker)",
		"tâches avant la sauvegarde (pre_tasks) changées",
		"tâches après la sauvegarde (post_tasks) changées",
		"outil pg_dump changé",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("absent : %s\nobtenu :\n%s", want, got)
		}
	}
	// Une préparation docker sans gel ne fait pas entrer le service dans le groupe.
	off := false
	cur = weakCfg()
	cur.Prepare = append(cur.Prepare, config.Prepare{ID: "vols", Type: config.PrepareDocker, Pause: &off})
	if got := strings.Join(Weakenings(weakCfg(), cur), "\n"); strings.Contains(got, "groupe docker") || !strings.Contains(got, "ajoutée") {
		t.Errorf("docker sans gel :\n%s", got)
	}
	// Outil retiré : rien de plus lancé.
	old := weakCfg()
	old.Tools.Zip = "/usr/bin/zip"
	if got := Weakenings(old, weakCfg()); len(got) != 0 {
		t.Errorf("outil retiré : %q", got)
	}
}

// Mode système : un dossier retiré ou une exclusion ajoutée affaiblit la sauvegarde.
func TestWeakeningsSystem(t *testing.T) {
	old, cur := weakCfg(), weakCfg()
	old.Prepare = append(old.Prepare, config.Prepare{ID: "systeme", Type: config.PrepareSystem, Manifest: []string{"/home"}})
	cur.Prepare = append(cur.Prepare, config.Prepare{ID: "systeme", Type: config.PrepareSystem,
		Paths: []string{"/etc", "/root", "/usr/local", "/var/spool/cron"}, Exclude: []string{"/etc/ssh"}})
	got := strings.Join(Weakenings(old, cur), "\n")
	for _, want := range []string{"dossiers retirés de la préparation systeme (/opt)", "exclusions ajoutées à la préparation systeme (/etc/ssh)",
		"droits de dossiers retirés de la préparation systeme (/home)"} {
		if !strings.Contains(got, want) {
			t.Errorf("absent : %s\nobtenu :\n%s", want, got)
		}
	}
	if got := Weakenings(cur, old); len(got) != 0 {
		t.Errorf("dossier ajouté, exclusion retirée : %q", got)
	}
}
