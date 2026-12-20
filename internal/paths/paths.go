// Package paths centralise les emplacements de kura-agent sur disque.
//
//	              données                          configuration   journaux             secrets
//	Windows       C:\ProgramData\Kura              (données)       (données)\logs       (données)\credentials
//	Linux         /var/lib/kura                    /etc/kura       /var/log/kura        /etc/credstore.encrypted
//	macOS         /Library/Application Support/Kura (données)      /Library/Logs/Kura   (données)/credentials
//
// KURA_DATA_DIR remplace tout (tests, développement) : configuration et journaux
// vont alors sous ce dossier, comme sous Windows.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

type layout struct{ data, config, logs, creds string }

func current() layout {
	return layoutFor(runtime.GOOS, os.Getenv("KURA_DATA_DIR"), os.Getenv("ProgramData"))
}

func layoutFor(goos, override, programData string) layout {
	if override != "" {
		return layout{override, override, filepath.Join(override, "logs"), filepath.Join(override, "credentials")}
	}
	switch goos {
	case "windows":
		if programData == "" {
			programData = `C:\ProgramData`
		}
		d := filepath.Join(programData, "Kura")
		return layout{d, d, filepath.Join(d, "logs"), filepath.Join(d, "credentials")}
	case "darwin":
		// Chemins Unix, écrits tels quels (filepath.Join les écrirait à la façon du
		// système de compilation).
		d := "/Library/Application Support/Kura"
		return layout{d, d, "/Library/Logs/Kura", d + "/credentials"}
	default:
		// Secrets chiffrés par systemd-creds, à l'emplacement standard de systemd.
		return layout{"/var/lib/kura", "/etc/kura", "/var/log/kura", "/etc/credstore.encrypted"}
	}
}

// DataDir : état, coffre, bilans en attente.
func DataDir() string { return current().data }

// ConfigDir : dossier de la configuration.
func ConfigDir() string { return current().config }

// LogsDir : dossier des journaux.
func LogsDir() string { return current().logs }

// ConfigFile est le fichier de configuration par défaut.
func ConfigFile() string { return filepath.Join(current().config, "config.yaml") }

// StatusFile est l'état courant, relu par les icônes.
func StatusFile() string { return filepath.Join(DataDir(), "status.json") }

// HistoryFile garde une ligne JSON par exécution.
func HistoryFile() string { return filepath.Join(DataDir(), "history.jsonl") }

// RunsDir contient un dossier de journaux par exécution.
func RunsDir() string { return filepath.Join(current().logs, "runs") }

// CredentialsDir contient le coffre de secrets (DPAPI sous Windows, systemd-creds
// sous Linux).
func CredentialsDir() string { return current().creds }

// PendingDir garde les bilans webhook non envoyés, renvoyés à l'exécution suivante.
func PendingDir() string { return filepath.Join(DataDir(), "pending") }

// QuarantineFile : préfixes du bucket jamais servis depuis l'icône (liens apparus
// pendant une sauvegarde).
func QuarantineFile() string { return filepath.Join(DataDir(), "quarantine.json") }

// LockedFile : fichiers verrouillés tolérés (locked_files), suivis jusqu'à leur envoi.
func LockedFile() string { return filepath.Join(DataDir(), "locked.json") }

// DockerPausedFile : conteneurs gelés par une préparation docker_volume, notés avant le
// gel pour être dégelés par l'exécution suivante si l'agent est tué entre-temps.
func DockerPausedFile() string { return filepath.Join(DataDir(), "docker-paused.json") }

// VerifyFile : dernier test de restauration (kura-agent verify, status).
func VerifyFile() string { return filepath.Join(DataDir(), "verify.json") }

// VerificationsFile : une ligne par test de restauration, les 200 derniers.
func VerificationsFile() string { return filepath.Join(DataDir(), "verifications.jsonl") }

// VerifyDir : copies téléchargées par un test de restauration, effacées à sa fin
// (réservé aux administrateurs, ou au compte de l'agent en 0700).
func VerifyDir() string { return filepath.Join(DataDir(), "verify") }

// CertificatesDir : certificats de PRA signés (kura-agent certificate, EVO-22).
func CertificatesDir() string { return filepath.Join(DataDir(), "certificates") }

// VerifyLogsDir : journaux des tests de restauration (un dossier par test).
func VerifyLogsDir() string { return filepath.Join(current().logs, "verify") }

// RestoreFile : dernière restauration (kura-agent status).
func RestoreFile() string { return filepath.Join(DataDir(), "restore.json") }

// SuspendFile est la suspension de la planification (kura-agent suspend).
func SuspendFile() string { return filepath.Join(DataDir(), "suspend.json") }

// StagingDir : zone de préparation (exports, archives) remplie avant les jobs et vidée
// à la fin de chaque exécution ; réservée à l'agent.
func StagingDir() string { return filepath.Join(DataDir(), "staging") }

// KnownConfigFile : copie de la dernière configuration installée par install ou
// config apply, ou vue par une exécution ; une configuration qui en diffère a été
// modifiée hors de Kura (EVO-31).
func KnownConfigFile() string { return filepath.Join(DataDir(), "config.known.yaml") }
