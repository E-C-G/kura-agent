//go:build windows

package main

import "github.com/E-C-G/kura-agent/internal/secdir"

// editDirSDDL : SYSTEM et Administrateurs seuls (copie de travail de l'éditeur,
// fichier candidat vérifié avant installation).
const editDirSDDL = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

func secureEditDir(dir string) error { return secdir.Secure(dir, editDirSDDL) }

// cmdConfigEdit : éditeur de l'icône (à venir dans ce lot).
func cmdConfigEdit([]string) int { return exitApplyFailed }
