package config

import (
	"slices"
	"strings"
	"testing"
)

const withSystem = `
version: 1
profile:
  endpoint: https://s3.eu-central-1.wasabisys.com
  bucket: acme-srv01
schedule:
  type: daily
  time: "22:30"
prepare:
  - id: systeme
    type: system
  - id: systeme-chiffre
    type: age
    input: systeme
    recipients:
      - age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p
jobs:
  - id: systeme
    source: "${STAGING:systeme-chiffre}"
    destination: SYSTEME
    every: 24h
`

func TestSystemLoads(t *testing.T) {
	c, err := Parse([]byte(withSystem), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := c.PrepareByID("systeme")
	paths, declared := p.SystemPaths()
	if declared || !slices.Equal(paths, []string{"/etc", "/root", "/usr/local", "/opt", "/var/spool/cron"}) {
		t.Fatalf("dossiers par défaut : %v (déclarés %v)", paths, declared)
	}
	paths[0] = "/autre" // copie : les valeurs par défaut ne bougent pas
	if SystemDefaultPaths()[0] != "/etc" {
		t.Fatal("dossiers par défaut modifiables")
	}
	p.Paths = []string{"/srv/conf"}
	if paths, declared = p.SystemPaths(); !declared || !slices.Equal(paths, []string{"/srv/conf"}) {
		t.Fatalf("dossiers déclarés : %v (%v)", paths, declared)
	}
}

func TestSystemValidation(t *testing.T) {
	const typ = "    type: system\n"
	with := func(s string) string { return typ + "    " + s + "\n" }
	gpg := "    type: gpg\n    input: systeme\n"
	cases := []struct{ name, from, to, want string }{
		{"clair envoyé malgré age", "${STAGING:systeme-chiffre}", "${STAGING:systeme}", "son clair ne part jamais"},
		{"sans chiffrement", "    input: systeme\n", "    source: /srv\n", "prepare[0] : systeme : chiffrement obligatoire"},
		{"gpg", "    type: age\n    input: systeme\n", gpg, "se chiffre avec age seulement"},
		{"relatif", typ, with("paths: [etc]"), "prepare[0].paths[0]"},
		{"racine", typ, with("paths: [/]"), "autre que /"},
		{"..", typ, with("paths: [/etc/../root]"), "prepare[0].paths[0]"},
		{"recouvrement", typ, with("paths: [/etc, /etc/ssh]"), "recouvre l'entrée 1"},
		{"noyau", typ, with("paths: [/proc/sys]"), "système de fichiers du noyau"},
		{"coffre", typ, with("paths: [/etc/credstore.encrypted]"), "jamais archivé"},
		{"agent", typ, with("paths: [/var/lib/kura/staging]"), "jamais archivé"},
		{"exclusion relative", typ, with(`exclude: ["opt/cache"]`), "prepare[0].exclude[0]"},
		{"exclusion de tout", typ, with(`exclude: ["/**"]`), "exclurait tout"},
		{"clé d'un autre type", typ, with("source: /etc"), "system prend paths, manifest, exclude et timeout"},
		{"manifeste sans job", typ, with("manifest: [/srv]"), "prepare[0].manifest[0]"},
		{"manifeste déjà archivé", typ, with("manifest: [/opt/appli]"), "déjà dans l'archive"},
		{"manifeste relatif", typ, with("manifest: [home]"), "prepare[0].manifest[0]"},
		{"manifest ailleurs", "    input: systeme\n", "    input: systeme\n    manifest: [/home]\n", "réservés à system"},
		{"paths ailleurs", "    input: systeme\n", "    input: systeme\n    paths: [/etc]\n", "réservés à system"},
	}
	for _, c := range cases {
		yaml := strings.Replace(withSystem, c.from, c.to, 1)
		if yaml == withSystem {
			t.Fatalf("%s : %q introuvable", c.name, c.from)
		}
		if err := parseWith(t, yaml, LoadOptions{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s : %q attendu, reçu %v", c.name, c.want, err)
		}
	}
	// Manifeste : dossier d'un job, ou dossier qu'un job contient.
	for _, src := range []string{"/home", "/home/", "/"} {
		yaml := strings.Replace(withSystem, typ, with("manifest: [/home]"), 1) +
			"  - id: home\n    source: " + src + "\n    destination: HOME\n"
		if err := parseWith(t, yaml, LoadOptions{}); err != nil {
			t.Errorf("manifest de /home envoyé par %s : %v", src, err)
		}
	}
	// Sans préparation age, même si aucun job ne prend la version en clair.
	c, err := Parse([]byte(withSystem), LoadOptions{Env: testEnv()})
	if err != nil {
		t.Fatal(err)
	}
	c.Prepare = c.Prepare[:1]
	c.Jobs[0].Prepare = "systeme"
	if err := c.Validate(ValidateOptions{}); err == nil || !strings.Contains(err.Error(), "chiffrement obligatoire") {
		t.Errorf("archive en clair acceptée : %v", err)
	}
}
