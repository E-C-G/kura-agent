package config

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const withFrequency = `
version: 1
profile:
  endpoint: https://s3.eu-west-2.wasabisys.com
  bucket: acme-srv01
schedule:
  type: daily
  time: "22:30"
%s
pre_tasks:
  - type: close_process
    process: outlook.exe
jobs:
  - id: data
    source: "E:/"
    destination: DATA
    delete: true
    exclude: ["*.pst"]
  - id: pst
    source: "E:/"
    destination: PST/E
    delete: true
%s
    depends_on_pre_task: outlook.exe
`

func frequencyConfig(schedDays, jobKeys string) string {
	return strings.Replace(strings.Replace(withFrequency, "%s", schedDays, 1), "%s", jobKeys, 1)
}

func TestJobIncludeEveryDays(t *testing.T) {
	c, err := Parse([]byte(frequencyConfig("", `    include: ["*.pst"]
    every: 30d
    days: [sat, sun]`)), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	j, _ := c.Job("pst")
	if len(j.Include) != 1 || j.Include[0] != "*.pst" || j.Every.Duration != 30*24*time.Hour || len(j.Days) != 2 {
		t.Fatalf("clés mal lues : %+v", j)
	}
	if !j.HasFrequency() {
		t.Error("HasFrequency : vrai attendu")
	}
	if d, _ := c.Job("data"); d.HasFrequency() || d.Include != nil {
		t.Errorf("job sans les clés : comportement inchangé attendu, reçu %+v", d)
	}
	if len(c.Warnings()) != 0 {
		t.Errorf("aucun avertissement attendu : data exclut déjà *.pst ; reçu %v", c.Warnings())
	}
}

func TestJobFrequencyValidation(t *testing.T) {
	cases := []struct {
		name, sched, keys, field string
	}{
		{"include vide", "", "    include: []", "jobs[1].include"},
		{"motif vide", "", `    include: ["*.pst", " "]`, "jobs[1].include[1]"},
		{"every trop court", "", "    every: 30m", "jobs[1].every"},
		{"every trop long", "", "    every: 91d", "jobs[1].every"},
		{"every sous la planification", "", "    every: 12h", "jobs[1].every"},
		{"jour inconnu", "", "    days: [sam]", "jobs[1].days[0]"},
		{"jour hors schedule.days", "  days: [mon, tue, wed, thu, fri]", "    days: [sun]", "jobs[1].days[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(frequencyConfig(tc.sched, tc.keys)), LoadOptions{Env: testEnv()})
			var ve ValidationErrors
			if !errors.As(err, &ve) {
				t.Fatalf("ValidationErrors attendu, reçu %v", err)
			}
			for _, fe := range ve {
				if fe.Field == tc.field {
					if fe.Line == 0 {
						t.Errorf("%s : position attendue dans le texte", tc.field)
					}
					return
				}
			}
			t.Fatalf("erreur attendue sur %s, reçu :\n%v", tc.field, err)
		})
	}

	// Accepté : days dans schedule.days, every égal à la planification, hourly avec days.
	for _, ok := range []struct{ sched, keys string }{
		{"  days: [mon, sat]", "    days: [sat]\n    every: 1d"},
	} {
		if _, err := Parse([]byte(frequencyConfig(ok.sched, ok.keys)), LoadOptions{Env: testEnv()}); err != nil {
			t.Errorf("%q : accepté attendu, reçu %v", ok.keys, err)
		}
	}
	hourly := strings.Replace(frequencyConfig("", "    days: [sun]\n    every: 2h"), "type: daily\n  time: \"22:30\"", "type: hourly", 1)
	if _, err := Parse([]byte(hourly), LoadOptions{Env: testEnv()}); err != nil {
		t.Errorf("hourly avec days et every: 2h : accepté attendu, reçu %v", err)
	}
}

func TestIncludeRefusedOnStagingSource(t *testing.T) {
	y := strings.Replace(withPrepare, "    delete: true\n", "    delete: true\n    include: [\"*.zip\"]\n", 1)
	_, err := Parse([]byte(y), LoadOptions{Env: testEnv()})
	if err == nil || !strings.Contains(err.Error(), "jobs[0].include") {
		t.Fatalf("include sur une source ${STAGING:…} : refus attendu, reçu %v", err)
	}
}

