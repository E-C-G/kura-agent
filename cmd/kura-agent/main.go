// Commande kura-agent : sauvegarde planifiée vers Wasabi (wrapper de `aws s3 sync`).
//
// Étapes livrées : run, validate, status, credentials, install, uninstall, version ;
// bilan vers healthchecks ou webhook. À venir : tray, restore.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/awscli"
	"github.com/E-C-G/kura-agent/internal/awsinstall"
	"github.com/E-C-G/kura-agent/internal/certificate"
	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/internal/execx"
	"github.com/E-C-G/kura-agent/internal/ipc"
	"github.com/E-C-G/kura-agent/internal/launchd"
	"github.com/E-C-G/kura-agent/internal/lock"
	"github.com/E-C-G/kura-agent/internal/machine"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/platform"
	"github.com/E-C-G/kura-agent/internal/power"
	"github.com/E-C-G/kura-agent/internal/prepare"
	"github.com/E-C-G/kura-agent/internal/procs"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/runner"
	"github.com/E-C-G/kura-agent/internal/setup"
	"github.com/E-C-G/kura-agent/internal/state"
	"github.com/E-C-G/kura-agent/internal/systemd"
	"github.com/E-C-G/kura-agent/internal/verify"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Renseignés à la compilation : -ldflags "-X main.version=… -X main.commit=… -X main.date=…"
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

