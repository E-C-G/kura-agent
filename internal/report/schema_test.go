package report

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// fullStatus : une exécution qui remplit toutes les rubriques du bilan.
func fullStatus() state.Status {
	st := status(state.ResultOK, true)
	next := time.Date(2027, 1, 16, 22, 30, 0, 0, time.Local)
	until := next.Add(-14 * time.Hour)
	st.DurationS, st.NextRun, st.SuspendedUntil = 9000, &next, &until
	st.Phases = &state.Phases{PreTasksS: 12, PrepareS: 240, JobsS: 778, PostTasksS: 3, SnapshotS: 4.1}
	st.PreTasks = []state.PreTaskStatus{{Process: "outlook.exe", Found: 2, Closed: 2, Result: state.ResultOK,
		Sessions: []int{2}, Graceful: 2, Postponed: 1, Message: "fermé"}}
	st.Prepares = []state.PrepareStatus{
		{ID: "compta-db", Type: "db_export", Result: state.ResultOK, Files: 1, Size: 52428800, DurationS: 41.2,
			Databases: []string{"compta"}, Message: "ok"},
		{ID: "volumes", Type: "docker_volume", Result: state.ResultOK, Files: 2, Size: 7340032, DurationS: 198.6,
			PauseS: 12.4, Paused: []string{"app-db-1"}, Volumes: []state.VolumeStatus{{Name: "app_pgdata", Size: 7340032, Entries: 1532}}},
		{ID: "systeme-chiffre", Type: "age", Result: state.ResultOK, Files: 3, Size: 48234496, DurationS: 21.7,
			System: &state.SystemStatus{Entries: 3412, Size: 157286400, Accounts: 9, Manifest: 48210}},
	}
	due := time.Date(2027, 1, 16, 0, 0, 0, 0, time.Local)
	st.Jobs = []state.JobStatus{
		{ID: "data", Name: "Données", Result: state.ResultOK, Uploaded: 214, Deleted: 3, Attempts: 1, DurationS: 612.3, GuardS: 38.1,
			Snapshot: state.SnapshotVSS},
		{ID: "outlook", Name: "Outlook", Result: state.ResultWarning, Uploaded: 2, Skipped: 1, Locked: 1, ExitCode: 2,
			Attempts: 3, DurationS: 165.9, Message: "1 fichier(s) ignoré(s)", Snapshot: state.SnapshotLive,
			SnapshotError: "espace des clichés insuffisant (0x8004231F)"},
		{ID: "pst", Name: "PST", Result: state.ResultNotDue, NextDue: &due,
			Message: "pas dû : dernière réussite le 09/01/2027, prochain passage possible le 16/01/2027"},
	}
	boot := time.Date(2027, 1, 10, 7, 41, 0, 0, time.Local)
	st.Machine = &state.Machine{OS: "windows", OSName: "Windows Server 2022 Standard", OSBuild: "20348.2849",
		Arch: "amd64", BootTime: &boot, AWSCLIVersion: "2.27.3", TimeZone: "Europe/Paris"}
	st.Disks = []state.Disk{
		{Path: `C:\`, FreeBytes: 41234567168, TotalBytes: 254721126400, UsedBy: []string{"staging", "data"}},
		{Path: `D:\`, FreeBytes: 3435973836, TotalBytes: 1000202273280, UsedBy: []string{"outlook"}, Low: true},
	}
	st.Warnings = []string{"D: 3,2 Go libres sur 932 Go (0 %)"}
	return st
}

// readmeRunFinished : l'exemple run_finished du README, documentation de référence.
func readmeRunFinished(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile("(?s)```json\r?\n(.*?)```").FindAllSubmatch(data, -1) {
		if bytes.Contains(m[1], []byte(`"run_finished"`)) {
			var v map[string]any
			if err := json.Unmarshal(m[1], &v); err != nil {
				t.Fatalf("exemple run_finished du README illisible : %v", err)
			}
			return v
		}
	}
	t.Fatal("exemple run_finished absent du README")
	return nil
}

// shape décrit les champs d'un JSON et leur type : « jobs[].attempts number »…
func shape(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			shape(prefix+"."+k, e, out)
		}
		out[prefix] = "object"
	case []any:
		out[prefix] = "array"
		for _, e := range x {
			shape(prefix+"[]", e, out)
		}
	case string:
		out[prefix] = "string"
	case float64:
		out[prefix] = "number"
	case bool:
		out[prefix] = "bool"
	case nil:
		out[prefix] = "null"
	}
}

func webhookBody(t *testing.T, st state.Status, full bool) (string, *server) {
	t.Helper()
	s := newServer(t, nil)
	r, err := New(&config.Report{Type: config.ReportWebhook, URL: s.URL + "/kura"}, creds.Store{}, opts(s, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Finish(context.Background(), st, full); err != nil {
		t.Fatal(err)
	}
	return s.hits[0].body, s
}

// Le bilan envoyé a exactement les champs (et les types) de l'exemple du README.
func TestWebhookMatchesReadmeReference(t *testing.T) {
	body, _ := webhookBody(t, fullStatus(), true)
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got["schema"] != float64(Schema) {
		t.Errorf("schema %d attendu : %v", Schema, got["schema"])
	}
	want, have := map[string]string{}, map[string]string{}
	shape("", readmeRunFinished(t), want)
	shape("", got, have)
	var diff []string
	for k, typ := range want {
		if have[k] != typ {
			diff = append(diff, fmt.Sprintf("README %s (%s), envoyé %q", k, typ, have[k]))
		}
	}
	for k := range have {
		// message (seulement s'il y en a un) : décrit sous l'exemple, pas dans chaque rubrique.
		if _, ok := want[k]; !ok && !strings.HasSuffix(k, ".message") {
			diff = append(diff, "envoyé mais absent du README : "+k)
		}
	}
	sort.Strings(diff)
	if len(diff) > 0 {
		t.Errorf("bilan et README diffèrent :\n%s", strings.Join(diff, "\n"))
	}
}

// Les champs de la version 1 restent présents, avec le même nom et le même type.
func TestWebhookKeepsVersion1Fields(t *testing.T) {
	body, _ := webhookBody(t, fullStatus(), true)
	var got map[string]any
	json.Unmarshal([]byte(body), &got)
	have := map[string]string{}
	shape("", got, have)
	v1 := map[string]string{
		".event": "string", ".host": "string", ".profile": "string", ".bucket": "string", ".run_id": "string",
		".result": "string", ".success": "bool", ".exit_code": "number", ".partial": "bool", ".message": "",
		".started_at": "string", ".ended_at": "string", ".last_success": "string", ".agent_version": "string",
		".sent_at": "string", ".jobs": "array", ".jobs[].id": "string", ".jobs[].result": "string",
		".jobs[].uploaded": "number", ".jobs[].deleted": "number", ".jobs[].skipped": "number",
		".jobs[].locked": "number", ".jobs[].exit_code": "number", ".jobs[].message": "string",
		".prepares": "array", ".prepares[].id": "string", ".prepares[].type": "string",
		".prepares[].result": "string", ".prepares[].files": "number", ".prepares[].size": "number",
		".prepares[].message": "string",
	}
	for k, typ := range v1 {
		if typ != "" && have[k] != typ {
			t.Errorf("champ de la version 1 %s : %s attendu, reçu %q", k, typ, have[k])
		}
	}
}

// attempts et duration_s du bilan sont ceux de status.json ; pause_s est là pour un
// docker_volume qui a gelé des conteneurs.
func TestWebhookCarriesStatusValues(t *testing.T) {
	st := fullStatus()
	body, _ := webhookBody(t, st, true)
	var p Payload
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	for i, j := range st.Jobs {
		if p.Jobs[i].Attempts != j.Attempts || p.Jobs[i].DurationS != j.DurationS || p.Jobs[i].GuardS != j.GuardS {
			t.Errorf("job %s : %+v, status %+v", j.ID, p.Jobs[i], j)
		}
	}
	for i, pr := range st.Prepares {
		if p.Prepares[i].DurationS != pr.DurationS {
			t.Errorf("préparation %s : duration_s %v, status %v", pr.ID, p.Prepares[i].DurationS, pr.DurationS)
		}
	}
	if d := p.Prepares[1]; d.PauseS != 12.4 || len(d.Paused) != 1 || len(d.Volumes) != 1 {
		t.Errorf("docker_volume : gel attendu dans le bilan : %+v", d)
	}
	if *p.Phases != *st.Phases || p.DurationS != st.DurationS || !p.NextRun.Equal(*st.NextRun) ||
		!p.SuspendedUntil.Equal(*st.SuspendedUntil) {
		t.Errorf("exécution : %+v", p)
	}
	if len(p.PreTasks) != 1 || p.PreTasks[0].Postponed != 1 || p.PreTasks[0].Graceful != 2 {
		t.Errorf("pré-tâches : %+v", p.PreTasks)
	}
	if strings.Contains(body, `"sessions"`) || strings.Contains(body, `"name":"Données"`) {
		t.Errorf("sessions et noms de jobs ne font pas partie du bilan : %s", body)
	}
}

// Un bilan de version 1 resté en attente pendant la mise à jour repart tel qu'il a été
// écrit : mêmes champs, même ordre, seul sent_at change.
func TestPendingVersion1IsResentAsIs(t *testing.T) {
	s := newServer(t, nil)
	pending := t.TempDir()
	v1 := `{"event":"run_finished","host":"SRV01","profile":"acme-srv01","bucket":"acme-srv01",` +
		`"run_id":"2027-01-14_2230","result":"ok","success":true,"exit_code":0,"partial":false,` +
		`"started_at":"2027-01-14T22:30:02+01:00","ended_at":"2027-01-14T22:47:15+01:00",` +
		`"agent_version":"0.23.0","sent_at":"2027-01-14T21:47:16Z","futur":{"x":1},` +
		`"jobs":[{"id":"data","result":"ok","uploaded":3,"deleted":1,"exit_code":0}]}`
	os.WriteFile(filepath.Join(pending, "2027-01-14_2230.json"), []byte(v1), 0o644)
	r, _ := New(&config.Report{Type: config.ReportWebhook, URL: s.URL + "/kura"}, creds.Store{}, opts(s, pending))
	if err := r.Finish(context.Background(), fullStatus(), true); err != nil {
		t.Fatal(err)
	}
	if len(s.hits) != 2 {
		t.Fatalf("bilan en attente puis nouveau bilan attendus : %d requêtes", len(s.hits))
	}
	want := strings.Replace(v1, `"sent_at":"2027-01-14T21:47:16Z"`, `"sent_at":"2027-01-15T08:00:00Z"`, 1)
	if s.hits[0].body != want {
		t.Errorf("bilan de version 1 modifié :\n%s\nattendu :\n%s", s.hits[0].body, want)
	}
	if !strings.Contains(s.hits[1].body, `"schema":5`) {
		t.Errorf("le nouveau bilan est de version 5 : %s", s.hits[1].body)
	}
}

// Un bilan de la version courante mis en attente garde ses nouveaux champs au renvoi.
func TestPendingCurrentVersionKeepsItsFields(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	s := newServer(t, func(int) int {
		if down.Load() {
			return 502
		}
		return 200
	})
	pending := t.TempDir()
	r, _ := New(&config.Report{Type: config.ReportWebhook, URL: s.URL + "/kura"}, creds.Store{}, opts(s, pending))
	first := fullStatus()
	first.RunID = "2027-01-14_2230"
	r.Finish(context.Background(), first, true)
	down.Store(false)
	s.hits = nil
	r.Finish(context.Background(), fullStatus(), true)
	if len(s.hits) != 2 || !strings.Contains(s.hits[0].body, `"2027-01-14_2230"`) ||
		!strings.Contains(s.hits[0].body, `"schema":5`) || !strings.Contains(s.hits[0].body, `"guard_s":38.1`) ||
		!strings.Contains(s.hits[0].body, `"next_due":`) {
		t.Fatalf("renvoi du bilan de version 5 : %+v", s.hits)
	}
}

// Aucun chemin sous une source, adresse IP ni nom de compte dans le bilan.
func TestWebhookLeaksNoPathsAccountsOrAddresses(t *testing.T) {
	st := fullStatus()
	st.PreTasks[0].Sessions = []int{2, 3}
	body, _ := webhookBody(t, st, true)
	var v any
	json.Unmarshal([]byte(body), &v)
	ip := regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}$|^[0-9a-fA-F:]*::[0-9a-fA-F:]*$`)
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				walk(path+"."+k, e)
			}
		case []any:
			for _, e := range x {
				walk(path+"[]", e)
			}
		case string:
			// Seuls passent les lettres de lecteur ou points de montage, le fuseau
			// (Europe/Paris) et les messages.
			allowed := path == ".disks[].path" || path == ".machine.time_zone" || path == ".message" ||
				strings.HasSuffix(path, "].message")
			if strings.ContainsAny(x, `\/`) && !allowed {
				t.Errorf("%s : chemin dans le bilan : %q", path, x)
			}
			if ip.MatchString(x) {
				t.Errorf("%s : adresse dans le bilan : %q", path, x)
			}
			if strings.Contains(strings.ToLower(x), "alice") {
				t.Errorf("%s : nom de compte dans le bilan : %q", path, x)
			}
		}
	}
	walk("", v)
}

