//go:build !windows

package secdir

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// Secure : hors Windows, crée le dossier en 0700 et vérifie, comme sous Windows, qu'il
// n'est pas un lien et qu'il appartient au compte du processus (root pour les commandes
// d'administration) ; les dossiers de l'agent sont protégés par leurs droits Unix
// (internal/setup, internal/creds).
func Secure(dir, _ string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return CheckOwnDir(dir)
}

// CheckOwnDir : dir est un vrai dossier (pas un lien) du compte du processus ; ses droits
// sont ramenés à 0700.
func CheckOwnDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("%s : %w", dir, ErrNotDir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%s : %w", dir, ErrOwner)
	}
	return os.Chmod(dir, 0o700)
}

// ErrNotDir : lien ou autre chose qu'un dossier à la place d'un dossier de l'agent.
var ErrNotDir = errors.New("lien ou fichier à la place du dossier")

// ErrOwner : dossier d'un autre compte.
var ErrOwner = errors.New("dossier d'un autre compte")
