package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Suspension : alerte seulement si une exécution planifiée tombe dedans.
func TestSuspendEvent(t *testing.T) {
	s := config.Schedule{Type: "daily", Time: "22:30"}
	afternoon := time.Date(2026, 12, 19, 14, 0, 0, 0, time.Local)
	ev := suspendEvent(s, afternoon.Add(time.Hour), `SRV01\eric`, afternoon)
	if ev.Alert || ev.SkippedRuns != 0 || ev.Change != report.ChangeSuspended || !strings.Contains(ev.Summary, "aucune exécution") {
		t.Fatalf("1 h l'après-midi : %+v", ev)
	}
	evening := time.Date(2026, 12, 19, 21, 0, 0, 0, time.Local)
	until, _, _ := suspendUntil("tomorrow", evening)
	ev = suspendEvent(s, until, `SRV01\eric`, evening)
	if !ev.Alert || ev.SkippedRuns != 1 || ev.Until == nil || !ev.Until.Equal(until) ||
		!strings.Contains(ev.Summary, "1 exécution(s) planifiée(s) sautée(s), la première sam. 19/12 22:30") ||
		!strings.Contains(ev.Summary, `par SRV01\eric`) {
		t.Fatalf("jusqu'à demain : %+v", ev)
	}
	ev = suspendEvent(s, evening.Add(72*time.Hour), "", evening)
	if ev.SkippedRuns != 3 || !strings.Contains(ev.Summary, "par ?") {
		t.Fatalf("3 jours : %+v", ev)
	}
	if r := resumeEvent("eric", evening); r.Alert || r.Change != report.ChangeResumed {
		t.Fatalf("reprise : %+v", r)
	}
}

func parseCfg(t *testing.T, y string) *config.Config {
	t.Helper()
	c, err := config.Parse([]byte(y), config.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const baseCfg = `version: 1
profile:
  name: acme
  aws_credentials: credential:wasabi
  endpoint: https://s3.eu-central-1.wasabisys.com
  bucket: acme
schedule:
  type: daily
  time: "22:30"
jobs:
  - id: data
    source: /srv/data
    destination: DATA
  - id: compta
    source: /srv/compta
    destination: COMPTA
notify:
  report:
    type: healthchecks
    url: credential:hc-url
`

// Modification hors de Kura : copie créée sans signal au premier passage, puis
// signal une seule fois par modification ; alerte si elle affaiblit la protection.
func TestOutsideChange(t *testing.T) {
	known := filepath.Join(t.TempDir(), "config.known.yaml")
	cur := parseCfg(t, baseCfg)
	var sent []sentEvent
	send := func(c *config.Config, ev report.ProtectionEvent) error {
		sent = append(sent, sentEvent{cfg: c, ev: ev})
		return nil
	}
	now := time.Date(2026, 12, 20, 22, 30, 0, 0, time.Local)
	mod := now.Add(-3 * time.Hour)
	if w, err := outsideChange(known, []byte(baseCfg), mod, cur, now, send); err != nil || w != "" || len(sent) != 0 {
		t.Fatalf("premier passage : %q %v %v", w, err, sent)
	}
	if b, _ := os.ReadFile(known); string(b) != baseCfg {
		t.Fatal("copie de référence non créée")
	}
	if w, _ := outsideChange(known, []byte(baseCfg), mod, cur, now, send); w != "" || len(sent) != 0 {
		t.Fatal("signal sans modification")
	}

	// job compta retiré à la main : alerte, une seule fois
	weak := strings.Replace(baseCfg, "  - id: compta\n    source: /srv/compta\n    destination: COMPTA\n", "", 1)
	w, err := outsideChange(known, []byte(weak), mod, parseCfg(t, weak), now, send)
	if err != nil || !strings.Contains(w, "hors de Kura") || !strings.Contains(w, "le 20/12/2026 19:30") || !strings.Contains(w, "−3 lignes") {
		t.Fatalf("avertissement : %q %v", w, err)
	}
	if len(sent) != 1 || !sent[0].ev.Alert || sent[0].ev.Change != report.ChangeConfigOutside ||
		len(sent[0].ev.Reasons) != 1 || sent[0].ev.Reasons[0] != "job compta retiré" {
		t.Fatalf("signal : %+v", sent)
	}
	if w, _ := outsideChange(known, []byte(weak), mod, parseCfg(t, weak), now, send); w != "" || len(sent) != 1 {
		t.Fatal("même modification signalée deux fois")
	}

	// commentaire ajouté : trace
	sent = nil
	cosmetic := weak + "# note\n"
	if _, err := outsideChange(known, []byte(cosmetic), mod, parseCfg(t, cosmetic), now, send); err != nil || len(sent) != 1 || sent[0].ev.Alert {
		t.Fatalf("trace attendue : %+v %v", sent, err)
	}

	// destination du bilan changée : alerte sur l'ancienne, trace sur la nouvelle
	sent = nil
	moved := strings.Replace(cosmetic, "credential:hc-url", "credential:hc-autre", 1)
	if _, err := outsideChange(known, []byte(moved), mod, parseCfg(t, moved), now, send); err != nil || len(sent) != 2 {
		t.Fatalf("deux signaux attendus : %+v %v", sent, err)
	}
	if sent[0].cfg.Notify.Report.URL != "credential:hc-url" || !sent[0].ev.Alert ||
		sent[1].cfg.Notify.Report.URL != "credential:hc-autre" || sent[1].ev.Alert {
		t.Fatalf("destinations : %+v", sent)
	}
}