func manyJobs(n, msgLen int) state.Status {
	st := fullStatus()
	st.Jobs = nil
	for i := 0; i < n; i++ {
		st.Jobs = append(st.Jobs, state.JobStatus{ID: fmt.Sprintf("job-%02d", i), Result: state.ResultError, ExitCode: 2,
			Attempts: 3, DurationS: 61, Message: strings.Repeat("é", msgLen)})
	}
	for i := 0; i < 40; i++ {
		st.Prepares = append(st.Prepares, state.PrepareStatus{ID: fmt.Sprintf("prep-%02d", i), Type: "zip",
			Result: state.ResultOK, DurationS: 5, Message: strings.Repeat("x", 100)})
	}
	return st
}

// Texte healthchecks : lignes de tête d'abord ; sous 10 ko avec 30 jobs, le détail des
// préparations part avant le résultat d'un job.
func TestHealthchecksText(t *testing.T) {
	o := Options{Version: "0.24.0", Host: "SRV01"}
	st := fullStatus()
	st.DurationS = 1033
	txt := Text(st, o, bodyLimit)
	lines := strings.Split(txt, "\n")
	if lines[0] != "kura-agent 0.24.0 sur SRV01 (Windows Server 2022 Standard, build 20348.2849, CLI AWS 2.27.3)" {
		t.Errorf("ligne 1 : %q", lines[0])
	}
	next := st.NextRun.Local()
	wantDate := frenchDays[next.Weekday()] + " " + next.Format("02/01 15:04")
	if !strings.HasPrefix(lines[1], "Durée 17 min 13 s (pré-tâches 12 s, préparations 4 min, jobs 13 min, post-tâches 3 s) ; ") ||
		!strings.HasSuffix(lines[1], "prochaine exécution "+wantDate) || !strings.Contains(lines[1], "suspendue jusqu'au") {
		t.Errorf("ligne 2 : %q", lines[1])
	}
	if !strings.Contains(txt, "job data : ok, 214 envoi(s), 3 suppression(s), 1 tentative, 10 min 12 s\n") ||
		!strings.Contains(txt, "job outlook : warning, 2 envoi(s), 0 suppression(s), 1 ignoré(s), 1 verrouillé(s), 3 tentatives, 2 min 46 s — 1 fichier(s) ignoré(s)") {
		t.Errorf("lignes des jobs :\n%s", txt)
	}
	if !strings.Contains(txt, "1 conteneur(s) gelé(s) 12 s") || !strings.Contains(txt, "1 report accordé") {
		t.Errorf("gel et reports :\n%s", txt)
	}

	for _, msgLen := range []int{50, 400} {
		st := manyJobs(30, msgLen)
		txt := Text(st, o, bodyLimit)
		if len(txt) > bodyLimit || !utf8.ValidString(txt) {
			t.Fatalf("message %d : %d octets (UTF-8 valide : %v)", msgLen, len(txt), utf8.ValidString(txt))
		}
		head := strings.SplitN(txt, "\n", 4)
		if !strings.HasPrefix(head[0], "kura-agent 0.24.0 sur SRV01 (") || !strings.HasPrefix(head[1], "Durée ") ||
			!strings.HasPrefix(head[2], "Espace libre : ") {
			t.Errorf("lignes de tête coupées :\n%.200s", txt)
		}
		for _, j := range st.Jobs {
			if !strings.Contains(txt, "job "+j.ID+" : error") {
				t.Errorf("message %d : résultat du job %s coupé", msgLen, j.ID)
			}
		}
		if strings.Contains(txt, "préparation prep-") {
			t.Errorf("message %d : le détail des préparations part en premier", msgLen)
		}
	}
	// Assez court : rien n'est retiré.
	if txt := Text(manyJobs(3, 10), o, bodyLimit); !strings.Contains(txt, "préparation prep-39") {
		t.Error("texte court : détail des préparations attendu")
	}
}

