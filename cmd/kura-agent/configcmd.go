package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/E-C-G/kura-agent/internal/confedit"
	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/internal/lock"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/report"
	"github.com/E-C-G/kura-agent/internal/setup"
	"github.com/E-C-G/kura-agent/internal/tray"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// Codes de sortie de config apply / config edit.
const (
	exitApplyOK       = 0 // appliquée (ou inchangée)
	exitApplyCanceled = 1 // éditeur fermé sans appliquer
	exitApplyFailed   = 2 // refusée ou en échec : configuration installée inchangée
)

const configUsage = `usage :
  kura-agent config apply FICHIER [--offline] [--wait] [--expect-sha256 EMPREINTE]
  kura-agent config edit          (Windows, depuis l'icône : éditeur, après l'invite UAC)`

func cmdConfig(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, configUsage)
		return exitApplyFailed
	}
	switch args[0] {
	case "apply":
		return cmdConfigApply(args[1:])
	case "edit":
		return cmdConfigEdit(args[1:])
	}
	fmt.Fprintf(os.Stderr, "sous-commande inconnue %q\n%s\n", args[0], configUsage)
	return exitApplyFailed
}

func cmdConfigApply(args []string) int {
	fs := flag.NewFlagSet("config apply", flag.ContinueOnError)
	offline := fs.Bool("offline", false, "valider sans tester l'accès au bucket (refusé si profile change)")
	wait := fs.Bool("wait", false, "attendre la fin d'une sauvegarde en cours au lieu d'abandonner")
	expect := fs.String("expect-sha256", "", "n'appliquer que si config.yaml a encore cette empreinte")
	if err := fs.Parse(reorderFlags(args)); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, configUsage)
		return exitApplyFailed
	}
	text, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ÉCHEC :", err)
		return exitApplyFailed
	}
	sys := realSystem()
	res, err := applyConfig(sys, applyRequest{Text: text, ExpectedSHA: *expect, Offline: *offline, Wait: *wait,
		By: sessionUser(), Source: "console"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ÉCHEC :", err)
		var inv *invalidConfigError
		if errors.As(err, &inv) {
			for _, p := range inv.Problems {
				fmt.Fprintln(os.Stderr, "  "+p.String())
			}
		}
		return exitApplyFailed
	}
	fmt.Fprintln(sys.out, res.Summary())
	return exitApplyOK
}

// reorderFlags met les options avant le fichier (flag s'arrête au premier argument).
func reorderFlags(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if a == "--expect-sha256" || a == "-expect-sha256" {
				if i+1 < len(args) {
					flags = append(flags, args[i+1])
					i++
				}
			}
			continue
		}
		rest = append(rest, a)
	}
	return append(flags, rest...)
}

// sessionUser : compte qui a lancé la commande (celui de l'élévation sous UAC).
func sessionUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// shaMatches : la configuration installée a-t-elle encore l'empreinte attendue ? Sont
// acceptées l'empreinte exacte du fichier (éditeur de l'icône) et celle du texte aux fins
// de ligne près (config.TextSHA256), que calcule la console kura-ctl sur une configuration
// copiée depuis le poste puis collée dans le navigateur.
func shaMatches(current []byte, expected string) bool {
	return strings.EqualFold(confedit.SHA256(current), expected) ||
		strings.EqualFold(config.TextSHA256(current), expected)
}

// applyRequest : une configuration à installer à la place de config.yaml.
type applyRequest struct {
	Text []byte
	// ExpectedSHA : empreinte de config.yaml au moment où l'édition a commencé ; vide,
	// pas de contrôle. Différente : refus (ConflictError), rien n'est écrasé. Empreinte
	// exacte du fichier ou config.TextSHA256 (fins de ligne ignorées), voir shaMatches.
	ExpectedSHA string
	// Offline : validate sans le bucket ni le bilan. Refusé si profile change.
	Offline bool
	// Wait : une sauvegarde en cours est attendue ; sinon l'application est refusée.
	Wait bool
	// WaitStatus est appelé une fois si l'application attend la fin d'une sauvegarde.
	WaitStatus func()
	By         string    // compte de la session (trace)
	Source     string    // « l'icône » ou « console » (trace)
	Log        io.Writer // lignes de validate ; nil : sys.out
}

