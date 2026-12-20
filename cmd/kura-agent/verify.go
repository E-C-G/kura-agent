package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/awsinstall"
	"github.com/E-C-G/kura-agent/internal/certificate"
	"github.com/E-C-G/kura-agent/internal/execx"
	"github.com/E-C-G/kura-agent/internal/history"
	"github.com/E-C-G/kura-agent/internal/lock"
	"github.com/E-C-G/kura-agent/internal/machine"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/selfupdate"
	"github.com/E-C-G/kura-agent/internal/setup"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// verifyDeps : ce que verify demande au système, remplaçable dans les tests.
type verifyDeps struct {
	checkAdmin func() error
	loadConfig func(path string) (*config.Config, []byte, error)
	lock       func() (func(), error)
	bucket     func(cfg *config.Config) (verify.Bucket, error)
	reporter   func(cfg *config.Config) (verify.Reporter, error)
	workDir    string
	logsDir    string
	resultFile string
	histFile   string
	statusFile string
	quarantine func() ([]state.QuarantineEntry, error)
	freeSpace  func(dir string) (uint64, error)
	ensureDir  func(dir string) error
	secret     func(ref string) (string, error)
	tools      func(cfg *config.Config) map[string]string
	now        func() time.Time
	// Certificat de PRA (EVO-22) : dossier, historique pour le RPO, poste.
	certDir     string
	historyFile string
	suspendFile string
	host        func() string
	machine     func() *state.Machine
}

func realVerifyDeps() verifyDeps {
	rd := realRestoreDeps()
	return verifyDeps{
		checkAdmin: setup.CheckAdmin,
		loadConfig: func(p string) (*config.Config, []byte, error) {
			data, err := os.ReadFile(p)
			if err != nil {
				return nil, nil, fmt.Errorf("lecture de la configuration : %w", err)
			}
			cfg, err := config.Parse(data, config.LoadOptions{StagingDir: paths.StagingDir()})
			if err == nil {
				err = platformConfig(cfg)
			}
			return cfg, data, err
		},
		lock: func() (func(), error) {
			r, err := lock.Acquire()
			return func() { r() }, err
		},
		bucket: func(cfg *config.Config) (verify.Bucket, error) {
			b, err := rd.bucket(cfg)
			if err != nil {
				return nil, err
			}
			return b, nil
		},
		reporter:    newVerifyReporter,
		workDir:     paths.VerifyDir(),
		logsDir:     paths.VerifyLogsDir(),
		resultFile:  paths.VerifyFile(),
		histFile:    paths.VerificationsFile(),
		statusFile:  paths.StatusFile(),
		quarantine:  func() ([]state.QuarantineEntry, error) { return state.ReadQuarantine(paths.QuarantineFile()) },
		freeSpace:   selfupdate.FreeSpace,
		secret:      vault().Resolve,
		tools:       verifyTools,
		now:         time.Now,
		certDir:     paths.CertificatesDir(),
		historyFile: paths.HistoryFile(),
		suspendFile: paths.SuspendFile(),
		host:        hostname,
		machine:     func() *state.Machine { return machine.Collect("") },
	}
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// verifyTools : versions des outils (agent, CLI AWS, outils des préparations), pour le
// résultat et le certificat de PRA (EVO-22).
func verifyTools(cfg *config.Config) map[string]string {
	t := map[string]string{"agent": version}
	for _, c := range checkPrepareTools(cfg) {
		if c.Err == nil && c.Version != "" {
			t[strings.TrimPrefix(c.Field, "tools.")] = c.Version
		}
	}
	if aws, err := resolveAWS(cfg.Profile.AWSCLI); err == nil {
		if line, err := awsinstall.Version(aws); err == nil {
			if v := machine.ParseAWSVersion(line); v != "" {
				t["aws_cli"] = v
			}
		}
	}
	return t
}

func cmdVerify(args []string) int {
	return runVerify(args, os.Stdout, os.Stderr, realVerifyDeps())
}

func runVerify(args []string, stdout, stderr io.Writer, d verifyDeps) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", paths.ConfigFile(), "fichier de configuration installé")
	var jobs multiFlag
	fs.Var(&jobs, "job", "ne tester que ce job (répétable, ou liste séparée par des virgules) ; aucun bilan envoyé")
	plan := fs.Bool("plan", false, "inventaire et échantillon, sans rien télécharger ni envoyer")
	asJSON := fs.Bool("json", false, "résultat en JSON (format de verify.json)")
	last := fs.Bool("last", false, "affiche le dernier résultat, sans refaire le test")
	cert := fs.Bool("certificate", false, "certificat de PRA signé si le test est réussi ou partiel (EVO-22)")
	if err := fs.Parse(args); err != nil {
		return verify.ExitConfig
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "Refusé : argument inattendu %q\n", fs.Arg(0))
		return verify.ExitRefused
	}
	if *last {
		if *plan || len(jobs) > 0 || *cert {
			fmt.Fprintln(stderr, "Refusé : --last s'emploie seul (avec --json au besoin) ; kura-agent certificate --last pour le certificat du dernier test")
			return verify.ExitRefused
		}
		return showLastVerify(stdout, stderr, d.resultFile, *asJSON)
	}
	if *cert && (*plan || len(jobs) > 0) {
		fmt.Fprintln(stderr, "Refusé : --certificate porte sur un test complet, sans --plan ni --job")
		return verify.ExitRefused
	}
	if err := d.checkAdmin(); err != nil {
		fmt.Fprintf(stderr, "Refusé : %v\n", err)
		return verify.ExitRefused
	}
	cfg, data, err := d.loadConfig(*cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return verify.ExitConfig
	}
	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals()...)
	defer stop()
	if !*plan {
		// Le verrou de la sauvegarde : jamais de relecture d'un bucket à moitié synchronisé.
		release, err := d.lock()
		if err != nil {
			if errors.Is(err, lock.ErrBusy) {
				fmt.Fprintln(stderr, "Refusé : une sauvegarde ou une restauration en place est en cours ; relancer le test quand elle sera finie")
			} else {
				fmt.Fprintf(stderr, "Refusé : verrou de la sauvegarde : %v\n", err)
			}
			return verify.ExitRefused
		}
		defer release()
	}
	var out io.Writer = stdout
	if *asJSON {
		out = io.Discard
	}
	res, err := doVerify(ctx, cfg, data, verify.Options{JobIDs: jobs, Plan: *plan, Certificate: *cert}, d, out, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return verify.ExitConfig
	}
	switch {
	case *asJSON:
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
	case *plan:
		fmt.Fprint(stdout, verify.PlanText(res))
	default:
		fmt.Fprintln(stdout)
		fmt.Fprint(stdout, verify.Text(res, "", 0))
		fmt.Fprintf(stdout, "Journal : %s\n", d.logsDir+string(os.PathSeparator)+res.RunID+string(os.PathSeparator)+"verify.log")
	}
	return res.ExitCode
}

