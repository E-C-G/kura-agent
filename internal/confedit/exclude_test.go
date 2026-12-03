package confedit

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/E-C-G/kura-agent/internal/awscli"
)

func TestExcludePattern(t *testing.T) {
	cases := []struct {
		source, path string
		windows      bool
		want         string
	}{
		{"D:/Developpement", `D:\Developpement\MOD1\outils\bin\ericbatd.log`, true, "MOD1/outils/bin/ericbatd.log"},
		{`d:\developpement\`, `D:\Developpement\a [1]\x*y?.txt`, true, "a [[]1]/x[*]y[?].txt"},
		{"/srv/data", "/srv/data/compta/verrou.xlsx", false, "compta/verrou.xlsx"},
	}
	for _, c := range cases {
		got, err := ExcludePattern(c.source, c.path, c.windows)
		if err != nil || got != c.want {
			t.Errorf("%s : %q, %v ; attendu %q", c.path, got, err, c.want)
			continue
		}
		// Le motif écarte bien ce fichier, et lui seul, comme le ferait aws.
		m := awscli.ExcludeMatcherFor(c.source, []string{got}, c.windows)
		if !m(c.path) {
			t.Errorf("%q n'exclut pas %s", got, c.path)
		}
		if m(c.path + ".old") {
			t.Errorf("%q exclut aussi un autre fichier", got)
		}
	}
	if _, err := ExcludePattern("/srv/data", "/srv/database/x", false); err == nil {
		t.Error("chemin hors de la source accepté")
	}
}

const anchored = `version: 1
profile:
  name: poste
  endpoint: https://s3.eu-west-2.wasabisys.com
  bucket: poste-eric
schedule:
  type: daily
  time: "12:30"
jobs:
  - id: dev-d
    source: "/d"
    destination: D
    exclude: &dev_exclude
      - "*/.git/*"
      - "*Thumbs.db"
      # Sorties de compilation, à décommenter
      # - "*/target/*"
    guard:
      min_source_files: 10

  - id: dev-c
    source: "/c"
    destination: C
    exclude: *dev_exclude

  - id: ghidra
    source: "/g"
    destination: G
    delete: true
`

func TestAddExcludeAnchoredList(t *testing.T) {
	// dev-c reprend la liste de dev-d : le motif va dans l'ancre, dev-d est nommé.
	res, err := AddExclude([]byte(anchored), "dev-c", "MOD1/outils/bin/ericbatd.log")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(anchored, "      - \"*Thumbs.db\"\n", "      - \"*Thumbs.db\"\n      - \"MOD1/outils/bin/ericbatd.log\"\n", 1)
	if string(res.Text) != want {
		t.Fatalf("texte :\n%s", res.Text)
	}
	if res.Line != 16 || res.Anchor != "dev_exclude" || !reflect.DeepEqual(res.Shared, []string{"dev-d"}) {
		t.Fatalf("%+v", res)
	}
	if _, err := AddExclude(res.Text, "dev-d", "MOD1/outils/bin/ericbatd.log"); !errors.Is(err, ErrAlreadyExcluded) {
		t.Errorf("doublon : %v", err)
	}
}

func TestAddExcludeNewKey(t *testing.T) {
	res, err := AddExclude([]byte(anchored), "ghidra", "projet.lock")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(res.Text), "    delete: true\n    exclude:\n      - \"projet.lock\"\n") || res.Line != 30 || res.Anchor != "" {
		t.Fatalf("%+v\n%s", res, res.Text)
	}
}

func TestAddExcludeFlowAndCRLF(t *testing.T) {
	text := strings.ReplaceAll(strings.Replace(anchored, "    delete: true\n", "    delete: true\n    exclude: [\"*.lock\"]   # verrous\n", 1), "\n", "\r\n")
	res, err := AddExclude([]byte(text), "ghidra", "a.tmp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Text), "    exclude: [\"*.lock\", \"a.tmp\"]   # verrous\r\n") || strings.Count(string(res.Text), "\r\n") != strings.Count(text, "\r\n") {
		t.Fatalf("%q", res.Text)
	}
	empty := strings.Replace(anchored, "    delete: true\n", "    delete: true\n    exclude: []\n", 1)
	if res, err := AddExclude([]byte(empty), "ghidra", "a.tmp"); err != nil || !strings.Contains(string(res.Text), `exclude: ["a.tmp"]`) {
		t.Fatalf("liste vide en ligne : %v %s", err, res.Text)
	}
}

func TestAddExcludeErrors(t *testing.T) {
	if _, err := AddExclude([]byte(anchored), "absent", "x"); err == nil {
		t.Error("job absent accepté")
	}
	if _, err := AddExclude([]byte("jobs: [\n"), "x", "y"); err == nil {
		t.Error("YAML illisible accepté")
	}
}

func TestSharedChanges(t *testing.T) {
	res, err := AddExclude([]byte(anchored), "dev-d", "x.log")
	if err != nil {
		t.Fatal(err)
	}
	got := SharedChanges([]byte(anchored), res.Text)
	if len(got) != 1 || !strings.Contains(got[0], "&dev_exclude") || !strings.Contains(got[0], "dev-c, dev-d") {
		t.Fatalf("%q", got)
	}
	// Une liste propre à un job, ou aucun changement : rien à signaler.
	solo, _ := AddExclude([]byte(anchored), "ghidra", "y.log")
	if got := SharedChanges([]byte(anchored), solo.Text); len(got) != 0 {
		t.Errorf("liste non partagée : %q", got)
	}
	if got := SharedChanges([]byte(anchored), []byte(anchored)); len(got) != 0 {
		t.Errorf("sans changement : %q", got)
	}
}