func TestHealthchecksBodyStartsWithHead(t *testing.T) {
	s := newServer(t, nil)
	r, _ := New(&config.Report{Type: config.ReportHealthchecks, URL: s.URL + "/ping/abc"}, creds.Store{}, opts(s, ""))
	r.Finish(context.Background(), manyJobs(30, 400), true)
	if b := s.hits[0].body; !strings.HasPrefix(b, "kura-agent 1.2.3 sur SRV01 (") || len(b) > bodyLimit {
		t.Errorf("corps healthchecks : %d octets, %.80q", len(b), b)
	}
}

func TestHumanSeconds(t *testing.T) {
	for in, want := range map[float64]string{0: "0 s", 41.4: "41 s", 612.3: "10 min 12 s", 3725: "1 h 02 min 05 s"} {
		if got := HumanSeconds(in); got != want {
			t.Errorf("%v : %q, attendu %q", in, got, want)
		}
	}
}

// include_machine: false : ni machine ni disks ; l'avertissement reste.
func TestHideMachine(t *testing.T) {
	s := newServer(t, nil)
	o := opts(s, t.TempDir())
	o.HideMachine = true
	r, _ := New(&config.Report{Type: config.ReportWebhook, URL: s.URL + "/kura"}, creds.Store{}, o)
	if err := r.Finish(context.Background(), fullStatus(), true); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal([]byte(s.hits[0].body), &got)
	if _, ok := got["machine"]; ok {
		t.Error("machine envoyée malgré include_machine: false")
	}
	if _, ok := got["disks"]; ok {
		t.Error("disks envoyés malgré include_machine: false")
	}
	if _, ok := got["warnings"]; !ok {
		t.Error("l'avertissement d'espace libre reste")
	}
	txt := Text(fullStatus(), o, bodyLimit)
	if strings.Contains(txt, "Windows Server") || strings.Contains(txt, "Espace libre :") ||
		!strings.Contains(txt, "Attention : D: 3,2 Go libres") {
		t.Errorf("texte sans machine :\n%s", txt)
	}
}