// doVerify fait un test ; le verrou est déjà pris (verify, ou run qui le lance).
func doVerify(ctx context.Context, cfg *config.Config, data []byte, opt verify.Options, d verifyDeps, out, stderr io.Writer) (verify.Result, error) {
	st, stErr := state.Read(d.statusFile)
	if stErr != nil {
		fmt.Fprintln(stderr, "état de la sauvegarde illisible :", stErr)
	}
	var q []state.QuarantineEntry
	var qErr error
	if d.quarantine != nil {
		if q, qErr = d.quarantine(); qErr != nil {
			fmt.Fprintln(stderr, "quarantaine illisible :", qErr)
		}
	}
	var rep verify.Reporter
	if !opt.Plan && len(opt.JobIDs) == 0 && d.reporter != nil {
		r, err := d.reporter(cfg)
		if err != nil {
			fmt.Fprintln(stderr, "bilan du test désactivé :", err)
		} else {
			rep = r
		}
	}
	deps := verify.Deps{
		Bucket:        func() (verify.Bucket, error) { return d.bucket(cfg) },
		WorkDir:       d.workDir,
		LogsDir:       d.logsDir,
		Status:        st,
		StatusErr:     stErr,
		Quarantine:    q,
		QuarantineErr: qErr,
		FreeSpace:     d.freeSpace,
		EnsureDir:     d.ensureDir,
		Exec:          execx.System{},
		Secret:        d.secret,
		Reporter:      rep,
		Now:           d.now,
		Out:           out,
		FoldCase:      runtime.GOOS == "windows" || runtime.GOOS == "darwin",
		Windows:       runtime.GOOS == "windows",
		ConfigSHA:     config.TextSHA256(data),
		ResultFile:    d.resultFile,
		HistoryFile:   d.histFile,
	}
	if opt.Plan {
		deps.ResultFile, deps.HistoryFile = "", ""
	}
	if d.tools != nil {
		deps.Tools = d.tools(cfg)
	}
	if opt.Certificate {
		deps.Certify = func(r verify.Result) (*verify.CertificateRef, error) { return issueCertificate(cfg, r, d) }
	}
	res, err := verify.Run(ctx, cfg, opt, deps)
	var ce verify.ConfigError
	if errors.As(err, &ce) {
		return res, ce
	}
	return res, err
}

// issueCertificate signe et garde le certificat de PRA d'un test (EVO-22).
func issueCertificate(cfg *config.Config, r verify.Result, d verifyDeps) (*verify.CertificateRef, error) {
	key, err := certificate.LoadKey(d.secret)
	if err != nil {
		return nil, err
	}
	in := certificateInputs(cfg, r, d)
	return certStore(d).Issue(certificate.Build(in), key)
}

