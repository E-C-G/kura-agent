//go:build !windows

package state

import (
	"os"

	"github.com/E-C-G/kura-agent/internal/safefile"
)

// writeFile : temporaire au nom aléatoire, synchronisé, renommé ; jamais à travers un
// lien (le dossier des données appartient au compte du service sous Linux, et des
// commandes lancées en root y écrivent).
func writeFile(path string, data []byte, perm os.FileMode) error {
	return safefile.WriteFile(path, data, perm)
}

func readFile(path string) ([]byte, error) { return os.ReadFile(path) }
