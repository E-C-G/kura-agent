package main

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// suspendUntil interprète l'argument de suspend : une durée (1h, 90m), « tomorrow »
// (demain 08:00) ; ok=false pour « off » (reprise).
func suspendUntil(arg string, now time.Time) (until time.Time, ok bool, err error) {
	switch strings.ToLower(arg) {
	case "off", "resume", "reprendre":
		return time.Time{}, false, nil
	case "tomorrow", "demain":
		d := now.AddDate(0, 0, 1)
		return time.Date(d.Year(), d.Month(), d.Day(), 8, 0, 0, 0, now.Location()), true, nil
	}
	d, err := time.ParseDuration(arg)
	if err != nil || d <= 0 || d > 31*24*time.Hour {
		return time.Time{}, false, errors.New("durée attendue (ex. 1h, 12h), tomorrow ou off ; 31 jours au plus")
	}
	return now.Add(d), true, nil
}

func cmdSuspend(args []string) int {
	force := false
	var rest []string
	for _, a := range args {
		if a == "--force" || a == "-force" {
			force = true
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) != 1 {
		fmt.Fprintln(os.Stderr, "usage : kura-agent suspend [--force] DURÉE | tomorrow | off")
		return 2
	}
	now := time.Now()
	until, on, err := suspendUntil(rest[0], now)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	by := ""
	if u, err := user.Current(); err == nil {
		by = u.Username
	}
	cfg := signalConfig()
	if !on {
		cur, _ := state.ReadSuspension(paths.SuspendFile())
		if err := state.ClearSuspension(paths.SuspendFile()); err != nil {
			fmt.Fprintln(os.Stderr, "reprise impossible (console d'administration ?) :", err)
			return 2
		}
		fmt.Println("planification reprise")
		// Trace seulement s'il y avait une suspension en cours.
		if cur.Active(now) {
			warnSignal(signalProtection(cfg, resumeEvent(by, now)))
		}
		return 0
	}
	// Une suspension doit être vue : sans destination du bilan connue, elle n'est
	// posée qu'avec --force (elle est alors signalée à chaque passage planifié dès
	// qu'une destination revient).
	if cfg == nil && !force {
		fmt.Fprintln(os.Stderr, "suspension refusée : aucune destination du bilan connue (configuration illisible ou sans notify.report), elle ne serait signalée à personne. Corriger la configuration, ou relancer avec --force.")
		return 2
	}
	if err := state.WriteSuspension(paths.SuspendFile(), state.Suspension{Until: until, By: by, At: now}); err != nil {
		fmt.Fprintln(os.Stderr, "suspension impossible (console d'administration ?) :", err)
		return 2
	}
	fmt.Printf("planification suspendue jusqu'au %s\n", until.Format("02/01/2006 15:04"))
	if cfg == nil {
		fmt.Fprintln(os.Stderr, "aucune destination du bilan connue : suspension non signalée pour l'instant")
		return 0
	}
	if err := signalProtection(cfg, suspendEvent(cfg.Schedule, until, by, now)); err != nil {
		fmt.Fprintln(os.Stderr, "signal non envoyé à la destination du bilan :", err)
		fmt.Fprintln(os.Stderr, "il repartira à chaque passage planifié tant que dure la suspension")
	}
	return 0
}

// signalConfig : configuration dont la destination du bilan reçoit les signaux de
// suspension. La configuration installée, ou à défaut la copie de référence
// config.known.yaml (dernière configuration installée par Kura) : une
// configuration devenue illisible n'empêche pas le signal. nil sans destination.
func signalConfig() *config.Config {
	if cfg := installedConfig(); cfg != nil && cfg.Notify.Report != nil {
		return cfg
	}
	data, err := os.ReadFile(paths.KnownConfigFile())
	if err != nil {
		return nil
	}
	cfg, err := config.Parse(data, config.LoadOptions{StagingDir: paths.StagingDir()})
	if err != nil || cfg.Notify.Report == nil {
		return nil
	}
	return cfg
}

// scheduledSuspension : décision d'un passage planifié (run --scheduled) devant
// suspend.json. Une suspension posée par kura-agent suspend fait sauter le passage,
// signalé en alerte à chaque fois (le check reste en échec tant qu'elle dure) ; une
// suspension que Kura n'a pas posée est ignorée et signalée. skip : passage sauté.
func scheduledSuspension(sp *state.Suspension, posted bool, cfg *config.Config, now time.Time,
	send func(*config.Config, report.ProtectionEvent) error) (skip bool, msg string, err error) {
	if !sp.Active(now) {
		return false, "", nil
	}
	if !posted {
		msg = fmt.Sprintf("suspension jusqu'au %s posée hors de Kura (sans kura-agent suspend) : ignorée, la sauvegarde a lieu", report.DayTime(sp.Until))
		return false, msg, send(cfg, report.ProtectionEvent{Change: report.ChangeSuspended, Alert: true, At: now, Summary: msg})
	}
	msg = fmt.Sprintf("planification suspendue jusqu'au %s par %s : passage planifié sauté", report.DayTime(sp.Until), orUnknown(sp.By))
	u := sp.Until
	return true, msg, send(cfg, report.ProtectionEvent{Change: report.ChangeSuspended, Alert: true, By: sp.By, At: now,
		Until: &u, SkippedRuns: 1, Summary: msg})
}

// warnSignal affiche l'échec d'un signal (EVO-31) sans changer le code de sortie :
// la suspension ou la reprise a eu lieu.
func warnSignal(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "signal non envoyé à la destination du bilan :", err)
	}
}
