package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/confedit"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// installed prépare un poste installé : config.yaml en place, secrets dans le coffre.
func installed(t *testing.T) (*fakeSys, system, string) {
	t.Helper()
	dir := t.TempDir()
	f := &fakeSys{t: t}
	sys := f.system(dir)
	src := writeConfig(t, dir, "")
	if code := install(sys, installOptions{cfgPath: src}); code != 0 {
		t.Fatalf("install : code %d, appels %v", code, f.calls)
	}
	f.calls, f.asked = nil, nil
	text, err := os.ReadFile(sys.configFile)
	if err != nil {
		t.Fatal(err)
	}
	return f, sys, string(text)
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func backups(t *testing.T, cfg string) []confedit.Backup {
	t.Helper()
	bs, err := confedit.Backups(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return bs
}

// Empreinte calculée par la console sur une copie collée depuis le Bloc-notes (CRLF) :
// acceptée ; une configuration modifiée depuis reste refusée.
func TestApplyExpectTextSHA(t *testing.T) {
	_, sys, cur := installed(t)
	pasted := strings.ReplaceAll(cur, "\n", "\r\n")
	next := cur + "# modif\n"
	if _, err := applyConfig(sys, applyRequest{Text: []byte(next), ExpectedSHA: config.TextSHA256([]byte(pasted)), By: "eric", Source: "la console"}); err != nil {
		t.Fatalf("empreinte du texte refusée : %v", err)
	}
	if mustRead(t, sys.configFile) != next {
		t.Fatal("configuration non remplacée")
	}
	// La configuration installée est maintenant next : l'empreinte de cur ne vaut plus.
	_, err := applyConfig(sys, applyRequest{Text: []byte(next + "# encore\n"), ExpectedSHA: config.TextSHA256([]byte(pasted)), By: "eric", Source: "la console"})
	var ce *ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("conflit attendu, obtenu %v", err)
	}
	if mustRead(t, sys.configFile) != next {
		t.Fatal("configuration écrasée malgré le conflit")
	}
}

func TestApplyAddsExclusion(t *testing.T) {
	f, sys, cur := installed(t)
	next := strings.Replace(cur, "    destination: DATA\n", "    destination: DATA\n    exclude: [\"*/outils/bin/ericbatd.log\"]\n", 1)
	res, err := applyConfig(sys, applyRequest{Text: []byte(next), ExpectedSHA: confedit.SHA256([]byte(cur)), By: "eric", Source: "l'icône"})
	if err != nil {
		t.Fatal(err)
	}
	if mustRead(t, sys.configFile) != next {
		t.Fatal("configuration non remplacée")
	}
	if res.Added != 1 || res.Removed != 0 || res.Backup == "" || mustRead(t, res.Backup) != cur {
		t.Fatalf("résultat %+v", res)
	}
	got := strings.Join(f.calls, " ")
	if strings.Contains(got, "task") {
		t.Errorf("planification refaite sans raison : %v", got)
	}
	if !strings.Contains(got, "validate") || f.validated == sys.configFile || f.mode != validateNoPing {
		t.Errorf("validate doit porter sur le candidat, avec le bucket, sans signal de test au bilan : %v (%s, mode %d)", got, f.validated, f.mode)
	}
	if _, err := os.Stat(f.validated); !os.IsNotExist(err) {
		t.Errorf("candidat laissé derrière : %v", err)
	}
	if len(f.audits) != 1 || !strings.Contains(f.audits[0], "depuis l'icône par eric (+1 −0 lignes") ||
		!strings.Contains(f.audits[0], "ericbatd.log") || !strings.Contains(f.audits[0], "élévation : admin") {
		t.Errorf("trace : %q", f.audits)
	}
	if len(f.reports) != 1 || !strings.Contains(f.reports[0], "par eric") {
		t.Errorf("bilan : %q", f.reports)
	}
	// EVO-31 : une exclusion ajoutée affaiblit la protection : alerte.
	if ev := f.events[0].ev; !ev.Alert || ev.Change != report.ChangeConfig || len(ev.Reasons) != 1 ||
		!strings.Contains(ev.Reasons[0], "exclusions ajoutées au job data (*/outils/bin/ericbatd.log)") {
		t.Errorf("signal : %+v", ev)
	}
	if mustRead(t, knownConfigFile(sys)) != next {
		t.Error("copie de référence non mise à jour")
	}
	if !strings.Contains(res.Summary(), "+1 −0 lignes") {
		t.Errorf("résumé : %s", res.Summary())
	}
}

func TestApplyScheduleChangeRedoesTask(t *testing.T) {
	f, sys, cur := installed(t)
	next := strings.Replace(cur, `time: "22:30"`, `time: "12:30"`, 1)
	res, err := applyConfig(sys, applyRequest{Text: []byte(next)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f.calls, " "), "task") || !strings.Contains(f.xml, "T12:30:00") {
		t.Fatalf("tâche non réenregistrée : %v", f.calls)
	}
	if len(res.Redone) != 1 {
		t.Errorf("étapes refaites : %v", res.Redone)
	}
}

func TestApplyTaskFailureRestoresEverything(t *testing.T) {
	f, sys, cur := installed(t)
	f.taskErr = errors.New("schtasks : accès refusé")
	next := strings.Replace(cur, `time: "22:30"`, `time: "12:30"`, 1)
	_, err := applyConfig(sys, applyRequest{Text: []byte(next)})
	if err == nil || !strings.Contains(err.Error(), "remises") {
		t.Fatalf("erreur attendue, ancienne configuration remise : %v", err)
	}
	if mustRead(t, sys.configFile) != cur {
		t.Fatal("ancienne configuration non remise")
	}
	if n := strings.Count(strings.Join(f.calls, " "), "task"); n < 2 {
		t.Errorf("ancienne tâche non réenregistrée : %v", f.calls)
	}
	if len(f.audits) != 0 || len(f.reports) != 0 {
		t.Errorf("trace d'un échec : %v %v", f.audits, f.reports)
	}
}

func TestApplyRefusals(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(cur string) string
		setup func(f *fakeSys)
		req   func(r *applyRequest)
		check func(t *testing.T, err error)
	}{
		{"YAML invalide", func(c string) string { return c + "jobs: [\n" }, nil, nil, func(t *testing.T, err error) {
			var inv *invalidConfigError
			if !errors.As(err, &inv) || len(inv.Problems) == 0 || inv.Problems[0].Line == 0 {
				t.Fatalf("%v", err)
			}
		}},
		{"secret en clair", func(c string) string { return c + "# AKIAABCDEFGHIJKLMNOP\n" }, nil, nil, func(t *testing.T, err error) {
			var inv *invalidConfigError
			if !errors.As(err, &inv) || !strings.Contains(inv.Msg, "secret") {
				t.Fatalf("%v", err)
			}
		}},
		{"conflit", func(c string) string { return c + "# modif\n" }, nil, func(r *applyRequest) { r.ExpectedSHA = "00" }, func(t *testing.T, err error) {
			var ce *ConflictError
			if !errors.As(err, &ce) || len(ce.Current) == 0 {
				t.Fatalf("%v", err)
			}
		}},
		{"validate en échec", func(c string) string { return c + "# modif\n" }, func(f *fakeSys) { f.validate = 3 }, nil, func(t *testing.T, err error) {
			if !errors.Is(err, errValidate) {
				t.Fatalf("%v", err)
			}
		}},
		{"sauvegarde en cours", func(c string) string { return c + "# modif\n" }, func(f *fakeSys) { f.busy = 1 }, nil, func(t *testing.T, err error) {
			if !errors.Is(err, errBusy) {
				t.Fatalf("%v", err)
			}
		}},
		{"hors ligne et profile changé", func(c string) string { return strings.Replace(c, "bucket: acme-srv01", "bucket: acme-srv02", 1) },
			nil, func(r *applyRequest) { r.Offline = true }, func(t *testing.T, err error) {
				if err == nil || !strings.Contains(err.Error(), "profile change") {
					t.Fatalf("%v", err)
				}
			}},
		{"secret manquant non saisi", func(c string) string { return strings.Replace(c, "credential:hc-url", "credential:hc-neuf", 1) },
			func(f *fakeSys) { f.askErr = errors.New("annulé") }, nil, func(t *testing.T, err error) {
				if err == nil || !strings.Contains(err.Error(), "hc-neuf") {
					t.Fatalf("%v", err)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, sys, cur := installed(t)
			if c.setup != nil {
				c.setup(f)
			}
			req := applyRequest{Text: []byte(c.edit(cur))}
			if c.req != nil {
				c.req(&req)
			}
			_, err := applyConfig(sys, req)
			c.check(t, err)
			if mustRead(t, sys.configFile) != cur {
				t.Fatal("configuration installée modifiée malgré le refus")
			}
			if len(backups(t, sys.configFile)) != 0 || len(f.audits) != 0 {
				t.Errorf("traces d'un refus : copies %v, journal %v", backups(t, sys.configFile), f.audits)
			}
			if strings.Contains(strings.Join(f.calls, " "), "task") {
				t.Errorf("planification touchée : %v", f.calls)
			}
		})
	}
}

func TestApplyWaitsForRunningBackup(t *testing.T) {
	f, sys, cur := installed(t)
	f.busy = 3
	waited := 0
	_, err := applyConfig(sys, applyRequest{Text: []byte(cur + "# modif\n"), Wait: true, WaitStatus: func() { waited++ }})
	if err != nil || waited != 1 || f.busy != 0 {
		t.Fatalf("attente : err %v, annoncée %d fois, reste %d", err, waited, f.busy)
	}
}

func TestApplyOfflineWhenProfileUnchanged(t *testing.T) {
	f, sys, cur := installed(t)
	if _, err := applyConfig(sys, applyRequest{Text: []byte(cur + "# modif\n"), Offline: true}); err != nil {
		t.Fatal(err)
	}
	if !f.offline {
		t.Error("validate pas appelé hors ligne")
	}
}

func TestApplyAsksMissingSecret(t *testing.T) {
	f, sys, cur := installed(t)
	next := strings.Replace(cur, "credential:hc-url", "credential:hc-neuf", 1)
	if _, err := applyConfig(sys, applyRequest{Text: []byte(next)}); err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 1 || !strings.Contains(f.asked[0], "hc-neuf") {
		t.Fatalf("saisies : %v", f.asked)
	}
	if v, err := sys.vault.Get("hc-neuf"); err != nil || v == "" {
		t.Fatalf("secret non enregistré : %v", err)
	}
}

func TestApplyUnchanged(t *testing.T) {
	f, sys, cur := installed(t)
	res, err := applyConfig(sys, applyRequest{Text: []byte(cur)})
	if err != nil || !res.Unchanged || len(f.audits) != 0 {
		t.Fatalf("inchangée : %+v, %v", res, err)
	}
}

func TestApplyKeepsTwentyBackups(t *testing.T) {
	_, sys, cur := installed(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	for i := 0; i < 30; i++ {
		p := sys.configFile + "." + base.Add(time.Duration(i)*time.Hour).Format(confedit.BackupLayout) + ".bak"
		os.WriteFile(p, []byte("x"), 0o644)
	}
	if _, err := applyConfig(sys, applyRequest{Text: []byte(cur + "# modif\n")}); err != nil {
		t.Fatal(err)
	}
	if n := len(backups(t, sys.configFile)); n != confedit.KeepBackups {
		t.Fatalf("%d copies", n)
	}
}

// install ne remplace plus la configuration en place quand validate échoue.
func TestInstallValidateFailureKeepsInstalledConfig(t *testing.T) {
	f, sys, cur := installed(t)
	f.validate = 3
	src := filepath.Join(filepath.Dir(sys.dataDir), "new.yaml")
	os.WriteFile(src, []byte(cur+"# nouvelle\n"), 0o644)
	if code := install(sys, installOptions{cfgPath: src}); code == 0 {
		t.Fatal("install réussi malgré validate en échec")
	}
	if mustRead(t, sys.configFile) != cur {
		t.Fatal("configuration en échec installée")
	}
	if f.validated == sys.configFile {
		t.Error("validate doit porter sur le candidat")
	}
}

func TestReorderFlags(t *testing.T) {
	got := strings.Join(reorderFlags([]string{"f.yaml", "--offline", "--expect-sha256", "ab"}), " ")
	if got != "--offline --expect-sha256 ab f.yaml" {
		t.Errorf("%s", got)
	}
}

// EVO-31 : une modification sans effet sur la protection reste une trace ; retirer
// la destination du bilan est une alerte, envoyée à l'ancienne destination.
func TestApplySignalsWeakening(t *testing.T) {
	f, sys, cur := installed(t)
	next := cur + "# commentaire\n"
	if _, err := applyConfig(sys, applyRequest{Text: []byte(next), By: "eric"}); err != nil {
		t.Fatal(err)
	}
	if len(f.events) != 1 || f.events[0].ev.Alert || len(f.events[0].ev.Reasons) != 0 {
		t.Fatalf("trace attendue : %+v", f.events)
	}
	f.events = nil
	i := strings.Index(next, "notify:")
	bare := next[:i]
	if _, err := applyConfig(sys, applyRequest{Text: []byte(bare), By: "eric"}); err != nil {
		t.Fatal(err)
	}
	if len(f.events) != 2 {
		t.Fatalf("deux signaux attendus : %+v", f.events)
	}
	old, quiet := f.events[0], f.events[1]
	if old.cfg.Notify.Report == nil || !old.ev.Alert || !strings.Contains(strings.Join(old.ev.Reasons, ";"), "notify.report) retirée") {
		t.Errorf("alerte sur l'ancienne destination : %+v", old)
	}
	if quiet.cfg.Notify.Report != nil || quiet.ev.Alert {
		t.Errorf("nouvelle configuration : %+v", quiet)
	}
}

// install qui remplace une configuration différente : signalé comme config apply.
func TestInstallOverSignalsChange(t *testing.T) {
	f, sys, cur := installed(t)
	if mustRead(t, knownConfigFile(sys)) != cur {
		t.Fatal("install n'a pas gardé la copie de référence")
	}
	if len(f.events) != 0 {
		t.Fatalf("premier install signalé : %+v", f.events)
	}
	src := filepath.Join(t.TempDir(), "autre.yaml")
	next := strings.Replace(cur, "days: [mon, fri]", "days: [mon]", 1)
	os.WriteFile(src, []byte(next), 0o644)
	if code := install(sys, installOptions{cfgPath: src}); code != 0 {
		t.Fatalf("install : code %d", code)
	}
	if len(f.events) != 1 || !f.events[0].ev.Alert || !strings.Contains(f.events[0].ev.Summary, "remplacée par install, par admin") ||
		!strings.Contains(strings.Join(f.events[0].ev.Reasons, ";"), "planification moins fréquente (4 → 2") {
		t.Fatalf("signal : %+v", f.events)
	}
}

func TestPlanWarnsSharedAnchor(t *testing.T) {
	cur := []byte(`version: 1
profile:
  name: poste
  endpoint: https://s3.eu-west-2.wasabisys.com
  bucket: poste-eric
schedule:
  type: daily
  time: "12:30"
jobs:
  - id: a
    source: "/a"
    destination: A
    exclude: &ex
      - "*.tmp"
  - id: b
    source: "/b"
    destination: B
    exclude: *ex
`)
	next := []byte(strings.Replace(string(cur), "      - \"*.tmp\"\n", "      - \"*.tmp\"\n      - \"*.log\"\n", 1))
	plan := strings.Join(planConfigChange(cur, next), " | ")
	if !strings.Contains(plan, "attention : la liste &ex change pour tous les jobs qui la reprennent (a, b)") {
		t.Fatalf("%s", plan)
	}
}
