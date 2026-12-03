//go:build windows

package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/E-C-G/kura-agent/internal/creds"
	"github.com/E-C-G/kura-agent/internal/ipc"
	"github.com/E-C-G/kura-agent/internal/lock"
	"github.com/E-C-G/kura-agent/internal/paths"
	"github.com/E-C-G/kura-agent/internal/procs"
	"github.com/E-C-G/kura-agent/internal/secdir"
	"github.com/E-C-G/kura-agent/internal/setup"
	"github.com/E-C-G/kura-agent/internal/tray"
)

// editDirSDDL : SYSTEM et Administrateurs seuls (copie de travail de l'éditeur,
// fichier candidat vérifié avant installation, verrou de l'éditeur).
const editDirSDDL = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

func secureEditDir(dir string) error { return secdir.Secure(dir, editDirSDDL) }

// cmdConfigEdit ouvre l'éditeur de configuration. Lancé par l'icône avec le verbe
// runas, sans argument : il ne reçoit rien de la session non élevée.
func cmdConfigEdit(args []string) int {
	if len(args) != 0 {
		return exitApplyFailed
	}
	host, _ := os.Hostname()
	sys := realSystem()
	opt := tray.EditOptions{
		ConfigFile:  sys.configFile,
		Host:        host,
		SessionUser: tray.SessionUser(),
		Check:       checkConfigText,
		Plan:        planConfigChange,
		Notify:      notifySessionTray,
		Jobs:        configJobs,
		Simulate: func(text []byte, jobID string, out io.Writer) (string, error) {
			return simulateJob(realSimDeps(), text, jobID, out)
		},
		Failed: func(text []byte) ([]tray.FailedFile, time.Time) {
			return failedFiles(paths.StatusFile(), text, true)
		},
		Lock: func() (func(), error) {
			if err := setup.CheckAdmin(); err != nil {
				return nil, err
			}
			dir := filepath.Join(sys.dataDir, "edit")
			if err := secureEditDir(dir); err != nil {
				return nil, err
			}
			release, err := lock.AcquireFile(filepath.Join(dir, "edit.lock"))
			if errors.Is(err, lock.ErrBusy) {
				return nil, tray.ErrEditorOpen
			}
			return func() { release() }, err
		},
	}
	opt.Apply = func(req tray.EditRequest) (string, error) {
		s := sys
		s.out = req.Log
		s.askSecret = req.AskSecret
		s.askAWSKeys = func(name string) (string, error) {
			v, err := req.AskAWSKeys(name)
			if err != nil {
				return "", err
			}
			id, secret, _ := strings.Cut(v, "\n")
			return creds.JoinAWSKeys(id, secret)
		}
		by := opt.SessionUser
		if by == "" {
			by = sessionUser()
		}
		res, err := applyConfig(s, applyRequest{Text: req.Text, ExpectedSHA: req.ExpectedSHA, Offline: req.Offline,
			Wait: req.Wait, WaitStatus: req.WaitStatus, By: by, Source: "l'icône", Log: req.Log})
		if err != nil {
			return "", err
		}
		return res.Summary(), nil
	}
	return tray.EditMain(opt)
}

// notifySessionTray prévient l'icône de la session de l'éditeur (notification et
// rechargement). Sans icône joignable, rien : elle relira la configuration seule.
func notifySessionTray(summary string) {
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil {
		return
	}
	_ = procs.EnableDebugPrivilege() // Dial inspecte le processus de l'icône
	conn, err := ipc.Dial(int(session))
	if err != nil {
		return
	}
	p := ipc.NewPeer(conn, nil)
	_ = p.Send(ipc.Msg{Type: ipc.TypeConfigApplied, Message: summary})
	time.Sleep(300 * time.Millisecond) // le temps que l'icône lise avant la fermeture
	_ = p.Close()
}

// hideConsole : pas de fenêtre console pour les outils lancés par validate (aws.exe),
// qui tourne aussi dans l'éditeur, programme graphique.
func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
