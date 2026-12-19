package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/history"
	"github.com/E-C-G/kura-agent/internal/state"
)

// historyBench : configuration d'exemple (quotidienne à 22:30, job documents) et
// 30 jours d'historique, une exécution manquée et une ligne illisible.
func historyBench(t *testing.T) (historyEnv, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	loc := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = loc })
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join("..", "..", "configs", "example-linux.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, src, 0o600); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for d := time.Date(2026, 11, 20, 22, 30, 0, 0, time.UTC); !d.After(time.Date(2026, 12, 19, 22, 30, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
		if d.Day() == 7 {
			continue
		}
		res := state.ResultOK
		if d.Day() == 15 {
			res = state.ResultWarning
		}
		start := d.Add(20 * time.Second)
		end := start.Add(17 * time.Minute)
		st := state.Status{State: "idle", RunID: start.Format("2006-01-02_1504"), Result: res, StartedAt: start, EndedAt: &end,
			LastSuccess: &end, DurationS: 17 * 60,
			Jobs: []state.JobStatus{{ID: "documents", Name: "Documents", Result: res, Uploaded: 30, Attempts: 1, DurationS: 900,
				Message: map[bool]string{true: "1 fichier ignoré"}[res == state.ResultWarning]}}}
		b, _ := json.Marshal(st)
		lines = append(lines, string(b))
		if d.Day() == 1 {
			lines = append(lines, `{"run_id": coupée`)
		}
	}
	hist := filepath.Join(dir, "history.jsonl")
	if err := os.WriteFile(hist, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runs := filepath.Join(dir, "logs", "runs")
	// Journal gardé pour la dernière exécution seulement.
	if err := os.MkdirAll(filepath.Join(runs, "2026-12-19_2230"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	return historyEnv{
		now: time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC), host: "SRV01", configPath: cfg, historyFile: hist,
		statusFile: filepath.Join(dir, "status.json"), suspendFile: filepath.Join(dir, "suspend.json"), runsDir: runs,
		stdout: &out, stderr: &errb,
	}, &out, &errb
}

func TestHistoryText(t *testing.T) {
	env, out, errb := historyBench(t)
	if code := runHistory(nil, env); code != 0 {
		t.Fatalf("code %d : %s", code, errb)
	}
	text := out.String()
	for _, want := range []string{
		"SRV01 – 30 derniers jours (19/11 au 19/12), planification quotidienne 22:30",
		"29 sur 30 prévues (1 manquée : 07/12, poste éteint ?)",
		"28 OK · 1 avertissement · 0 erreur · 0 garde-fou",
		"97 % (OK et avertissements, sur les exécutions prévues)",
		"2 j 0 h 00 sans sauvegarde réussie (du 06/12 22:47 au 08/12 22:47)",
		"médiane 17 min",
		"documents",
		"19/12 22:30  OK      17 min  " + filepath.Join(env.runsDir, "2026-12-19_2230", "run.log"),
		"18/12 22:30  OK      17 min  journal purgé",
		"1 ligne illisible ignorée",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("%q absent de :\n%s", want, text)
		}
	}
	if n := strings.Count(text, "journal purgé"); n != 9 {
		t.Errorf("10 exécutions listées attendues (9 journaux purgés), reçu %d :\n%s", n, text)
	}
}

