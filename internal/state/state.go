// Package state lit et écrit status.json et history.jsonl.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Résultats possibles d'un job ou d'une exécution, du meilleur au pire.
const (
	ResultOK        = "ok"
	ResultSkipped   = "skipped"
	ResultWarning   = "warning"
	ResultError     = "error"
	ResultGuard     = "guard"
	ResultCancelled = "cancelled"
	// ResultNotDue : job à fréquence propre (every, days) pas dû à cette exécution. Ni
	// sauté ni en échec : il ne compte pas dans le résultat global (code de sortie 0).
	ResultNotDue = "not_due"
)

var severity = map[string]int{
	ResultOK: 0, ResultNotDue: 0, ResultSkipped: 1, ResultWarning: 1, ResultError: 2, ResultGuard: 3, ResultCancelled: 4,
}

// Worst renvoie le résultat le plus grave.
func Worst(results ...string) string {
	w := ResultOK
	for _, r := range results {
		if severity[r] > severity[w] {
			w = r
		}
	}
	return w
}

// Status est le contenu de status.json.
type Status struct {
	State  string `json:"state"` // running | idle
	RunID  string `json:"run_id"`
	Result string `json:"result,omitempty"`
	DryRun bool   `json:"dry_run,omitempty"`
	// Partial : exécution lancée avec --job, tous les jobs configurés n'ont pas tourné.
	Partial     bool       `json:"partial,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	LastSuccess *time.Time `json:"last_success,omitempty"` // tous les jobs configurés réussis
	// JobLastSuccess : dernière synchronisation réussie (ok ou avertissement) de chaque job.
	JobLastSuccess map[string]time.Time `json:"job_last_success,omitempty"`
	// JobLastResult : résultat du dernier passage réel de chaque job (jamais not_due) ;
	// dit si un job pas dû à cette exécution est à jour.
	JobLastResult map[string]string `json:"job_last_result,omitempty"`
	// JobSince : première exécution où chaque job a figuré dans la configuration ; point
	// de départ du retard d'un job à fréquence propre qui n'a jamais réussi.
	JobSince map[string]time.Time `json:"job_since,omitempty"`
	// PrepareLastSize : taille du dernier résultat réussi de chaque préparation, pour
	// vérifier l'espace libre avant la suivante (export de base : +20 %).
	PrepareLastSize map[string]int64 `json:"prepare_last_size,omitempty"`
	ExitCode        int              `json:"exit_code"`
	Message         string           `json:"message,omitempty"`
	PreTasks        []PreTaskStatus  `json:"pre_tasks,omitempty"`
	Prepares        []PrepareStatus  `json:"prepares,omitempty"`
	Jobs            []JobStatus      `json:"jobs"`
	// Current est le job en cours pendant une exécution (info-bulle de l'icône).
	Current *Progress `json:"current,omitempty"`
	// DurationS : durée totale de l'exécution, de StartedAt à EndedAt.
	DurationS float64 `json:"duration_s,omitempty"`
	// Phases : temps passé dans chaque étape de l'exécution.
	Phases *Phases `json:"phases,omitempty"`
	// NextRun : prochain déclenchement planifié (après la suspension s'il y en a une).
	NextRun *time.Time `json:"next_run,omitempty"`
	// SuspendedUntil : fin de la suspension de la planification en cours (kura-agent suspend).
	SuspendedUntil *time.Time `json:"suspended_until,omitempty"`
	// Machine : système de la machine, relevé à chaque exécution.
	Machine *Machine `json:"machine,omitempty"`
	// Disks : espace libre de chaque volume utilisé (agent, staging, sources des jobs).
	Disks []Disk `json:"disks,omitempty"`
	// Warnings : avertissements qui ne changent pas le résultat (espace libre faible).
	Warnings []string `json:"warnings,omitempty"`
}

// Machine décrit le système. Une valeur introuvable reste vide (omise), jamais devinée.
// Ni adresse, ni compte, ni identifiant matériel : le bilan part chez un tiers.
type Machine struct {
	OS            string     `json:"os"`                // windows, linux, darwin
	OSName        string     `json:"os_name,omitempty"` // « Windows 11 Pro 24H2 », « Debian 12 »
	OSBuild       string     `json:"os_build,omitempty"`
	Kernel        string     `json:"kernel,omitempty"` // Linux
	Arch          string     `json:"arch"`
	BootTime      *time.Time `json:"boot_time,omitempty"`
	AWSCLIVersion string     `json:"aws_cli_version,omitempty"`
	TimeZone      string     `json:"time_zone,omitempty"`
}

// Disk : espace d'un volume et ce qui l'utilise.
type Disk struct {
	Path       string   `json:"path"` // lettre de lecteur (C:\) ou point de montage
	FreeBytes  uint64   `json:"free_bytes"`
	TotalBytes uint64   `json:"total_bytes"`
	UsedBy     []string `json:"used_by"`       // staging (zone de préparation), identifiants des jobs
	Low        bool     `json:"low,omitempty"` // sous le seuil notify.disk_free_warning
}

// Phases : durée de chaque étape d'une exécution, en secondes. Les pré-tâches avancent
// en même temps que les jobs qui n'en dépendent pas : leur somme peut dépasser la
// durée totale.
type Phases struct {
	PreTasksS  float64 `json:"pre_tasks_s"`  // pré-tâches (fermeture d'Outlook, reports compris)
	PrepareS   float64 `json:"prepare_s"`    // préparations, additionnées
	JobsS      float64 `json:"jobs_s"`       // jobs, additionnés
	PostTasksS float64 `json:"post_tasks_s"` // post-tâches (relance d'Outlook)
	// SnapshotS : création et libération des clichés VSS, additionnées (EVO-06).
	SnapshotS float64 `json:"snapshot_s,omitempty"`
}

// Progress situe le job en cours.
type Progress struct {
	Job   string `json:"job"`   // nom du job
	Index int    `json:"index"` // 1..Total
	Total int    `json:"total"`
}

// PreTaskStatus résume une pré-tâche.
type PreTaskStatus struct {
	Process   string `json:"process"`
	Found     int    `json:"found"`  // instances trouvées
	Closed    int    `json:"closed"` // instances arrêtées
	Result    string `json:"result"`
	Sessions  []int  `json:"sessions,omitempty"`
	Graceful  int    `json:"graceful,omitempty"`  // instances fermées par l'icône (fermeture douce)
	Postponed int    `json:"postponed,omitempty"` // reports accordés à l'utilisateur
	Message   string `json:"message,omitempty"`
}

// PrepareStatus résume une préparation (archive, export) faite avant les jobs.
type PrepareStatus struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Result  string `json:"result"`
	Files   int    `json:"files,omitempty"`   // fichiers archivés
	Missing int    `json:"missing,omitempty"` // fichiers illisibles laissés de côté (on_locked: skip)
	Size    int64  `json:"size,omitempty"`    // octets produits
	// Databases : bases exportées (db_export), dans l'ordre.
	Databases []string `json:"databases,omitempty"`
	// Recipients : destinataires du chiffrement (gpg : empreintes ; age : clés publiques).
	Recipients []string `json:"recipients,omitempty"`
	// docker_volume : volumes archivés, conteneurs gelés et durée du gel.
	Volumes   []VolumeStatus `json:"volumes,omitempty"`
	Paused    []string       `json:"paused,omitempty"`
	PauseS    float64        `json:"pause_s,omitempty"`
	DurationS float64        `json:"duration_s"`
	Message   string         `json:"message,omitempty"`
	// System : archive du système (system) ; des nombres seulement, jamais un chemin.
	System *SystemStatus `json:"system,omitempty"`
	// Snapshot, SnapshotError : comme pour un job, source lue dans un cliché VSS (zip,
	// gpg et age avec source ; EVO-06).
	Snapshot      string `json:"snapshot,omitempty"`
	SnapshotError string `json:"snapshot_error,omitempty"`
}

// VolumeStatus : un volume Docker archivé.
type VolumeStatus struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`    // octets de l'archive
	Entries int    `json:"entries"` // fichiers, dossiers et liens
}

