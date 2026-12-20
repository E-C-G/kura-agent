package state

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Suspension est le contenu de suspend.json : tant qu'elle court, les exécutions
// planifiées (run --scheduled) se terminent aussitôt sans rien faire.
type Suspension struct {
	Until time.Time `json:"until"`
	By    string    `json:"by,omitempty"`
	At    time.Time `json:"at"`
}

// Active indique si la suspension court encore.
func (s *Suspension) Active(now time.Time) bool { return s != nil && now.Before(s.Until) }

// ReadSuspension relit suspend.json ; nil s'il n'existe pas.
func ReadSuspension(path string) (*Suspension, error) {
	data, err := readFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s Suspension
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s illisible : %w", path, err)
	}
	return &s, nil
}

// WriteSuspension enregistre une suspension (écriture atomique) et la note dans
// suspensions.jsonl, à côté.
func WriteSuspension(path string, s Suspension) error {
	if err := WriteAtomic(path, s); err != nil {
		return err
	}
	logSuspension(path, s)
	return nil
}

// ClearSuspension reprend la planification ; absente n'est pas une erreur. Une
// suspension en cours est notée close dans suspensions.jsonl.
func ClearSuspension(path string) error {
	cur, _ := ReadSuspension(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if now := time.Now(); cur.Active(now) {
		logSuspension(path, Suspension{Until: now, By: cur.By, At: now})
	}
	return nil
}

// SuspensionLogMax : entrées gardées dans suspensions.jsonl.
const SuspensionLogMax = 1000

// SuspensionLogFile : journal des suspensions, à côté de suspend.json. kura-agent
// history en retire les heures suspendues des exécutions prévues.
func SuspensionLogFile(suspendFile string) string {
	return filepath.Join(filepath.Dir(suspendFile), "suspensions.jsonl")
}

// logSuspension ajoute une entrée au journal des suspensions. Chaque entrée vaut
// jusqu'à Until ou jusqu'à l'entrée suivante (reprise : Until = At). Sans effet sur
// la suspension elle-même si l'écriture échoue.
func logSuspension(suspendFile string, s Suspension) {
	path := SuspensionLogFile(suspendFile)
	line, err := json.Marshal(s)
	if err != nil {
		return
	}
	lines := readLines(path)
	lines = append(lines, line)
	if len(lines) > SuspensionLogMax {
		lines = lines[len(lines)-SuspensionLogMax:]
	}
	_ = writeLines(path, ".suspensions-*.tmp", lines)
}

// ReadSuspensionLog relit suspensions.jsonl dans l'ordre ; les lignes illisibles
// sont sautées, un fichier absent donne une liste vide.
func ReadSuspensionLog(suspendFile string) []Suspension {
	var out []Suspension
	for _, l := range readLines(SuspensionLogFile(suspendFile)) {
		var s Suspension
		if json.Unmarshal(l, &s) == nil && !s.At.IsZero() {
			out = append(out, s)
		}
	}
	return out
}

// readLines lit les lignes non vides d'un fichier JSON Lines ; absent : aucune.
func readLines(path string) [][]byte {
	data, err := readFile(path)
	if err != nil {
		return nil
	}
	return splitLines(data)
}

// splitLines découpe un contenu JSON Lines en lignes non vides.
func splitLines(data []byte) [][]byte {
	var lines [][]byte
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if l := bytes.TrimSpace(sc.Bytes()); len(l) > 0 {
			lines = append(lines, append([]byte(nil), l...))
		}
	}
	return lines
}

// writeLines remplace path par lines, par fichier temporaire renommé (lecteurs
// jamais face à un fichier à moitié écrit), lisible par tous.
func writeLines(path, _ string, lines [][]byte) error {
	return writeFile(path, append(bytes.Join(lines, []byte("\n")), '\n'), 0o644)
}

// AppendCapped ajoute v en JSON à la fin du fichier JSON Lines path et ne garde que
// les maxLines dernières lignes (verifications.jsonl).
func AppendCapped(path string, v any, maxLines int) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	lines := append(readLines(path), line)
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return writeLines(path, ".jsonl-*.tmp", lines)
}

// ReadLines relit un fichier JSON Lines (lignes non vides) ; absent : os.ErrNotExist.
func ReadLines(path string) ([][]byte, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, err
	}
	return splitLines(data), nil
}

// Posted indique si la suspension s a été posée par kura-agent suspend : la
// commande note chaque suspension dans suspensions.jsonl, et la dernière entrée du
// journal est alors s elle-même. Un suspend.json écrit autrement (à la main, par un
// autre programme) n'y correspond pas.
func Posted(suspendFile string, s *Suspension) bool {
	if s == nil {
		return false
	}
	log := ReadSuspensionLog(suspendFile)
	if len(log) == 0 {
		return false
	}
	l := log[len(log)-1]
	return l.Until.Equal(s.Until) && l.At.Equal(s.At) && l.By == s.By
}