// certStore : dossier des certificats, réservé à l'agent et aux administrateurs.
func certStore(d verifyDeps) certificate.Store {
	ensure := d.ensureDir
	if ensure == nil {
		ensure = prepare.EnsurePrivateDir
	}
	return certificate.Store{Dir: d.certDir, EnsureDir: ensure}
}

// certificateInputs : historique, suspensions et poste, pour le certificat d'un test.
func certificateInputs(cfg *config.Config, r verify.Result, d verifyDeps) certificate.Inputs {
	in := certificate.Inputs{Result: r, Config: cfg, IssuedAt: d.now()}
	if d.host != nil {
		in.Host = d.host()
	}
	if d.machine != nil {
		in.Machine = d.machine()
	}
	if d.historyFile != "" {
		if runs, _, err := state.ReadHistory(d.historyFile); err == nil {
			in.Runs = runs
		}
	}
	if d.suspendFile != "" {
		cur, _ := state.ReadSuspension(d.suspendFile)
		in.Suspensions = history.SuspensionIntervals(state.ReadSuspensionLog(d.suspendFile), cur, in.Runs)
	}
	return in
}

// showLastVerify : verify --last.
func showLastVerify(stdout, stderr io.Writer, file string, asJSON bool) int {
	r, err := verify.ReadLast(file)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return verify.ExitConfig
	}
	if r == nil {
		fmt.Fprintln(stdout, "aucun test de restauration enregistré")
		return verify.ExitOK
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(r)
		return r.ExitCode
	}
	fmt.Fprint(stdout, verify.Text(*r, "", 0))
	return r.ExitCode
}

// verifyReporter relie le bilan du test au résultat : texte pour healthchecks, message
// verify_finished pour le webhook.
type verifyReporter struct {
	v    *report.Verify
	head string
}

func (r verifyReporter) Start(ctx context.Context) error { return r.v.Start(ctx) }

func (r verifyReporter) Finish(ctx context.Context, res verify.Result) error {
	return r.v.Finish(ctx, res.Result == verify.ResultOK, verify.Text(res, r.head, 10_000), res)
}

// newVerifyReporter : verify.report (check dédié), sinon notify.report.
func newVerifyReporter(cfg *config.Config) (verify.Reporter, error) {
	set := cfg.VerifySettings()
	v, err := report.NewVerify(set.Report, cfg.Notify.Report, vault(), reportOptions(cfg))
	if err != nil || v == nil {
		return nil, err
	}
	host, _ := os.Hostname()
	head := "kura-agent " + version
	if host != "" {
		head += " sur " + host
	}
	return verifyReporter{v: v, head: head}, nil
}

// verifyAfterRun : à la fin d'une sauvegarde planifiée réussie (code 0 ou 1), complète
// et réelle, lance le test s'il est dû, dans le même processus et sous le même verrou.
// Son bilan part après celui de la sauvegarde ; il ne change jamais le code de run.
func verifyAfterRun(ctx context.Context, cfgPath string, cfg *config.Config, st *state.Status, out, stderr io.Writer, d verifyDeps) (ran bool, code int) {
	set := cfg.VerifySettings()
	if set.Every <= 0 || st == nil || st.DryRun || st.Partial || (st.ExitCode != 0 && st.ExitCode != 1) {
		return false, 0
	}
	last, err := verify.ReadLast(d.resultFile)
	if err != nil {
		fmt.Fprintln(stderr, "dernier test de restauration illisible :", err)
	}
	if !verify.Due(last, set.Every, d.now()) {
		return false, 0
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, "test de restauration non lancé :", err)
		return false, 0
	}
	fmt.Fprintln(out, "\n== test de restauration dû : lancement ==")
	res, err := doVerify(ctx, cfg, data, verify.Options{Scheduled: true, Certificate: set.Certificate}, d, out, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "test de restauration non lancé :", err)
		return false, 0
	}
	fmt.Fprint(out, verify.Text(res, "", 0))
	return true, res.ExitCode
}

// printVerifyStatus : dernier test, pour kura-agent status.
func printVerifyStatus(w io.Writer, file string, cfg *config.Config) {
	r, err := verify.ReadLast(file)
	if err != nil {
		fmt.Fprintf(w, "\n%s\n", err)
		return
	}
	if r == nil && (cfg == nil || !cfg.VerifySettings().Configured) {
		return
	}
	fmt.Fprintf(w, "\n%s\n", verify.StatusLine(r))
	if cfg != nil {
		if every := cfg.VerifySettings().Every; every > 0 && r != nil {
			fmt.Fprintf(w, "  prochain test : après la première sauvegarde planifiée réussie à partir du %s\n",
				r.StartedAt.Add(every).Local().Format("02/01/2006"))
		}
	}
}

// installedConfig : configuration installée, pour status et les signaux de
// désactivation (EVO-31) ; nil si illisible.
func installedConfig() *config.Config {
	cfg, err := config.Load(paths.ConfigFile(), config.LoadOptions{StagingDir: paths.StagingDir()})
	if err != nil {
		return nil
	}
	return cfg
}