// Le texte et --json donnent les mêmes chiffres.
func TestHistoryJSONMatchesText(t *testing.T) {
	env, out, _ := historyBench(t)
	runHistory(nil, env)
	text := out.String()
	out.Reset()
	if code := runHistory([]string{"--json"}, env); code != 0 {
		t.Fatal(code)
	}
	var rep history.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Schema != 1 || rep.Host != "SRV01" || rep.UnreadableLines != 1 {
		t.Errorf("en-tête JSON : %+v", rep)
	}
	num := func(re string) int {
		m := regexp.MustCompile(re).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("%s absent du texte", re)
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	s := rep.Summary
	checks := []struct {
		re   string
		json int
	}{
		{`(\d+) sur \d+ prévues`, s.Executed},
		{`\d+ sur (\d+) prévues`, *s.Planned},
		{`(\d+) OK ·`, s.OK},
		{`(\d+) avertissement`, s.Warning},
		{`(\d+) erreur`, s.Error},
		{`(\d+) garde-fou`, s.Guard},
		{`Réussite\s+(\d+) %`, int(*s.SuccessRate*100 + 0.5)},
		{`médiane (\d+) min`, int(*s.Duration.MedianS / 60)},
		{`(\d+) ligne illisible`, rep.UnreadableLines},
	}
	for _, c := range checks {
		if got := num(c.re); got != c.json {
			t.Errorf("%s : texte %d, JSON %d", c.re, got, c.json)
		}
	}
	if len(rep.Runs) != 10 || rep.Runs[0].LogDir == "" || !rep.Runs[1].LogPurged {
		t.Errorf("runs : log_dir / log_purged : %+v", rep.Runs[:2])
	}
	if strings.Count(text, "journal purgé") != countPurged(rep.Runs) {
		t.Error("journaux purgés : texte et JSON diffèrent")
	}
}

func countPurged(runs []history.RunEntry) int {
	n := 0
	for _, r := range runs {
		if r.LogPurged {
			n++
		}
	}
	return n
}

func TestHistoryOptions(t *testing.T) {
	cases := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--days", "90", "--since", "2026-11-01"}, 4, "s'excluent"},
		{[]string{"--job", "documents", "--prepare", "x"}, 4, "s'excluent"},
		{[]string{"--days", "0"}, 4, "de 1 à 365"},
		{[]string{"--days", "400"}, 4, "de 1 à 365"},
		{[]string{"--since", "19/11/2026"}, 4, "AAAA-MM-JJ"},
		{[]string{"--runs", "-1"}, 4, "--runs"},
		{[]string{"--job", "inconnu"}, 4, "jobs connus : documents"},
		{[]string{"--prepare", "x"}, 4, "préparations connues : aucun"},
		{[]string{"--inconnue"}, 4, ""},
	}
	for _, c := range cases {
		env, _, errb := historyBench(t)
		if code := runHistory(c.args, env); code != c.code || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%v : code %d (%d attendu), %q", c.args, code, c.code, errb)
		}
	}

	env, out, _ := historyBench(t)
	if code := runHistory([]string{"--failures", "--runs", "all"}, env); code != 0 {
		t.Fatal(code)
	}
	if text := out.String(); !strings.Contains(text, "15/12 22:30  AVERT.") || strings.Contains(text, "22:30  OK") {
		t.Errorf("--failures :\n%s", text)
	}
	env, out, _ = historyBench(t)
	runHistory([]string{"--runs", "0", "--since", "2026-12-10"}, env)
	if text := out.String(); strings.Contains(text, "Dernières exécutions") || !strings.Contains(text, "depuis le 10/12/2026") ||
		!strings.Contains(text, "10 sur 10 prévues") {
		t.Errorf("--runs 0 --since :\n%s", text)
	}
	env, out, _ = historyBench(t)
	runHistory([]string{"--days", "90"}, env)
	if text := out.String(); !strings.Contains(text, "historique disponible depuis le 20/11/2026") {
		t.Errorf("période raccourcie non signalée :\n%s", text)
	}
}

func TestHistoryAbsentOrUnreadable(t *testing.T) {
	env, _, errb := historyBench(t)
	env.historyFile = filepath.Join(t.TempDir(), "absent.jsonl")
	if code := runHistory(nil, env); code != 3 || !strings.Contains(errb.String(), "aucune exécution") {
		t.Errorf("absent : code %d, %s", code, errb)
	}
	env, _, errb = historyBench(t)
	if err := os.WriteFile(env.historyFile, []byte("pas du json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runHistory(nil, env); code != 3 || !strings.Contains(errb.String(), "illisible") {
		t.Errorf("illisible : code %d, %s", code, errb)
	}
}

// Sans configuration lisible : bilan sans exécutions prévues, signalé.
func TestHistoryWithoutConfig(t *testing.T) {
	env, out, _ := historyBench(t)
	env.configPath = filepath.Join(t.TempDir(), "absente.yaml")
	if code := runHistory(nil, env); code != 0 {
		t.Fatal(code)
	}
	if text := out.String(); !strings.Contains(text, "configuration illisible") || !strings.Contains(text, "29 (planification inconnue)") {
		t.Errorf("sans configuration :\n%s", text)
	}
}

// history n'écrit aucun fichier.
func TestHistoryWritesNothing(t *testing.T) {
	env, _, _ := historyBench(t)
	dir := filepath.Dir(env.historyFile)
	before := snapshot(t, dir)
	runHistory(nil, env)
	runHistory([]string{"--json", "--runs", "all"}, env)
	if after := snapshot(t, dir); after != before {
		t.Errorf("fichiers modifiés :\navant %s\naprès %s", before, after)
	}
}

func snapshot(t *testing.T, dir string) string {
	var b strings.Builder
	err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		b.WriteString(p + " " + strconv.FormatInt(fi.Size(), 10) + " " + fi.ModTime().String() + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
