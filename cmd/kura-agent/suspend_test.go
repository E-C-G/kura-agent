package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

func TestSuspendUntil(t *testing.T) {
	now := time.Date(2026, 10, 26, 21, 0, 0, 0, time.Local)
	if u, on, err := suspendUntil("1h", now); err != nil || !on || !u.Equal(now.Add(time.Hour)) {
		t.Fatalf("1h : %v %v %v", u, on, err)
	}
	if u, on, _ := suspendUntil("tomorrow", now); !on || u.Format("2006-01-02 15:04") != "2026-10-27 08:00" {
		t.Fatalf("tomorrow : %v", u)
	}
	if _, on, err := suspendUntil("off", now); on || err != nil {
		t.Fatal("off")
	}
	for _, bad := range []string{"-1h", "0s", "lundi", "800h"} {
		if _, _, err := suspendUntil(bad, now); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
}

// Un passage planifié pendant une suspension envoie une alerte à chaque fois ; une
// suspension que Kura n'a pas posée est ignorée et signalée.
func TestScheduledSuspensionSignalsEachPass(t *testing.T) {
	now := time.Date(2026, 10, 26, 21, 0, 0, 0, time.Local)
	cfg := &config.Config{Notify: config.Notify{Report: &config.Report{Type: config.ReportHealthchecks, URL: "credential:hc"}}}
	sp := &state.Suspension{Until: now.Add(12 * time.Hour), By: "admin", At: now.Add(-time.Hour)}
	var sent []report.ProtectionEvent
	send := func(c *config.Config, ev report.ProtectionEvent) error {
		if c != cfg {
			t.Error("autre destination")
		}
		sent = append(sent, ev)
		return nil
	}
	for i := 0; i < 2; i++ {
		skip, msg, err := scheduledSuspension(sp, true, cfg, now, send)
		if !skip || err != nil || !strings.Contains(msg, "passage planifié sauté") {
			t.Fatalf("passage %d : %v %q %v", i, skip, msg, err)
		}
	}
	if len(sent) != 2 || !sent[0].Alert || sent[0].Change != report.ChangeSuspended || sent[0].Until == nil {
		t.Fatalf("signaux : %+v", sent)
	}
	sent = nil
	skip, msg, _ := scheduledSuspension(sp, false, cfg, now, send)
	if skip || !strings.Contains(msg, "posée hors de Kura") || len(sent) != 1 || !sent[0].Alert {
		t.Fatalf("hors de Kura : %v %q %+v", skip, msg, sent)
	}
	sent = nil
	if skip, _, _ := scheduledSuspension(sp, true, cfg, now.Add(13*time.Hour), send); skip || len(sent) != 0 {
		t.Fatal("suspension finie : passage sauté")
	}
	// Envoi en échec : le passage reste sauté, l'erreur remonte (affichée).
	skip, _, err := scheduledSuspension(sp, true, cfg, now, func(*config.Config, report.ProtectionEvent) error { return errors.New("injoignable") })
	if !skip || err == nil {
		t.Fatal("échec d'envoi")
	}
}
