//go:build !windows

package main

import (
	"fmt"
	"os"

	"github.com/E-C-G/kura-agent/internal/secdir"
)

// secureEditDir : dossier réservé à root (0700), créé s'il manque.
func secureEditDir(dir string) error { return secdir.Secure(dir, "") }

// cmdConfigEdit : l'éditeur vit dans l'icône, propre à Windows. Ailleurs :
// modifier un fichier puis sudo kura-agent config apply FICHIER.
func cmdConfigEdit([]string) int {
	fmt.Fprintln(os.Stderr, "config edit : éditeur de l'icône, propre à Windows ; ici : modifier une copie puis « sudo kura-agent config apply FICHIER »")
	return exitApplyFailed
}
