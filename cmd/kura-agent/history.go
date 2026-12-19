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
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/E-C-G/kura-agent/internal/history"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/state"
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
	stdout      io.Writer
	stderr      io.Writer
}

func cmdHistory(args []string) int {
	host, _ := os.Hostname()
	return runHistory(args, historyEnv{
		now: time.Now(), host: host, configPath: paths.ConfigFile(), historyFile: paths.HistoryFile(),
		statusFile: paths.StatusFile(), suspendFile: paths.SuspendFile(), runsDir: paths.RunsDir(),
		stdout: os.Stdout, stderr: os.Stderr,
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
			av.In(env.now.Location()).Format("02/01/2006"), plural(int(math.Ceil(rep.Period.Days())), "jour", "jours")))
	}
	rep.Warnings = append(warnings, rep.Warnings...)

	if *asJSON {
		enc := json.NewEncoder(env.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintln(env.stderr, err)
		}
		return exitHistoryOK
	}
	renderHistory(env.stdout, rep, set["days"] || !set["since"], env.now.Location())
	return exitHistoryOK
}

// renderHistory écrit le bilan en texte. lastDays : période donnée en jours
// (« 30 derniers jours ») plutôt que par une date (« depuis le »).
func renderHistory(w io.Writer, rep history.Report, lastDays bool, loc *time.Location) {
	day := func(t time.Time) string { return t.In(loc).Format("02/01") }
	dayTime := func(t time.Time) string { return t.In(loc).Format("02/01 15:04") }
	p := rep.Period
	n := int(math.Round(p.Days()))
	title := fmt.Sprintf("depuis le %s (%s)", p.From.In(loc).Format("02/01/2006"), plural(n, "jour", "jours"))
	if lastDays && p.AvailableSince == nil {
		title = fmt.Sprintf("%s (%s au %s)", plural(n, "dernier jour", "derniers jours"), day(p.From), day(p.To))
	}
	head := rep.Host
	if head == "" {
		head = "Poste"
	}
	fmt.Fprintf(w, "%s – %s", head, title)
	if p.Schedule != nil {
		fmt.Fprintf(w, ", %s", scheduleLabel(*p.Schedule))
	}
	switch {
	case p.Job != "":
		fmt.Fprintf(w, " · job %s", p.Job)
	case p.Prepare != "":
		fmt.Fprintf(w, " · préparation %s", p.Prepare)
	}
	fmt.Fprintln(w)
	for _, warn := range rep.Warnings {
		fmt.Fprintf(w, "attention : %s\n", warn)
	}
	fmt.Fprintln(w)

	s := rep.Summary
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if s.Planned != nil {
		line := fmt.Sprintf("%d sur %d prévues", s.Executed, *s.Planned)
		if len(s.Missed) > 0 {
			var dates []string
			for i, t := range s.Missed {
				if i == 5 {
					dates = append(dates, "…")
					break
				}
				dates = append(dates, day(t))
			}
			line += fmt.Sprintf(" (%s : %s, poste éteint ?)", plural(len(s.Missed), "manquée", "manquées"), strings.Join(dates, ", "))
		}
		if s.Suspended > 0 {
			line += fmt.Sprintf(" · %s pendant une suspension", plural(s.Suspended, "non lancée", "non lancées"))
		}
		fmt.Fprintf(tw, "Exécutions\t%s\n", line)
	} else {
		fmt.Fprintf(tw, "Exécutions\t%d (planification inconnue)\n", s.Executed)
	}
	results := fmt.Sprintf("%d OK · %s · %s · %d garde-fou", s.OK, plural(s.Warning, "avertissement", "avertissements"),
		plural(s.Error, "erreur", "erreurs"), s.Guard)
	if s.Cancelled > 0 {
		results += fmt.Sprintf(" · %s", plural(s.Cancelled, "annulée", "annulées"))
	}
	fmt.Fprintf(tw, "Résultats\t%s\n", results)
	if s.SuccessRate != nil {
		basis := "sur les exécutions prévues"
		if s.Planned == nil {
			basis = "sur les exécutions faites"
		}
		fmt.Fprintf(tw, "Réussite\t%s %% (OK et avertissements, %s)\n", percent(*s.SuccessRate*100), basis)
	} else {
		fmt.Fprintf(tw, "Réussite\t–\n")
	}
	if g := s.LongestGap; g != nil {
		switch {
		case g.From == nil:
			fmt.Fprintf(tw, "Plus long trou\taucune sauvegarde réussie sur la période\n")
		case g.Ongoing:
			fmt.Fprintf(tw, "Plus long trou\t%s sans sauvegarde réussie (depuis le %s, en cours)\n", gapLabel(g.Seconds), dayTime(*g.From))
		default:
			fmt.Fprintf(tw, "Plus long trou\t%s sans sauvegarde réussie (du %s au %s)\n", gapLabel(g.Seconds), dayTime(*g.From), dayTime(g.To))
		}
	}
	d := s.Duration
	if d.MedianS != nil {
		fmt.Fprintf(tw, "Durée\tmédiane %s · la plus longue %s (%s) · dernière %s\n",
			durLabel(d.MedianS), durLabel(d.MaxS), day(*d.MaxAt), durLabel(d.LastS))
	} else {
		fmt.Fprintf(tw, "Durée\t–\n")
	}
	tw.Flush()

	if len(rep.Jobs) > 0 {
		fmt.Fprintln(w)
		tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
		// Noms alignés à gauche, chiffres à droite.
		width := len("Job")
		for _, j := range rep.Jobs {
			width = max(width, utf8.RuneCountInString(j.ID))
		}
		pad := func(s string) string { return s + strings.Repeat(" ", width-utf8.RuneCountInString(s)) }
		fmt.Fprintf(tw, "%s\tOK\tAvert.\tErreur\tDurée méd.\tTentatives\tEnvoyés/j\t\n", pad("Job"))
		for _, j := range rep.Jobs {
			var att string
			if j.AvgAttempts != nil {
				att = decimal(*j.AvgAttempts, 1)
			} else {
				att = "–"
			}
			fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%s\t%s\t\n", pad(j.ID), j.OK, j.Warning+j.Skipped, j.Error+j.Guard+j.Cancelled,
				durLabel(j.MedianS), att, perDay(j.UploadedPerDay))
		}
		tw.Flush()
	}
	if len(rep.Prepares) > 0 {
		fmt.Fprintln(w)
		tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Préparation\tOK\tErreur\tTaille (début → fin)\tÉcart")
		for _, pr := range rep.Prepares {
			size, change := "–", "–"
			if pr.FirstSize != nil {
				size = sizeLabel(*pr.FirstSize) + " → " + sizeLabel(*pr.LastSize)
			}
			if pr.ChangePct != nil {
				change = signedPercent(*pr.ChangePct)
			}
			fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\n", pr.ID, pr.OK, pr.Error, size, change)
		}
		tw.Flush()
	}
	if len(rep.Runs) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Dernières exécutions")
		tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, r := range rep.Runs {
			res := runLabel(r.Result)
			if r.Partial {
				res += " (partielle)"
			}
			msg := r.Message
			switch {
			case r.LogDir != "":
				msg = joinNonEmpty(msg, filepath.Join(r.LogDir, "run.log"))
			case r.LogPurged:
				msg = joinNonEmpty(msg, "journal purgé")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", dayTime(r.StartedAt), res, durLabel(r.DurationS), msg)
		}
		tw.Flush()
	}
	if rep.UnreadableLines > 0 {
		fmt.Fprintf(w, "\n%s\n", plural(rep.UnreadableLines, "ligne illisible ignorée", "lignes illisibles ignorées"))
	}
}

