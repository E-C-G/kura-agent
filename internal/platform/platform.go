// Package platform dit ce que cette version de kura-agent sait faire sur le système
// où elle tourne.
//
// Le cœur de l'agent (configuration, garde-fou, synchronisation, bilan, paquet .kura,
// état) est commun à tous les systèmes. Les fonctions qui dépendent du système sont
// séparées par paquet, un fichier par système (`*_windows.go`, `*_other.go`) :
//
//	Fonction                      Paquets                         Windows   Linux, macOS
//	planification                 schedtask, systemd              oui       Linux (systemd) ; macOS à venir
//	coffre des secrets            creds                           oui       Linux (systemd-creds) ; macOS à venir
//	installation                  setup, cmd/kura-agent install   oui       Linux ; macOS à venir
//	CLI AWS automatique           awsinstall                      oui       Linux (zip, PGP) ; macOS à venir
//	icône et canal vers l'icône   tray, ipc                       oui       non (à venir)
//	fermeture d'applications      procs (pré-tâches)              oui       non (à venir)
//	export SQL Server             prepare (db_export sqlserver)   oui       non (à venir)
//	volumes Docker                prepare (docker_volume)         non       Linux
//	mode système                  prepare (system)                non       Linux (Windows : EVO-27)
//	test de restauration          verify                          oui       oui (SQL Server : Windows, comme l'export)
//	certificat de PRA             certificate, pkg/pra            oui       oui
//	clichés VSS                   vss, runner (vss.enabled)       oui       non (EVO-26 : LVM, btrfs, ZFS)
//	veille bloquée                power, cmd/kura-agent run       oui       non
//
// Hors Windows, une fonction non encore écrite renvoie une NotImplementedError, et les
// commandes qui en ont besoin s'arrêtent dès le départ avec un message clair. Les
// remplaçants de développement (secrets non chiffrés, processus lus dans /proc)
// restent utilisables avec KURA_DEV=1, jamais en production.
package platform

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"testing"
)

// Feature est une fonction de l'agent qui dépend du système.
type Feature int

// Fonctions dépendantes du système.
const (
	Scheduling      Feature = iota + 1 // tâche planifiée (Windows : \Kura\Sync)
	Vault                              // coffre des secrets (Windows : DPAPI)
	Install                            // installation, désinstallation
	AWSCLISetup                        // installation automatique de la CLI AWS
	Tray                               // icône par session et canal vers elle
	AppControl                         // fermeture et relance d'applications (pré-tâches)
	SQLServerExport                    // export SQL Server par sqlcmd (préparation db_export)
	DockerVolume                       // archive de volumes Docker (préparation docker_volume)
	Snapshots                          // clichés VSS des sources (section vss, kura-agent vss test)
	KeepAwake                          // mise en veille automatique bloquée pendant run
	SystemArchive                      // archive du système (préparation system)
)

// All : toutes les fonctions, dans l'ordre d'affichage.
var All = []Feature{Scheduling, Vault, Install, AWSCLISetup, Tray, AppControl, SQLServerExport, DockerVolume, Snapshots, KeepAwake, SystemArchive}

var labels = map[Feature]string{
	Scheduling:      "planification",
	Vault:           "coffre des secrets",
	Install:         "installation",
	AWSCLISetup:     "installation de la CLI AWS",
	Tray:            "icône",
	AppControl:      "fermeture d'applications",
	SQLServerExport: "export SQL Server",
	DockerVolume:    "volumes Docker",
	Snapshots:       "clichés VSS",
	KeepAwake:       "blocage de la mise en veille",
	SystemArchive:   "mode système (type: system)",
}

func (f Feature) String() string {
	if l, ok := labels[f]; ok {
		return l
	}
	return fmt.Sprintf("fonction %d", int(f))
}

// ErrNotImplemented : fonction non encore écrite pour ce système.
var ErrNotImplemented = errors.New("non pris en charge sur ce système dans cette version")

// NotImplementedError précise la fonction et le système.
type NotImplementedError struct {
	Feature Feature
	OS      string
}

func (e *NotImplementedError) Error() string {
	if e.Feature == Snapshots {
		return fmt.Sprintf("%s : propres à Windows, non pris en charge sous %s (clichés LVM, btrfs, ZFS : EVO-26, à venir)", e.Feature, e.OS)
	}
	if e.Feature == SystemArchive {
		msg := fmt.Sprintf("%s : Linux seulement, non pris en charge sous %s", e.Feature, e.OS)
		if e.OS == "Windows" {
			msg += " (mode système Windows : EVO-27, à venir)"
		}
		return msg
	}
	if e.Feature == DockerVolume {
		return fmt.Sprintf("%s : non pris en charge sous %s (Docker Engine sous Linux uniquement)", e.Feature, e.OS)
	}
	return fmt.Sprintf("%s : non pris en charge sous %s dans cette version (Windows uniquement pour l'instant)", e.Feature, e.OS)
}

// Unwrap : errors.Is(err, ErrNotImplemented).
func (e *NotImplementedError) Unwrap() error { return ErrNotImplemented }

// NotImplemented renvoie l'erreur d'une fonction absente sur ce système.
func NotImplemented(f Feature) error { return &NotImplementedError{Feature: f, OS: OSName()} }

// OSName : nom du système pour les messages.
func OSName() string { return osName(runtime.GOOS) }

func osName(goos string) string {
	switch goos {
	case "windows":
		return "Windows"
	case "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	}
	return goos
}

// Supported indique si la fonction est écrite pour ce système.
func Supported(f Feature) bool { return implemented[f] }

// DevMode : KURA_DEV=1 autorise, hors Windows, les remplaçants de développement
// (secrets non chiffrés, processus lus dans /proc). Jamais en production : ignoré
// dans un processus root, administrateur élevé ou SYSTEM (DevIgnored), sauf dans
// les tests.
func DevMode() bool { return devRequested() && (!elevated() || testing.Testing()) }

// DevIgnored : KURA_DEV=1 demandé mais ignoré, le processus ayant les droits
// d'administration.
func DevIgnored() bool { return devRequested() && elevated() && !testing.Testing() }

func devRequested() bool { return os.Getenv("KURA_DEV") == "1" }

// Require renvoie l'erreur de la première fonction absente, sauf en mode
// développement.
func Require(fs ...Feature) error { return require(Supported, DevMode(), fs...) }

// Missing liste les fonctions absentes parmi fs, mode développement ignoré.
func Missing(fs ...Feature) []Feature {
	var out []Feature
	for _, f := range fs {
		if !Supported(f) {
			out = append(out, f)
		}
	}
	return out
}

func require(supported func(Feature) bool, dev bool, fs ...Feature) error {
	if dev {
		return nil
	}
	for _, f := range fs {
		if !supported(f) {
			return NotImplemented(f)
		}
	}
	return nil
}
