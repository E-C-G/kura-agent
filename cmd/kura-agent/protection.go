package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/E-C-G/kura-agent/internal/confedit"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/schedtask"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Repérage d'une désactivation (EVO-31) : suspension, désinstallation et
// configuration modifiée sont signalées tout de suite à la destination du bilan,
// en alerte (healthchecks /fail) quand la sauvegarde est coupée ou affaiblie.

// protectionTimeout borne l'envoi : la commande ne reste jamais bloquée par une
// destination injoignable.
const protectionTimeout = 30 * time.Second

// signalProtection envoie ev à la destination du bilan de cfg (aucune : rien).
func signalProtection(cfg *config.Config, ev report.ProtectionEvent) error {
	if cfg == nil || cfg.Notify.Report == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), protectionTimeout)
	defer cancel()
	return report.Protection(ctx, cfg.Notify.Report, vault(), reportOptions(cfg), ev)
}

// suspendEvent décrit une suspension : alerte si au moins une exécution planifiée
// tombe avant until.
func suspendEvent(s config.Schedule, until time.Time, by string, now time.Time) report.ProtectionEvent {
	var first time.Time
	n := 0
	for c := schedtask.Next(s, now); !c.IsZero() && c.Before(until); c = schedtask.Next(s, c) {
		if n == 0 {
			first = c
		}
		n++
	}
	sum := fmt.Sprintf("planification suspendue jusqu'au %s par %s", until.Local().Format("02/01/2006 15:04"), orUnknown(by))
	if n > 0 {
		sum += fmt.Sprintf(" (%d exécution(s) planifiée(s) sautée(s), la première %s)", n, report.DayTime(first))
	} else {
		sum += " (aucune exécution planifiée sautée)"
	}
	u := until
	return report.ProtectionEvent{Change: report.ChangeSuspended, Alert: n > 0, By: by, At: now, Until: &u,
		SkippedRuns: n, Summary: sum}
}

// resumeEvent : reprise avant la fin d'une suspension (trace).
func resumeEvent(by string, now time.Time) report.ProtectionEvent {
	return report.ProtectionEvent{Change: report.ChangeResumed, By: by, At: now,
		Summary: "planification reprise par " + orUnknown(by)}
}

// uninstallEvent : désinstallation (alerte).
func uninstallEvent(by string, purge bool, now time.Time) report.ProtectionEvent {
	sum := "kura-agent désinstallé par " + orUnknown(by)
	if purge {
		sum += " (--purge : configuration, secrets et journaux effacés)"
	} else {
		sum += " (configuration, secrets et journaux conservés)"
	}
	return report.ProtectionEvent{Change: report.ChangeUninstalled, Alert: true, By: by, At: now, Summary: sum}
}

// configEvents : signaux d'une modification de la configuration (old → cur), par
// destination. Une modification qui affaiblit la protection est une alerte ; si
// elle retire ou change notify.report, l'alerte part sur l'ancienne destination, la
// nouvelle recevant une trace.
func configEvents(old, cur *config.Config, ev report.ProtectionEvent) []destEvent {
	ev.Reasons = confedit.Weakenings(old, cur)
	ev.Alert = len(ev.Reasons) > 0
	if !confedit.ReportChanged(old, cur) {
		return []destEvent{{cur, ev}}
	}
	quiet := ev
	quiet.Alert = false
	return []destEvent{{old, ev}, {cur, quiet}}
}

// destEvent : un signal et la configuration dont il prend la destination.
type destEvent struct {
	cfg *config.Config
	ev  report.ProtectionEvent
}

func orUnknown(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// writeKnownConfig garde la copie de référence de la configuration installée
// (fichier temporaire renommé, lisible par tous : aucun secret, seulement des
// références credential:).
func writeKnownConfig(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// outsideChange compare la configuration installée (data, déjà chargée en cur) à
// la copie de référence. Sans copie (poste mis à jour depuis une version qui n'en
// gardait pas), elle est créée sans signal. Si elles diffèrent : signal, puis copie
// mise à jour, pour ne signaler qu'une fois. Renvoie la ligne à reprendre dans les
// avertissements du bilan, ou "".
func outsideChange(knownFile string, data []byte, modTime time.Time, cur *config.Config, now time.Time,
	send func(*config.Config, report.ProtectionEvent) error) (warning string, err error) {
	prev, err := os.ReadFile(knownFile)
	if errors.Is(err, os.ErrNotExist) {
		return "", writeKnownConfig(knownFile, data)
	}
	if err != nil {
		return "", err
	}
	if bytes.Equal(prev, data) {
		return "", nil
	}
	old, _ := config.Parse(prev, config.LoadOptions{StagingDir: paths.StagingDir()})
	added, removed := confedit.Stats(confedit.Diff(string(prev), string(data)))
	sum := fmt.Sprintf("configuration modifiée hors de Kura (sans config apply ni l'éditeur de l'icône) le %s (+%d −%d lignes)",
		modTime.Local().Format("02/01/2006 15:04"), added, removed)
	var errs []error
	for _, d := range configEvents(old, cur, report.ProtectionEvent{Change: report.ChangeConfigOutside, At: now, Summary: sum}) {
		if err := send(d.cfg, d.ev); err != nil {
			errs = append(errs, err)
		}
	}
	if err := writeKnownConfig(knownFile, data); err != nil {
		errs = append(errs, fmt.Errorf("copie de référence : %w", err))
	}
	return sum, errors.Join(errs...)
}

// checkOutsideChange : outsideChange sur la configuration installée, erreurs
// affichées sans arrêter la sauvegarde.
func checkOutsideChange(file string, cfg *config.Config) string {
	fi, err := os.Stat(file)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	w, err := outsideChange(paths.KnownConfigFile(), data, fi.ModTime(), cfg, time.Now(), signalProtection)
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration modifiée hors de Kura :", err)
	}
	return w
}