var runLabels = map[string]string{
	state.ResultOK: "OK", state.ResultWarning: "AVERT.", state.ResultError: "ERREUR",
	state.ResultGuard: "GARDE-FOU", state.ResultCancelled: "ANNULÉE", state.ResultSkipped: "SAUTÉ",
}

func runLabel(r string) string {
	if l, ok := runLabels[r]; ok {
		return l
	}
	if r == "" {
		return "–"
	}
	return strings.ToUpper(r)
}

var scheduleTypes = map[string]string{"daily": "quotidienne", "weekly": "hebdomadaire", "hourly": "toutes les heures"}

// scheduleLabel : « planification quotidienne 22:30 », « … toutes les heures à partir de 08:00 (lun, mar) ».
func scheduleLabel(s config.Schedule) string {
	t := scheduleTypes[s.Type]
	if t == "" {
		t = s.Type
	}
	b := "planification " + t
	if s.Time != "" {
		if s.Type == "hourly" {
			b += " à partir de " + s.Time
		} else {
			b += " " + s.Time
		}
	}
	if len(s.Days) > 0 {
		days := make([]string, len(s.Days))
		for i, d := range s.Days {
			days[i] = dayLabels[d]
		}
		b += " (" + strings.Join(days, ", ") + ")"
	}
	return b
}

