package config

import (
	"strings"
	"testing"
)

// positionBase : configuration valide, sur laquelle chaque cas fait une erreur.
const positionBase = `version: 1
profile:
  name: poste
  endpoint: https://s3.eu-west-2.wasabisys.com
  bucket: poste-eric
schedule:
  type: daily
  time: "12:30"
  days: [mon, tue]
jobs:
  - id: dev-d
    source: "D:/Developpement"
    destination: D/Developpement
    exclude: &dev
      - "*/.git/*"
  - id: dev-c
    source: "C:/Dev"
    destination: C/Dev
    exclude: *dev
`

func problemsOf(t *testing.T, text string) []Problem {
	t.Helper()
	_, err := Parse([]byte(text), LoadOptions{Env: testEnv()})
	if err == nil {
		t.Fatal("erreur attendue")
	}
	ps := Problems([]byte(text), err)
	if len(ps) == 0 {
		t.Fatalf("aucun problème placé pour %v", err)
	}
	return ps
}

func find(ps []Problem, field string) (Problem, bool) {
	for _, p := range ps {
		if p.Field == field {
			return p, true
		}
	}
	return Problem{}, false
}

func TestBaseIsValid(t *testing.T) {
	if _, err := Parse([]byte(positionBase), LoadOptions{Env: testEnv()}); err != nil {
		t.Fatalf("base invalide : %v", err)
	}
}

func TestProblemsValidationFields(t *testing.T) {
	cases := []struct {
		name, from, to, field string
		line, col             int
	}{
		{"valeur scalaire", "bucket: poste-eric", "bucket: Poste_Eric", "profile.bucket", 5, 11},
		{"élément de liste en ligne", "days: [mon, tue]", "days: [mon, tux]", "schedule.days[1]", 9, 15},
		{"champ d'un job", `destination: C/Dev`, `destination: "/C/Dev"`, "jobs[1].destination", 18, 18},
		{"heure", `time: "12:30"`, `time: "25:30"`, "schedule.time", 8, 9},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text := strings.Replace(positionBase, c.from, c.to, 1)
			ps := problemsOf(t, text)
			p, ok := find(ps, c.field)
			if !ok {
				t.Fatalf("pas d'erreur sur %s : %v", c.field, ps)
			}
			if p.Line != c.line || p.Column != c.col {
				t.Errorf("%s placé ligne %d colonne %d, attendu %d:%d (%s)", c.field, p.Line, p.Column, c.line, c.col, p)
			}
		})
	}
}

func TestProblemsMissingFieldOnParent(t *testing.T) {
	// bucket absent : l'erreur est placée sur « profile », où l'ajouter.
	text := strings.Replace(positionBase, "  bucket: poste-eric\n", "", 1)
	p, ok := find(problemsOf(t, text), "profile.bucket")
	if !ok || p.Line != 2 || p.Column != 1 {
		t.Fatalf("profile.bucket absent : %+v, attendu ligne 2 colonne 1", p)
	}
}

func TestProblemsThroughAlias(t *testing.T) {
	// Le champ fautif vient d'une ancre : l'erreur est placée sur l'ancre, là où on
	// peut la corriger, pour chaque job qui la reprend.
	text := strings.Replace(positionBase, "    exclude: &dev\n", "    guard: &g {max_delete_ratio: 3}\n    exclude: &dev\n", 1)
	text = strings.Replace(text, "    exclude: *dev\n", "    guard: *g\n    exclude: *dev\n", 1)
	ps := problemsOf(t, text)
	for _, f := range []string{"jobs[0].guard.max_delete_ratio", "jobs[1].guard.max_delete_ratio"} {
		p, ok := find(ps, f)
		if !ok {
			t.Fatalf("pas d'erreur sur %s : %v", f, ps)
		}
		if p.Line != 14 || p.Column != 34 {
			t.Errorf("%s placé %d:%d, attendu 14:34 (l'ancre)", f, p.Line, p.Column)
		}
	}
}

func TestProblemsUnknownField(t *testing.T) {
	text := strings.Replace(positionBase, "    destination: D/Developpement\n", "    destination: D/Developpement\n    exlude: []\n", 1)
	ps := problemsOf(t, text)
	if len(ps) != 1 || ps[0].Line != 14 || ps[0].Column != 5 || !strings.Contains(ps[0].Message, "exlude") {
		t.Fatalf("champ inconnu : %+v, attendu ligne 14 colonne 5", ps)
	}
	if strings.HasPrefix(ps[0].Message, "line") {
		t.Errorf("la ligne doit être donnée à part, pas dans le message : %q", ps[0].Message)
	}
}

func TestProblemsSyntax(t *testing.T) {
	text := strings.Replace(positionBase, "  type: daily", "  type: daily: x", 1)
	ps := problemsOf(t, text)
	if ps[0].Line != 7 {
		t.Fatalf("erreur de syntaxe : %+v, attendu ligne 7", ps)
	}
}

func TestProblemsDurationLine(t *testing.T) {
	text := strings.Replace(positionBase, `  time: "12:30"`, "  time: \"12:30\"\n  max_duration: deux heures", 1)
	ps := problemsOf(t, text)
	if ps[0].Line != 9 || ps[0].Column != 3 {
		t.Fatalf("durée invalide : %+v, attendu ligne 9 colonne 3", ps)
	}
}

func TestProblemsSecondDocument(t *testing.T) {
	text := positionBase + "---\nversion: 2\n"
	ps := problemsOf(t, text)
	if ps[0].Line != 20 {
		t.Fatalf("second document : %+v, attendu ligne 20", ps)
	}
}

func TestProblemsEmpty(t *testing.T) {
	ps := problemsOf(t, "# rien\n")
	if ps[0].Line != 1 || ps[0].Message != "configuration vide" {
		t.Fatalf("configuration vide : %+v", ps)
	}
}

func TestErrorTextUnchanged(t *testing.T) {
	// Les messages d'erreur de Parse ne changent pas : la place est à part.
	text := strings.Replace(positionBase, "bucket: poste-eric", "bucket: Poste_Eric", 1)
	_, err := Parse([]byte(text), LoadOptions{Env: testEnv()})
	if err == nil || strings.Contains(err.Error(), "ligne") {
		t.Fatalf("message : %v", err)
	}
}

func TestProblemString(t *testing.T) {
	p := Problem{Line: 12, Column: 5, Field: "jobs[1].source", Message: "obligatoire"}
	if got, want := p.String(), "ligne 12, colonne 5 : jobs[1].source : obligatoire"; got != want {
		t.Errorf("%q, attendu %q", got, want)
	}
}
