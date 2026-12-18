package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Locked est le contenu de locked.json : les fichiers verrouillés tolérés par
// locked_files, par job puis par chemin relatif à la source (barres « / »), jusqu'à ce
// qu'une synchronisation les envoie. Fichier à part de status.json : il peut compter des
// centaines d'entrées, que history.jsonl n'a pas à recopier à chaque exécution.
type Locked struct {
	Jobs map[string]map[string]*LockedEntry `json:"jobs,omitempty"`
}

// LockedEntry suit un fichier verrouillé.
type LockedEntry struct {
	// Since : première synchronisation où le fichier n'a pas pu être ouvert, depuis son
	// dernier envoi réussi (ou depuis toujours).
	Since time.Time `json:"since"`
	Last  time.Time `json:"last"` // dernière synchronisation où il était verrouillé
	// InBucket : une copie existe dans le bucket ; nil tant que ce n'est pas vérifié.
	InBucket *bool `json:"in_bucket,omitempty"`
}

// ReadLocked lit locked.json ; un fichier absent donne un état vide.
func ReadLocked(path string) (*Locked, error) {
	l := &Locked{Jobs: map[string]map[string]*LockedEntry{}}
	data, err := readFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(data, l); err != nil {
		return &Locked{Jobs: map[string]map[string]*LockedEntry{}}, fmt.Errorf("%s illisible : %w", path, err)
	}
	if l.Jobs == nil {
		l.Jobs = map[string]map[string]*LockedEntry{}
	}
	return l, nil
}

// WriteLocked réécrit locked.json (écriture atomique).
func WriteLocked(path string, l *Locked) error { return WriteAtomic(path, l) }
