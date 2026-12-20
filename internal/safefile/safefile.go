// Package safefile écrit les fichiers de l'agent dans ses propres dossiers sans jamais
// suivre un lien. Sous Linux, le dossier des données et celui des journaux appartiennent
// au compte du service, alors que des commandes lancées en root y écrivent : un lien
// planté par ce compte ne doit jamais faire écrire root ailleurs.
//
// Hors Windows, le chemin est parcouru depuis le plus proche dossier parent de confiance
// (appartenant à root ou au compte du processus, non modifiable par d'autres) : chaque
// dossier au-dessous est ouvert sans suivre de lien. Un fichier est écrit par un
// temporaire au nom aléatoire créé en exclusif, puis renommé ; un ajout en fin de
// journal refuse un lien, un fichier d'un autre compte ou à plusieurs liens physiques.
// Sous Windows, les dossiers de l'agent sont réservés aux administrateurs et à SYSTEM et
// internal/secdir y refuse les points de reparse.
package safefile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// ErrNotOwned : lien, fichier d'un autre compte ou à plusieurs liens physiques.
var ErrNotOwned = errors.New("fichier refusé : lien, fichier d'un autre compte ou à plusieurs liens physiques")

// ErrLink : un dossier du chemin est un lien.
var ErrLink = errors.New("dossier refusé : lien dans le chemin")

// WriteFile remplace path par data, en mode perm ; les dossiers manquants sont créés en
// 0755.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	return writeFile(filepath.Clean(path), data, perm)
}

// OpenAppend ouvre path pour y ajouter à la fin, créé en perm s'il manque ; les
// dossiers manquants sont créés en 0755.
func OpenAppend(path string, perm os.FileMode) (*os.File, error) {
	return openAppend(filepath.Clean(path), perm)
}

// AppendFile ajoute data à la fin de path (OpenAppend).
func AppendFile(path string, data []byte, perm os.FileMode) error {
	f, err := OpenAppend(path, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func tmpName(name string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "." + name + "-" + hex.EncodeToString(b[:]) + ".tmp"
}