// Espace disque faible : avertissement seulement, le check reste au vert.
func TestLowDiskKeepsHealthchecksGreen(t *testing.T) {
	s := newServer(t, nil)
	r, _ := New(&config.Report{Type: config.ReportHealthchecks, URL: s.URL + "/ping/abc"}, creds.Store{}, opts(s, ""))
	r.Finish(context.Background(), fullStatus(), true)
	if s.hits[0].path != "/ping/abc" {
		t.Errorf("succès attendu malgré l'espace faible : %s", s.hits[0].path)
	}
	lines := strings.Split(s.hits[0].body, "\n")
	if lines[0] != "kura-agent 1.2.3 sur SRV01 (Windows Server 2022 Standard, build 20348.2849, CLI AWS 2.27.3)" {
		t.Errorf("ligne 1 : %q", lines[0])
	}
	if lines[2] != "Espace libre : C: 38 Go (16 %) ; D: 3,2 Go (0 %) ← attention" {
		t.Errorf("ligne 3 : %q", lines[2])
	}
}

func TestDiskLabels(t *testing.T) {
	for in, want := range map[string]string{`C:\`: "C:", "/": "/", "/srv/data/": "/srv/data", `D:\Montage\`: `D:\Montage`} {
		if got := VolumeLabel(in); got != want {
			t.Errorf("%q : %q", in, got)
		}
	}
	for in, want := range map[uint64]string{3435973836: "3,2 Go", 41234567168: "38 Go", 512 << 20: "512 Mo"} {
		if got := Gigabytes(in); got != want {
			t.Errorf("%d : %q, attendu %q", in, got, want)
		}
	}
}
