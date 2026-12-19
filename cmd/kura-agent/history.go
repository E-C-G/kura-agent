package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/history"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Codes de sortie de history.
const (
	exitHistoryOK         = 0
	exitHistoryUnreadable = 3 // historique illisible ou absent
	exitHistoryOptions    = 4 // options refusées
)

// historyEnv : fichiers et horloge de kura-agent history (remplacés par les tests).
type historyEnv struct {
	now         time.Time
	host        string
	configPath  string
	historyFile string
	statusFile  string
	suspendFile string
	runsDir     string
	verifyFile  string // verifications.jsonl ; vide : non lu
	stdout      io.Writer
	stderr      io.Writer
}

func cmdHistory(args []string) int {
	host, _ := os.Hostname()
	return runHistory(args, historyEnv{
		now: time.Now(), host: host, configPath: paths.ConfigFile(), historyFile: paths.HistoryFile(),
		statusFile: paths.StatusFile(), suspendFile: paths.SuspendFile(), runsDir: paths.RunsDir(),
		verifyFile: paths.VerificationsFile(),
		stdout:     os.Stdout, stderr: os.Stderr,
	})
}

func runHistory(args []string, env historyEnv) int {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(env.stderr)
	cfgPath := fs.String("config", env.configPath, "fichier de configuration (planification, jobs)")
	days := fs.Int("days", 0, "période en jours (30 par défaut, au plus logging.history_days)")
	since := fs.String("since", "", "début de la période, AAAA-MM-JJ (heure locale)")
	job := fs.String("job", "", "un seul job")
	prep := fs.String("prepare", "", "une seule préparation")
	failures := fs.Bool("failures", false, "ne lister que les exécutions en erreur, garde-fou, avertissement ou annulées")
	runsArg := fs.String("runs", "10", "exécutions listées : un nombre, 0 (aucune) ou all (toutes)")
	asJSON := fs.Bool("json", false, "sortie JSON")
	if err := fs.Parse(args); err != nil {
		return exitHistoryOptions
	}
	refuse := func(format string, a ...any) int {
		fmt.Fprintf(env.stderr, "history : "+format+"\n", a...)
		return exitHistoryOptions
	}
	if fs.NArg() > 0 {
		return refuse("argument inattendu %q", fs.Arg(0))
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["days"] && set["since"] {
		return refuse("--days et --since s'excluent")
	}
	if *job != "" && *prep != "" {
		return refuse("--job et --prepare s'excluent")
	}
	nRuns := -1
	if *runsArg != "all" {
		n, err := strconv.Atoi(*runsArg)
		if err != nil || n < 0 {
			return refuse("--runs : un nombre, 0 ou all attendu (reçu %q)", *runsArg)
		}
		nRuns = n
	}

	// Configuration : planification, jobs et durée de conservation. Illisible, le
	// bilan se fait sans exécutions prévues.
	var warnings []string
	var cfg *config.Config
	if c, err := config.Load(*cfgPath, config.LoadOptions{}); err != nil {
		warnings = append(warnings, "configuration illisible, exécutions prévues non calculées : "+firstLine(err.Error()))
	} else {
		cfg = c
	}
	maxDays := config.DefaultHistoryDays
	if cfg != nil {
		maxDays = cfg.Logging.HistoryDays
	}

	from := env.now.AddDate(0, 0, -30)
	switch {
	case set["days"]:
		if *days < 1 || *days > maxDays {
			return refuse("--days : de 1 à %d jours (logging.history_days)", maxDays)
		}
		from = env.now.AddDate(0, 0, -*days)
	case set["since"]:
		t, err := time.ParseInLocation("2006-01-02", *since, env.now.Location())
		if err != nil {
			return refuse("--since : date AAAA-MM-JJ attendue (reçu %q)", *since)
		}
		if !t.Before(env.now) {
			return refuse("--since : date dans le futur")
		}
		from = t
	}

	runs, unreadable, err := state.ReadHistory(env.historyFile)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(runs) == 0 && unreadable == 0) {
		fmt.Fprintf(env.stderr, "aucune exécution enregistrée (%s absent ou vide)\n", env.historyFile)
		return exitHistoryUnreadable
	}
	if err != nil {
		fmt.Fprintf(env.stderr, "historique illisible : %v\n", err)
		return exitHistoryUnreadable
	}
	if len(runs) == 0 {
		fmt.Fprintf(env.stderr, "historique illisible : aucune des %d lignes de %s n'est lisible\n", unreadable, env.historyFile)
		return exitHistoryUnreadable
	}
	knownJobs, knownPrepares := history.Names(runs)
	if *job != "" && !contains(knownJobs, *job) {
		return refuse("job %q absent de l'historique ; jobs connus : %s", *job, listOrNone(knownJobs))
	}
	if *prep != "" && !contains(knownPrepares, *prep) {
		return refuse("préparation %q absente de l'historique ; préparations connues : %s", *prep, listOrNone(knownPrepares))
	}

	opt := history.Options{Now: env.now, From: from, Job: *job, Prepare: *prep, Failures: *failures, Runs: nRuns,
		LogDir: func(id string) (string, bool) {
			dir := filepath.Join(env.runsDir, id)
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				return dir, true
			}
			return "", false
		}}
	if cfg != nil {
		s := cfg.Schedule
		opt.Schedule = &s
		opt.ConfiguredJobs = []string{}
		for _, j := range cfg.Jobs {
			opt.ConfiguredJobs = append(opt.ConfiguredJobs, j.ID)
		}
	}
	cur, _ := state.ReadSuspension(env.suspendFile)
	opt.Suspensions = history.SuspensionIntervals(state.ReadSuspensionLog(env.suspendFile), cur, runs)
	if st, err := state.Read(env.statusFile); err == nil && st != nil && st.State == "running" {
		t := st.StartedAt
		opt.RunningSince = &t
	}

	rep := history.Compute(runs, unreadable, opt)
	rep.Host = env.host
	if av := rep.Period.AvailableSince; av != nil {
		warnings = append(warnings, fmt.Sprintf("historique disponible depuis le %s : période raccourcie à %s",
			av.In(env.now.Location()).Format("02/01/2006"), history.Plural(int(math.Ceil(rep.Period.Days())), "jour", "jours")))
	}
	rep.Warnings = append(warnings, rep.Warnings...)
	if env.verifyFile != "" && *job == "" && *prep == "" {
		rep.Verifications = verificationsOf(env.verifyFile, rep.Period.From, rep.Period.To, cfg)
	}

	if *asJSON {
		enc := json.NewEncoder(env.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintln(env.stderr, err)
		}
		return exitHistoryOK
	}
	history.WriteText(env.stdout, rep, history.TextOptions{LastDays: set["days"] || !set["since"], Location: env.now.Location(), Runs: true, Prepares: true})
	return exitHistoryOK
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func listOrNone(list []string) string {
	if len(list) == 0 {
		return "aucun"
	}
	return strings.Join(list, ", ")
}

// verificationsOf : tests de restauration de la période ; nil sans test ni section verify.
func verificationsOf(file string, from, to time.Time, cfg *config.Config) *history.Verifications {
	list, err := verify.ReadHistory(file)
	if err != nil || (len(list) == 0 && (cfg == nil || !cfg.VerifySettings().Configured)) {
		return nil
	}
	v := &history.Verifications{}
	for _, r := range list {
		if r.StartedAt.Before(from) || r.StartedAt.After(to) {
			continue
		}
		v.Count++
		t := r.StartedAt
		v.Last, v.LastResult, v.LastLabel = &t, r.Result, verify.Label(r.Result)
		if r.Result == verify.ResultOK {
			ok := t
			v.LastOK = &ok
		}
	}
	return v
}