// applyResult : ce qui a été fait.
type applyResult struct {
	Unchanged      bool
	Backup         string // copie de l'ancienne configuration
	Added, Removed int
	Redone         []string // étapes refaites (tâche planifiée…)
	Warnings       []string // non bloquants (bilan non envoyé…)
}

// Summary : une ligne de bilan.
func (r applyResult) Summary() string {
	if r.Unchanged {
		return "Configuration inchangée : rien à faire"
	}
	s := fmt.Sprintf("Configuration appliquée (+%d −%d lignes", r.Added, r.Removed)
	if r.Backup != "" {
		s += " ; ancienne version : " + filepath.Base(r.Backup)
	}
	s += ")"
	if len(r.Redone) > 0 {
		s += " ; " + strings.Join(r.Redone, ", ")
	}
	for _, w := range r.Warnings {
		s += "\nAttention : " + w
	}
	return s
}

// invalidConfigError : configuration refusée avant toute écriture, erreurs placées.
type invalidConfigError = tray.InvalidError

// ConflictError : config.yaml a changé depuis le début de l'édition.
type ConflictError = tray.ConflictError

// errValidate : validate a échoué sur le candidat (détail dans le rapport de validate).
var errValidate = tray.ErrApplyValidate

// errBusy : une sauvegarde est en cours et l'attente n'est pas demandée.
var errBusy = fmt.Errorf("%w : réessayer à la fin, ou attendre (--wait)", tray.ErrApplyBusy)

