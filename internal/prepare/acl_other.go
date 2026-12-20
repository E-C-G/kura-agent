//go:build !linux && !windows

package prepare

import (
	"os/exec"
	"strings"
)

// extendedACL : macOS, les ACL ne se lisent pas sans cgo : /bin/ls -ld marque d'un « + »
// les droits d'un fichier qui en porte une. Sans réponse lisible, on ne sait pas : refusé.
func extendedACL(p string) bool {
	out, err := exec.Command("/bin/ls", "-ld", "--", p).Output()
	if err != nil {
		return true
	}
	return aclMarked(string(out))
}

// aclMarked : la colonne des droits de ls -l se termine par « + » (ACL étendue).
func aclMarked(line string) bool {
	mode, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	return len(mode) < 10 || strings.HasSuffix(mode, "+")
}
