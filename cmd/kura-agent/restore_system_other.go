//go:build !linux

package main

import (
	"fmt"
	"io"

	"github.com/E-C-G/kura-agent/internal/platform"
	"github.com/E-C-G/kura-agent/pkg/config"
)

// restoreSystem : Linux seulement ; déjà refusé à la lecture des options.
func restoreSystem(_, stderr io.Writer, _ restoreDeps, _ *config.Config, _ systemOptions) int {
	fmt.Fprintf(stderr, "Refusé : %v\n", platform.NotImplemented(platform.SystemArchive))
	return exitRestoreRefused
}