// SystemStatus : ce que contient une archive du système (EVO-24).
type SystemStatus struct {
	Entries  int   `json:"entries"`  // fichiers, dossiers et liens
	Size     int64 `json:"size"`     // octets lus, avant compression
	Changed  int   `json:"changed"`  // fichiers modifiés ou disparus pendant la lecture
	Accounts int   `json:"accounts"` // comptes propriétaires distincts
	Mounts   int   `json:"mounts"`   // points de montage non traversés
	// Manifest : entrées du manifeste des droits (/home, /srv) ; Unreadable : celles dont
	// les droits n'ont pas pu être lus.
	Manifest   int `json:"manifest"`
	Unreadable int `json:"unreadable"`
}

// JobStatus résume un job.
type JobStatus struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Result   string `json:"result"`
	Uploaded int    `json:"uploaded"`
	Deleted  int    `json:"deleted"`
	Skipped  int    `json:"skipped,omitempty"`
	// Locked : fichiers verrouillés tolérés (locked_files) toujours pas sauvegardés.
	Locked    int     `json:"locked,omitempty"`
	ExitCode  int     `json:"exit_code"`
	Attempts  int     `json:"attempts"`
	DurationS float64 `json:"duration_s"`
	// GuardS : temps des contrôles avant synchronisation (parcours de la source,
	// simulation et seuils du garde-fou), toutes tentatives comprises.
	GuardS  float64 `json:"guard_s,omitempty"`
	Message string  `json:"message,omitempty"`
	// NextDue : début du prochain jour où un job pas dû le sera (result: not_due).
	NextDue *time.Time `json:"next_due,omitempty"`
	// FailedFiles : fichiers en échec ou ignorés (verrouillés, illisibles) au dernier
	// passage réel, 50 au plus ; FailedTotal les compte tous. L'éditeur de
	// configuration propose de les exclure.
	FailedFiles []string `json:"failed_files,omitempty"`
	FailedTotal int      `json:"failed_total,omitempty"`
	// Snapshot : vss, source lue dans un cliché VSS ; live, lue en direct alors que
	// vss.enabled est vrai ; absent sans clichés configurés (EVO-06).
	Snapshot string `json:"snapshot,omitempty"`
	// SnapshotError : pourquoi le cliché a été impossible (lecture directe ou erreur).
	SnapshotError string `json:"snapshot_error,omitempty"`
}

