package confedit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/pkg/config"
)

func render(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteByte(l.Kind)
		b.WriteString(l.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestDiffAddedLine(t *testing.T) {
	old := "a\nb\nc\n"
	cur := "a\nb\nb2\nc\n"
	got := Diff(old, cur)
	if want := " a\n b\n+b2\n c\n"; render(got) != want {
		t.Fatalf("diff :\n%s", render(got))
	}
	if a, r := Stats(got); a != 1 || r != 0 {
		t.Errorf("stats %d/%d", a, r)
	}
	ch := Changed(got)
	if len(ch) != 1 || ch[0].NewNo != 3 || ch[0].OldNo != 0 {
		t.Errorf("ligne ajoutée : %+v", ch)
	}
}

func TestDiffReplaceAndCRLF(t *testing.T) {
	got := Diff("x: 1\r\ny: 2\r\nz: 3\r\n", "x: 1\ny: 20\nz: 3")
	if want := " x: 1\n+y: 20\n-y: 2\n z: 3\n"; render(got) != want && render(got) != " x: 1\n-y: 2\n+y: 20\n z: 3\n" {
		t.Fatalf("diff :\n%s", render(got))
	}
	for _, l := range got {
		if l.Kind == Removed && l.OldNo != 2 || l.Kind == Added && l.NewNo != 2 {
			t.Errorf("numéros : %+v", l)
		}
	}
}

func TestDiffIdenticalAndEmpty(t *testing.T) {
	if ch := Changed(Diff("a\nb", "a\nb\n")); len(ch) != 0 {
		t.Errorf("textes identiques au saut de ligne final près : %v", ch)
	}
	if a, r := Stats(Diff("", "a\nb\n")); a != 2 || r != 0 {
		t.Errorf("depuis un texte vide : %d/%d", a, r)
	}
}

func TestDiffLargeFallsBackToBlock(t *testing.T) {
	var a, b []string
	for i := 0; i < 3000; i++ {
		a = append(a, "a"+string(rune('a'+i%26)))
		b = append(b, "b"+string(rune('a'+i%26)))
	}
	got := Diff(strings.Join(a, "\n"), strings.Join(b, "\n"))
	if ad, r := Stats(got); ad != 3000 || r != 3000 {
		t.Fatalf("bloc : %d/%d", ad, r)
	}
}

const valid = `version: 1
profile:
  name: poste
  endpoint: https://s3.eu-west-2.wasabisys.com
  bucket: poste-eric
schedule:
  type: daily
  time: "12:30"
jobs:
  - id: d
    source: "/tmp"
    destination: D
`

func parse(t *testing.T, s string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(s), config.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPlainSecrets(t *testing.T) {
	cases := map[string]string{
		"clé AWS":             "# AKIAABCDEFGHIJKLMNOP\n",
		"clé secrète":         "aws_secret_access_key = x\n",
		"ping healthchecks":   "# https://hc-ping.com/0b6d3f8e-1111-2222-3333-444455556666\n",
		"ping avec majuscule": "# HTTPS://HC-PING.COM/abc\n",
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			text := valid + extra
			ps := PlainSecrets([]byte(text), nil)
			if len(ps) != 1 || ps[0].Line != 13 || ps[0].Column < 1 {
				t.Fatalf("%+v", ps)
			}
		})
	}
	if ps := PlainSecrets([]byte(valid+"  # credential:wasabi, AKIA en minuscules : akiaabcdefghijklmnop\n"), nil); len(ps) != 0 {
		t.Errorf("faux positif : %+v", ps)
	}
}

func TestPlainHealthchecksURLFromConfig(t *testing.T) {
	text := valid + "notify:\n  report:\n    type: healthchecks\n    url: https://hc.example.org/ping/abc\n"
	ps := PlainSecrets([]byte(text), parse(t, text))
	if len(ps) != 1 || ps[0].Field != "notify.report.url" || ps[0].Line != 16 || ps[0].Column != 10 {
		t.Fatalf("%+v", ps)
	}
	ref := valid + "notify:\n  report:\n    type: healthchecks\n    url: credential:hc-url\n"
	if ps := PlainSecrets([]byte(ref), parse(t, ref)); len(ps) != 0 {
		t.Errorf("référence refusée : %+v", ps)
	}
}

func TestBackupsAndPrune(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	for i := 0; i < 25; i++ {
		name := cfg + "." + base.Add(time.Duration(i)*time.Minute).Format(BackupLayout) + ".bak"
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	other := cfg + ".perso.bak"
	os.WriteFile(other, []byte("x"), 0o644)
	bs, err := Backups(cfg)
	if err != nil || len(bs) != 25 {
		t.Fatalf("%d copies, %v", len(bs), err)
	}
	if !bs[0].Time.Equal(base.Add(24 * time.Minute)) {
		t.Errorf("la plus récente d'abord : %v", bs[0].Time)
	}
	if err := Prune(cfg, KeepBackups); err != nil {
		t.Fatal(err)
	}
	bs, _ = Backups(cfg)
	if len(bs) != KeepBackups || !bs[len(bs)-1].Time.Equal(base.Add(5*time.Minute)) {
		t.Fatalf("après tri : %d copies, la plus ancienne %v", len(bs), bs[len(bs)-1].Time)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("fichier étranger supprimé : %v", err)
	}
}

func TestCompare(t *testing.T) {
	old := parse(t, valid)
	if c := Compare(old, parse(t, valid+"logging:\n  level: debug\n")); c.Task || c.Profile {
		t.Errorf("journal seul : %+v", c)
	}
	if c := Compare(old, parse(t, strings.Replace(valid, "12:30", "13:00", 1))); !c.Task || c.Profile {
		t.Errorf("heure : %+v", c)
	}
	if c := Compare(old, parse(t, strings.Replace(valid, "bucket: poste-eric", "bucket: poste-eric2", 1))); c.Task || !c.Profile {
		t.Errorf("bucket : %+v", c)
	}
	if c := Compare(old, parse(t, valid+"tray:\n  users: [eric]\n")); !c.Task {
		t.Errorf("comptes de l'icône : %+v", c)
	}
	if c := Compare(nil, old); !c.Task || !c.Profile {
		t.Errorf("sans ancienne configuration : %+v", c)
	}
}

func TestSHA256(t *testing.T) {
	if got := SHA256([]byte("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Error(got)
	}
}
