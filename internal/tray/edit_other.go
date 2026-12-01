//go:build !windows

package tray

import (
	"fmt"
	"os"

	"github.com/E-C-G/kura-agent/internal/platform"
)

// EditMain : l'éditeur vit dans l'icône, pas encore écrite pour ce système.
func EditMain(EditOptions) int {
	fmt.Fprintln(os.Stderr, "kura-agent config edit :", platform.NotImplemented(platform.Tray))
	return 2
}

// SessionUser : propre à Windows.
func SessionUser() string { return "" }