const usage = `kura-agent — sauvegarde planifiée vers Wasabi

Usage :
  kura-agent run      [--config FICHIER] [--job ID]... [--all] [--dry-run] [--force-deletes --job ID] [--quiet] [--scheduled [--catch-up]]
  kura-agent validate [--config FICHIER] [--offline]
  kura-agent status   [--json]
  kura-agent history  [--days N | --since AAAA-MM-JJ] [--job ID | --prepare ID] [--failures] [--runs N|all] [--json]
  kura-agent credentials set NOM [--from-env VARIABLE]
  kura-agent credentials set-aws NOM
  kura-agent credentials delete NOM
  kura-agent credentials list
  kura-agent import   FICHIER.kura [--config FICHIER] [--no-test] [--force] [--keep]
  kura-agent install   [--config FICHIER] [--skip-validate]
  kura-agent config apply FICHIER [--offline] [--wait] [--expect-sha256 EMPREINTE]
  kura-agent config edit
  kura-agent uninstall [--purge]
  kura-agent suspend  DURÉE | tomorrow | off
  kura-agent tray     [--config FICHIER]
  kura-agent self-update [--check] [--version vX.Y.Z] [--channel stable|beta|pre-release]
                      [--yes] [--json] [--config FICHIER]
  kura-agent self-update --to-stable [--yes]
  kura-agent self-update --rollback
  kura-agent restore  CHEMIN --versions [--json] [--config FICHIER]
  kura-agent restore  CHEMIN | --all  --list [--at DATE] [--json] [--config FICHIER]
  kura-agent restore  CHEMIN | --all  --to DOSSIER [--at DATE] [--yes] [--json] [--config FICHIER]
  kura-agent restore  CHEMIN | --all  --in-place [--replace] [--at DATE] [--list] [--yes] [--json]
  kura-agent restore  --system [ID] --list | --to DOSSIER | --in-place [--at DATE] [--identity FICHIER]
                      [--owners by-name|by-number] [--include-identity] [--force-distribution]
                      [--replace] [--yes] [--config FICHIER]
  kura-agent verify   [--job ID]... [--plan] [--certificate] [--json] [--config FICHIER]
  kura-agent verify   --last [--json]
  kura-agent certificate --last | --list | --public-key [--json]
  kura-agent certificate --verify FICHIER [--key CLÉ] [--json]
  kura-agent vss test [--config FICHIER]
  kura-agent version

Commandes :
  run          exécute la sauvegarde (normalement lancée par la tâche planifiée \Kura\Sync)
  validate     vérifie la configuration, la présence d'aws.exe et l'accès au bucket
  status       affiche l'état de la dernière exécution
  history      bilan des dernières semaines (30 jours par défaut) : exécutions prévues et
               manquées, taux de réussite, plus long trou sans sauvegarde réussie, durées,
               détail par job et par préparation, dernières exécutions ; lecture seule,
               sans droits. Codes : 0 affiché, 3 historique absent ou illisible, 4 options refusées
  credentials  gère les secrets référencés par credential:NOM dans la configuration
               (set-aws : paire de clés d'accès Wasabi) ; console d'administration
  import       range dans le coffre la clé d'un paquet .kura préparé par la console kura-ctl
               (mot de passe affiché par la console) ; la clé est testée avant de
               remplacer l'ancienne ; console d'administration
  install      installe ou met à jour : exécutable, configuration,
               secrets manquants, validate, tâche \Kura\Sync ; console d'administration
  config       apply : remplace la configuration installée par FICHIER, vérifié d'abord
               (validate sur le fichier, secrets manquants saisis), ancienne version
               gardée (config.yaml.<date>.bak, 20 au plus), planification refaite si
               besoin ; rien ne change en cas d'échec ; console d'administration.
               edit : éditeur de l'icône (Windows), lancé après l'invite UAC
  uninstall    retire la tâche, le compte et l'exécutable ; --purge efface aussi les données ;
               signalé en alerte à la destination du bilan
  suspend      suspend la planification (ex. 1h, tomorrow = demain 08:00) ; off pour reprendre ;
               signalé à la destination du bilan (alerte si une exécution planifiée est sautée,
               puis à chaque passage sauté) ; refusée sans destination connue, sauf --force
  tray         icône de la barre de notification (kura-agentw.exe, lancée à l'ouverture de session)
  self-update  installe la dernière version publiée sur GitHub dans le canal du poste
               (update.channel, ou --channel pour cette fois), attestation de release
               vérifiée, en gardant la précédente (--rollback la remet) ; --to-stable :
               dernière stable, même plus ancienne ; dans les deux cas, seulement si elle
               accepte la configuration installée ; console d'administration. --check : recherche seule, sans droits (code 3 : disponible)
  restore      restaure des fichiers depuis le bucket, tels qu'à la dernière sauvegarde
               ou à la date --at (AAAA-MM-JJ ou "AAAA-MM-JJ HH:MM", 90 jours au plus),
               dans un dossier --to absent ou vide, ou à leur place (--in-place : les
               absents ; --replace : aussi ceux qui diffèrent, l'actuel gardé à côté) ;
               --versions : historique d'un fichier ; --list : ce qui serait restauré ;
               --system (Linux) : remonte la machine depuis l'archive du système, puis
               /home et /srv avec leurs droits ; clé privée age demandée, jamais gardée ;
               console d'administration
  verify       test de restauration : relit depuis le bucket un échantillon des dernières
               versions (verify.sample_files par job, résultats de préparation entiers,
               verify.max_bytes au plus) dans un dossier temporaire, contrôle tailles,
               empreintes, source, archives, exports et chiffrés (structure seule), puis
               envoie le bilan ; lancé aussi par run quand il est dû (verify.every).
               --plan : échantillon sans téléchargement ; --last : dernier résultat ;
               --certificate : certificat de PRA signé si le test est réussi ou partiel ;
               console d'administration. Codes : 0 ok · 1 partiel · 2 échec · 3 configuration
               4 refusé · 5 bucket injoignable · 6 annulé · 7 certificat refusé
  certificate  certificats de PRA signés par la clé du poste (credential:pra-signing) :
               --last : certificat produit à la fin du dernier test (verify --certificate
               ou verify.certificate) ; --list : certificats gardés (24 derniers) ;
               --public-key : clé publique et empreinte ; --verify : contrôle d'une
               signature (--key : clé publique donnée, sans droits) ; console
               d'administration. Codes : 0 ok · 2 signature invalide · 3 aucun certificat
               4 refusé · 7 clé de signature absente
  vss          test : prend et libère un cliché VSS de chaque volume des sources, liste
               les writers et leur état, et l'espace des clichés de chaque volume (Windows,
               console d'administration). Codes : 0 ok · 1 avertissement (espace des
               clichés sous 5 %) · 2 cliché impossible · 3 configuration
  version      affiche la version

Codes de sortie de run : 0 OK · 1 avertissement · 2 erreur · 3 configuration invalide
                         4 déjà en cours · 5 garde-fou · 6 annulée
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if platform.DevIgnored() {
		fmt.Fprintln(os.Stderr, "KURA_DEV=1 ignoré : jamais avec les droits d'administration (root, administrateur ou SYSTEM)")
	}
	if _, ok := commandNeeds[os.Args[1]]; ok && !checkPlatform(os.Args[1], os.Stderr) {
		os.Exit(unsupportedCode(os.Args[1]))
	}
	var code int
	switch os.Args[1] {
	case "run":
		code = cmdRun(os.Args[2:])
	case "validate":
		code = cmdValidate(os.Args[2:])
	case "status":
		code = cmdStatus(os.Args[2:])
	case "history":
		code = cmdHistory(os.Args[2:])
	case "credentials":
		code = cmdCredentials(os.Args[2:])
	case "install":
		code = cmdInstall(os.Args[2:])
	case "config":
		code = cmdConfig(os.Args[2:])
	case "import":
		code = cmdImport(os.Args[2:])
	case "suspend":
		code = cmdSuspend(os.Args[2:])
	case "tray":
		code = cmdTray(os.Args[2:])
	case "uninstall":
		code = cmdUninstall(os.Args[2:])
	case "self-update":
		code = cmdSelfUpdate(os.Args[2:])
	case "restore":
		code = cmdRestore(os.Args[2:])
	case "verify":
		code = cmdVerify(os.Args[2:])
	case "certificate":
		code = cmdCertificate(os.Args[2:])
	case "vss":
		code = cmdVSS(os.Args[2:])
	case "version", "--version", "-v":
		fmt.Printf("kura-agent %s (commit %s, compilé le %s)\n", version, commit, date)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "commande inconnue %q\n\n%s", os.Args[1], usage)
		code = 2
	}
	os.Exit(code)
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			*m = append(*m, p)
		}
	}
	return nil
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgPath := fs.String("config", paths.ConfigFile(), "fichier de configuration")
	var jobs multiFlag
	fs.Var(&jobs, "job", "n'exécuter que ce job (répétable, ou liste séparée par des virgules)")
	all := fs.Bool("all", false, "lancer tous les jobs, y compris ceux qui ne sont pas dus (every, days)")
	dryRun := fs.Bool("dry-run", false, "simulation : rien n'est copié ni supprimé, Outlook n'est pas fermé")
	force := fs.Bool("force-deletes", false, "lever les plafonds de suppressions du garde-fou (avec --job)")
	quiet := fs.Bool("quiet", false, "ne pas recopier le journal à l'écran")
	scheduled := fs.Bool("scheduled", false, "lancement par la tâche planifiée : respecte la suspension (kura-agent suspend)")
	catchUp := fs.Bool("catch-up", false, "avec --scheduled, lancement au démarrage (macOS) : ne sauvegarde que si un passage prévu a été manqué")
	if err := fs.Parse(args); err != nil {
		return runner.ExitConfig
	}
	if *catchUp && !*scheduled {
		fmt.Fprintln(os.Stderr, "--catch-up s'emploie avec --scheduled")
		return runner.ExitConfig
	}
	if *scheduled {
		if sp, err := state.ReadSuspension(paths.SuspendFile()); err == nil && sp.Active(time.Now()) {
			skip, msg, err := scheduledSuspension(sp, state.Posted(paths.SuspendFile(), sp), signalConfig(), time.Now(), signalProtection)
			fmt.Println(msg)
			warnSignal(err)
			if skip {
				return runner.ExitOK
			}
		}
	}
	if *catchUp {
		missed, why := catchUpNeeded(*cfgPath, launchd.System().InstalledAt(), time.Now())
		fmt.Println(why)
		if !missed {
			return runner.ExitOK
		}
		// Au démarrage, le réseau n'est pas toujours prêt.
		time.Sleep(catchUpDelay)
	}

	if *all && len(jobs) > 0 {
		fmt.Fprintln(os.Stderr, "--all et --job s'excluent : --job lance déjà le job choisi, qu'il soit dû ou non")
		return runner.ExitConfig
	}
	if *force && len(jobs) != 1 {
		fmt.Fprintln(os.Stderr, "--force-deletes exige un seul --job : on ne lève le garde-fou que pour le job vérifié")
		return runner.ExitConfig
	}

	// Verrou d'abord : une erreur de config ne doit pas écraser l'état d'une exécution en cours.
	release, err := lock.Acquire()
	if errors.Is(err, lock.ErrBusy) && updateInProgress() {
		// Une mise à jour de l'agent tient le verrou : la sauvegarde attend sa fin au
		// lieu d'être perdue.
		fmt.Fprintln(os.Stderr, "mise à jour de l'agent en cours : attente de sa fin (10 min au plus)")
		for deadline := time.Now().Add(10 * time.Minute); errors.Is(err, lock.ErrBusy) && time.Now().Before(deadline); {
			time.Sleep(5 * time.Second)
			release, err = lock.Acquire()
		}
	}
	if errors.Is(err, lock.ErrBusy) {
		fmt.Fprintln(os.Stderr, "une exécution est déjà en cours : abandon")
		return runner.ExitBusy
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "verrou impossible :", err)
		return runner.ExitError
	}
	defer release()
	// Pas de mise en veille automatique avant la fin : sauvegarde, bilan, test de restauration.
	allowSleep, awakeErr := power.KeepAwake("Sauvegarde Kura en cours")
	defer allowSleep()
	sleepWatch := power.StartWatch()
	defer sleepWatch.Stop()
	recoverInterruptedUpdate()
	// Copies d'un test de restauration interrompu (arrêt brutal) : jamais gardées.
	if err := verify.Clean(paths.VerifyDir()); err != nil {
		fmt.Fprintln(os.Stderr, "copies d'un test de restauration non effacées :", err)
	}

	cfg, err := config.Load(*cfgPath, config.LoadOptions{StagingDir: paths.StagingDir()})
	if err == nil {
		err = platformConfig(cfg)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		recordConfigError(err)
		return runner.ExitConfig
	}
	aws, err := resolveAWS(cfg.Profile.AWSCLI)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		recordConfigError(err)
		return runner.ExitConfig
	}
	awsEnv, err := awsKeysEnv(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		recordConfigError(err)
		return runner.ExitConfig
	}

	ignoreLogoff()
	sigCtx, stop := signal.NotifyContext(context.Background(), shutdownSignals()...)
	defer stop()
	ctx, cancel := context.WithCancelCause(sigCtx)
	defer cancel(nil)

	// Icônes des sessions : préavis, fermeture douce et relance d'Outlook, annulation.
	// Seuls les comptes de tray.allow_run_now peuvent annuler : on compare le compte du
	// processus de l'icône (SID de son jeton) à ceux de la liste.
	if err := procs.EnableDebugPrivilege(); err != nil {
		fmt.Fprintln(os.Stderr, "icônes : SeDebugPrivilege indisponible :", err)
	}
	cancelSIDs := map[string]string{}
	for _, name := range cfg.Tray.AllowRunNow {
		if sid, err := setup.AccountSID(name); err == nil {
			cancelSIDs[sid] = name
		}
	}
	hub := ipc.NewHub(ipc.Dial, ipc.Msg{Version: version}, func(session int, sid string) {
		name, ok := cancelSIDs[sid]
		if sid == "" || !ok {
			fmt.Fprintf(os.Stderr, "annulation demandée depuis la session %d : refusée, compte hors de tray.allow_run_now\n", session)
			return
		}
		cancel(fmt.Errorf("annulée depuis l'icône par %s", name))
	})
	defer hub.Close()
	hub.Discover(ipc.Sessions)
	if dir := setup.ProgramDir(); dir != "" {
		if self, err := os.Executable(); err == nil && !strings.EqualFold(filepath.Dir(self), dir) {
			fmt.Fprintf(os.Stderr, "note : lancé hors de %s, run ne dialogue qu'avec les icônes lancées depuis son propre dossier ;\n"+
				"les icônes installées ne seront pas jointes (préavis par simple attente, pas de relance d'Outlook)\n", dir)
		}
	}

	var console io.Writer = os.Stdout
	if *quiet {
		console = nil
	}
	// Une destination de bilan mal configurée (secret absent…) ne doit pas empêcher la
	// sauvegarde : on le signale et on continue sans bilan.
	rep, err := report.New(cfg.Notify.Report, vault(), reportOptions(cfg))
	if err != nil {
		fmt.Fprintln(os.Stderr, "bilan désactivé pour cette exécution :", err)
	}
	// Configuration installée modifiée hors de Kura depuis la dernière fois (EVO-31) :
	// signalée avant la sauvegarde, et reprise dans les avertissements du bilan.
	var warnings []string
	if awakeErr != nil {
		warnings = append(warnings, "mise en veille non bloquée pendant la sauvegarde : "+awakeErr.Error())
	}
	if !*dryRun && samePath(*cfgPath, paths.ConfigFile()) {
		if w := checkOutsideChange(*cfgPath, cfg); w != "" {
			warnings = append(warnings, w)
		}
	}
	// Système de la machine, pour le bilan : une valeur illisible est omise.
	awsLine, _ := awsinstall.Version(aws)
	st, err := runner.Run(ctx, cfg, runner.Options{JobIDs: jobs, All: *all, DryRun: *dryRun, ForceDeletes: *force, Warnings: warnings}, runner.Deps{
		Exec:        execx.System{},
		Procs:       procs.System(),
		AWSCLI:      aws,
		StatusFile:  paths.StatusFile(),
		HistoryFile: paths.HistoryFile(),
		RunsDir:     paths.RunsDir(),
		Console:     console,
		Reporter:    rep,
		AWSEnv:      awsEnv,
		Trays:       hub,
		Quarantine: func(p []string) error {
			return state.AddQuarantine(paths.QuarantineFile(), p, time.Now())
		},
		StagingDir:  paths.StagingDir(),
		PrepareExec: execx.System{},
		AgentDirs:   agentDirs(),
		Secret:      vault().Resolve,
		PausedFile:  paths.DockerPausedFile(),
		LockedFile:  paths.LockedFile(),
		SuspendFile: paths.SuspendFile(),
		Machine:     machine.Collect(awsLine),
		Asleep:      sleepWatch.Asleep,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return runner.ExitConfig
	}
	printSummary(os.Stdout, &st)
	// Test de restauration dû : après le bilan de la sauvegarde, sous le même verrou ; son
	// résultat ne change jamais le code de sortie de run.
	if *scheduled {
		vd := realVerifyDeps()
		if _, vcode := verifyAfterRun(ctx, *cfgPath, cfg, &st, console0(console), os.Stderr, vd); vcode != 0 {
			fmt.Fprintf(os.Stderr, "test de restauration : code %d (voir kura-agent verify --last)\n", vcode)
		}
	}
	if !*dryRun {
		scheduledUpdateCheck(cfg)
	}
	return st.ExitCode
}

// console0 : sortie de la console, ou rien (run --quiet).
func console0(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// recordConfigError publie l'erreur dans status.json pour que l'icône l'affiche.
func recordConfigError(cause error) {
	now := time.Now()
	st := state.Status{State: "idle", RunID: now.Format("2006-01-02_1504"), Result: state.ResultError,
		StartedAt: now, EndedAt: &now, ExitCode: runner.ExitConfig, Message: cause.Error(), Jobs: []state.JobStatus{}}
	if prev, _ := state.Read(paths.StatusFile()); prev != nil {
		st.LastSuccess = prev.LastSuccess
	}
	_ = state.WriteAtomic(paths.StatusFile(), st)
}

func resolveAWS(configured string) (string, error) {
	if configured != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("profile.aws_cli : %q introuvable (AWS CLI v2 installée ?)", configured)
		}
		if awsinstall.IsSnap(configured) {
			return "", fmt.Errorf("profile.aws_cli : %q est la CLI AWS du paquet snap, qui ne démarre pas sous le service (droits restreints) : laisser profile.aws_cli vide et relancer sudo kura-agent install, qui installe la version officielle", configured)
		}
		return configured, nil
	}
	// Emplacement officiel puis dossiers fixes d'administrateurs, jamais le PATH.
	p, err := awsinstall.Find()
	if err != nil {
		return "", fmt.Errorf("%w (ou relancer kura-agent install)", err)
	}
	return p, nil
}

// awsKeysEnv lit les clés d'accès désignées par profile.aws_credentials.
func awsKeysEnv(cfg *config.Config) ([]string, error) {
	if cfg.Profile.AWSCredentials == "" {
		return nil, nil
	}
	v, err := vault().Resolve(cfg.Profile.AWSCredentials)
	if err != nil {
		return nil, fmt.Errorf("profile.aws_credentials : %w", err)
	}
	k, err := creds.ParseAWSKeys(v)
	if err != nil {
		return nil, fmt.Errorf("profile.aws_credentials : %w", err)
	}
	return k.Env(), nil
}

// vault : coffre du système. Sous Linux, chaque secret enregistré ou supprimé met à
// jour la liste des secrets du service quand systemd (250 à 253) n'a pas
// ImportCredential= : sans cela, un secret ajouté n'arriverait pas au service, et
// un secret supprimé l'empêcherait de démarrer.
func vault() creds.Store {
	s := creds.System(paths.CredentialsDir())
	if runtime.GOOS == "linux" && !platform.DevMode() {
		s = s.OnChange(systemd.System().SyncCredentials)
	}
	return s
}

func joinAWSKeys(id, secret string) (string, error) { return creds.JoinAWSKeys(id, secret) }

func cmdValidate(args []string) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	cfgPath := fs.String("config", paths.ConfigFile(), "fichier de configuration")
	offline := fs.Bool("offline", false, "ne pas tester l'accès au bucket")
	if err := fs.Parse(args); err != nil {
		return runner.ExitConfig
	}
	mode := validateFull
	if *offline {
		mode = validateOffline
	}
	return runValidate(*cfgPath, mode, os.Stdout)
}

// validateMode : ce que validate teste hors de la machine.
type validateMode int

const (
	validateFull    validateMode = iota // bucket et bilan (signal de test healthchecks)
	validateNoPing                      // bucket testé ; bilan : secrets résolus, rien d'envoyé
	validateOffline                     // ni bucket ni envoi (--offline)
)

// runValidate vérifie la configuration du fichier path et écrit une ligne OK / ÉCHEC
// par point dans out.
func runValidate(path string, mode validateMode, out io.Writer) int {
	offline := mode == validateOffline
	printf := func(format string, a ...any) { fmt.Fprintf(out, format, a...) }
	ok := true
	check := func(label string, err error) {
		if err != nil {
			ok = false
			printf("ÉCHEC  %s\n       %s\n", label, strings.ReplaceAll(err.Error(), "\n", "\n       "))
			return
		}
		printf("OK     %s\n", label)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		check("configuration "+path, fmt.Errorf("lecture de la configuration : %w", err))
		return runner.ExitConfig
	}
	cfg, err := config.Parse(data, config.LoadOptions{CheckSystem: true, StagingDir: paths.StagingDir()})
	if err != nil {
		// Chaque erreur avec sa place dans le fichier.
		var lines []string
		for _, p := range config.Problems(data, err) {
			lines = append(lines, p.String())
		}
		check("configuration "+path, errors.New(strings.Join(lines, "\n")))
		return runner.ExitConfig
	}
	check("configuration "+path, nil)
	if err := platformConfig(cfg); err != nil {
		check("fonctions demandées sous "+platform.OSName(), err)
	}
	for _, t := range checkPrepareTools(cfg) {
		check(t.Field+" "+t.Path, t.Err)
		if t.Err == nil && t.Version != "" {
			printf("       version %s\n", t.Version)
		}
	}
	for _, w := range cfg.Warnings() {
		printf("ATTENTION %s\n", w)
	}
	validateVSS(cfg, systemVSS, printf)
	if cfg.Verify != nil {
		st, _ := state.Read(paths.StatusFile())
		last, _ := verify.ReadLast(paths.VerifyFile())
		for _, w := range verify.ConfigWarnings(cfg, st, last) {
			printf("ATTENTION %s\n", w)
		}
		if cfg.VerifySettings().Certificate {
			if _, err := certificate.LoadKey(vault().Resolve); err != nil {
				printf("ATTENTION verify.certificate : %v\n", err)
			}
		}
	}
	for _, c := range checkDockerVolumes(cfg) {
		check("volumes Docker de "+c.ID, c.Err)
		if c.Err == nil {
			printf("       %s\n", c.Detail)
		}
	}
	for _, k := range checkGPGKeys(cfg) {
		check("clés gpg de "+k.ID, k.Err)
		if k.Err == nil {
			printf("       %s\n", strings.Join(k.Fingerprints, ", "))
		}
		for _, w := range k.Warnings {
			printf("ATTENTION %s\n", w)
		}
	}
	for _, c := range checkDBConnections(cfg) {
		if c.Note != "" {
			printf("INFO   base %s : %s\n", c.ID, c.Note)
			continue
		}
		check("base "+c.ID+" : connexion", c.Err)
		if c.Err == nil {
			printf("       bases exportées : %s\n", strings.Join(c.Databases, ", "))
		}
	}
	aws, err := resolveAWS(cfg.Profile.AWSCLI)
	check("AWS CLI", err)
	if err == nil {
		vc := exec.Command(aws, "--version")
		hideConsole(vc)
		ver, err := vc.CombinedOutput()
		if err == nil {
			printf("       %s\n", strings.TrimSpace(string(ver)))
		}
		check("AWS CLI exécutable", err)
		keys, err := awsKeysEnv(cfg)
		if cfg.Profile.AWSCredentials != "" {
			check("clés d'accès "+cfg.Profile.AWSCredentials, err)
		}
		if !offline && err == nil {
			cmd := exec.Command(aws, "s3api", "head-bucket", "--bucket", cfg.Profile.Bucket,
				"--endpoint-url", cfg.Profile.Endpoint)
			cmd.Env = append(append(os.Environ(), awscli.Env(cfg.Profile)...), keys...)
			hideConsole(cmd)
			res, err := cmd.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%v : %s", err, strings.TrimSpace(string(res)))
			}
			via := cfg.Profile.AWSCredentials
			if via == "" {
				via = fmt.Sprintf("profil %q", cfg.Profile.AWSProfile)
			}
			check(fmt.Sprintf("accès au bucket %s (%s)", cfg.Profile.Bucket, via), err)
		}
	}
	if r := cfg.Notify.Report; r != nil {
		label := "bilan : " + r.Type
		if mode != validateFull {
			_, err := report.New(r, vault(), reportOptions(cfg))
			check(label+" (secrets résolus, pas d'envoi)", err)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			note, err := report.Check(ctx, r, vault(), reportOptions(cfg))
			cancel()
			check(label, err)
			if err == nil && note != "" {
				printf("       %s\n", note)
			}
		}
	}
	if !ok {
		return runner.ExitConfig
	}
	return runner.ExitOK
}

func reportOptions(cfg *config.Config) report.Options {
	host, _ := os.Hostname()
	return report.Options{Version: version, Host: host, Profile: cfg.Profile.Name,
		Bucket: cfg.Profile.Bucket, PendingDir: paths.PendingDir(),
		HideMachine:  !cfg.Notify.Report.MachineIncluded(),
		AllowPrivate: cfg.Notify.Report != nil && cfg.Notify.Report.AllowPrivate}
}

func cmdCredentials(args []string) int {
	store := vault()
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "list":
		names, err := store.List()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if len(names) == 0 {
			fmt.Println("aucun secret enregistré")
		}
		for _, n := range names {
			fmt.Println(n)
		}
		return 0
	case "delete":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage : kura-agent credentials delete NOM")
			return 2
		}
		if err := store.Delete(args[1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Printf("secret %q supprimé\n", args[1])
		return 0
	case "set":
		fs := flag.NewFlagSet("credentials set", flag.ContinueOnError)
		fromEnv := fs.String("from-env", "", "lire la valeur dans cette variable d'environnement")
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			fmt.Fprintln(os.Stderr, "usage : kura-agent credentials set NOM [--from-env VARIABLE]")
			return 2
		}
		name := args[1]
		if err := fs.Parse(args[2:]); err != nil {
			return 2
		}
		var value string
		if *fromEnv != "" {
			value = os.Getenv(*fromEnv)
		} else {
			v, err := askSecret(fmt.Sprintf("valeur de %q (non affichée) : ", name))
			if err != nil {
				fmt.Fprintln(os.Stderr, "lecture impossible :", err)
				return 2
			}
			value = v
		}
		if err := store.Set(name, value); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Printf("secret %q enregistré ; référence dans la configuration : credential:%s\n", name, name)
		return 0
	case "set-aws":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage : kura-agent credentials set-aws NOM")
			return 2
		}
		value, err := askAWSKeys(args[1])
		if err == nil {
			err = store.Set(args[1], value)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Printf("clés %q enregistrées ; référence dans la configuration : aws_credentials: credential:%s\n", args[1], args[1])
		return 0
	default:
		fmt.Fprintf(os.Stderr, "sous-commande inconnue %q (set, set-aws, delete, list)\n", args[0])
		return 2
	}
}

func cmdStatus(args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "sortie JSON brute")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st, err := state.Read(paths.StatusFile())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if st == nil {
		fmt.Println("aucune exécution enregistrée")
		if !*asJSON {
			printRestoreStatus(os.Stdout, paths.RestoreFile())
			printVerifyStatus(os.Stdout, paths.VerifyFile(), installedConfig())
			printQuarantine(os.Stdout, paths.QuarantineFile())
			printUpdateStatus(os.Stdout, paths.ConfigFile())
		}
		return 0
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return 0
	}
	printSummary(os.Stdout, st)
	printRestoreStatus(os.Stdout, paths.RestoreFile())
	printVerifyStatus(os.Stdout, paths.VerifyFile(), installedConfig())
	printQuarantine(os.Stdout, paths.QuarantineFile())
	printUpdateStatus(os.Stdout, paths.ConfigFile())
	printDockerPaused(os.Stdout, paths.DockerPausedFile())
	return 0
}

// printDockerPaused signale les conteneurs qu'une exécution interrompue a laissés gelés
// (l'exécution suivante les dégèle ; sinon docker unpause).
func printDockerPaused(w io.Writer, file string) {
	data, err := os.ReadFile(file)
	if err != nil {
		return
	}
	var list []prepare.PausedEntry
	if json.Unmarshal(data, &list) != nil || len(list) == 0 {
		return
	}
	names := make([]string, len(list))
	for i, e := range list {
		names[i] = e.Name
	}
	fmt.Fprintf(w, "  attention : conteneur(s) peut-être resté(s) gelé(s) depuis le %s : %s\n             la prochaine exécution les dégèle ; tout de suite : sudo docker unpause %s\n",
		list[0].At.Local().Format("02/01/2006 15:04"), strings.Join(names, ", "), strings.Join(names, " "))
}

var resultLabel = map[string]string{
	state.ResultOK: "OK", state.ResultWarning: "avertissement", state.ResultError: "erreur",
	state.ResultGuard: "bloqué par le garde-fou", state.ResultCancelled: "annulé", state.ResultSkipped: "sauté",
	state.ResultNotDue: "pas dû",
}

func label(r string) string {
	if l, ok := resultLabel[r]; ok {
		return l
	}
	return r
}

func printSummary(w io.Writer, st *state.Status) {
	if st.State == "running" {
		fmt.Fprintf(w, "\nExécution %s : en cours depuis %s", st.RunID, st.StartedAt.Local().Format("15:04"))
	} else {
		fmt.Fprintf(w, "\nExécution %s : %s (code %d)", st.RunID, label(st.Result), st.ExitCode)
	}
	if st.DryRun {
		fmt.Fprint(w, " — simulation")
	}
	fmt.Fprintln(w)
	if st.Message != "" {
		fmt.Fprintf(w, "  %s\n", st.Message)
	}
	if st.State != "running" && st.DurationS > 0 {
		fmt.Fprintf(w, "  durée %s", report.HumanSeconds(st.DurationS))
		if ph := st.Phases; ph != nil {
			fmt.Fprintf(w, " (pré-tâches %s, préparations %s, jobs %s, post-tâches %s", report.HumanSeconds(ph.PreTasksS),
				report.HumanSeconds(ph.PrepareS), report.HumanSeconds(ph.JobsS), report.HumanSeconds(ph.PostTasksS))
			if ph.SnapshotS > 0 {
				fmt.Fprintf(w, ", clichés %s", report.HumanSeconds(ph.SnapshotS))
			}
			fmt.Fprint(w, ")")
		}
		fmt.Fprintln(w)
	}
	// Notées à la fin de l'exécution : périmées une fois passées.
	if st.SuspendedUntil != nil && st.SuspendedUntil.After(time.Now()) {
		fmt.Fprintf(w, "  planification suspendue jusqu'au %s\n", report.DayTime(*st.SuspendedUntil))
	}
	if st.NextRun != nil && st.NextRun.After(time.Now()) {
		fmt.Fprintf(w, "  prochaine exécution %s\n", report.DayTime(*st.NextRun))
	}
	if m := st.Machine; m != nil {
		desc := m.OSName
		if desc == "" {
			desc = m.OS
		}
		var extra []string
		if m.OSBuild != "" {
			extra = append(extra, "build "+m.OSBuild)
		}
		if m.Kernel != "" {
			extra = append(extra, "noyau "+m.Kernel)
		}
		extra = append(extra, m.Arch)
		fmt.Fprintf(w, "  machine : %s (%s)", desc, strings.Join(extra, ", "))
		if m.BootTime != nil {
			fmt.Fprintf(w, " · démarrée le %s", m.BootTime.Local().Format("02/01/2006 15:04"))
		}
		if m.AWSCLIVersion != "" {
			fmt.Fprintf(w, " · CLI AWS %s", m.AWSCLIVersion)
		}
		if m.TimeZone != "" {
			fmt.Fprintf(w, " · %s", m.TimeZone)
		}
		fmt.Fprintln(w)
	}
	for _, d := range st.Disks {
		fmt.Fprintf(w, "  espace libre %-6s %s sur %s · %s", report.VolumeLabel(d.Path), report.Gigabytes(d.FreeBytes),
			report.Gigabytes(d.TotalBytes), strings.Join(d.UsedBy, ", "))
		if d.Low {
			fmt.Fprint(w, " · attention : sous le seuil de notify.disk_free_warning")
		}
		fmt.Fprintln(w)
	}
	for _, p := range st.PreTasks {
		fmt.Fprintf(w, "  pré-tâche %-12s %s : %d trouvé(s), %d arrêté(s) %s\n", p.Process, label(p.Result), p.Found, p.Closed, p.Message)
	}
	for _, p := range st.Prepares {
		fmt.Fprintf(w, "  préparation %-10s %-16s %s · %d fichier(s) · %s · %.0f s", p.ID, label(p.Result), p.Type, p.Files, humanSize(p.Size), p.DurationS)
		if len(p.Databases) > 0 {
			fmt.Fprintf(w, "\n             bases : %s", strings.Join(p.Databases, ", "))
		}
		if len(p.Recipients) > 0 {
			fmt.Fprintf(w, "\n             chiffré pour : %s", strings.Join(p.Recipients, ", "))
		}
		for _, v := range p.Volumes {
			fmt.Fprintf(w, "\n             volume %s : %s", v.Name, humanSize(v.Size))
		}
		if s := p.System; s != nil {
			fmt.Fprintf(w, "\n             système : %d entrées, %s lus, %d compte(s)", s.Entries, humanSize(s.Size), s.Accounts)
			if s.Mounts > 0 {
				fmt.Fprintf(w, ", %d point(s) de montage non traversé(s)", s.Mounts)
			}
			if s.Manifest > 0 {
				fmt.Fprintf(w, " ; droits de %d entrées relevés", s.Manifest)
			}
		}
		if len(p.Paused) > 0 {
			fmt.Fprintf(w, "\n             gelés %.0f s : %s", p.PauseS, strings.Join(p.Paused, ", "))
		}
		if p.Message != "" {
			fmt.Fprintf(w, "\n             %s", p.Message)
		}
		fmt.Fprintln(w)
	}
	for _, j := range st.Jobs {
		if j.Result == state.ResultNotDue {
			fmt.Fprintf(w, "  job %-10s %-24s %s\n", j.ID, label(j.Result), strings.TrimPrefix(j.Message, "pas dû : "))
			continue
		}
		fmt.Fprintf(w, "  job %-10s %-24s envois %d · suppressions %d · %.0f s", j.ID, label(j.Result), j.Uploaded, j.Deleted, j.DurationS)
		if j.Attempts > 1 {
			fmt.Fprintf(w, " · %d tentatives", j.Attempts)
		}
		switch j.Snapshot {
		case state.SnapshotVSS:
			fmt.Fprint(w, " · cliché VSS")
		case state.SnapshotLive:
			fmt.Fprint(w, " · lecture directe")
		}
		if j.Message != "" {
			fmt.Fprintf(w, "\n             %s", j.Message)
		}
		fmt.Fprintln(w)
	}
	if st.LastSuccess != nil {
		fmt.Fprintf(w, "  dernière sauvegarde réussie : %s\n", st.LastSuccess.Local().Format("02/01/2006 15:04"))
	}
}