// durLabel : « 45 s », « 17 min », « 1 h 05 » ; « – » sans valeur.
func durLabel(v *float64) string {
	if v == nil {
		return "–"
	}
	s := *v
	if s < 60 {
		return fmt.Sprintf("%.0f s", math.Round(s))
	}
	m := int64(math.Round(s / 60))
	if m >= 60 {
		return fmt.Sprintf("%d h %02d", m/60, m%60)
	}
	return fmt.Sprintf("%d min", m)
}

// gapLabel : « 2 j 0 h 49 », « 5 h 12 », « 40 min ».
func gapLabel(s float64) string {
	m := int64(math.Round(s / 60))
	switch {
	case m >= 24*60:
		return fmt.Sprintf("%d j %d h %02d", m/(24*60), m/60%24, m%60)
	case m >= 60:
		return fmt.Sprintf("%d h %02d", m/60, m%60)
	}
	return fmt.Sprintf("%d min", m)
}

// sizeLabel : « 48,1 Mo », « 1,21 Go » (trois chiffres significatifs, puissances de 1000).
func sizeLabel(b int64) string {
	units := []string{"o", "ko", "Mo", "Go", "To"}
	v := float64(b)
	u := 0
	for v >= 1000 && u < len(units)-1 {
		v /= 1000
		u++
	}
	if u == 0 {
		return fmt.Sprintf("%d o", b)
	}
	prec := 2
	switch {
	case v >= 100:
		prec = 0
	case v >= 10:
		prec = 1
	}
	return decimal(v, prec) + " " + units[u]
}

// decimal écrit v avec prec décimales et une virgule.
func decimal(v float64, prec int) string {
	return strings.Replace(strconv.FormatFloat(v, 'f', prec, 64), ".", ",", 1)
}

// percent : pourcentage arrondi à l'unité, sauf entre 99 et 100 (99,5 %) pour ne pas
// afficher 100 % quand une exécution manque.
func percent(v float64) string {
	if v > 99 && v < 100 {
		return decimal(math.Floor(v*10)/10, 1)
	}
	return strconv.Itoa(int(math.Round(v)))
}

func signedPercent(v float64) string {
	r := int(math.Round(v))
	if r > 0 {
		return fmt.Sprintf("+%d %%", r)
	}
	return fmt.Sprintf("%d %%", r)
}

// perDay : « 214 », « 2 », « 0,4 ».
func perDay(v float64) string {
	if v >= 10 || v == 0 {
		return strconv.Itoa(int(math.Round(v)))
	}
	s := decimal(v, 1)
	return strings.TrimSuffix(s, ",0")
}

func joinNonEmpty(a, b string) string {
	if a == "" {
		return b
	}
	return a + " · " + b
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

// plural : « 1 erreur », « 2 erreurs », « 0 erreur ».
func plural(n int, one, many string) string {
	if n <= 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