// applyConfig installe req.Text à la place de config.yaml : vérifications, secrets
// manquants, validate sur le candidat, puis seulement copie de l'ancienne version,
// remplacement et tâches. Tout échec avant le remplacement laisse le poste inchangé ;
// un échec après remet l'ancienne configuration et sa tâche.
func applyConfig(sys system, req applyRequest) (applyResult, error) {
	var res applyResult
	log := req.Log
	if log == nil {
		log = sys.out
	}
	if err := sys.checkAdmin(); err != nil {
		return res, err
	}
	cfg, err := config.Parse(req.Text, config.LoadOptions{CheckSystem: true, StagingDir: paths.StagingDir()})
	if err != nil {
		return res, &invalidConfigError{Msg: "configuration invalide", Problems: config.Problems(req.Text, err)}
	}
	if ps := confedit.PlainSecrets(req.Text, cfg); len(ps) > 0 {
		return res, &invalidConfigError{Msg: "secret en clair dans la configuration", Problems: ps}
	}

	current, err := os.ReadFile(sys.configFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("lecture de %s : %w", sys.configFile, err)
	}
	if req.ExpectedSHA != "" && !shaMatches(current, req.ExpectedSHA) {
		return res, &ConflictError{Current: current}
	}
	diff := confedit.Diff(string(current), string(req.Text))
	res.Added, res.Removed = confedit.Stats(diff)
	if bytes.Equal(current, req.Text) {
		res.Unchanged = true
		return res, nil
	}
	var old *config.Config
	if len(current) > 0 {
		old, _ = config.Parse(current, config.LoadOptions{StagingDir: paths.StagingDir()})
	}
	changes := confedit.Compare(old, cfg)
	if req.Offline && changes.Profile {
		return res, errors.New("profile change : l'accès au bucket doit être testé (sans --offline)")
	}

	// Secrets référencés absents du coffre : saisis avant validate, qui en a besoin.
	for _, ref := range cfg.CredentialRefs() {
		if _, err := sys.vault.Get(ref.Name); err == nil {
			continue
		} else if !errors.Is(err, creds.ErrNotFound) {
			return res, fmt.Errorf("secret %q : %w", ref.Name, err)
		}
		var value string
		if ref.AWS {
			value, err = sys.askAWSKeys(ref.Name)
		} else {
			value, err = sys.askSecret(fmt.Sprintf("%s (%s, non affiché) : ", ref.Name, ref.Field))
		}
		if err == nil && value == "" {
			err = errors.New("saisie vide")
		}
		if err == nil {
			err = sys.vault.Set(ref.Name, value)
		}
		if err != nil {
			return res, fmt.Errorf("secret %q non enregistré (%v) : configuration installée inchangée", ref.Name, err)
		}
		fmt.Fprintf(log, "secret %q enregistré dans le coffre\n", ref.Name)
	}

	// validate sur le candidat, dans un dossier réservé aux administrateurs : le
	// fichier vérifié est celui qui sera installé.
	candidate, cleanup, err := writeCandidate(sys, req.Text)
	if err != nil {
		return res, err
	}
	defer cleanup()
	// Pas de signal de test au bilan : la modification y est tracée une fois faite.
	mode := validateNoPing
	if req.Offline {
		mode = validateOffline
	}
	if code := sys.validate(candidate, mode, log); code != 0 {
		return res, errValidate
	}

	// Une sauvegarde lit la configuration au départ : on ne la remplace pas pendant.
	release, err := sys.acquireLock()
	if errors.Is(err, lock.ErrBusy) && req.Wait {
		if req.WaitStatus != nil {
			req.WaitStatus()
		}
		for errors.Is(err, lock.ErrBusy) {
			sys.sleep(5 * time.Second)
			release, err = sys.acquireLock()
		}
	}
	if errors.Is(err, lock.ErrBusy) {
		return res, errBusy
	}
	if err != nil {
		return res, fmt.Errorf("verrou : %w", err)
	}
	defer release()
	// Relu sous le verrou : un install a pu passer pendant validate ou l'attente.
	if again, _ := os.ReadFile(sys.configFile); !bytes.Equal(again, current) {
		return res, &ConflictError{Current: again}
	}

	backup, err := installConfigData(req.Text, "", sys.configFile, sys.now())
	if err != nil {
		return res, fmt.Errorf("écriture de %s : %w (configuration installée inchangée)", sys.configFile, err)
	}
	res.Backup = backup
	if changes.Task {
		if err := reinstallSchedule(sys, cfg); err != nil {
			// Remise de l'ancienne configuration, puis de sa tâche.
			restoreErr := restoreBackup(sys, backup)
			if restoreErr == nil && old != nil {
				_ = reinstallSchedule(sys, old)
			}
			if restoreErr != nil {
				return res, fmt.Errorf("%v ; ancienne configuration NON remise : %v (copie : %s)", err, restoreErr, backup)
			}
			return res, fmt.Errorf("%v ; ancienne configuration et planification remises", err)
		}
		res.Redone = append(res.Redone, "planification réenregistrée")
	}
	if err := confedit.Prune(sys.configFile, confedit.KeepBackups); err != nil {
		res.Warnings = append(res.Warnings, "anciennes copies non supprimées : "+err.Error())
	}

	// Trace : journal de l'agent, puis bilan (healthchecks), sans bloquer.
	if err := sys.auditConfig(auditEntry(sys, req, res, diff)); err != nil {
		res.Warnings = append(res.Warnings, "trace non écrite : "+err.Error())
	}
	if err := writeKnownConfig(knownConfigFile(sys), req.Text); err != nil {
		res.Warnings = append(res.Warnings, "copie de référence non écrite : "+err.Error())
	}
	// Signal (EVO-31) : alerte si la modification affaiblit la protection, trace sinon.
	ev := report.ProtectionEvent{Change: report.ChangeConfig, By: req.By, At: sys.now(), Summary: changeSummary(req, res)}
	for _, d := range configEvents(old, cfg, ev) {
		if err := sys.reportConfig(d.cfg, d.ev); err != nil {
			res.Warnings = append(res.Warnings, "bilan non envoyé : "+err.Error())
		}
	}
	return res, nil
}

// writeCandidate écrit le texte à valider dans <données>/edit, réservé aux
// administrateurs ; cleanup le supprime.
func writeCandidate(sys system, text []byte) (string, func(), error) {
	dir := filepath.Join(sys.dataDir, "edit")
	if err := sys.secureEditDir(dir); err != nil {
		return "", func() {}, fmt.Errorf("dossier %s : %w", dir, err)
	}
	f, err := os.CreateTemp(dir, "candidate-*.yaml")
	if err != nil {
		return "", func() {}, err
	}
	name := f.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err := f.Write(text); err != nil {
		f.Close()
		cleanup()
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return name, cleanup, nil
}

// restoreBackup remet la copie à la place de config.yaml.
func restoreBackup(sys system, backup string) error {
	if backup == "" {
		return os.Remove(sys.configFile) // il n'y avait pas de configuration
	}
	data, err := os.ReadFile(backup)
	if err != nil {
		return err
	}
	tmp := sys.configFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, sys.configFile)
}