func TestIncludeOverlapWarning(t *testing.T) {
	y := strings.Replace(frequencyConfig("", `    include: ["*.pst", "*.ost"]`), `exclude: ["*.pst"]`, `exclude: ["*.tmp"]`, 1)
	c, err := Parse([]byte(y), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	w := c.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "*.pst, *.ost") || !strings.Contains(w[0], "data") {
		t.Fatalf("un avertissement attendu sur *.pst et *.ost envoyés deux fois, reçu %v", w)
	}
}

func TestParseDurationDays(t *testing.T) {
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "90d": 90 * 24 * time.Hour, "6h": 6 * time.Hour, "90s": 90 * time.Second} {
		if got, err := ParseDuration(in); err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v ; attendu %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"d", "1.5d", "-1d", "7j"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("ParseDuration(%q) : erreur attendue", bad)
		}
	}
}

func TestJobDue(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("fuseau Europe/Paris indisponible")
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, paris)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	ptr := func(s string) *time.Time { v := at(s); return &v }
	week := Duration{7 * 24 * time.Hour}

	cases := []struct {
		name string
		job  Job
		last *time.Time
		now  string
		due  bool
		next string // prochain passage si pas dû
	}{
		{"sans fréquence", Job{}, ptr("2026-12-16 22:45"), "2026-12-17 22:30", true, ""},
		{"jamais réussi", Job{Every: week}, nil, "2026-12-17 22:30", true, ""},
		{"days : bon jour", Job{Days: []string{"sat", "sun"}}, nil, "2026-12-19 22:30", true, ""},
		{"days : mauvais jour", Job{Days: []string{"sat", "sun"}}, nil, "2026-12-17 22:30", false, "2026-12-19 00:00"},
		// Réussi samedi 22:47, passage le samedi suivant 22:30 : dû (dates locales).
		{"every 7d : même jour une semaine après", Job{Every: week}, ptr("2026-12-12 22:47"), "2026-12-19 22:30", true, ""},
		{"every 7d : trop tôt", Job{Every: week}, ptr("2026-12-12 22:47"), "2026-12-18 22:30", false, "2026-12-19 00:00"},
		{"every 30d et week-end", Job{Every: Duration{30 * 24 * time.Hour}, Days: []string{"sat", "sun"}},
			ptr("2026-11-14 23:10"), "2026-12-15 22:30", false, "2026-12-19 00:00"},
		{"every 30d et week-end : dû", Job{Every: Duration{30 * 24 * time.Hour}, Days: []string{"sat", "sun"}},
			ptr("2026-11-14 23:10"), "2026-12-19 22:30", true, ""},
		// Passage à l'heure d'été (29 mars 2026) : 7 jours calendaires, 167 h seulement.
		{"heure d'été", Job{Every: week}, ptr("2026-03-26 02:30"), "2026-04-02 01:00", true, ""},
		// Heure d'hiver (25 octobre 2026) : 7 jours calendaires, 169 h.
		{"heure d'hiver", Job{Every: week}, ptr("2026-10-22 23:00"), "2026-10-28 23:30", false, "2026-10-29 00:00"},
		// hourly : comparaison des instants, tolérance de 10 %.
		{"every 2h : 1h50 suffit", Job{Every: Duration{2 * time.Hour}}, ptr("2026-12-17 10:05"), "2026-12-17 11:55", true, ""},
		{"every 2h : 1h40 ne suffit pas", Job{Every: Duration{2 * time.Hour}}, ptr("2026-12-17 10:05"), "2026-12-17 11:45", false, "2026-12-17 11:53"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := at(tc.now)
			if got := JobDue(tc.job, tc.last, now); got != tc.due {
				t.Fatalf("JobDue = %v, attendu %v", got, tc.due)
			}
			next := NextDue(tc.job, tc.last, now)
			if tc.due {
				if !next.Equal(now) {
					t.Errorf("NextDue d'un job dû = %v, attendu now", next)
				}
				return
			}
			if want := at(tc.next); !next.Equal(want) {
				t.Errorf("NextDue = %v, attendu %v", next, want)
			}
		})
	}
}

func TestLateThreshold(t *testing.T) {
	for _, tc := range []struct {
		job  Job
		want time.Duration
	}{
		{Job{}, 0},
		{Job{Every: Duration{30 * 24 * time.Hour}}, 60 * 24 * time.Hour},
		{Job{Every: Duration{7 * 24 * time.Hour}, Days: []string{"sun"}}, 14 * 24 * time.Hour},
		{Job{Days: []string{"sat", "sun"}}, 8 * 24 * time.Hour},
	} {
		if got := LateThreshold(tc.job); got != tc.want {
			t.Errorf("LateThreshold(%+v) = %v, attendu %v", tc.job, got, tc.want)
		}
	}
}