// Valeurs de JobStatus.Snapshot.
const (
	SnapshotVSS  = "vss"
	SnapshotLive = "live"
)

// WriteAtomic écrit v en JSON dans path sans jamais laisser un fichier à moitié écrit :
// fichier temporaire dans le même dossier, synchronisé, puis renommé.
func WriteAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	// Lisible par tous : l'icône et kura-agent status tournent sous le compte de
	// l'utilisateur ; aucun secret ici. Sous Windows, seuls les droits du dossier comptent.
	return writeFile(path, append(data, '\n'), 0o644)
}

// Read lit status.json ; un fichier absent renvoie (nil, nil).
func Read(path string) (*Status, error) {
	data, err := readFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Status
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s illisible : %w", path, err)
	}
	return &s, nil
}

// HistoryMaxLines borne history.jsonl quelle que soit la durée de conservation :
// une sauvegarde par heure pendant 365 jours donne environ 8 760 lignes.
const HistoryMaxLines = 20000

// HistoryPurge dit ce qu'AppendHistory a retiré.
type HistoryPurge struct {
	Expired int // lignes d'exécutions de plus de keepDays jours
	Capped  int // lignes retirées au-delà de HistoryMaxLines, malgré la durée
}

// AppendHistory ajoute une exécution à l'historique et retire les lignes des
// exécutions de plus de keepDays jours (0 : aucune limite de durée) comptés depuis
// now, puis les plus anciennes au-delà de HistoryMaxLines. Une ligne illisible est
// gardée tant qu'une ligne lisible plus récente ne la rend pas vieille : l'ordre du
// fichier fait foi.
func AppendHistory(path string, s Status, keepDays int, now time.Time) (HistoryPurge, error) {
	var purge HistoryPurge
	line, err := json.Marshal(s)
	if err != nil {
		return purge, err
	}
	lines := readLines(path)
	if keepDays > 0 {
		limit := now.AddDate(0, 0, -keepDays)
		// Dernière ligne trop vieille : elle et tout ce qui la précède partent.
		cut := 0
		for i, l := range lines {
			var h struct {
				StartedAt time.Time `json:"started_at"`
			}
			if json.Unmarshal(l, &h) == nil && !h.StartedAt.IsZero() && h.StartedAt.Before(limit) {
				cut = i + 1
			}
		}
		purge.Expired = cut
		lines = lines[cut:]
	}
	lines = append(lines, line)
	if len(lines) > HistoryMaxLines {
		purge.Capped = len(lines) - HistoryMaxLines
		lines = lines[purge.Capped:]
	}
	return purge, writeLines(path, ".history-*.tmp", lines)
}

// ReadHistory relit history.jsonl sans verrou : AppendHistory remplace le fichier par
// renommage, la lecture voit toujours une version complète. Une ligne illisible
// (ancien format, coupure) est sautée et comptée. Fichier absent : os.ErrNotExist.
func ReadHistory(path string) (runs []Status, unreadable int, err error) {
	data, err := readFile(path)
	// Sous Windows, l'ouverture peut échouer l'instant d'un remplacement : réessayée.
	for i := 1; err != nil && !errors.Is(err, os.ErrNotExist) && i <= 5; i++ {
		time.Sleep(time.Duration(20*i) * time.Millisecond)
		data, err = readFile(path)
	}
	if err != nil {
		return nil, 0, err
	}
	for _, l := range splitLines(data) {
		var s Status
		if json.Unmarshal(l, &s) != nil || s.StartedAt.IsZero() {
			unreadable++
			continue
		}
		runs = append(runs, s)
	}
	return runs, unreadable, nil
}