// reinstallSchedule réenregistre la planification (tâches Windows, timer systemd ou
// démons launchd) d'après cfg, avec l'exécutable installé.
func reinstallSchedule(sys system, cfg *config.Config) error {
	exe := sys.installedExe()
	if exe == "" {
		return errors.New("exécutable installé introuvable : relancer install")
	}
	var msg string
	step := func(format string, a ...any) { fmt.Fprintf(sys.out, "• "+format+"\n", a...) }
	fail := func(code int, format string, a ...any) int {
		msg = fmt.Sprintf(format, a...)
		return code
	}
	var code int
	switch {
	case sys.linux:
		code = installLinuxTimer(sys, cfg, exe, step, fail)
	case sys.darwin:
		code = installMacDaemons(sys, cfg, exe, step, fail)
	default:
		code = installWindowsTask(sys, cfg, exe, step, fail)
	}
	if code != exitInstallOK {
		if msg == "" {
			msg = fmt.Sprintf("code %d", code)
		}
		return errors.New(msg)
	}
	return nil
}

// auditEntry : bloc ajouté au journal des modifications (config-changes.log).
func auditEntry(sys system, req applyRequest, res applyResult, diff []confedit.Line) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", sys.now().Format("2006-01-02 15:04:05"), changeSummary(req, res))
	if elevated := sessionUserOf(sys); elevated != "" && !strings.EqualFold(elevated, req.By) {
		fmt.Fprintf(&b, "  élévation : %s\n", elevated)
	}
	changed := confedit.Changed(diff)
	const maxLines = 200
	for i, l := range changed {
		if i == maxLines {
			fmt.Fprintf(&b, "  … %d autre(s) ligne(s)\n", len(changed)-maxLines)
			break
		}
		no := l.NewNo
		if l.Kind == confedit.Removed {
			no = l.OldNo
		}
		fmt.Fprintf(&b, "  %c %4d  %s\n", l.Kind, no, l.Text)
	}
	return b.String()
}

func sessionUserOf(sys system) string {
	if sys.currentUser != nil {
		return sys.currentUser()
	}
	return ""
}

// changeSummary : « configuration modifiée depuis l'icône par eric (+1 −0 lignes ;
// copie config.yaml.20261201-134502.bak) ».
func changeSummary(req applyRequest, res applyResult) string {
	by := req.By
	if by == "" {
		by = "?"
	}
	src := req.Source
	if src == "" {
		src = "console"
	}
	s := fmt.Sprintf("configuration modifiée depuis %s par %s (+%d −%d lignes", src, by, res.Added, res.Removed)
	if res.Backup != "" {
		s += " ; copie " + filepath.Base(res.Backup)
	}
	return s + ")"
}

// appendAudit ajoute entry au journal des modifications de la configuration.
func appendAudit(dir string) func(string) error {
	return func(entry string) error {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(dir, "config-changes.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		if _, err := f.WriteString(entry); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	}
}

// knownConfigFile : copie de référence de la configuration installée (EVO-31).
func knownConfigFile(sys system) string { return filepath.Join(sys.dataDir, "config.known.yaml") }

// checkConfigText : vérification continue de l'éditeur, sans rien écrire : lecture,
// champs (avec le système : comptes, dossiers), secrets en clair.
func checkConfigText(text []byte) []config.Problem {
	cfg, err := config.Parse(text, config.LoadOptions{CheckSystem: true, StagingDir: paths.StagingDir()})
	if err != nil {
		return config.Problems(text, err)
	}
	return confedit.PlainSecrets(text, cfg)
}

// planConfigChange : ce que l'application fera, montré avec les différences.
func planConfigChange(current, next []byte) []string {
	cur, err := config.Parse(next, config.LoadOptions{StagingDir: paths.StagingDir()})
	if err != nil {
		return nil
	}
	var old *config.Config
	if len(current) > 0 {
		old, _ = config.Parse(current, config.LoadOptions{StagingDir: paths.StagingDir()})
	}
	plan := []string{"vérification complète (validate) du nouveau texte", "ancienne version gardée (config.yaml.<date>.bak)"}
	ch := confedit.Compare(old, cur)
	if ch.Task {
		plan = append(plan, "planification réenregistrée")
	}
	if ch.Profile {
		plan = append(plan, "accès au bucket testé (section profile modifiée)")
	}
	for _, w := range confedit.SharedChanges(current, next) {
		plan = append(plan, "attention : "+w)
	}
	return plan
}

// installedExe : exécutable lancé par la planification.
func installedExe() string { return setup.InstalledExe() }
